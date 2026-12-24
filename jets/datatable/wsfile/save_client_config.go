package wsfile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/platformclient"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file contains function to save client configuration to local workspace

// SaveClientConfig writes a client's configuration, as ExportClientConfig
// builds it, to process_config/<client>_workspace_init_db.sql in the local
// workspace and in the database, as an override.
func SaveClientConfig(dbpool *pgxpool.Pool, workspaceName, clientName, userEmail string) error {
	script, err := ExportClientConfig(dbpool, clientName)
	if err != nil {
		return err
	}
	err = SaveContent(dbpool, workspaceName,
		fmt.Sprintf("process_config/%s_workspace_init_db.sql", strings.ToLower(clientName)),
		script, userEmail)
	if err != nil {
		return fmt.Errorf("while saving %s client to local workspace and DB: %v", clientName, err)
	}
	return nil
}

// AllClients is the client the export dialog sends to export every client.
const AllClients = "*"

// ExportableClients is every registered client but JetStore's own, by name:
// the clients an export of all clients writes. The platform clients
// (platformclient.Names) are the clients jets_init_db.sql writes itself, with
// their process inputs. No workspace carries their configuration, so an export
// of all clients leaves them out: a workspace script for one of them would
// write JetStore's own rows a second time.
func ExportableClients(dbpool *pgxpool.Pool) ([]string, error) {
	rows, err := dbpool.Query(context.Background(),
		`SELECT client FROM jetsapi.client_registry WHERE client <> ALL($1) ORDER BY client`, platformclient.Names())
	if err != nil {
		return nil, fmt.Errorf("while listing the clients to export: %v", err)
	}
	clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while listing the clients to export: %v", err)
	}
	return clients, nil
}

// SaveAllClientConfigs writes every exportable client's configuration, as
// SaveClientConfig does for one, and returns the clients it wrote. A client
// whose export is refused (a dangling reference, say) does not stop the
// others: the error names each one refused, with its reason.
func SaveAllClientConfigs(dbpool *pgxpool.Pool, workspaceName, userEmail string) ([]string, error) {
	return saveEachClient(dbpool, func(client string) error {
		return SaveClientConfig(dbpool, workspaceName, client, userEmail)
	})
}

func saveEachClient(dbpool *pgxpool.Pool, save func(client string) error) ([]string, error) {
	clients, err := ExportableClients(dbpool)
	if err != nil {
		return nil, err
	}
	saved := make([]string, 0, len(clients))
	var refused []string
	for _, client := range clients {
		if err := save(client); err != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", client, err))
			continue
		}
		saved = append(saved, client)
	}
	if len(refused) > 0 {
		return saved, fmt.Errorf("exported %d of %d clients; not exported: %s",
			len(saved), len(clients), strings.Join(refused, "; "))
	}
	return saved, nil
}

