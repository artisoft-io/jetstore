package migratedb

// The migration of a database holding a row that a CHECK constraint the
// release adds would refuse. The test needs JETS_TEST_DSN and is skipped
// otherwise (jets/sessionpurge/purgetest).

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// A database of the release before the constraints, which holds an empty
// client in input_registry, is migrated: the constraint is added NOT VALID and
// a warning names the table, the constraint, the count and the query that
// finds the rows, in the log and in reported_event, once per migration. A new
// empty client is refused, the old row stays. Once it is deleted, the next
// migration validates the constraint and reports nothing.
func TestMigrationAddsAViolatedConstraintNotValid(t *testing.T) {
	pool := purgetest.DB(t, "migratedb_check_test")
	ctx := context.Background()
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))

	// The release before: no client constraint, and workspace_registry without
	// a column the migration adds.
	for _, table := range []string{"client_registry", "client_org_registry", "source_config", "input_registry",
		"pipeline_config", "process_input", "rule_config", "rule_configv2"} {
		purgetest.Exec(t, pool, `ALTER TABLE jetsapi.`+table+` DROP CONSTRAINT `+table+`_client_not_empty`)
	}
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.workspace_registry DROP COLUMN schema_provider_json`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('', 'ObjectA', 'k', 1, 't', 'file', '1', 'system')`)

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	if err := MigrateSystemTables(ctx, pool); err != nil {
		t.Fatalf("a database with an empty client in input_registry was not migrated: %v", err)
	}
	for _, want := range []string{"WARNING: 1 row(s) of jetsapi.input_registry violate constraint input_registry_client_not_empty",
		"adds the constraint NOT VALID", `SELECT * FROM jetsapi.input_registry WHERE NOT (client <> '')`} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log does not say %q", want)
		}
	}
	reported := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.reported_event
			WHERE severity = 'warning' AND source = 'migratedb' AND event_code = 'check_constraint_not_valid'
			  AND session_id IS NULL AND details->>'constraint' = 'input_registry_client_not_empty'
			  AND details->>'table' = 'jetsapi.input_registry' AND (details->>'rows')::int = 1
			  AND message LIKE '%SELECT * FROM jetsapi.input_registry WHERE NOT (client <> '''')%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := reported(); n != 1 {
		t.Errorf("the migration reported the NOT VALID constraint %d times, want once", n)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'jetsapi' AND table_name = 'workspace_registry' AND column_name = 'schema_provider_json'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("workspace_registry was not migrated: %d, %v", n, err)
	}
	validated := func(name string) bool {
		var v bool
		if err := pool.QueryRow(ctx, `SELECT convalidated FROM pg_catalog.pg_constraint WHERE conname = $1`, name).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if validated("input_registry_client_not_empty") {
		t.Error("the constraint is validated over a violating row")
	}
	if !validated("source_config_client_not_empty") {
		t.Error("a constraint no row violates was not added valid")
	}
	_, err := pool.Exec(ctx, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('', 'ObjectA', 'k', 1, 't', 'file', '2', 'system')`)
	if err == nil || !strings.Contains(err.Error(), "input_registry_client_not_empty") {
		t.Errorf("an empty client was written after the migration: %v", err)
	}

	// A second migration with the row still there warns again and validates nothing.
	logged.Reset()
	if err = MigrateSystemTables(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "WARNING: constraint input_registry_client_not_empty of jetsapi.input_registry is NOT VALID: 1 row(s)") {
		t.Errorf("the second migration does not warn: %s", logged.String())
	}
	if n := reported(); n != 2 {
		t.Errorf("after the second migration the NOT VALID constraint is reported %d times, want twice", n)
	}
	if validated("input_registry_client_not_empty") {
		t.Error("the constraint is validated over a violating row")
	}

	// The row deleted, the next migration validates it.
	purgetest.Exec(t, pool, `DELETE FROM jetsapi.input_registry WHERE client = ''`)
	logged.Reset()
	if err = MigrateSystemTables(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !validated("input_registry_client_not_empty") {
		t.Error("the constraint was not validated once no row violated it")
	}
	if strings.Contains(logged.String(), "WARNING") {
		t.Errorf("a warning with no violating row: %s", logged.String())
	}
	if n := reported(); n != 2 {
		t.Errorf("a migration with no violating row reported it: %d events", n)
	}
}
