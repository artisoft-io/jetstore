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
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

const clientPurgeDB = "client_purge_test"

// newClientPurgeFixture is two clients. c1, the one purged, has a registration,
// two orgs, o1 and "", a source configuration and its staging table for each
// (c1_claim of o1, c1_member of ""), their mappings, a process input reading
// each (11, 12), a pipeline reading each (1 the claims, 2 the members), two
// rule configurations and a staged file key of o1; a registered file session
// f1 of o1, a completed run r1 of pipeline 1 reading it that never registered,
// and a failed run u1 of pipeline 1 that read nothing and never registered. c2
// has a registration, a source configuration, its staging table and mapping,
// and a registered session g1.
func newClientPurgeFixture(t *testing.T) (*pgxpool.Pool, *DataTableContext) {
	t.Helper()
	pool := purgetest.DB(t, clientPurgeDB)
	for _, stmt := range []string{
		`INSERT INTO jetsapi.client_registry (client, details) VALUES ('c1', 'one'), ('c2', 'two')`,
		`INSERT INTO jetsapi.client_org_registry (client, org) VALUES ('c1', 'o1'), ('c1', '')`,
		`CREATE TABLE public.c1_claim (session_id text)`,
		`CREATE TABLE public.c1_member (session_id text)`,
		`CREATE TABLE public.c2_claim (session_id text)`,
		`INSERT INTO jetsapi.source_config (object_type, client, org, table_name, user_email) VALUES
			('Claim', 'c1', 'o1', 'c1_claim', 'system'), ('Member', 'c1', '', 'c1_member', 'system'),
			('Claim', 'c2', '', 'c2_claim', 'system')`,
		`INSERT INTO jetsapi.process_mapping (table_name, data_property, user_email) VALUES
			('c1_claim', 'p1', 'system'), ('c1_member', 'p2', 'system'), ('c2_claim', 'p1', 'system')`,
		`INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type, entity_rdf_type, user_email)
			VALUES (11, 'c1', 'o1', 'Claim', 'c1_claim', 'file', 'rdf:Claim', 'system'),
			(12, 'c1', '', 'Member', 'c1_member', 'file', 'rdf:Member', 'system')`,
		`INSERT INTO jetsapi.pipeline_config (key, process_name, client, process_config_key, main_process_input_key, main_object_type,
			main_source_type, user_email) VALUES (1, 'proc', 'c1', 1, 11, 'Claim', 'file', 'system'),
			(2, 'proc', 'c1', 1, 12, 'Member', 'file', 'system')`,
		`INSERT INTO jetsapi.rule_config (process_config_key, process_name, client, subject, predicate, object, rdf_type)
			VALUES (1, 'proc', 'c1', 's', 'p', 'o', 'text')`,
		`INSERT INTO jetsapi.rule_configv2 (process_config_key, process_name, client, rule_config_json, user_email)
			VALUES (1, 'proc', 'c1', '[]', 'system')`,
		`INSERT INTO jetsapi.file_key_staging (client, org, object_type, file_key, source_period_key)
			VALUES ('c1', 'o1', 'Claim', 'k1', 1)`,
		`INSERT INTO jetsapi.session_registry (session_id, source_type, client, source_period_key, month_period,
			week_period, day_period) VALUES ('f1', 'file', 'c1', 1, 313, 1357, 9497),
			('g1', 'file', 'c2', 1, 313, 1357, 9497)`,
		`INSERT INTO jetsapi.input_registry (client, org, object_type, file_key, source_period_key, table_name,
			source_type, session_id, user_email) VALUES ('c1', 'o1', 'Claim', 'k1', 1, 'c1_claim', 'file', 'f1', 'system'),
			('c2', '', 'Claim', 'k2', 1, 'c2_claim', 'file', 'g1', 'system')`,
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
	res, code, err := ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": client}}}, true)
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
		"admin@example.com", true)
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
	want := map[string]int64{"process_mapping": 2, "pipeline_config": 2, "process_input": 2, "rule_config": 1,
		"rule_configv2": 1, "source_config": 2, "file_key_staging": 1, "client_org_registry": 2, "client_registry": 1}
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
	if got := (*res)["dropped"]; !reflect.DeepEqual(got, []string{"c1_claim", "c1_member"}) {
		t.Errorf("dropped %v, want c1's two staging tables", got)
	}
	for tbl, want := range map[string]bool{"c1_claim": false, "c1_member": false, "c2_claim": true} {
		if got := count(t, pool, `SELECT count(*) FROM pg_class WHERE oid = to_regclass($1)`, "public."+tbl) == 1; got != want {
			t.Errorf("staging table %s exists: %v, want %v", tbl, got, want)
		}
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
	// The executor then deletes them, its staging table dropped under it: it
	// looks each table up first and skips one that is gone.
	report, err := sessionpurge.Execute(context.Background(), pool, sessionpurge.Options{
		Reasons: []sessionpurge.Reason{sessionpurge.ReasonUser}, Deadline: time.Now().Add(time.Minute)})
	if err != nil || report.Done != 3 || report.Failed != 0 {
		t.Fatalf("the executor after the purge: %s, %v; want 3 done", report.Summary(), err)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_registry WHERE session_id IN ('f1', 'g1')`); n != 1 {
		t.Errorf("%d of f1 and g1 registered after the executor, want g1 alone", n)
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
	_, code, err := ctx.PurgeClient(&DataTableAction{Data: []map[string]any{{"client": "c1"}}}, "admin@example.com", true)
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
			(key, process_name, client, process_config_key, main_process_input_key, merged_process_input_keys, main_object_type, main_source_type,
			user_email) VALUES (9, 'proc2', 'c2', 1, 99, '{11}', 'Claim', 'file', 'system')`,
			"c2 pipeline", []any{"f1", "r1", "u1"}},
		{"another client's process input reading one of this client's staging tables", `INSERT INTO jetsapi.process_input
			(key, client, object_type, table_name, source_type, entity_rdf_type, user_email)
			VALUES (21, 'c2', 'Claim', 'c1_claim', 'file', 'rdf:Claim', 'system')`,
			"reads staging table c1_claim", []any{"f1", "r1", "u1"}},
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
			if n := count(t, pool, `SELECT count(*) FROM pg_class WHERE oid = to_regclass('public.c1_claim')`); n != 1 {
				t.Error("a refused purge dropped a staging table")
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
	_, code, err := ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": "nobody"}}}, true)
	if code != http.StatusNotFound || err == nil {
		t.Errorf("preview of a client with nothing answered %d, %v; want 404", code, err)
	}
	_, code, _ = ctx.PreviewClientPurge(&DataTableAction{Data: []map[string]any{{"client": "c1"}, {"client": "c2"}}}, true)
	if code != http.StatusBadRequest {
		t.Errorf("preview of two clients answered %d, want 400", code)
	}
}

func previewOrgOf(t *testing.T, ctx *DataTableContext, client, org string) *ClientPurgePlan {
	t.Helper()
	res, code, err := ctx.PreviewOrgPurge(&DataTableAction{Data: []map[string]any{{"client": client, "org": org}}}, true)
	if err != nil || code != http.StatusOK {
		t.Fatalf("preview_org_purge %s %q answered %d, %v", client, org, code, err)
	}
	rows, ok := (*res)["rows"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("preview_org_purge answered %v, want one row", *res)
	}
	return rows[0].(*ClientPurgePlan)
}

func planTables(plan *ClientPurgePlan) map[string]int64 {
	out := map[string]int64{}
	for _, tbl := range plan.Tables {
		out[tbl.Table] = tbl.Rows
	}
	return out
}

func stagingExists(t *testing.T, pool *pgxpool.Pool, table string) bool {
	t.Helper()
	return count(t, pool, `SELECT count(*) FROM pg_class WHERE oid = to_regclass($1)`, "public."+table) == 1
}

// Purging o1 deletes its file session and the runs of the pipelines reading
// its process input, its source configuration, mapping, process input, both
// pipelines reading that input (pipeline 3 of the org "" merges it), its staged
// file key and registration, and drops its staging table. The org "" keeps the
// rest, and the client keeps its registration and rule configurations.
func TestPurgeOrgDeletesTheOrgAndWhatReadsIt(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_config (key, process_name, client, process_config_key,
		main_process_input_key, merged_process_input_keys, main_object_type, main_source_type, user_email)
		VALUES (3, 'proc', 'c1', 1, 12, '{11}', 'Member', 'file', 'system')`)
	plan := previewOrgOf(t, ctx, "c1", "o1")
	if plan.Org == nil || *plan.Org != "o1" {
		t.Errorf("org %v, want o1", plan.Org)
	}
	if ids := plan.sessionIDs(); !reflect.DeepEqual(ids, []string{"f1", "r1", "u1"}) {
		t.Errorf("sessions %v, want f1, r1, u1", ids)
	}
	want := map[string]int64{"process_mapping": 1, "pipeline_config": 2, "process_input": 1, "source_config": 1,
		"file_key_staging": 1, "client_org_registry": 1}
	if got := planTables(plan); !reflect.DeepEqual(got, want) {
		t.Errorf("tables %v, want %v", got, want)
	}
	if !reflect.DeepEqual(plan.StagingTables, []string{"c1_claim"}) || len(plan.Blockers) != 0 {
		t.Errorf("staging tables %v, blockers %v; want c1_claim and none", plan.StagingTables, plan.Blockers)
	}
	res, code, err := ctx.PurgeOrg(&DataTableAction{Data: []map[string]any{
		{"client": "c1", "org": "o1", "expected": []any{"f1", "r1", "u1"}}}}, "admin@example.com", true)
	if err != nil || code != http.StatusOK || (*res)["queued"] != 3 {
		t.Fatalf("purge_org answered %v, %d, %v", res, code, err)
	}
	if stagingExists(t, pool, "c1_claim") || !stagingExists(t, pool, "c1_member") {
		t.Error("want c1_claim dropped and c1_member kept")
	}
	left := configRows(t, pool, "c1")
	if want := map[string]int{"process_mapping": 1, "pipeline_config": 1, "process_input": 1, "rule_config": 1,
		"rule_configv2": 1, "source_config": 1, "file_key_staging": 0, "client_org_registry": 1, "client_registry": 1}; !reflect.DeepEqual(left, want) {
		t.Errorf("c1 left %v, want %v", left, want)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.pipeline_config WHERE key = 2`); n != 1 {
		t.Error("the org \"\"'s own pipeline was deleted")
	}
}

// The org "" is an org: its purge takes c1_member and what reads it, and
// leaves o1's.
func TestPurgeOrgOfTheEmptyOrg(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	plan := previewOrgOf(t, ctx, "c1", "")
	if len(plan.Sessions) != 0 || !reflect.DeepEqual(plan.StagingTables, []string{"c1_member"}) {
		t.Errorf("sessions %v, staging tables %v; want none and c1_member", plan.Sessions, plan.StagingTables)
	}
	_, code, err := ctx.PurgeOrg(&DataTableAction{Data: []map[string]any{
		{"client": "c1", "org": "", "expected": []any{}}}}, "admin@example.com", true)
	if err != nil || code != http.StatusOK {
		t.Fatalf("purge_org answered %d, %v", code, err)
	}
	if !stagingExists(t, pool, "c1_claim") || stagingExists(t, pool, "c1_member") {
		t.Error("want c1_member dropped and c1_claim kept")
	}
	for stmt, want := range map[string]int{
		`SELECT count(*) FROM jetsapi.pipeline_config WHERE client = 'c1'`:                    1,
		`SELECT count(*) FROM jetsapi.process_input WHERE client = 'c1' AND key = 11`:         1,
		`SELECT count(*) FROM jetsapi.client_org_registry WHERE client = 'c1' AND org = 'o1'`: 1,
		`SELECT count(*) FROM jetsapi.client_org_registry WHERE client = 'c1' AND org = ''`:   0,
	} {
		if n := count(t, pool, stmt); n != want {
			t.Errorf("%s: %d, want %d", stmt, n, want)
		}
	}
}

func TestPurgeOrgNeedsTheOrg(t *testing.T) {
	_, ctx := newClientPurgeFixture(t)
	_, code, err := ctx.PreviewOrgPurge(&DataTableAction{Data: []map[string]any{{"client": "c1"}}}, true)
	if code != http.StatusBadRequest || err == nil {
		t.Errorf("preview_org_purge with no org answered %d, %v; want 400", code, err)
	}
	_, code, _ = ctx.PurgeOrg(&DataTableAction{Data: []map[string]any{{"client": "c1", "org": nil, "expected": []any{}}}},
		"admin@example.com", true)
	if code != http.StatusBadRequest {
		t.Errorf("purge_org with a null org answered %d, want 400", code)
	}
}

// Another client's pipeline reading the org's process input blocks the org's
// purge, as it does the client's.
func TestOrgPurgeBlockedByAnotherClientsPipeline(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_config (key, process_name, client, process_config_key,
		main_process_input_key, merged_process_input_keys, main_object_type, main_source_type, user_email)
		VALUES (9, 'proc2', 'c2', 1, 99, '{11}', 'Claim', 'file', 'system')`)
	plan := previewOrgOf(t, ctx, "c1", "o1")
	if !strings.Contains(strings.Join(plan.Blockers, "\n"), "c2 pipeline") {
		t.Errorf("blockers %v, want c2's pipeline", plan.Blockers)
	}
	_, code, _ := ctx.PurgeOrg(&DataTableAction{Data: []map[string]any{
		{"client": "c1", "org": "o1", "expected": plan.sessionIDs()}}}, "admin@example.com", true)
	if code != http.StatusConflict || !stagingExists(t, pool, "c1_claim") {
		t.Errorf("purge_org answered %d; want 409 and c1_claim kept", code)
	}
}

func sourceKeyOf(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	return count(t, pool, `SELECT key FROM jetsapi.source_config WHERE table_name = $1`, table)
}

// Purging c1_claim's source configuration (o1's Claim) deletes its file
// session and the runs of the pipelines reading its process input, its
// mapping, its process input, both pipelines reading it, its staged file key
// and its row, and drops its staging table; the org keeps its registration and
// c1_member's configuration is untouched.
func TestPurgeSourceConfigDeletesItAndWhatReadsIt(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_config (key, process_name, client, process_config_key,
		main_process_input_key, merged_process_input_keys, main_object_type, main_source_type, user_email)
		VALUES (3, 'proc', 'c1', 1, 12, '{11}', 'Member', 'file', 'system')`)
	key := sourceKeyOf(t, pool, "c1_claim")
	res, code, err := ctx.PreviewSourceConfigPurge(&DataTableAction{Data: []map[string]any{{"key": fmt.Sprint(key)}}}, true)
	if err != nil || code != http.StatusOK {
		t.Fatalf("preview_source_config_purge answered %d, %v", code, err)
	}
	plan := (*res)["rows"].([]any)[0].(*ClientPurgePlan)
	if plan.ObjectType == nil || *plan.ObjectType != "Claim" || plan.Org == nil || *plan.Org != "o1" {
		t.Errorf("org %v, object type %v; want o1 and Claim", plan.Org, plan.ObjectType)
	}
	if ids := plan.sessionIDs(); !reflect.DeepEqual(ids, []string{"f1", "r1", "u1"}) {
		t.Errorf("sessions %v, want f1, r1, u1", ids)
	}
	want := map[string]int64{"process_mapping": 1, "pipeline_config": 2, "process_input": 1, "source_config": 1,
		"file_key_staging": 1}
	if got := planTables(plan); !reflect.DeepEqual(got, want) {
		t.Errorf("tables %v, want %v", got, want)
	}
	if !reflect.DeepEqual(plan.StagingTables, []string{"c1_claim"}) || len(plan.Blockers) != 0 {
		t.Errorf("staging tables %v, blockers %v; want c1_claim and none", plan.StagingTables, plan.Blockers)
	}
	res, code, err = ctx.PurgeSourceConfig(&DataTableAction{Data: []map[string]any{
		{"key": float64(key), "expected": []any{"f1", "r1", "u1"}}}}, "admin@example.com", true)
	if err != nil || code != http.StatusOK || (*res)["queued"] != 3 {
		t.Fatalf("purge_source_config answered %v, %d, %v", res, code, err)
	}
	if stagingExists(t, pool, "c1_claim") || !stagingExists(t, pool, "c1_member") {
		t.Error("want c1_claim dropped and c1_member kept")
	}
	for stmt, want := range map[string]int{
		`SELECT count(*) FROM jetsapi.client_org_registry WHERE client = 'c1' AND org = 'o1'`: 1,
		`SELECT count(*) FROM jetsapi.source_config WHERE client = 'c1'`:                      1,
		`SELECT count(*) FROM jetsapi.pipeline_config WHERE client = 'c1'`:                    1,
		`SELECT count(*) FROM jetsapi.process_input WHERE client = 'c1'`:                      1,
		`SELECT count(*) FROM jetsapi.process_mapping WHERE table_name = 'c1_member'`:         1,
	} {
		if n := count(t, pool, stmt); n != want {
			t.Errorf("%s: %d, want %d", stmt, n, want)
		}
	}
}

