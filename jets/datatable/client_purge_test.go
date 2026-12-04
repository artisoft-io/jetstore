package datatable

// Purge Client's two actions, against a real PostgreSQL. Needs JETS_TEST_DSN;
// skipped otherwise. Each test rebuilds the database client_purge_test. Locally:
//
//	docker run -d --rm --name client-purge-pg -e POSTGRES_PASSWORD=pw -p 55433:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:55433/postgres \
//	  go test -count=1 ./jets/datatable/ -run 'ClientPurge|PurgeClient'

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

const clientPurgeDB = "client_purge_test"

// newClientPurgeFixture is two clients. c1, the one purged, has a registration,
// an org, two source configurations, their mappings, a process input, a
// pipeline, two rule configurations and a staged file key; a registered file
// session f1, a completed run r1 reading it that never registered, and a failed
// run u1 that read nothing and never registered. c2 has a registration, a
// source configuration, its mapping, and a registered session g1.
func newClientPurgeFixture(t *testing.T) (*pgxpool.Pool, *DataTableContext) {
	t.Helper()
	pool := purgetest.DB(t, clientPurgeDB)
	for _, stmt := range []string{
		`INSERT INTO jetsapi.client_registry (client, details) VALUES ('c1', 'one'), ('c2', 'two')`,
		`INSERT INTO jetsapi.client_org_registry (client, org) VALUES ('c1', 'o1')`,
		`INSERT INTO jetsapi.source_config (object_type, client, org, table_name, user_email) VALUES
			('Claim', 'c1', 'o1', 'c1_claim', 'system'), ('Member', 'c1', '', 'c1_member', 'system'),
			('Claim', 'c2', '', 'c2_claim', 'system')`,
		`INSERT INTO jetsapi.process_mapping (table_name, data_property, user_email) VALUES
			('c1_claim', 'p1', 'system'), ('c1_member', 'p2', 'system'), ('c2_claim', 'p1', 'system')`,
		`INSERT INTO jetsapi.process_input (key, client, object_type, table_name, source_type, entity_rdf_type, user_email)
			VALUES (11, 'c1', 'Claim', 'c1_claim', 'file', 'rdf:Claim', 'system')`,
		`INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key, main_object_type,
			main_source_type, user_email) VALUES ('proc', 'c1', 1, 11, 'Claim', 'file', 'system')`,
		`INSERT INTO jetsapi.rule_config (process_config_key, process_name, client, subject, predicate, object, rdf_type)
			VALUES (1, 'proc', 'c1', 's', 'p', 'o', 'text')`,
		`INSERT INTO jetsapi.rule_configv2 (process_config_key, process_name, client, rule_config_json, user_email)
			VALUES (1, 'proc', 'c1', '[]', 'system')`,
		`INSERT INTO jetsapi.file_key_staging (client, object_type, file_key, source_period_key)
			VALUES ('c1', 'Claim', 'k1', 1)`,
		`INSERT INTO jetsapi.session_registry (session_id, source_type, client, source_period_key, month_period,
			week_period, day_period) VALUES ('f1', 'file', 'c1', 1, 313, 1357, 9497),
			('g1', 'file', 'c2', 1, 313, 1357, 9497)`,
		`INSERT INTO jetsapi.input_registry (client, object_type, file_key, source_period_key, table_name,
			source_type, session_id, user_email) VALUES ('c1', 'Claim', 'k1', 1, 'c1_claim', 'file', 'f1', 'system'),
			('c2', 'Claim', 'k2', 1, 'c2_claim', 'file', 'g1', 'system')`,
		`INSERT INTO jetsapi.pipeline_execution_status (pipeline_config_key, client, process_name, main_object_type,
			input_session_id, session_id, source_period_key, status, user_email) VALUES
			(1, 'c1', 'proc', 'Claim', 'f1', 'r1', 1, 'completed', 'system'),
			(1, 'c1', 'proc', 'Claim', NULL, 'u1', 1, 'failed', 'system')`,
	} {
		purgetest.Exec(t, pool, stmt)
	}
	return pool, &DataTableContext{Dbpool: pool}
}

