package main

// The platform clients of jets_init_db.sql, Any and JetsA, when a client of
// the installation holds one of their names in another letter case. The
// database test needs JETS_TEST_DSN naming a PostgreSQL without aws_s3, and is
// skipped otherwise (jets/sessionpurge/purgetest). Run with -count=1.

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// platformClients is the list jets_init_db.sql deletes and inserts.
func TestPlatformClientsAreTheInitScripts(t *testing.T) {
	buf, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`DELETE FROM jetsapi\.client_registry WHERE client IN \(([^)]*)\);`).FindSubmatch(buf)
	if m == nil {
		t.Fatal("jets_init_db.sql deletes no platform client from client_registry")
	}
	var inScript []string
	for _, q := range strings.Split(string(m[1]), ",") {
		inScript = append(inScript, strings.Trim(strings.TrimSpace(q), "'"))
	}
	if !reflect.DeepEqual(inScript, platformClients) {
		t.Errorf("jets_init_db.sql's platform clients %v, platformClients %v", inScript, platformClients)
	}
}

// A client any, made once the platform client Any was deleted, holds its name
// in another case. The base init then goes on without inserting Any, as it
// did, and now warns of it, in the log and in reported_event, at every init
// while it lasts. Once any is renamed the next init inserts Any and warns of
// nothing. Inserting Any with its conflict on the primary key alone would
// have failed the script instead.
func TestBaseInitWarnsOfAPlatformClientHeldInAnotherCase(t *testing.T) {
	pool := purgetest.DB(t, "update_db_platform_clients")
	ctx := context.Background()
	var available bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'aws_s3')`).
		Scan(&available); err != nil {
		t.Fatal(err)
	}
	if available {
		t.Skip("this PostgreSQL offers aws_s3; jets_init_db.sql is tested on one that does not")
	}
	saved := jetsDbInitScriptPath
	jetsDbInitScriptPath = filepath.Join(purgetest.JetsDir(), "jets_init_db.sql")
	t.Cleanup(func() { jetsDbInitScriptPath = saved })
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{"process_config/base__workspace_init_db.sql": "SELECT 1;\n"})
	initPath := filepath.Join(ws, "process_config")

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	baseInit := func(when string) {
		t.Helper()
		logged.Reset()
		if _, err := InitializeBaseJetsapiDb(pool, pool, &initPath); err != nil {
			t.Fatalf("%s: the base init failed: %v", when, err)
		}
	}
	clients := func() []string {
		t.Helper()
		var c []string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(array_agg(client ORDER BY client COLLATE "C"), '{}')
			FROM jetsapi.client_registry`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	events := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.reported_event WHERE event_code = $1`,
			reportedevent.PlatformClientNotInserted).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	baseInit("a new installation")
	if got := clients(); !reflect.DeepEqual(got, []string{"Any", "JetsA"}) {
		t.Fatalf("clients of a new installation: %v", got)
	}
	if n := events(); n != 0 || strings.Contains(logged.String(), "platform client") {
		t.Fatalf("a new installation warned of a platform client: %d events\n%s", n, logged.String())
	}

	// The platform client Any deleted, and a client any added in its place.
	purgetest.Exec(t, pool, `DELETE FROM jetsapi.client_registry WHERE client = 'Any'`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.client_registry (client, details) VALUES ('any', 'a client of the installation')`)

	// Targeting the conflict on the primary key alone leaves the case clash to
	// fail the statement, and with it the script and a new release's start.
	if _, err := pool.Exec(ctx, `INSERT INTO jetsapi.client_registry (client, details) VALUES ('Any', 'Any client')
		ON CONFLICT (client) DO NOTHING`); err == nil || !strings.Contains(err.Error(), lowerClientIndex) {
		t.Fatalf("an insert of Any targeting its primary key beside client any: %v", err)
	}

	for i, when := range []string{"the first init with client any", "the second init with client any"} {
		baseInit(when)
		if got := clients(); !reflect.DeepEqual(got, []string{"JetsA", "any"}) {
			t.Fatalf("%s: clients %v, want JetsA and any", when, got)
		}
		want := "WARNING: platform client Any was not inserted into jetsapi.client_registry: client any holds " +
			"its name in another letter case, and unique index " + lowerClientIndex + " refuses a second. " +
			"Rename or delete client any; the next base init (a new release, a workspace compile or a reset) inserts Any"
		if !strings.Contains(logged.String(), want) {
			t.Errorf("%s: the log does not say %q:\n%s", when, want, logged.String())
		}
		if strings.Contains(logged.String(), "platform client JetsA") {
			t.Errorf("%s: JetsA, which was inserted, was warned of", when)
		}
		if n := events(); n != i+1 {
			t.Fatalf("%s: %d platform_client_not_inserted events, want %d", when, n, i+1)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.reported_event
		WHERE event_code = $1 AND severity = 'warning' AND source = 'update_db' AND session_id IS NULL
		  AND details = jsonb_build_object('client', 'Any', 'held_by', jsonb_build_array('any'), 'index', $2::text)
		  AND message LIKE 'platform client Any was not inserted%'`,
		reportedevent.PlatformClientNotInserted, lowerClientIndex).Scan(&n); err != nil || n != 2 {
		t.Fatalf("events with the severity, source, details and message: %d (%v), want 2", n, err)
	}

	// Client any renamed: the next init inserts Any and warns of nothing.
	purgetest.Exec(t, pool, `UPDATE jetsapi.client_registry SET client = 'any_client' WHERE client = 'any'`)
	baseInit("the init after any was renamed")
	if got := clients(); !reflect.DeepEqual(got, []string{"Any", "JetsA", "any_client"}) {
		t.Fatalf("clients once any was renamed: %v", got)
	}
	if n := events(); n != 2 || strings.Contains(logged.String(), "platform client") {
		t.Errorf("the init after any was renamed warned: %d events in all, want 2\n%s", n, logged.String())
	}
}

// A check that cannot be made is logged, and does not fail the init.
func TestPlatformClientCheckThatFailsIsLogged(t *testing.T) {
	dsn := os.Getenv("JETS_TEST_DSN")
	if dsn == "" {
		t.Skip("JETS_TEST_DSN is not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool.Close() // every query fails
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	reportPlatformClientsHeldInAnotherCase(context.Background(), pool)
	if !strings.Contains(logged.String(), "the platform clients were not checked") {
		t.Errorf("the log:\n%s", logged.String())
	}
}
