package migratedb

// The migration of a database holding two clients whose names differ only in
// letter case, which client_registry's unique index on lower(client) would
// refuse. The test needs JETS_TEST_DSN and is skipped otherwise
// (jets/sessionpurge/purgetest).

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

const lowerClientIndex = "client_registry_lower_client_uidx"

// A database of the release before the index, which holds the clients Client_A and
// client_a, is migrated: the index is not created, the migration goes on, and a
// warning names the clashing names and the query that finds them, in the log
// and in reported_event, once per migration. Once one of them is renamed, the
// next migration creates the index and reports nothing, and a third client
// differing only in case is then refused by the database.
func TestMigrationSkipsAUniqueIndexRowsClashOn(t *testing.T) {
	pool := purgetest.DB(t, "migratedb_unique_index_test")
	ctx := context.Background()
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
	indexed := func() bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_indexes
			WHERE schemaname = 'jetsapi' AND indexname = $1`, lowerClientIndex).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !indexed() {
		t.Fatal("a new installation has no unique index on lower(client)")
	}

	// The release before: no index, and two clients differing only in case.
	purgetest.Exec(t, pool, `DROP INDEX jetsapi.`+lowerClientIndex)
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.workspace_registry DROP COLUMN schema_provider_json`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.client_registry (client) VALUES ('Client_A'), ('client_a'), ('Other')`)

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	if err := MigrateSystemTables(ctx, pool); err != nil {
		t.Fatalf("a database with clients differing only in case was not migrated: %v", err)
	}
	for _, want := range []string{
		"WARNING: 1 value(s) of (lower(client)) of jetsapi.client_registry are held by more than one row, " +
			"so unique index " + lowerClientIndex + " is not created: [Client_A, client_a]",
		`SELECT * FROM "jetsapi"."client_registry" WHERE (lower(client)) IN (SELECT lower(client) FROM`,
		"a later migration creates the index once none is left"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log does not say %q:\n%s", want, logged.String())
		}
	}
	if indexed() {
		t.Error("the index was created over clashing rows")
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'jetsapi' AND table_name = 'workspace_registry' AND column_name = 'schema_provider_json'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("workspace_registry was not migrated: %d, %v", n, err)
	}
	reported := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.reported_event
			WHERE severity = 'warning' AND source = 'migratedb' AND event_code = 'unique_index_not_created'
			  AND session_id IS NULL AND details->>'index' = $1
			  AND details->>'table' = 'jetsapi.client_registry' AND details->'clashes' = '["Client_A, client_a"]'::jsonb
			  AND message LIKE '%[Client_A, client_a]%'`, lowerClientIndex).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := reported(); n != 1 {
		t.Errorf("the migration reported the index %d times, want once", n)
	}

	// A second migration with the clients still there warns again.
	logged.Reset()
	if err := MigrateSystemTables(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "unique index "+lowerClientIndex+" is not created") {
		t.Errorf("the second migration does not warn: %s", logged.String())
	}
	if n := reported(); n != 2 || indexed() {
		t.Errorf("after the second migration: reported %d times (want 2), index created %v", n, indexed())
	}

	// One renamed, the next migration creates the index.
	purgetest.Exec(t, pool, `UPDATE jetsapi.client_registry SET client = 'client_a2' WHERE client = 'client_a'`)
	logged.Reset()
	if err := MigrateSystemTables(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !indexed() {
		t.Error("the index was not created once no rows clashed")
	}
	if strings.Contains(logged.String(), "WARNING") {
		t.Errorf("a warning with no clashing rows: %s", logged.String())
	}
	if n := reported(); n != 2 {
		t.Errorf("a migration with no clashing rows reported it: %d events", n)
	}
	_, err := pool.Exec(ctx, `INSERT INTO jetsapi.client_registry (client) VALUES ('CLIENT_A')`)
	if err == nil || !strings.Contains(err.Error(), lowerClientIndex) {
		t.Errorf("a client differing only in case was written after the migration: %v", err)
	}
	// And a migration with the index in place is a no-op for it.
	logged.Reset()
	if err := MigrateSystemTables(ctx, pool); err != nil || strings.Contains(logged.String(), "WARNING") {
		t.Errorf("a migration with the index in place: %v\n%s", err, logged.String())
	}
}

// A database of the release before the index, which holds the platform client
// Any and a client any, is migrated: the warning names Any as the one to keep,
// in the log and in reported_event.
func TestMigrationNamesThePlatformClientToKeep(t *testing.T) {
	pool := purgetest.DB(t, "migratedb_platform_clash_test")
	ctx := context.Background()
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
	purgetest.Exec(t, pool, `DROP INDEX jetsapi.`+lowerClientIndex)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.client_registry (client) VALUES ('Any'), ('any'), ('JetsA')`)

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	if err := MigrateSystemTables(ctx, pool); err != nil {
		t.Fatalf("the database was not migrated: %v", err)
	}
	const keep = "keeping the platform client, which jets_init_db.sql writes at every base init and the " +
		"platform's own configurations name: keep Any and rename or delete any; a later migration creates " +
		"the index once none is left"
	if !strings.Contains(logged.String(), "is not created: [Any, any]") || !strings.Contains(logged.String(), keep) {
		t.Errorf("the log does not name Any as the client to keep:\n%s", logged.String())
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.reported_event
		WHERE event_code = 'unique_index_not_created' AND details->'clashes' = '["Any, any"]'::jsonb
		  AND message LIKE '%' || $1`, keep).Scan(&n); err != nil || n != 1 {
		t.Errorf("reported_event holds %d warning(s) naming Any as the client to keep, want 1: %v", n, err)
	}
}