// ExportClientConfig returns the script that loads a client's configuration
// into a database: the script update_db runs for the client.
//
// The script names every row another row refers to by its alternate key, never
// by its serial key. A serial key is a number the exporting database assigned,
// and another database has assigned its own: on a new installation
// jets_init_db.sql takes keys 1 and 2 for JetStore's own process inputs. Until
// 2026-11-29 the script carried process_input's key and the pipeline
// configurations' references to it as numbers, so an input whose key the
// database had already given away was dropped by ON CONFLICT DO NOTHING, with
// no error, and the client's pipelines named somebody else's input. So:
//
//   - process_input is written without its key, and inserted on its unique
//     constraint (client, object_type, source_type, table_name,
//     entity_rdf_type, lookback_periods): a row the database has keeps its key
//     and takes the script's other values, a new one takes the next serial, and
//     the client's rows the script does not name are deleted, as before. Loading
//     the script twice changes nothing.
//   - pipeline_config's main_process_input_key, merged_process_input_keys and
//     injected_process_input_keys are written as lookups of process_input by
//     that alternate key, the arrays in their order; pipeline_config's,
//     rule_config's and rule_configv2's process_config_key as a lookup of
//     process_config by process_name, which is unique. A workspace authors most
//     process keys, but JetStore's own processes take theirs from the serial.
//   - pipeline_config has no unique columns but its key, so its rows are
//     matched with the client's on every column (matchingStatement): a
//     pipeline the script names as the database holds it keeps its key, which
//     the client's past runs name (pipeline_execution_status.pipeline_config_key).
//   - before each table whose rows hold lookups, a DO block checks that every
//     row they name exists, and stops the script with an error naming the ones
//     that do not. The whole script runs as one statement batch, which
//     PostgreSQL runs in one transaction, so a script stopped there loads
//     nothing. A lookup that found nothing would otherwise be a NULL in an array,
//     which no constraint refuses.
//
// A reference to a row the exporting database does not have cannot be written
// by its alternate key, so the export fails, naming the row and the key, rather
// than write a script that would not load or drop the reference.
//
// A script written before 2026-11-29, with its keys, still loads as it always
// has, and the next export of the client writes it in this form.
func ExportClientConfig(dbpool *pgxpool.Pool, clientName string) (string, error) {
	var buf strings.Builder
	var err error
	buf.WriteString("-- =============================================================================================================\n")
	buf.WriteString(fmt.Sprintf("-- %s\n", clientName))
	buf.WriteString(fmt.Sprintf("-- generated on %v\n", time.Now()))
	buf.WriteString("-- =============================================================================================================\n")
	buf.WriteString("-- Jets Database Init Script\n")

	// Approach, for each table of interest:
	//	- specify the delete and the select criteria
	//	- Get the list of columns and data type of the table from jets schema definition
	//	- Make the select statement with the list of columns
	//	- Create the insert statement with the list of columns
	//	- Make an list of any based on columns spec to read each row
	//	- Write each row based on the data type of the any, a reference to
	//	  another table's row as a lookup by its alternate key
	//  - Write the insert termination clause
	jetsSchema, err := getJetsSchema()
	if err != nil {
		return "", fmt.Errorf("while reading JetStore DB schema from file: %v", err)
	}
	keys, err := loadKeyRefs(dbpool)
	if err != nil {
		return "", err
	}
	processRef := map[string]refKind{"process_config_key": processKeyRef}

	tables := []tableExport{
		{table: "client_registry", whereColumn: "client", orderBy: "client", skipKey: true, oneLinePerRow: true},
		{table: "client_org_registry", whereColumn: "client", orderBy: "org", skipKey: true, oneLinePerRow: true},
		{table: "source_config", whereColumn: "client", orderBy: "key", skipKey: true},
		{table: "rule_config", whereColumn: "client", orderBy: "process_name, client, subject, predicate, object",
			skipKey: true, oneLinePerRow: true, refs: processRef},
		{table: "rule_configv2", whereColumn: "client", orderBy: "key", skipKey: true, refs: processRef},
		{table: "process_input", whereColumn: "client", skipKey: true, oneLinePerRow: true,
			orderBy:  strings.Join(processInputAltKey, ", "),
			upsertOn: processInputAltKey},
		{table: "pipeline_config", whereColumn: "client", orderBy: "key", skipKey: true, matchAll: true, refs: map[string]refKind{
			"process_config_key":          processKeyRef,
			"main_process_input_key":      inputKeyRef,
			"merged_process_input_keys":   inputKeysRef,
			"injected_process_input_keys": inputKeysRef,
		}},
	}
	for _, t := range tables {
		t.whereValue = clientName
		if err = exportTable(dbpool, jetsSchema, keys, t, &buf); err != nil {
			return "", fmt.Errorf("while reading table %s: %v", t.table, err)
		}
	}

	// Get the list of staging tables from source_config table
	stagingTables := make([]string, 0)
	rows, err := dbpool.Query(context.Background(),
		"SELECT table_name FROM jetsapi.source_config WHERE client = $1 ORDER BY table_name", clientName)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("while reading staging table names from table source_config: %v", err)
		}
	} else {
		for rows.Next() {
			var stagingTableName string
			if err := rows.Scan(&stagingTableName); err != nil {
				rows.Close()
				return "", err
			}
			stagingTables = append(stagingTables, stagingTableName)
		}
		rows.Close()
	}

	// Write jetsapi.process_mapping
	tableName := "process_mapping"
	for i := range stagingTables {
		err = writeTable(dbpool, jetsSchema, tableName, "table_name", stagingTables[i], "key", true, true, &buf)
		if err != nil {
			return "", fmt.Errorf("while reading table %s: %v", tableName, err)
		}
	}
	buf.WriteString("\n-- End of Export Client Script\n")
	return buf.String(), nil
}

// processInputAltKey is process_input's alternate key, the columns of its
// unique constraint process_input_unique_cstraintv4.
var processInputAltKey = []string{"client", "object_type", "source_type", "table_name", "entity_rdf_type", "lookback_periods"}

// inputAltKey is a process input's alternate key.
type inputAltKey struct {
	client, objectType, sourceType, tableName, entityRdfType string
	lookbackPeriods                                          int64
}