func previewOf(t *testing.T, ctx *DataTableContext, client string) *ClientPurgePlan {
	t.Helper()
	res, code, err := ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": client}}})
	if err != nil || code != http.StatusOK {
		t.Fatalf("preview_client_purge %s answered %d, %v", client, code, err)
	}
	rows, ok := (*res)["rows"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("preview_client_purge answered %v, want one row", *res)
	}
	return rows[0].(*ClientPurgePlan)
}

func purge(ctx *DataTableContext, client string, expected []any) (*map[string]any, int, error) {
	return ctx.PurgeClient(&DataTableAction{Data: []map[string]any{{"client": client, "expected": expected}}},
		"admin@example.com")
}

func count(t *testing.T, pool *pgxpool.Pool, stmt string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), stmt, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
	return n
}

// configRows counts a client's rows in every configuration table, by table.
func configRows(t *testing.T, pool *pgxpool.Pool, client string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, tbl := range clientConfigTables {
		out[tbl.name] = count(t, pool, `SELECT count(*) FROM jetsapi.`+tbl.name+` WHERE `+tbl.where, client)
	}
	return out
}

func TestPreviewClientPurgeListsWhatItDeletes(t *testing.T) {
	_, ctx := newClientPurgeFixture(t)
	plan := previewOf(t, ctx, "c1")
	var ids []string
	for _, s := range plan.Sessions {
		ids = append(ids, s.SessionID)
	}
	if want := []string{"f1", "r1", "u1"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("sessions %v, want %v: the registered one, the run reading it, and the run that never registered", ids, want)
	}
	tables := map[string]int64{}
	for _, tbl := range plan.Tables {
		tables[tbl.Table] = tbl.Rows
	}
	want := map[string]int64{"process_mapping": 2, "pipeline_config": 1, "process_input": 1, "rule_config": 1,
		"rule_configv2": 1, "source_config": 2, "file_key_staging": 1, "client_org_registry": 1, "client_registry": 1}
	if !reflect.DeepEqual(tables, want) {
		t.Errorf("tables %v, want %v", tables, want)
	}
	if !reflect.DeepEqual(plan.StagingTables, []string{"c1_claim", "c1_member"}) {
		t.Errorf("staging tables %v", plan.StagingTables)
	}
	if len(plan.Blockers) != 0 {
		t.Errorf("blockers %v, want none", plan.Blockers)
	}
	if plan.Script != "process_config/c1_workspace_init_db.sql" {
		t.Errorf("script %q", plan.Script)
	}
}

func TestPurgeClientQueuesItsSessionsAndDeletesItsConfiguration(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	before := configRows(t, pool, "c2")
	res, code, err := purge(ctx, "c1", []any{"u1", "f1", "r1"})
	if err != nil || code != http.StatusOK {
		t.Fatalf("purge_client answered %d, %v", code, err)
	}
	if (*res)["queued"] != 3 || (*res)["sessions"] != 3 {
		t.Errorf("answered %v, want 3 of 3 queued", *res)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_deletion
		WHERE session_id IN ('f1', 'r1', 'u1') AND reason = 'user' AND requested_by = 'admin@example.com'`); n != 3 {
		t.Errorf("%d of c1's sessions queued by the user, want 3", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_deletion WHERE session_id = 'g1'`); n != 0 {
		t.Error("c2's session was queued")
	}
	for tbl, n := range configRows(t, pool, "c1") {
		if n != 0 {
			t.Errorf("%d rows of c1 left in %s", n, tbl)
		}
	}
	if after := configRows(t, pool, "c2"); !reflect.DeepEqual(after, before) {
		t.Errorf("c2's configuration changed: %v, was %v", after, before)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.process_mapping WHERE table_name = 'c2_claim'`); n != 1 {
		t.Errorf("%d mappings of c2's table, want its one", n)
	}
	// The sessions' own rows are the executor's: queued, not yet deleted.
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_registry WHERE session_id = 'f1'`); n != 1 {
		t.Error("f1's registration was deleted by the purge itself rather than by the executor")
	}
}

