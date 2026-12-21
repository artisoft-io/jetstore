// Package migratedb applies the JetStore *system* table schema -- the tables
// described by jets_schema.json, which is baked into the image.
//
// **It exists because that migration had exactly one entry point and that entry
// point cannot run early.** The only caller was the update_db binary, and
// update_db's last stage is unconditional and reads
// $WORKSPACES_HOME/$WORKSPACE/build/tables.json (`doJob`,
// `jets/update_db/main.go`) -- a file the workspace compile writes
// (`compileWorkspaceV2`, `jets/workspace/compile_workspace_v2.go`) and which
// every workspace .gitignore excludes. (Since 2026-11-14 the stage skips a missing
// file under JETSTORE_DEV_MODE, a workstation setting: `readTableMap`.) So the
// *process* is downstream of the compile even though the system half of its work
// is not: MigrateDb read only the schema file, and UpdateTableSchema only the
// database.
//
// Splitting the workspace-independent half out is what lets the apiserver bring
// the system tables to the deployed release before anything reads or writes one.
// The domain-table half stays in update_db, where the compile has already run.
//
// The two callers run the same code: update_db's -migrateDb and the apiserver's
// checkSystemTablesVersion (`checkSystemTablesVersion`,
// `jets/apiserver/server.go`). On a release bump both fire, which is a second
// idempotent pass rather than a second migration -- UpdateTable emits
// ADD COLUMN IF NOT EXISTS, DROP COLUMN IF EXISTS and CREATE/DROP INDEX IF NOT
// EXISTS, and adds a named constraint only when the existing schema does not carry
// it (`jets/schema/schema.go`'s `UpdateTable`).
package migratedb

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SchemaFileName is the JetStore system schema definition, from JETS_SCHEMA_FILE
// when it is set and jets_schema.json relative to the working directory otherwise.
//
// **Both callers resolve it identically and that is not a coincidence.** The image
// sets JETS_SCHEMA_FILE=/usr/local/bin/jets_schema.json
// (`dockerfiles/Dockerfile.ui_service_ws:70`), and RunUpdateDb passes os.Environ()
// through and sets no cmd.Dir (`RunUpdateDb`,
// `jets/datatable/workspace_helper_functions.go`), so the child inherited the
// apiserver's environment and working directory already. Calling in process
// changes nothing about which file is read.
func SchemaFileName() string {
	if name := os.Getenv("JETS_SCHEMA_FILE"); name != "" {
		return name
	}
	return "jets_schema.json"
}