// lookup is the scalar subselect that finds the input's key.
func (a inputAltKey) lookup() string {
	return fmt.Sprintf("(SELECT key FROM jetsapi.process_input WHERE client = '%s' AND object_type = '%s'"+
		" AND source_type = '%s' AND table_name = '%s' AND entity_rdf_type = '%s' AND lookback_periods = %d)",
		escapeTics(a.client), escapeTics(a.objectType), escapeTics(a.sourceType), escapeTics(a.tableName),
		escapeTics(a.entityRdfType), a.lookbackPeriods)
}

// values is the input's alternate key as a row of a VALUES list.
func (a inputAltKey) values() string {
	return fmt.Sprintf("('%s', '%s', '%s', '%s', '%s', %d)",
		escapeTics(a.client), escapeTics(a.objectType), escapeTics(a.sourceType), escapeTics(a.tableName),
		escapeTics(a.entityRdfType), a.lookbackPeriods)
}

func processLookup(processName string) string {
	return fmt.Sprintf("(SELECT key FROM jetsapi.process_config WHERE process_name = '%s')", escapeTics(processName))
}

// keyRefs is what the exporting database's serial keys name.
type keyRefs struct {
	inputs    map[int64]inputAltKey
	processes map[int64]string
}

func loadKeyRefs(dbpool *pgxpool.Pool) (*keyRefs, error) {
	ctx := context.Background()
	keys := &keyRefs{inputs: map[int64]inputAltKey{}, processes: map[int64]string{}}
	rows, err := dbpool.Query(ctx, `SELECT key, client, object_type, source_type, table_name, entity_rdf_type, lookback_periods
		FROM jetsapi.process_input`)
	if err != nil {
		return nil, fmt.Errorf("while reading the process inputs' keys: %v", err)
	}
	for rows.Next() {
		var k int64
		var a inputAltKey
		if err := rows.Scan(&k, &a.client, &a.objectType, &a.sourceType, &a.tableName, &a.entityRdfType, &a.lookbackPeriods); err != nil {
			rows.Close()
			return nil, err
		}
		keys.inputs[k] = a
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = dbpool.Query(ctx, `SELECT key, process_name FROM jetsapi.process_config`)
	if err != nil {
		return nil, fmt.Errorf("while reading the processes' keys: %v", err)
	}
	for rows.Next() {
		var k int64
		var name string
		if err := rows.Scan(&k, &name); err != nil {
			rows.Close()
			return nil, err
		}
		keys.processes[k] = name
	}
	rows.Close()
	return keys, rows.Err()
}

// refKind is how a column refers to a row of another table.
type refKind int

const (
	processKeyRef refKind = iota + 1 // process_config.key, written as a lookup by process_name
	inputKeyRef                      // process_input.key, written as a lookup by its alternate key
	inputKeysRef                     // an array of process_input.key, each written so, in order
)

// tableExport says what to write of one table.
type tableExport struct {
	table, whereColumn, whereValue, orderBy string
	skipKey, oneLinePerRow                  bool
	// refs names the columns holding another table's serial key, written as
	// lookups by the alternate key.
	refs map[string]refKind
	// upsertOn is the table's unique columns. When set, the script deletes only
	// the rows of whereValue it does not name, and inserts the rest ON CONFLICT
	// on those columns DO UPDATE, so a row keeps its key.
	upsertOn []string
	// matchAll is for a table with no unique columns but its key: the script's
	// rows are matched with the rows of whereValue on every column it writes,
	// a row that matches keeps its key, the rows the script does not name are
	// deleted and the others inserted. Identical rows are matched one for one,
	// so a script naming a row twice holds two.
	matchAll bool
}

// sqlExpr is a value written into the script as it is.
type sqlExpr string

// refsUsed collects the rows a table's lookups name, for the check before its
// INSERT.
type refsUsed struct {
	inputs        []inputAltKey
	seenInputs    map[inputAltKey]bool
	processes     []string
	seenProcesses map[string]bool
}

func (u *refsUsed) input(a inputAltKey) {
	if !u.seenInputs[a] {
		u.seenInputs[a] = true
		u.inputs = append(u.inputs, a)
	}
}

func (u *refsUsed) process(name string) {
	if !u.seenProcesses[name] {
		u.seenProcesses[name] = true
		u.processes = append(u.processes, name)
	}
}

// renderRef writes a reference column's value, the key as text, as a lookup.
func renderRef(kind refKind, column string, v *sql.NullString, keys *keyRefs, used *refsUsed, describe func() string) (sqlExpr, error) {
	if !v.Valid {
		return "NULL", nil
	}
	dangling := func(table string, key int64) error {
		return fmt.Errorf("%s names %s key %d in %s, and no %s row has that key: "+
			"the reference cannot be written by its alternate key; correct or delete the row, then export again",
			describe(), table, key, column, table)
	}
	switch kind {
	case processKeyRef:
		k, err := strconv.ParseInt(v.String, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%s: %s %q is not a key", describe(), column, v.String)
		}
		name, ok := keys.processes[k]
		if !ok {
			return "", dangling("process_config", k)
		}
		used.process(name)
		return sqlExpr(processLookup(name)), nil
	case inputKeyRef:
		k, err := strconv.ParseInt(v.String, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%s: %s %q is not a key", describe(), column, v.String)
		}
		a, ok := keys.inputs[k]
		if !ok {
			return "", dangling("process_input", k)
		}
		used.input(a)
		return sqlExpr(a.lookup()), nil
	case inputKeysRef:
		s := strings.TrimSpace(v.String)
		if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
			return "", fmt.Errorf("%s: %s %q is not an array", describe(), column, v.String)
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			return "'{}'", nil
		}
		parts := strings.Split(s, ",")
		lookups := make([]string, 0, len(parts))
		for _, p := range parts {
			k, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
			if err != nil {
				return "", fmt.Errorf("%s: %s %q is not an array of keys", describe(), column, v.String)
			}
			a, ok := keys.inputs[k]
			if !ok {
				return "", dangling("process_input", k)
			}
			used.input(a)
			lookups = append(lookups, a.lookup())
		}
		return sqlExpr("ARRAY[" + strings.Join(lookups, ",\n     ") + "]::integer[]"), nil
	}
	return "", fmt.Errorf("%s: unknown reference kind for %s", describe(), column)
}

