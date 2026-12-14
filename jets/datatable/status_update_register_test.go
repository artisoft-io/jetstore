package datatable

// A run's outputs registered by the status update (registerRunOutputs): a
// status update run again registers nothing twice, and a registration that
// fails fails the status update, where it was only logged before 2026-12-14,
// and is recorded in reported_event, since the run's status reads completed.
// Uses the fixture of status_update_manifest_test.go; needs JETS_TEST_DSN.

import (
	"context"
	"maps"
	"strings"
	"testing"
)

func TestARunsRegistrationFailsItsStatusUpdate(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	withNoManifestUpload(t)
	startPipelinesOverride = func(c *DataTableContext, irKey, spKey int, inputSessionId, client, objectType,
		fileKey, token string, skipStarted bool) error {
		return nil
	}
	t.Cleanup(func() { startPipelinesOverride = nil })

	dbTableEnv := func(sessionId string) map[string]any {
		return map[string]any{
			"${REGISTER_DB_TABLE}": 1, "$CLIENT": "acme", "$ORG": "", "${DB_TABLE_OBJ_TYPE}": "claim_summary",
			"$SESSIONID": sessionId, "$YEAR": 2026, "$MONTH": 9, "$DAY": 21, "${TABLE_NAME}": "claims_summary",
		}
	}
	update := func(peKey int, env map[string]any) error {
		ca := &StatusUpdate{CpipesMode: true, CpipesEnv: env, Dbpool: pool, PeKey: peKey,
			Status: "completed", FileKey: "in/claims.csv"}
		return ca.CoordinateWork()
	}
	count := func(query string, args ...any) int {
		var n int
		if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Run twice, the db_table is registered once and both succeed.
	peKey := seedRun(t, pool, "register-twice", []string{"completed"})
	for i := range 2 {
		if err := update(peKey, dbTableEnv("register-twice")); err != nil {
			t.Fatalf("status update %d: %v", i+1, err)
		}
	}
	if n := count(`SELECT count(*) FROM jetsapi.input_registry WHERE session_id = $1 AND source_type = 'db_table'`,
		"register-twice"); n != 1 {
		t.Errorf("the db_table is registered %d times, want once", n)
	}
	if n := count(`SELECT count(*) FROM jetsapi.reported_event WHERE session_id = $1 AND severity = 'error'`,
		"register-twice"); n != 0 {
		t.Errorf("%d error events reported for a run registered without error", n)
	}

	// A registration the database refuses fails the status update, and the
	// session is not registered.
	cases := map[string]struct {
		change map[string]any
		want   string
	}{
		"an empty client":  {map[string]any{"$CLIENT": ""}, "input_registry_client_not_empty"},
		"no source period": {map[string]any{"$YEAR": 1999}, "no source period for year 1999"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			sessionId := "register-" + caseId(name)
			peKey := seedRun(t, pool, sessionId, []string{"completed"})
			env := dbTableEnv(sessionId)
			maps.Copy(env, c.change)
			err := update(peKey, env)
			if err == nil || !strings.Contains(err.Error(), "registering db_table") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("the status update: %v; want the registration's error naming %q", err, c.want)
			}
			if n := count(`SELECT count(*) FROM jetsapi.session_registry WHERE session_id = $1`, sessionId); n != 0 {
				t.Errorf("the session is in session_registry after its registration failed")
			}
			// Reported, with the run and its client: the run's status reads
			// completed, so this row is what the database has of the failure.
			var severity, source, code, client, message string
			var key int
			if err := pool.QueryRow(context.Background(), `SELECT severity, source, event_code, coalesce(client, ''),
				pipeline_execution_status_key, message FROM jetsapi.reported_event WHERE session_id = $1`, sessionId).
				Scan(&severity, &source, &code, &client, &key, &message); err != nil {
				t.Fatalf("the reported event: %v", err)
			}
			if severity != "error" || source != "status_update" || code != "output_registration_failed" ||
				client != "acme" || key != peKey || !strings.Contains(message, c.want) {
				t.Errorf("reported event: %s %s %s client %q run %d %q", severity, source, code, client, key, message)
			}
		})
	}
}

// A run's domain tables: registered once however often the registration runs,
// and a registration the database refuses is an error, here a run whose client
// is empty (pipeline_execution_status keeps no client constraint).
func TestRegisterDomainTablesOnceAndFailsOnARefusedRow(t *testing.T) {
	pool := widenedTestPool(t, append(manifestRunTables, "pipeline_config", "domain_keys_registry")...)
	startPipelinesOverride = func(c *DataTableContext, irKey, spKey int, inputSessionId, client, objectType,
		fileKey, token string, skipStarted bool) error {
		return nil
	}
	t.Cleanup(func() { startPipelinesOverride = nil })
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO jetsapi.process_config (process_name, main_rules, is_rule_set, output_tables, user_email)
			VALUES ('myprocess', 'main.jr', 0, '{a:Claim}', 'x@y.z')`,
		`INSERT INTO jetsapi.domain_keys_registry (entity_rdf_type, object_types, domain_keys_json)
			VALUES ('a:Claim', '{Claim}', '{}')`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	registered := func(sessionId string) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.input_registry
			WHERE session_id = $1 AND source_type = 'domain_table'`, sessionId).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// A run as the start records it, with its main input's file key.
	seed := func(sessionId string) int {
		peKey := seedRun(t, pool, sessionId, []string{"completed"})
		if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status SET main_input_file_key = 'in/claims.csv'
			WHERE key = $1`, peKey); err != nil {
			t.Fatal(err)
		}
		return peKey
	}
	peKey := seed("domain-twice")
	for i := range 2 {
		ca := &StatusUpdate{Dbpool: pool, PeKey: peKey, SessionId: "domain-twice"}
		if err := ca.RegisterDomainTables(); err != nil {
			t.Fatalf("registration %d: %v", i+1, err)
		}
	}
	if n := registered("domain-twice"); n != 1 {
		t.Errorf("the domain table is registered %d times, want once", n)
	}

	peKey = seed("domain-no-client")
	if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status SET client = '' WHERE key = $1`, peKey); err != nil {
		t.Fatal(err)
	}
	ca := &StatusUpdate{Dbpool: pool, PeKey: peKey, SessionId: "domain-no-client"}
	err := ca.RegisterDomainTables()
	if err == nil || !strings.Contains(err.Error(), "while registering output table a:Claim, object type Claim, of session domain-no-client") ||
		!strings.Contains(err.Error(), "input_registry_client_not_empty") {
		t.Errorf("RegisterDomainTables with an empty client: %v", err)
	}
}