// MigrateSystemTables brings the jetsapi system tables to the schema described by
// SchemaFileName, then installs the agentic audit store, which rides the same
// migration and whose DDL is generated from the jets_agentic model.
//
// A table marked deleted is dropped; every other one is created if absent and
// altered towards the definition if present.
func MigrateSystemTables(ctx context.Context, dbpool *pgxpool.Pool) error {
	schemaFname := SchemaFileName()
	file, err := os.Open(schemaFname)
	if err != nil {
		return fmt.Errorf("error while opening jetstore schema file: %v", err)
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	var schemaDef []schema.TableDefinition
	if err := dec.Decode(&schemaDef); err != nil {
		return fmt.Errorf("error while decoding jstore schema: %v", err)
	}
	if err = checkNewConstraints(dbpool, schemaDef); err != nil {
		return err
	}
	clashes, err := checkNewUniqueIndexes(dbpool, schemaDef)
	if err != nil {
		return err
	}
	for i := range schemaDef {
		log.Println("Got schema for", schemaDef[i].SchemaName, ".", schemaDef[i].TableName)
		if schemaDef[i].Deleted {
			if err = schemaDef[i].DropTable(dbpool); err != nil {
				return fmt.Errorf("error while droping table: %v", err)
			}
			continue
		}
		if err = schemaDef[i].UpdateTableSchema(dbpool, false); err != nil {
			return fmt.Errorf("error while migrating jetstore schema: %v", err)
		}
	}
	reportUniqueIndexClashes(dbpool, clashes)
	if err = validateChecks(dbpool, schemaDef); err != nil {
		return err
	}
	if err = syncColumnDefaults(ctx, dbpool, schemaDef); err != nil {
		return err
	}
	// The agentic audit store rides the same migration; its DDL is
	// generated from the jets_agentic model and idempotent.
	log.Println("Installing jetsapi.agent_audit (agentic audit store)")
	if err = audit.InstallSchema(ctx, dbpool); err != nil {
		return err
	}
	return nil
}

// checkNewConstraints counts, before any table is changed, the rows that each
// CHECK constraint the migration adds would refuse. A constraint that some rows
// violate is added NOT VALID (MarkCheckNotValid), so that the migration goes on
// and the apiserver starts: rows written from then on are checked, and the
// rows already there are not. A warning names the table, the constraint, the
// count of rows and the query that finds them; validateChecks validates the
// constraint at a later migration, once no row violates it.
//
// Until 2026-12-14 such a row stopped the migration before it changed any
// table, and the apiserver, which migrates at its first start of a release,
// did not start; the error was seen only in its log. The first CHECK
// constraints, which keep an empty client out of the tables whose client names
// a client, came on 2026-12-13.
func checkNewConstraints(dbpool *pgxpool.Pool, schemaDef []schema.TableDefinition) error {
	for i := range schemaDef {
		violations, err := schemaDef[i].NewCheckViolations(dbpool)
		if err != nil {
			return fmt.Errorf("while checking the constraints the migration adds: %v", err)
		}
		for _, v := range violations {
			schemaDef[i].MarkCheckNotValid(v.Constraint.Name)
			log.Printf("WARNING: %s; the migration adds the constraint NOT VALID: rows written from now on are "+
				"checked, these are not. Find them with SELECT * FROM %s WHERE NOT (%s), then correct or delete "+
				"them; a later migration validates the constraint once none is left", v, v.Table, v.Expression)
		}
	}
	return nil
}

// checkNewUniqueIndexes finds, before any table is changed, the unique
// indexes the migration creates that rows already clash on
// (NewUniqueIndexClashes), and makes UpdateTable skip each (SkipIndex), so
// that the migration goes on and the apiserver starts. It logs a warning for
// each, naming the clashing rows' values and the query that finds them, and
// returns them for reportUniqueIndexClashes, which records them once the
// tables are migrated. Every migration counts again, and the one that finds
// no clash creates the index.
//
// The first is client_registry's unique index on lower(client), since
// 2026-12-19: a client's init script is found by the lower-cased name
// (process_config/<client>_workspace_init_db.sql), so two clients whose
// names differ only in letter case read the same script.
func checkNewUniqueIndexes(dbpool *pgxpool.Pool, schemaDef []schema.TableDefinition) ([]schema.UniqueIndexClash, error) {
	var all []schema.UniqueIndexClash
	for i := range schemaDef {
		clashes, err := schemaDef[i].NewUniqueIndexClashes(dbpool)
		if err != nil {
			return nil, fmt.Errorf("while checking the unique indexes the migration creates: %v", err)
		}
		for _, c := range clashes {
			schemaDef[i].SkipIndex(c.Index.IndexName)
			log.Printf("WARNING: %s", uniqueIndexClashMessage(c))
		}
		all = append(all, clashes...)
	}
	return all, nil
}

// uniqueIndexClashMessage is the warning for a unique index the migration
// does not create, logged and recorded in reported_event. Where
// client_registry's names clash with a platform client's in another case, it
// names the platform client as the one to keep (platformClientsToKeep).
func uniqueIndexClashMessage(c schema.UniqueIndexClash) string {
	keep := platformClientsToKeep(c)
	if len(keep) == 0 {
		return fmt.Sprintf("%s. Find them with %s, then rename or delete all but one row of each; "+
			"a later migration creates the index once none is left", c, c.FindQuery)
	}
	return fmt.Sprintf("%s. Find them with %s, then rename or delete all but one row of each, keeping the "+
		"platform client, which jets_init_db.sql writes at every base init and the platform's own "+
		"configurations name: %s; a later migration creates the index once none is left",
		c, c.FindQuery, strings.Join(keep, "; "))
}

// platformClients are the clients jets_init_db.sql deletes and inserts again
// into jetsapi.client_registry at every base init. They are listed in update_db
// too (platformClients, jets/update_db/platform_clients.go) and in the export
// of all clients (PlatformClients, jets/datatable/wsfile/save_client_config.go).
var platformClients = []string{"Any", "JetsA"}

// platformClientsToKeep is, for each group of a clash on client_registry's
// lower(client) that holds a platform client's name in some case, what to do
// with it: `keep Any and rename or delete any`. A group that lacks the
// platform client itself, which a deletion leaves, gets the same advice, since
// the next base init inserts it beside them while the index does not exist.
// It is empty for any other clash, which gets the generic advice.
func platformClientsToKeep(c schema.UniqueIndexClash) []string {
	if c.Table != "jetsapi.client_registry" || c.Expressions != "lower(client)" {
		return nil
	}
	var keep []string
	for _, group := range c.Groups {
		// A group is the clashing rows' clients joined with ", "
		// (NewUniqueIndexClashes). A client name may hold one, but then a
		// piece is not a platform client's name, and the group is not one.
		names := strings.Split(group, ", ")
		for _, p := range platformClients {
			if slices.ContainsFunc(names, func(n string) bool { return strings.ToLower(n) != strings.ToLower(p) }) {
				continue
			}
			var others []string
			for _, n := range names {
				if n != p {
					others = append(others, n)
				}
			}
			keep = append(keep, fmt.Sprintf("keep %s and rename or delete %s", p, strings.Join(others, ", ")))
		}
	}
	return keep
}

// reportUniqueIndexClashes records in reported_event each unique index the
// migration did not create (checkNewUniqueIndexes), once per migration while
// rows clash on it. The table exists by now, since every table was updated.
func reportUniqueIndexClashes(dbpool *pgxpool.Pool, clashes []schema.UniqueIndexClash) {
	for _, c := range clashes {
		reportedevent.ReportOrLog(context.Background(), dbpool, reportedevent.Event{
			Severity: reportedevent.SeverityWarning,
			Source:   reportedevent.SourceMigrateDb,
			Code:     reportedevent.UniqueIndexNotCreated,
			Message:  uniqueIndexClashMessage(c),
			Details: map[string]any{"table": c.Table, "index": c.Index.IndexName,
				"expression": c.Expressions, "clashes": c.Groups},
		})
	}
}

// validateChecks validates each CHECK constraint a table carries NOT VALID
// that no row violates any more (ValidateChecks), and warns of each that some
// rows still violate.
func validateChecks(dbpool *pgxpool.Pool, schemaDef []schema.TableDefinition) error {
	for i := range schemaDef {
		remaining, err := schemaDef[i].ValidateChecks(dbpool)
		if err != nil {
			return err
		}
		for _, v := range remaining {
			message := fmt.Sprintf("constraint %s of %s is NOT VALID: %d row(s) violate it (%s). Find them with "+
				"SELECT * FROM %s WHERE NOT (%s), then correct or delete them; a later migration validates the "+
				"constraint once none is left", v.Constraint.Name, v.Table, v.Rows, v.Constraint.Definition,
				v.Table, v.Expression)
			log.Printf("WARNING: %s", message)
			// Recorded as well as logged, once per migration while it lasts: the
			// table exists by now, since every table was updated above.
			reportedevent.ReportOrLog(context.Background(), dbpool, reportedevent.Event{
				Severity: reportedevent.SeverityWarning,
				Source:   reportedevent.SourceMigrateDb,
				Code:     reportedevent.CheckConstraintNotValid,
				Message:  message,
				Details: map[string]any{"table": v.Table, "constraint": v.Constraint.Name,
					"expression": v.Expression, "rows": v.Rows},
			})
		}
	}
	return nil
}

// syncedDefaults are the columns whose default is set from the schema on every
// migration. UpdateTable only adds a missing column (ADD COLUMN IF NOT EXISTS),
// so a default changed in jets_schema.json reaches a new installation and not an
// existing table, which keeps the one it was created with. Listed here, the
// existing table takes it too.
//
// process_config.state_machine_name defaulted to a state machine removed in
// release 3.1.0, and defaults to cpipesSM since 2026-11-29; devmode_code
// defaulted to a code of the server path removed with it, and defaults to
// run_cpipes_reports since 2026-11-29.
var syncedDefaults = []struct{ schema, table, column string }{
	{"jetsapi", "process_config", "state_machine_name"},
	{"jetsapi", "process_config", "devmode_code"},
}

// syncColumnDefaults sets each of syncedDefaults' columns' default to the one
// schemaDef gives it. It is idempotent, and a table that does not exist yet is
// left to the create.
func syncColumnDefaults(ctx context.Context, dbpool *pgxpool.Pool, schemaDef []schema.TableDefinition) error {
	for _, sd := range syncedDefaults {
		def, err := columnDefault(schemaDef, sd.schema, sd.table, sd.column)
		if err != nil {
			return err
		}
		stmt := fmt.Sprintf("ALTER TABLE IF EXISTS %s ALTER COLUMN %s SET DEFAULT %s",
			pgx.Identifier{sd.schema, sd.table}.Sanitize(), pgx.Identifier{sd.column}.Sanitize(), def)
		if _, err = dbpool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("while setting the default of %s.%s.%s: %v", sd.schema, sd.table, sd.column, err)
		}
	}
	return nil
}

// columnDefault is the default schemaDef gives a column, which must have one.
func columnDefault(schemaDef []schema.TableDefinition, schemaName, table, column string) (string, error) {
	for i := range schemaDef {
		td := &schemaDef[i]
		if td.SchemaName != schemaName || td.TableName != table || td.Deleted {
			continue
		}
		for j := range td.Columns {
			col := &td.Columns[j]
			if col.ColumnName == column && !col.Deleted && col.Default != "" {
				return col.Default, nil
			}
		}
	}
	return "", fmt.Errorf("error: the schema gives %s.%s.%s no default to set", schemaName, table, column)
}