// checkBlock is the DO block that stops the script when a row named by the
// lookups in table's rows is missing, naming each one. A DO block creates
// nothing, so the IDE login, which may not create a function, runs it.
func checkBlock(table, client string, used *refsUsed) string {
	if len(used.inputs) == 0 && len(used.processes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("DECLARE missing text;\nBEGIN\n")
	if len(used.inputs) > 0 {
		vals := make([]string, len(used.inputs))
		for i, a := range used.inputs {
			vals[i] = "      " + a.values()
		}
		b.WriteString("  SELECT string_agg(format('(client %L, object_type %L, source_type %L, table_name %L, entity_rdf_type %L, lookback_periods %s)',\n")
		b.WriteString("      r.client, r.object_type, r.source_type, r.table_name, r.entity_rdf_type, r.lookback_periods), ', ')\n")
		b.WriteString("    INTO missing\n    FROM (VALUES\n")
		b.WriteString(strings.Join(vals, ",\n"))
		b.WriteString(") AS r(client, object_type, source_type, table_name, entity_rdf_type, lookback_periods)\n")
		b.WriteString("   WHERE NOT EXISTS (SELECT 1 FROM jetsapi.process_input p WHERE p.client = r.client AND p.object_type = r.object_type\n")
		b.WriteString("     AND p.source_type = r.source_type AND p.table_name = r.table_name AND p.entity_rdf_type = r.entity_rdf_type\n")
		b.WriteString("     AND p.lookback_periods = r.lookback_periods);\n")
		b.WriteString("  IF missing IS NOT NULL THEN\n")
		b.WriteString(fmt.Sprintf("    RAISE EXCEPTION '%s of client %%: process_input not found: %%', '%s', missing;\n",
			table, escapeTics(client)))
		b.WriteString("  END IF;\n")
	}
	if len(used.processes) > 0 {
		vals := make([]string, len(used.processes))
		for i, p := range used.processes {
			vals[i] = fmt.Sprintf("('%s')", escapeTics(p))
		}
		b.WriteString("  SELECT string_agg(format('%L', r.process_name), ', ') INTO missing\n")
		b.WriteString("    FROM (VALUES " + strings.Join(vals, ", ") + ") AS r(process_name)\n")
		b.WriteString("   WHERE NOT EXISTS (SELECT 1 FROM jetsapi.process_config p WHERE p.process_name = r.process_name);\n")
		b.WriteString("  IF missing IS NOT NULL THEN\n")
		b.WriteString(fmt.Sprintf("    RAISE EXCEPTION '%s of client %%: process_config not found: %%', '%s', missing;\n",
			table, escapeTics(client)))
		b.WriteString("  END IF;\n")
	}
	b.WriteString("END\n")
	body := b.String()
	tag := "$check$"
	for i := 1; strings.Contains(body, tag); i++ {
		tag = fmt.Sprintf("$check%d$", i)
	}
	return fmt.Sprintf("-- The rows below name these rows of other tables by their alternate key. The script stops here,\n"+
		"-- naming any the database does not have.\nDO %s\n%s%s;\n", tag, body, tag)
}

// Write table values into buf, assuming whereColumn is of type text
func writeTable(dbpool *pgxpool.Pool, jetsSchema *map[string]schema.TableDefinition,
	tableName, whereColumn, whereValue, orderByClause string, skipKeyColumn, oneLinePerRow bool, buf *strings.Builder) error {
	return exportTable(dbpool, jetsSchema, nil, tableExport{table: tableName, whereColumn: whereColumn,
		whereValue: whereValue, orderBy: orderByClause, skipKey: skipKeyColumn, oneLinePerRow: oneLinePerRow}, buf)
}

// exportTable writes the rows of t.table whose t.whereColumn, of type text, is
// t.whereValue into buf.
func exportTable(dbpool *pgxpool.Pool, jetsSchema *map[string]schema.TableDefinition, keys *keyRefs,
	t tableExport, buf *strings.Builder) error {

	buf.WriteString(fmt.Sprintf("\n-- Table %s\n", t.table))
	selectList, columnNames, err := getColumns(jetsSchema, t.skipKey, t.table)
	if err != nil {
		return err
	}
	if len(t.refs) > 0 && keys == nil {
		return fmt.Errorf("table %s: references to write and no keys to resolve them", t.table)
	}
	columnIndex := map[string]int{}
	for i, name := range columnNames {
		columnIndex[name] = i
		if _, ok := t.refs[name]; ok {
			selectList[i] = name + "::text"
		}
	}
	for _, c := range t.upsertOn {
		if _, ok := columnIndex[c]; !ok {
			return fmt.Errorf("table %s has no column %s", t.table, c)
		}
	}
	columnNamesStr := strings.Join(columnNames, ",")
	deleteStmt := fmt.Sprintf("DELETE FROM jetsapi.\"%s\" WHERE \"%s\" = '%s'", t.table, t.whereColumn, escapeTics(t.whereValue))
	stmt := fmt.Sprintf("SELECT %s FROM jetsapi.\"%s\" WHERE \"%s\" = $1 ORDER BY %s",
		strings.Join(selectList, ","), t.table, t.whereColumn, t.orderBy)
	rows, err := dbpool.Query(context.Background(), stmt, t.whereValue)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			buf.WriteString(deleteStmt + ";\n")
			return nil
		}
		return fmt.Errorf("while reading from table %s: %v", t.table, err)
	}
	defer rows.Close()
	used := &refsUsed{seenInputs: map[inputAltKey]bool{}, seenProcesses: map[string]bool{}}
	var insert strings.Builder
	var uniqueValues []string
	nrows := 0
	for rows.Next() {
		columnValues, err := makeColumnValues(jetsSchema, t.skipKey, t.table)
		if err != nil {
			return err
		}
		for name := range t.refs {
			columnValues[columnIndex[name]] = &sql.NullString{}
		}
		if err := rows.Scan(columnValues...); err != nil {
			return err
		}
		describe := func() string {
			d := t.table
			if i, ok := columnIndex["process_name"]; ok {
				d += " " + literal(columnValues[i])
			}
			if i, ok := columnIndex["client"]; ok {
				d += " of client " + literal(columnValues[i])
			}
			return d
		}
		// In column order, so the check lists the rows in the same order on
		// every export.
		for i, name := range columnNames {
			kind, ok := t.refs[name]
			if !ok {
				continue
			}
			expr, err := renderRef(kind, name, columnValues[i].(*sql.NullString), keys, used, describe)
			if err != nil {
				return err
			}
			columnValues[i] = expr
		}
		if len(t.upsertOn) > 0 {
			vals := make([]string, len(t.upsertOn))
			for i, c := range t.upsertOn {
				vals[i] = literal(columnValues[columnIndex[c]])
			}
			uniqueValues = append(uniqueValues, "("+strings.Join(vals, ", ")+")")
		}
		if nrows > 0 {
			insert.WriteString(",\n")
		}
		nrows++
		if t.matchAll {
			// The row's place in the script, so its rows are inserted in order.
			ordered := append([]any{sqlExpr(fmt.Sprint(nrows))}, columnValues...)
			writeRow(t.oneLinePerRow, &insert, &ordered)
		} else {
			writeRow(t.oneLinePerRow, &insert, &columnValues)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("while reading from table %s: %v", t.table, err)
	}
	if nrows == 0 {
		buf.WriteString(deleteStmt + ";\n")
		buf.WriteString(fmt.Sprintf("-- Table %s has no row for %s = %s\n", t.table, t.whereColumn, t.whereValue))
		return nil
	}
	if t.matchAll {
		stmt, err := matchingStatement(jetsSchema, t, columnNames, insert.String())
		if err != nil {
			return err
		}
		buf.WriteString(checkBlock(t.table, t.whereValue, used))
		buf.WriteString(stmt)
		return nil
	}
	if len(t.upsertOn) > 0 {
		// Delete only the rows the script does not name: the others keep their
		// keys, which the database's other rows may hold.
		buf.WriteString(fmt.Sprintf("%s\n  AND (%s) NOT IN (VALUES\n    %s);\n",
			deleteStmt, strings.Join(t.upsertOn, ", "), strings.Join(uniqueValues, ",\n    ")))
	} else {
		buf.WriteString(deleteStmt + ";\n")
	}
	buf.WriteString(checkBlock(t.table, t.whereValue, used))
	if len(t.upsertOn) > 0 {
		buf.WriteString(fmt.Sprintf("INSERT INTO jetsapi.\"%s\" AS t (%s) VALUES\n", t.table, columnNamesStr))
	} else {
		buf.WriteString(fmt.Sprintf("INSERT INTO jetsapi.\"%s\" (%s) VALUES\n", t.table, columnNamesStr))
	}
	buf.WriteString(insert.String())
	if len(t.upsertOn) == 0 {
		buf.WriteString("\nON CONFLICT DO NOTHING;\n\n")
		return nil
	}
	unique := map[string]bool{}
	for _, c := range t.upsertOn {
		unique[c] = true
	}
	var set, current, excluded []string
	for _, c := range columnNames {
		if unique[c] {
			continue
		}
		set = append(set, fmt.Sprintf("%s = EXCLUDED.%s", c, c))
		current = append(current, "t."+c)
		excluded = append(excluded, "EXCLUDED."+c)
	}
	if len(set) == 0 {
		buf.WriteString(fmt.Sprintf("\nON CONFLICT (%s) DO NOTHING;\n\n", strings.Join(t.upsertOn, ", ")))
		return nil
	}
	buf.WriteString(fmt.Sprintf("\nON CONFLICT (%s) DO UPDATE SET %s\n  WHERE (%s) IS DISTINCT FROM (%s);\n\n",
		strings.Join(t.upsertOn, ", "), strings.Join(set, ", "), strings.Join(current, ", "), strings.Join(excluded, ", ")))
	return nil
}

