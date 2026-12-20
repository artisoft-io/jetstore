package datatable

// Session Registry's Resubmit as Pending, against a real PostgreSQL.
// Needs JETS_TEST_DSN; skipped otherwise. Locally:
//
//	docker run -d --rm --name session-delete-pg -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:55432/postgres \
//	  go test -count=1 ./jets/datatable/ -run ResubmitSessions

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable/wsfile"
	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// newResubmitFixture is newStartFixture's file session f1 and m1, the
// domain_table session of a completed run that mapped it.
func newResubmitFixture(t *testing.T) *startFixture {
	t.Helper()
	f := newStartFixture(t)
	if _, _, err := f.start("m1"); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, f.pool, `UPDATE jetsapi.pipeline_execution_status SET status = 'completed' WHERE session_id = 'm1'`)
	purgetest.Exec(t, f.pool, `INSERT INTO jetsapi.session_registry
		(session_id, source_type, client, source_period_key, month_period, week_period, day_period)
		VALUES ('m1', 'domain_table', 'c1', 1, 313, 1357, 9497)`)
	// The pipeline the run names, key 1, on its main input.
	purgetest.Exec(t, f.pool, `INSERT INTO jetsapi.process_input
		(client, object_type, table_name, source_type, entity_rdf_type, user_email)
		VALUES ('c1', 'Claim', 'claim_table', 'file', 'a:Claim', 'system')`)
	purgetest.Exec(t, f.pool, `INSERT INTO jetsapi.pipeline_config
		(key, process_name, client, process_config_key, main_process_input_key, main_object_type, main_source_type, user_email)
		VALUES (1, 'proc', 'c1', (SELECT key FROM jetsapi.process_config WHERE process_name = 'proc'),
		        (SELECT key FROM jetsapi.process_input WHERE client = 'c1'), 'Claim', 'file', 'system')`)
	purgetest.Exec(t, f.pool, `SELECT setval(pg_get_serial_sequence('jetsapi.pipeline_config', 'key'), 1)`)
	return f
}

func resubmit(f *startFixture, ids ...any) (*map[string]any, int, error) {
	return f.ctx.ResubmitSessionsAsPending(&DataTableAction{
		Action: "resubmit_sessions_as_pending",
		Data:   []map[string]any{{"session_id": ids}},
	}, "u@example.com", "ws")
}

// pendingCopies are the pending runs of m1's pipeline on f1, other than m1's own.
func pendingCopies(t *testing.T, f *startFixture) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT session_id FROM jetsapi.pipeline_execution_status
		WHERE session_id <> 'm1' AND input_session_id = 'f1' AND status = 'pending' AND user_email = 'u@example.com'
		ORDER BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

// A domain_table session's run is copied as pending and nothing starts it; a
// file session, which has no run, is reported and skipped; a second press finds
// the pending copy and adds none; and the copy does not read m1, so deleting m1
// does not reach it.
func TestResubmitSessionsAsPendingCopiesTheRunsOnce(t *testing.T) {
	f := newResubmitFixture(t)
	res, code, err := resubmit(f, "m1", "f1")
	if err != nil || code != http.StatusOK {
		t.Fatalf("resubmit answered %d, %v", code, err)
	}
	copies := pendingCopies(t, f)
	if len(copies) != 1 {
		t.Fatalf("pending copies after one press: %v, want one", copies)
	}
	want := map[string]any{"resubmitted": 1, "sessions": copies, "no_run": []string{"f1"}, "already_pending": []string{},
		"remapped": []RemappedRun{}}
	if !reflect.DeepEqual(*res, want) {
		t.Errorf("answer %v, want %v", *res, want)
	}
	var workspace string
	if err := f.pool.QueryRow(context.Background(), `SELECT coalesce(workspace_name, '')
		FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, copies[0]).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if workspace != "ws" {
		t.Errorf("the copy is bound to workspace %q, want ws", workspace)
	}

	res, code, err = resubmit(f, "m1")
	if err != nil || code != http.StatusOK {
		t.Fatalf("second resubmit answered %d, %v", code, err)
	}
	if got := pendingCopies(t, f); !reflect.DeepEqual(got, copies) {
		t.Errorf("pending copies after a second press: %v, want %v", got, copies)
	}
	if (*res)["resubmitted"] != 0 || !reflect.DeepEqual((*res)["already_pending"], []string{"m1"}) {
		t.Errorf("second answer %v, want m1 already pending and nothing resubmitted", *res)
	}

	closure, err := sessionpurge.Closure(context.Background(), f.pool, []string{"m1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(closure); !reflect.DeepEqual(got, []string{"m1"}) {
		t.Errorf("deleting m1 after the resubmission deletes %v, want m1 alone", got)
	}
}

// A run whose input session is queued for deletion is refused with 409, as
// resubmit_pipeline refuses it, and the refusal writes nothing for any session.
func TestResubmitSessionsAsPendingRefusesAQueuedInput(t *testing.T) {
	f := newResubmitFixture(t)
	queueDeletion(t, f.pool, "f1", sessionpurge.ReasonUser)
	_, code, err := resubmit(f, "m1")
	if code != http.StatusConflict || err == nil {
		t.Errorf("resubmitting a run on a queued session answered %d, %v", code, err)
	}
	if got := pendingCopies(t, f); len(got) != 0 {
		t.Errorf("a refused resubmission left pending runs %v", got)
	}
}

// A run whose main input was purged is refused with 400, as resubmit_pipeline
// refuses it.
func TestResubmitSessionsAsPendingRefusesAPurgedInput(t *testing.T) {
	f := newResubmitFixture(t)
	purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.input_registry WHERE session_id = 'f1'`)
	if _, code, err := resubmit(f, "m1"); code != http.StatusBadRequest || err == nil {
		t.Errorf("resubmitting a run whose input was purged answered %d, %v", code, err)
	}
}

