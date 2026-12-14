package migratedb

// The migration of a database holding a row that a CHECK constraint the
// release adds would refuse. The test needs JETS_TEST_DSN and is skipped
// otherwise (jets/sessionpurge/purgetest).

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// A database of the release before the constraints, which holds an empty
// client in input_registry, is not migrated at all: the error names the table,
// the constraint and the count, and a table migrated before input_registry is
// left as it was. Corrected, it migrates, and an empty client is then refused.
func TestMigrationStopsBeforeChangingAnyTableOnAViolatingRow(t *testing.T) {
	pool := purgetest.DB(t, "migratedb_check_test")
	ctx := context.Background()
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))

	// The release before: no client constraint, and workspace_registry (which
	// jets_schema.json lists before input_registry) without a column the
	// migration adds.
	for _, table := range []string{"client_registry", "client_org_registry", "source_config", "input_registry",
		"pipeline_config", "process_input", "rule_config", "rule_configv2"} {
		purgetest.Exec(t, pool, `ALTER TABLE jetsapi.`+table+` DROP CONSTRAINT `+table+`_client_not_empty`)
	}
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.workspace_registry DROP COLUMN schema_provider_json`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('', 'ObjectA', 'k', 1, 't', 'file', '1', 'system')`)

	err := MigrateSystemTables(ctx, pool)
	if err == nil {
		t.Fatal("a database with an empty client in input_registry was migrated")
	}
	for _, want := range []string{"before changing any table", "1 row(s) of jetsapi.input_registry",
		"input_registry_client_not_empty", "CHECK (client <> '')"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	hasColumn := func() bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = 'jetsapi' AND table_name = 'workspace_registry' AND column_name = 'schema_provider_json'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if hasColumn() {
		t.Error("workspace_registry was migrated by a migration that stopped")
	}

	purgetest.Exec(t, pool, `DELETE FROM jetsapi.input_registry WHERE client = ''`)
	if err = MigrateSystemTables(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !hasColumn() {
		t.Error("workspace_registry was not migrated")
	}
	_, err = pool.Exec(ctx, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('', 'ObjectA', 'k', 1, 't', 'file', '2', 'system')`)
	if err == nil || !strings.Contains(err.Error(), "input_registry_client_not_empty") {
		t.Errorf("an empty client was written after the migration: %v", err)
	}
	// And a second migration is a no-op, the constraints already there.
	if err = MigrateSystemTables(ctx, pool); err != nil {
		t.Errorf("a second migration: %v", err)
	}
}