func escapeTics(str string) string {
	return strings.ReplaceAll(str, "'", "''")
}

// getColumns returns the columns of a table twice over: as select expressions,
// where an array column is cast to text so the export can read it as one value
// and write it back as an array literal, and as bare column names.
//
// **The two lists are not interchangeable, which is the bug this signature
// exists to prevent.** A cast is legal in a select list and illegal in an
// INSERT column list, and one list was being used for both — so
// `SaveClientConfig` emitted
// `INSERT INTO jetsapi."source_config" (..., domain_keys::text, ...)` and every
// export of a table with an array column was a script PostgreSQL refuses to
// parse. It shipped: `workspaces/jets_ws/process_config/ci_workspace_init_db.sql`,
// generated 2026-08-22, is unloadable at its line 23, and `source_config`'s
// `domain_keys` is the only array column among the exported tables today.
//
// Nothing caught it because a generated init script is not loaded by whoever
// generates it, and the loader reported it as a syntax error near `::` in a
// fragment of a 300-line file.
//
// A jsonb column is cast to text in the select list too, for a second reason:
// the row is scanned into sql.NullString and written back as a quoted literal,
// which PostgreSQL reads into jsonb on insert. source_config's
// feed_profile_json is the first jsonb column among the exported tables. The
// test that loads an export back, TestExportedFeedProfileLoadsBack, is what
// shows the literal is accepted.
func getColumns(jetsSchema *map[string]schema.TableDefinition, skipKeyColumn bool, tableName string) (selectList, columnNames []string, err error) {
	tableDef, ok := (*jetsSchema)[tableName]
	if !ok {
		return nil, nil, fmt.Errorf("table definition not found for table %s", tableName)
	}
	for i := range tableDef.Columns {
		name := tableDef.Columns[i].ColumnName
		if !isExported(tableName, &tableDef.Columns[i], skipKeyColumn) {
			continue
		}
		columnNames = append(columnNames, name)
		if tableDef.Columns[i].IsArray || tableDef.Columns[i].DataType == "jsonb" {
			selectList = append(selectList, name+"::text")
		} else {
			selectList = append(selectList, name)
		}
	}
	return selectList, columnNames, nil
}