// No user, or no session id, is refused before anything is read.
func TestResubmitSessionsAsPendingRefusesAMalformedRequest(t *testing.T) {
	f := newResubmitFixture(t)
	if _, code, _ := f.ctx.ResubmitSessionsAsPending(&DataTableAction{
		Data: []map[string]any{{"session_id": "m1"}}}, "", ""); code != http.StatusUnauthorized {
		t.Errorf("no user answered %d, want 401", code)
	}
	if _, code, _ := f.ctx.ResubmitSessionsAsPending(&DataTableAction{
		Data: []map[string]any{{}}}, "u@example.com", ""); code != http.StatusBadRequest {
		t.Errorf("no session id answered %d, want 400", code)
	}
}

// A run whose pipeline configuration no longer exists is refused, by Resubmit
// as Pending and by resubmit_pipeline's check, naming the run, rather than
// copied with a key that names nothing.
func TestResubmitRefusesARunWhosePipelineIsGone(t *testing.T) {
	f := newResubmitFixture(t)
	var runKey int
	if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.pipeline_execution_status
		WHERE session_id = 'm1'`).Scan(&runKey); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.pipeline_config WHERE key = 1`)
	want := fmt.Sprintf("run %d of session_id m1 names pipeline configuration 1, which no longer exists", runKey)
	_, code, err := resubmit(f, "m1")
	if code != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Resubmit as Pending answered %d, %v; want 400 and %q", code, err, want)
	}
	if got := pendingCopies(t, f); len(got) != 0 {
		t.Errorf("a refused resubmission left pending runs %v", got)
	}
	if err := CheckResubmittable(context.Background(), f.pool, "m1"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("CheckResubmittable: %v; want %q", err, want)
	}
}

// A client's configuration exported and loaded again keeps its pipelines'
// keys, so a past run's resubmission still names its pipeline.
func TestResubmitAfterAClientConfigReloadFindsThePipeline(t *testing.T) {
	f := newResubmitFixture(t)
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
	script, err := wsfile.ExportClientConfig(f.pool, "c1")
	if err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, f.pool, script)
	purgetest.Exec(t, f.pool, script)
	if _, code, err := resubmit(f, "m1"); err != nil || code != http.StatusOK {
		t.Fatalf("resubmit after a reload answered %d, %v", code, err)
	}
	copies := pendingCopies(t, f)
	if len(copies) != 1 {
		t.Fatalf("pending copies: %v, want one", copies)
	}
	var found bool
	if err := f.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM jetsapi.pipeline_config pc
		JOIN jetsapi.pipeline_execution_status pe ON pe.pipeline_config_key = pc.key WHERE pe.session_id = $1)`,
		copies[0]).Scan(&found); err != nil || !found {
		t.Errorf("the resubmitted run names no pipeline after the reload (%v)", err)
	}
}

// pipelineOf is the pipeline_config_key of session's run.
func pipelineOf(t *testing.T, f *startFixture, session string) int {
	t.Helper()
	var key int
	if err := f.pool.QueryRow(context.Background(), `SELECT pipeline_config_key
		FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, session).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// addPipeline adds a pipeline configuration of client c1 with key, for
// process, on a new main process input of org, object_type and source_type,
// and returns key.
func addPipeline(t *testing.T, f *startFixture, key int, process, org, objectType, sourceType, table string) int {
	t.Helper()
	purgetest.Exec(t, f.pool, fmt.Sprintf(`INSERT INTO jetsapi.process_input
		(client, org, object_type, table_name, source_type, entity_rdf_type, user_email)
		VALUES ('c1', '%s', '%s', '%s', '%s', 'a:Claim', 'system')`, org, objectType, table, sourceType))
	purgetest.Exec(t, f.pool, fmt.Sprintf(`INSERT INTO jetsapi.pipeline_config
		(key, process_name, client, process_config_key, main_process_input_key, main_object_type, main_source_type, user_email)
		VALUES (%d, '%s', 'c1', (SELECT key FROM jetsapi.process_config WHERE process_name = 'proc'),
		        (SELECT max(key) FROM jetsapi.process_input), '%s', '%s', 'system')`, key, process, objectType, sourceType))
	return key
}