func TestPurgeClientRefusesAChangedSetOfSessions(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	_, code, err := purge(ctx, "c1", []any{"f1", "r1"})
	if code != http.StatusConflict || !errors.Is(err, ErrClientPurgeChanged) {
		t.Fatalf("purge_client with a stale preview answered %d, %v; want 409 ErrClientPurgeChanged", code, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_deletion`); n != 0 {
		t.Errorf("%d sessions queued by a refused purge", n)
	}
	if n := configRows(t, pool, "c1")["client_registry"]; n != 1 {
		t.Error("a refused purge deleted the client")
	}
}

func TestPurgeClientNeedsExpected(t *testing.T) {
	_, ctx := newClientPurgeFixture(t)
	_, code, err := ctx.PurgeClient(&DataTableAction{Data: []map[string]any{{"client": "c1"}}}, "admin@example.com")
	if code != http.StatusBadRequest || err == nil {
		t.Errorf("purge_client with no expected answered %d, %v; want 400", code, err)
	}
}

// Each blocker is listed by the preview and refused by the purge, and the
// refusal deletes and queues nothing.
func TestClientPurgeBlockers(t *testing.T) {
	for _, tc := range []struct {
		name, stmt, says string
		expected         []any
	}{
		{"a pending run", `INSERT INTO jetsapi.pipeline_execution_status (pipeline_config_key, client, process_name,
			main_object_type, input_session_id, session_id, source_period_key, status, user_email)
			VALUES (1, 'c1', 'proc', 'Claim', NULL, 'p1', 1, 'pending', 'system')`,
			"session p1 has a pending or submitted run", []any{"f1", "r1", "u1", "p1"}},
		{"another client's session reading one of this client's", `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, client, process_name, main_object_type, input_session_id, session_id,
			source_period_key, status, user_email) VALUES (1, 'c2', 'proc', 'Claim', 'f1', 'x2', 1, 'completed', 'system')`,
			"session x2 of client c2 reads session f1", []any{"f1", "r1", "u1", "x2"}},
		{"another client's pipeline reading one of this client's process inputs", `INSERT INTO jetsapi.pipeline_config
			(process_name, client, process_config_key, main_process_input_key, merged_process_input_keys, main_object_type, main_source_type,
			user_email) VALUES ('proc2', 'c2', 1, 99, '{11}', 'Claim', 'file', 'system')`,
			"c2 pipeline", []any{"f1", "r1", "u1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, ctx := newClientPurgeFixture(t)
			purgetest.Exec(t, pool, tc.stmt)
			plan := previewOf(t, ctx, "c1")
			if !strings.Contains(strings.Join(plan.Blockers, "\n"), tc.says) {
				t.Errorf("blockers %v, want one saying %q", plan.Blockers, tc.says)
			}
			_, code, err := purge(ctx, "c1", tc.expected)
			if code != http.StatusConflict || err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("purge_client answered %d, %v; want 409 naming the blocker", code, err)
			}
			if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_deletion`); n != 0 {
				t.Errorf("%d sessions queued by a refused purge", n)
			}
			if n := configRows(t, pool, "c1")["source_config"]; n != 2 {
				t.Error("a refused purge deleted the client's configuration")
			}
		})
	}
}

// A client with configuration and no session purges with an empty expected.
func TestPurgeClientWithNoSession(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.client_registry (client) VALUES ('c3')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.client_org_registry (client, org) VALUES ('c3', 'o3')`)
	if plan := previewOf(t, ctx, "c3"); len(plan.Sessions) != 0 {
		t.Fatalf("c3's sessions %v, want none", plan.Sessions)
	}
	res, code, err := purge(ctx, "c3", []any{})
	if err != nil || code != http.StatusOK || (*res)["queued"] != 0 {
		t.Fatalf("purge_client c3 answered %v, %d, %v", res, code, err)
	}
	if n := configRows(t, pool, "c3")["client_org_registry"]; n != 0 {
		t.Error("c3's org survived the purge")
	}
}

func TestPreviewClientPurgeOfAnUnknownClient(t *testing.T) {
	_, ctx := newClientPurgeFixture(t)
	_, code, err := ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": "nobody"}}})
	if code != http.StatusNotFound || err == nil {
		t.Errorf("preview of a client with nothing answered %d, %v; want 404", code, err)
	}
	_, code, _ = ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": "c1"}, {"client": "c2"}}})
	if code != http.StatusBadRequest {
		t.Errorf("preview of two clients answered %d, want 400", code)
	}
}