// notExported names the columns an export leaves out of the scripts it writes,
// by table, each with its reason.
//
// source_config.automated: deprecated 2026-12-03 (jets_schema.json). Nothing
// reads it; pipeline_config.automated decides which pipelines start. The column
// is kept, not dropped, because every client's existing scripts name it; the
// scripts exported from now on simply do not.
//
// pipeline_config.max_rete_sessions_saved: deprecated 2026-12-14
// (jets_schema.json). Nothing has read it since the rule servers were removed;
// a rules step's jetrules_config.max_rete_sessions_saved decides. Kept for the
// same reason. pipeline_config's rows are matched on the columns the script
// writes (matchAll), so a row keeps its key and its stored value.
//
// This is a list rather than every column marked deprecated, deliberately:
// process_config_key is deprecated too, and the export rewrites it as a
// reference (processRef) rather than leaving it out.
var notExported = map[string]map[string]bool{
	"source_config":   {"automated": true},
	"pipeline_config": {"max_rete_sessions_saved": true},
}

// isExported reports whether an export writes the column: not last_update,
// not the key when the table's scripts reference rows by alternate key, not a
// column marked deleted (it is not in the database), and not one notExported
// names. getColumns and makeColumnValues must agree, row value for column.
func isExported(tableName string, col *schema.ColumnDefinition, skipKeyColumn bool) bool {
	switch {
	case col.ColumnName == "last_update", skipKeyColumn && col.ColumnName == "key", col.Deleted:
		return false
	case notExported[tableName][col.ColumnName]:
		return false
	}
	return true
}