// A run whose pipeline configuration was replaced, as a client configuration
// loaded with new keys replaces it, is resubmitted with the configuration that
// replaced it: the one of the run's client and process whose main process input
// has the org, object_type and source_type of the run's main input. The answer
// names both keys. A configuration of another process, or on another input, is
// not taken for it, and a second press finds the pending copy.
func TestResubmitSessionsAsPendingRemapsAReplacedPipeline(t *testing.T) {
	f := newResubmitFixture(t)
	runKey := 0
	if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.pipeline_execution_status
		WHERE session_id = 'm1'`).Scan(&runKey); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.pipeline_config WHERE key = 1`)
	addPipeline(t, f, 7, "other_proc", "", "Claim", "file", "claim_table_other")
	addPipeline(t, f, 8, "proc", "org2", "Claim", "file", "claim_table_org2")
	addPipeline(t, f, 9, "proc", "", "Member", "file", "member_table")
	addPipeline(t, f, 10, "proc", "", "Claim", "domain_table", "claim_table_dt")
	replacement := addPipeline(t, f, 11, "proc", "", "Claim", "file", "claim_table_v2")

	res, code, err := resubmit(f, "m1")
	if err != nil || code != http.StatusOK {
		t.Fatalf("resubmit answered %d, %v", code, err)
	}
	copies := pendingCopies(t, f)
	if len(copies) != 1 {
		t.Fatalf("pending copies: %v, want one", copies)
	}
	if got := pipelineOf(t, f, copies[0]); got != replacement {
		t.Errorf("the copy names pipeline configuration %d, want %d", got, replacement)
	}
	want := []RemappedRun{{SessionId: "m1", NewSessionId: copies[0], Run: runKey, From: 1, To: replacement}}
	if !reflect.DeepEqual((*res)["remapped"], want) {
		t.Errorf("remapped %v, want %v", (*res)["remapped"], want)
	}

	res, code, err = resubmit(f, "m1")
	if err != nil || code != http.StatusOK {
		t.Fatalf("second resubmit answered %d, %v", code, err)
	}
	if got := pendingCopies(t, f); !reflect.DeepEqual(got, copies) {
		t.Errorf("pending copies after a second press: %v, want %v", got, copies)
	}
	if !reflect.DeepEqual((*res)["already_pending"], []string{"m1"}) {
		t.Errorf("second answer %v, want m1 already pending", *res)
	}
	// resubmit_pipeline's check still refuses it: it resubmits a run as recorded.
	if err := CheckResubmittable(context.Background(), f.pool, "m1"); err == nil {
		t.Error("CheckResubmittable accepted a run whose pipeline is gone")
	}
}

// When none, or more than one, of the client's configurations could replace a
// run's pipeline configuration, the resubmission is refused, naming the run,
// what was matched, and the candidates, and writes nothing.
func TestResubmitSessionsAsPendingRefusesAnUnresolvedPipeline(t *testing.T) {
	for name, c := range map[string]struct {
		replacements []int
		want         string
	}{
		"none": {nil, "and no pipeline configuration of client c1, process proc, on a main input of " +
			`org "", object_type "Claim" and source_type "file" replaces it`},
		"two": {[]int{11, 12}, "and 2 pipeline configurations of client c1, process proc, on a main input of " +
			`org "", object_type "Claim" and source_type "file" could replace it ([11 12])`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResubmitFixture(t)
			var runKey int
			if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.pipeline_execution_status
				WHERE session_id = 'm1'`).Scan(&runKey); err != nil {
				t.Fatal(err)
			}
			purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.pipeline_config WHERE key = 1`)
			addPipeline(t, f, 7, "other_proc", "", "Claim", "file", "claim_table_other")
			for i, key := range c.replacements {
				addPipeline(t, f, key, "proc", "", "Claim", "file", fmt.Sprintf("claim_table_%d", i))
			}
			_, code, err := resubmit(f, "m1")
			prefix := fmt.Sprintf("run %d of session_id m1 names pipeline configuration 1, which no longer exists", runKey)
			if code != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), prefix) ||
				!strings.Contains(err.Error(), c.want) {
				t.Errorf("answered %d, %v; want 400, %q and %q", code, err, prefix, c.want)
			}
			if got := pendingCopies(t, f); len(got) != 0 {
				t.Errorf("a refused resubmission left pending runs %v", got)
			}
		})
	}
}