// Only the source configuration's object type: another object type of the same
// org, with its own table, input and pipeline, is kept.
func TestPurgeSourceConfigKeepsTheOrgsOtherObjectTypes(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.source_config (object_type, client, org, table_name, user_email)
		VALUES ('Lab', 'c1', 'o1', 'c1_lab', 'system')`)
	purgetest.Exec(t, pool, `CREATE TABLE public.c1_lab (session_id text)`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type,
		entity_rdf_type, user_email) VALUES (13, 'c1', 'o1', 'Lab', 'c1_lab', 'file', 'rdf:Lab', 'system')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_config (key, process_name, client, process_config_key,
		main_process_input_key, main_object_type, main_source_type, user_email)
		VALUES (4, 'proc', 'c1', 1, 13, 'Lab', 'file', 'system')`)
	key := sourceKeyOf(t, pool, "c1_lab")
	_, code, err := ctx.PurgeSourceConfig(&DataTableAction{Data: []map[string]any{
		{"key": fmt.Sprint(key), "expected": []any{}}}}, "admin@example.com", true)
	if err != nil || code != http.StatusOK {
		t.Fatalf("purge_source_config answered %d, %v", code, err)
	}
	if stagingExists(t, pool, "c1_lab") || !stagingExists(t, pool, "c1_claim") {
		t.Error("want c1_lab dropped and c1_claim kept")
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.pipeline_config WHERE key IN (1, 2)`); n != 2 {
		t.Errorf("%d of pipelines 1 and 2 left, want both", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.process_input WHERE key = 11`); n != 1 {
		t.Error("o1's Claim process input was deleted")
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.session_deletion`); n != 0 {
		t.Errorf("%d sessions queued, want none: f1 is Claim's", n)
	}
}

func TestPurgeSourceConfigOfAnUnknownKey(t *testing.T) {
	_, ctx := newClientPurgeFixture(t)
	_, code, err := ctx.PreviewSourceConfigPurge(&DataTableAction{Data: []map[string]any{{"key": "999"}}}, true)
	if code != http.StatusNotFound || err == nil {
		t.Errorf("preview of an unknown key answered %d, %v; want 404", code, err)
	}
	_, code, _ = ctx.PreviewSourceConfigPurge(&DataTableAction{Data: []map[string]any{{"key": "x"}}}, true)
	if code != http.StatusBadRequest {
		t.Errorf("preview of a key that is not a number answered %d, want 400", code)
	}
}

// Without delete_session a purge that deletes sessions is listed as blocked
// and refused with 403, and one that deletes none runs on client_config alone,
// as the deletes the purges replaced did.
func TestPurgeWithoutDeleteSession(t *testing.T) {
	pool, ctx := newClientPurgeFixture(t)
	res, code, err := ctx.PreviewOrgPurge(&DataTableAction{Data: []map[string]any{{"client": "c1", "org": "o1"}}}, false)
	if err != nil || code != http.StatusOK {
		t.Fatalf("preview answered %d, %v", code, err)
	}
	plan := (*res)["rows"].([]any)[0].(*ClientPurgePlan)
	if !strings.Contains(strings.Join(plan.Blockers, "\n"), "delete_session") {
		t.Errorf("blockers %v, want one naming delete_session", plan.Blockers)
	}
	_, code, _ = ctx.PurgeOrg(&DataTableAction{Data: []map[string]any{
		{"client": "c1", "org": "o1", "expected": []any{"f1", "r1", "u1"}}}}, "admin@example.com", false)
	if code != http.StatusForbidden || !stagingExists(t, pool, "c1_claim") {
		t.Errorf("purge_org without delete_session answered %d; want 403 and nothing dropped", code)
	}
	key := sourceKeyOf(t, pool, "c1_member")
	_, code, err = ctx.PurgeSourceConfig(&DataTableAction{Data: []map[string]any{
		{"key": fmt.Sprint(key), "expected": []any{}}}}, "admin@example.com", false)
	if err != nil || code != http.StatusOK || stagingExists(t, pool, "c1_member") {
		t.Errorf("purge_source_config of a configuration with no session answered %d, %v; want 200 and its table dropped", code, err)
	}
}