// Prepare the container that will hold a row of values
// The returned []any is a list of pointers to the proper sql type based on the schema
func makeColumnValues(jetsSchema *map[string]schema.TableDefinition, skipKeyColumn bool, tableName string) ([]any, error) {
	result := make([]any, 0)
	tableDef, ok := (*jetsSchema)[tableName]
	if !ok {
		return nil, fmt.Errorf("table definition not found for table %s", tableName)
	}
	for i := range tableDef.Columns {
		if isExported(tableName, &tableDef.Columns[i], skipKeyColumn) {
			switch tableDef.Columns[i].DataType {
			case "int", "bool":
				if tableDef.Columns[i].IsArray {
					result = append(result, &sql.NullString{})
				} else {
					result = append(result, &sql.NullInt32{})
				}
			case "uint", "long", "ulong":
				if tableDef.Columns[i].IsArray {
					result = append(result, &sql.NullString{})
				} else {
					result = append(result, &sql.NullInt64{})
				}
			case "double":
				if tableDef.Columns[i].IsArray {
					result = append(result, &sql.NullString{})
				} else {
					result = append(result, &sql.NullFloat64{})
				}
			default:
				result = append(result, &sql.NullString{})
			}
		}
	}
	return result, nil
}

func writeRow(oneLinePerRow bool, buf *strings.Builder, columnValues *[]any) {
	filedDelimit := ",\n   "
	if oneLinePerRow {
		filedDelimit = ", "
	}
	buf.WriteString("  (")
	for i := range *columnValues {
		if i > 0 {
			buf.WriteString(filedDelimit)
		}
		buf.WriteString(literal((*columnValues)[i]))
	}
	buf.WriteString(")")
}

// literal writes a scanned value as an SQL literal; an sqlExpr as it is.
func literal(value any) string {
	switch v := value.(type) {
	case sqlExpr:
		return string(v)
	case *sql.NullString:
		if v.Valid {
			return fmt.Sprintf("'%v'", escapeTics(v.String))
		}
	case *sql.NullInt32:
		if v.Valid {
			return fmt.Sprintf("%v", v.Int32)
		}
	case *sql.NullBool:
		if v.Valid {
			return fmt.Sprintf("%v", v.Bool)
		}
	case *sql.NullInt64:
		if v.Valid {
			return fmt.Sprintf("%v", v.Int64)
		}
	case *sql.NullFloat64:
		if v.Valid {
			return fmt.Sprintf("%v", v.Float64)
		}
	}
	return "NULL"
}

