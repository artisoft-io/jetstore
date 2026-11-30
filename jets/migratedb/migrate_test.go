package migratedb

// The column defaults a migration sets on an existing table. The database test
// needs JETS_TEST_DSN and is skipped otherwise (jets/sessionpurge/purgetest).

import (
	"context"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// Every synced column has a default in jets_schema.json, and the state machine
// and devmode defaults are ones a start accepts.
func TestSyncedDefaultsAreInTheSchema(t *testing.T) {
	defs := purgetest.SchemaDefinitions(t)
	for _, sd := range syncedDefaults {
		if _, err := columnDefault(defs, sd.schema, sd.table, sd.column); err != nil {
			t.Error(err)
		}
	}
	got, err := columnDefault(defs, "jetsapi", "process_config", "state_machine_name")
	if err != nil {
		t.Fatal(err)
	}
	if got != "'cpipesSM'" {
		t.Errorf("process_config.state_machine_name defaults to %s, want 'cpipesSM'", got)
	}
	got, err = columnDefault(defs, "jetsapi", "process_config", "devmode_code")
	if err != nil {
		t.Fatal(err)
	}
	if got != "'run_cpipes_reports'" {
		t.Errorf("process_config.devmode_code defaults to %s, want 'run_cpipes_reports'", got)
	}
}

func TestColumnDefaultRefusesAColumnWithNone(t *testing.T) {
	defs := purgetest.SchemaDefinitions(t)
	if _, err := columnDefault(defs, "jetsapi", "process_config", "process_name"); err == nil {
		t.Error("a column with no default was given one")
	}
	if _, err := columnDefault(defs, "jetsapi", "no_such_table", "x"); err == nil {
		t.Error("a missing table was given a default")
	}
}

// An existing table created with the old default takes the schema's, and a row
// inserted without the column gets it.
func TestSyncColumnDefaultsOnAnExistingTable(t *testing.T) {
	pool := purgetest.DB(t, "migratedb_defaults_test")
	ctx := context.Background()
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.process_config ALTER COLUMN state_machine_name SET DEFAULT 'serverv2SM'`)
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.process_config ALTER COLUMN devmode_code SET DEFAULT 'run_server_reports'`)
	defs := purgetest.SchemaDefinitions(t)
	for range 2 { // idempotent
		if err := syncColumnDefaults(ctx, pool, defs); err != nil {
			t.Fatal(err)
		}
	}
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_config
		(process_name, main_rules, is_rule_set, output_tables, user_email)
		VALUES ('p', 'main.jr', 0, '{}', 'system')`)
	var sm, devModeCode string
	if err := pool.QueryRow(ctx,
		`SELECT state_machine_name, devmode_code FROM jetsapi.process_config WHERE process_name = 'p'`).Scan(&sm, &devModeCode); err != nil {
		t.Fatal(err)
	}
	if sm != "cpipesSM" {
		t.Errorf("a row taking the default names %q, want cpipesSM", sm)
	}
	if devModeCode != "run_cpipes_reports" {
		t.Errorf("a row taking the default has devmode_code %q, want run_cpipes_reports", devModeCode)
	}
}