func getJetsSchema() (*map[string]schema.TableDefinition, error) {
	// read jetstore sys tables definition using schema in json from location specified by env var
	schemaFname := os.Getenv("JETS_SCHEMA_FILE")
	if len(schemaFname) == 0 {
		schemaFname = "jets_schema.json"
	}
	// open json file
	file, err := os.Open(schemaFname)
	if err != nil {
		return nil, fmt.Errorf("error while opening jetstore schema file: %v", err)
	}
	defer file.Close()
	// open and decode the schema definition
	dec := json.NewDecoder(file)
	var schemaDef []schema.TableDefinition
	if err := dec.Decode(&schemaDef); err != nil {
		return nil, fmt.Errorf("error while decoding jstore schema: %v", err)
	}
	result := make(map[string]schema.TableDefinition)
	for i := range schemaDef {
		result[schemaDef[i].TableName] = schemaDef[i]
	}
	return &result, nil
}

// matchingStatement is the one statement that brings the rows of t.whereValue
// in t.table to the script's rows, values, without a unique constraint to
// insert on. The script's rows and the table's are each numbered within their
// groups of identical rows (copy), and matched on every column and that number,
// with IS NOT DISTINCT FROM, so a NULL matches a NULL and an array matches the
// same keys in the same order. A table row with no match in the script is
// deleted, a script row with no match in the table inserted; a row that matches
// is left as it is and keeps its key. Both sides read the table as it was when
// the statement began.
func matchingStatement(jetsSchema *map[string]schema.TableDefinition, t tableExport, columnNames []string, values string) (string, error) {
	tableDef, ok := (*jetsSchema)[t.table]
	if !ok {
		return "", fmt.Errorf("table definition not found for table %s", t.table)
	}
	types := map[string]string{}
	for _, c := range tableDef.Columns {
		pgType, err := schema.ToPgType(c.DataType)
		if err != nil {
			return "", fmt.Errorf("table %s, column %s: %v", t.table, c.ColumnName, err)
		}
		if c.IsArray {
			pgType += "[]"
		}
		types[c.ColumnName] = pgType
	}
	cols := strings.Join(columnNames, ", ")
	typed := make([]string, len(columnNames))
	match := make([]string, len(columnNames))
	for i, c := range columnNames {
		typed[i] = fmt.Sprintf("CAST(%s AS %s) AS %s", c, types[c], c)
		match[i] = fmt.Sprintf("w.%s IS NOT DISTINCT FROM e.%s", c, c)
	}
	matched := strings.Join(match, "\n      AND ")
	var b strings.Builder
	b.WriteString("-- The client's rows are matched with the rows below on every column. A row that matches keeps its\n")
	b.WriteString("-- key, the client's rows that match none are deleted and the rows below that match none inserted.\n")
	b.WriteString(fmt.Sprintf("WITH script (row_order, %s) AS (VALUES\n%s),\n", cols, values))
	b.WriteString(fmt.Sprintf("typed AS (\n  SELECT row_order, %s\n  FROM script),\n", strings.Join(typed, ",\n    ")))
	b.WriteString(fmt.Sprintf("wanted AS (\n  SELECT *, row_number() OVER (PARTITION BY %s) AS copy FROM typed),\n", cols))
	b.WriteString(fmt.Sprintf("existing AS (\n  SELECT key, %s,\n    row_number() OVER (PARTITION BY %s ORDER BY key) AS copy\n"+
		"  FROM jetsapi.\"%s\" WHERE \"%s\" = '%s'),\n", cols, cols, t.table, t.whereColumn, escapeTics(t.whereValue)))
	b.WriteString(fmt.Sprintf("removed AS (\n  DELETE FROM jetsapi.\"%s\" d USING existing e\n  WHERE d.key = e.key\n"+
		"    AND NOT EXISTS (SELECT 1 FROM wanted w WHERE w.copy = e.copy\n      AND %s))\n", t.table, matched))
	b.WriteString(fmt.Sprintf("INSERT INTO jetsapi.\"%s\" (%s)\nSELECT %s FROM wanted w\n"+
		"WHERE NOT EXISTS (SELECT 1 FROM existing e WHERE e.copy = w.copy\n      AND %s)\nORDER BY w.row_order;\n\n", t.table, cols, cols, matched))
	return b.String(), nil
}
