package control

// The hub's control against a real PostgreSQL and a directory standing for the
// hub's bucket: a hub proposes, a spoke polls, starts, answers and sends a
// released result, and the hub's intake reads it back. One database plays both
// stacks, which is what a hub that is also a spoke is.
//
// Skipped unless JETS_TEST_DSN names a PostgreSQL (jets/sessionpurge/purgetest).
// Run with -count=1: the tests read jets_schema.json and jets_init_db.sql.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/runbook"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

// tAddr is where the test spoke's objects are in the hub's bucket.
var tAddr = transport.Address{Account: tAccount, StackID: tSpoke}

const (
	tWorkspace = "jets_ws"
	tSpoke     = "spoke-a"
	tAccount   = "111111111111"
	tKE        = "ke@hub.test"    // a person at the spoke, knowledge_engineer
	tHubUser   = "admin@hub.test" // a person at the hub, designated_admin
)

type noJetStore struct{}

func (noJetStore) StartPending(context.Context, string) error { return nil }
func (noJetStore) StartPipeline(context.Context, string, map[string]any) (string, error) {
	return "1", nil
}
func (noJetStore) PutSchemaEvent(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}
func (noJetStore) Compile(context.Context, string, string, time.Duration) error { return nil }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	exec  *datatable.RunbookExecutor
	store *flakyStore
	spoke *Spoke
	hub   *Hub
	ws    string // the workspace's root
}

// flakyStore is a DirStore whose puts fail while failPuts is above zero.
type flakyStore struct {
	transport.Store
	mu       sync.Mutex
	failPuts int
}

func (f *flakyStore) Put(ctx context.Context, key string, body []byte) error {
	f.mu.Lock()
	fail := f.failPuts > 0
	if fail {
		f.failPuts--
	}
	f.mu.Unlock()
	if fail {
		return errors.New("the bucket cannot be reached")
	}
	return f.Store.Put(ctx, key, body)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := purgetest.DB(t, "hub_control_test")
	ctx := context.Background()
	script, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(script)); err != nil {
		t.Fatalf("applying jets_init_db.sql: %v", err)
	}
	if err = audit.InstallSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err = EnsureServiceIdentity(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles) VALUES
			('` + tKE + `', 'KE', 'x', 1, '{knowledge_engineer}'),
			('` + tHubUser + `', 'Hub admin', 'x', 1, '{designated_admin}')`,
		`INSERT INTO jetsapi.workspace_registry (workspace_name, workspace_uri, user_email) VALUES ('` + tWorkspace + `', '', 'system')`,
		`CREATE TABLE public.ctl_target (n integer, label text)`,
		`INSERT INTO public.ctl_target VALUES (1, 'a'), (2, 'b')`,
	} {
		if _, err = pool.Exec(ctx, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	if err = datatable.EnsureRestrictedLogins(ctx, pool); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(datatable.CloseRestrictedLogins)
	prev := user.AdminEmail
	user.AdminEmail = "the-admin"
	t.Cleanup(func() { user.AdminEmail = prev })
	home := t.TempDir()
	ws := filepath.Join(home, tWorkspace)
	if err = os.MkdirAll(filepath.Join(ws, runbook.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKSPACES_HOME", home)
	t.Setenv("WORKSPACE", tWorkspace)
	dir, err := transport.NewDirStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &flakyStore{Store: dir}
	exec := datatable.NewRunbookExecutor(pool, noJetStore{}, nil)
	f := &fixture{t: t, ctx: ctx, pool: pool, exec: exec, store: store, ws: ws}
	f.spoke = NewSpoke(exec.Pool, store, tAddr, exec)
	f.hub = NewHub(exec.Pool, store, []transport.Spoke{{StackID: tSpoke, Account: "111111111111"}})
	f.writeRunbook("health", `{
	  "format": 1, "runbook": "health",
	  "parameters": {"min": {"type": "integer", "default": 1}},
	  "steps": [
	    {"id": "count", "type": "query", "returns": {"n": "integer"}},
	    {"id": "listing", "type": "query", "returns": {"n": "integer", "label": "text"}},
	    {"id": "enough", "type": "assert", "condition": {"output": "count.n", "ge": 1}}
	  ]}`, map[string]string{
		"count":   `SELECT count(*)::integer AS n FROM public.ctl_target`,
		"listing": `SELECT n, label FROM public.ctl_target ORDER BY n`,
	})
	f.writeRunbook("fill", `{"format": 1, "runbook": "fill", "steps": [{"id": "d", "type": "ddl"}]}`,
		map[string]string{"d": `INSERT INTO public.ctl_target VALUES (3, 'c')`})
	f.writeRunbook("unlisted", `{"format": 1, "runbook": "unlisted", "steps": [{"id": "count", "type": "query", "returns": {"one": "integer"}}]}`,
		map[string]string{"count": `SELECT 1 AS one`})
	f.allow(`{"runbooks": ["health", "fill", "missing"]}`)
	return f
}

func (f *fixture) writeRunbook(name, rb string, sql map[string]string) {
	f.t.Helper()
	dir := filepath.Join(f.ws, runbook.Dir)
	if err := os.WriteFile(filepath.Join(dir, name+runbook.FileSuffix), []byte(rb), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
		f.t.Fatal(err)
	}
	for id, text := range sql {
		if err := os.WriteFile(filepath.Join(dir, name, id+".sql"), []byte(text), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

// allow writes the spoke's allowed list; "" removes it.
func (f *fixture) allow(content string) {
	f.t.Helper()
	p := filepath.Join(f.ws, "hub", "allowed_requests.json")
	if content == "" {
		_ = os.Remove(p)
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) propose(name string, params map[string]any) string {
	f.t.Helper()
	given := map[string]json.RawMessage{}
	for k, v := range params {
		b, _ := json.Marshal(v)
		given[k] = b
	}
	res, err := f.hub.Propose(f.ctx, tHubUser, tSpoke, name, given)
	if err != nil {
		f.t.Fatalf("propose %s: %v", name, err)
	}
	// Two requests proposed in one millisecond would sort by their random part.
	time.Sleep(2 * time.Millisecond)
	return res["request_id"].(string)
}

func (f *fixture) cycle() {
	f.t.Helper()
	if err := f.spoke.Cycle(f.ctx); err != nil {
		f.t.Fatalf("spoke cycle: %v", err)
	}
}

// ack reads the ack of a request from the bucket, nil when there is none.
func (f *fixture) ack(requestID string) *contract.Ack {
	f.t.Helper()
	key, _ := transport.AckKey(tAddr, requestID)
	data, err := f.store.Get(f.ctx, key)
	if errors.Is(err, transport.ErrNotFound) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	env, err := contract.DecodeEnvelope(data, contract.KindAck)
	if err != nil {
		f.t.Fatalf("the ack of %s does not decode: %v", requestID, err)
	}
	return env.Record.(*contract.Ack)
}

func (f *fixture) result(requestID string) ([]byte, *contract.RunbookResult) {
	f.t.Helper()
	key, _ := transport.ResultKey(tAddr, requestID)
	data, err := f.store.Get(f.ctx, key)
	if errors.Is(err, transport.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	env, err := contract.DecodeEnvelope(data, contract.KindRunbookResult)
	if err != nil {
		f.t.Fatalf("the result of %s does not decode: %v", requestID, err)
	}
	return data, env.Record.(*contract.RunbookResult)
}

func (f *fixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func refusalOf(a *contract.Ack) string {
	if a == nil {
		return "no ack"
	}
	if a.RefusalClass == nil {
		return a.Outcome
	}
	return a.Outcome + ":" + *a.RefusalClass
}

// An allowed runbook starts, as the hub control user; one not on the list, one
// the workspace does not have, bad parameters, a reserved kind and a request
// that does not decode are each refused with their class.
func TestAllowedRefusedAndUnknownRunbooks(t *testing.T) {
	f := newFixture(t)
	ok := f.propose("health", map[string]any{"min": 2})
	unlisted := f.propose("unlisted", nil)
	missing := f.propose("missing", nil)
	badParams := f.propose("fill", map[string]any{"nope": 1})

	// A reserved kind, and an object that does not decode, written as a hub would.
	reserved := transport.NewRequestID(time.Now())
	env, _ := contract.NewEnvelope(tSpoke, &contract.Request{RequestID: reserved, RequestKind: contract.RequestReportVersions,
		Parameters: contract.Parameters{}, RequestedByRole: "designated_admin", RequestedAt: time.Now()}, time.Now())
	body, err := contract.EncodeEnvelope(env, contract.SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := transport.RequestKey(tAddr, reserved)
	if err = f.store.Put(f.ctx, key, body); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	garbled := transport.NewRequestID(time.Now())
	key, _ = transport.RequestKey(tAddr, garbled)
	if err = f.store.Put(f.ctx, key, []byte(`{"kind": "request", "sql": "DROP TABLE x"}`)); err != nil {
		t.Fatal(err)
	}

	f.cycle()
	a := f.ack(ok)
	if refusalOf(a) != contract.AckAccepted || a.RunKey == nil {
		t.Fatalf("the allowed runbook: %s", refusalOf(a))
	}
	var startedBy, acting string
	if err = f.pool.QueryRow(f.ctx, `SELECT started_by, acting_user FROM jetsapi.runbook_run WHERE key = $1`, *a.RunKey).
		Scan(&startedBy, &acting); err != nil || startedBy != ServiceUser || acting != ServiceUser {
		t.Fatalf("the run started as %q, acting %q (%v), want %s", startedBy, acting, err, ServiceUser)
	}
	for id, want := range map[string]string{
		unlisted:  "refused:" + contract.AckRefusedNotPermitted,
		missing:   "refused:" + contract.AckRefusedUnknownRunbook,
		badParams: "refused:" + contract.AckRefusedInvalidParameters,
		reserved:  "refused:" + contract.AckRefusedUnsupportedKind,
		garbled:   "refused:" + contract.AckRefusedMalformed,
	} {
		if got := refusalOf(f.ack(id)); got != want {
			t.Errorf("request %s: %s, want %s", id, got, want)
		}
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.runbook_run`); n != 1 {
		t.Errorf("%d runs started, want 1", n)
	}

	// The run steps as the hub control user, which holds jetstore_read.
	f.exec.DriveRun(f.ctx, *a.RunKey)
	var status string
	if err = f.pool.QueryRow(f.ctx, `SELECT status FROM jetsapi.runbook_run WHERE key = $1`, *a.RunKey).Scan(&status); err != nil ||
		status != runbook.RunCompleted {
		t.Fatalf("the requested run is %s (%v), want completed", status, err)
	}
}

// With no allowed list, every request is refused.
func TestNoAllowedListRefusesEverything(t *testing.T) {
	f := newFixture(t)
	f.allow("")
	id := f.propose("health", nil)
	f.cycle()
	if got := refusalOf(f.ack(id)); got != "refused:"+contract.AckRefusedNotPermitted {
		t.Fatalf("with no list: %s", got)
	}
	// A list that does not decode refuses everything too.
	f.allow(`{"runbooks": "health"}`)
	id = f.propose("health", nil)
	f.cycle()
	if got := refusalOf(f.ack(id)); got != "refused:"+contract.AckRefusedNotPermitted {
		t.Fatalf("with a list that does not decode: %s", got)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.runbook_run`); n != 0 {
		t.Fatalf("%d runs started", n)
	}
}

// A request is started once however many cycles read the prefix, a second
// request for a runbook still running is refused, and a cycle that stopped
// between the start and the answer is answered with the run it started.
func TestNoDoubleStart(t *testing.T) {
	f := newFixture(t)
	first := f.propose("fill", nil)
	f.cycle()
	f.cycle()
	second := f.propose("fill", nil)
	f.cycle()
	f.cycle()
	if n := f.count(`SELECT count(*) FROM jetsapi.runbook_run`); n != 1 {
		t.Fatalf("%d runs, want 1", n)
	}
	if got := refusalOf(f.ack(first)); got != contract.AckAccepted {
		t.Fatalf("first: %s", got)
	}
	if got := refusalOf(f.ack(second)); got != "refused:"+contract.AckRefusedAlreadyRunning {
		t.Fatalf("second, while the first runs: %s", got)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.spoke_request_seen`); n != 2 {
		t.Fatalf("%d requests seen, want 2", n)
	}

	// A cycle that stopped after the start: the row is unanswered, and the
	// run exists. The next cycle answers with it and starts nothing.
	var runKey int64
	if err := f.pool.QueryRow(f.ctx, `SELECT run_key FROM jetsapi.spoke_request_seen WHERE request_id = $1`, first).
		Scan(&runKey); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE jetsapi.spoke_request_seen SET outcome = NULL, run_key = NULL WHERE request_id = $1`,
		first); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	var got *int64
	if err := f.pool.QueryRow(f.ctx, `SELECT run_key FROM jetsapi.spoke_request_seen WHERE request_id = $1 AND outcome = 'accepted'`,
		first).Scan(&got); err != nil || got == nil || *got != runKey {
		t.Fatalf("the unanswered request was answered with %v (%v), want run %d", got, err, runKey)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.runbook_run`); n != 1 {
		t.Fatalf("%d runs after the recovery, want 1", n)
	}
}

// A ddl still stops for a person: the hub control user's run pauses at it,
// and only a person's Accept runs it, as that person.
func TestADDLStepStillPausesForAPerson(t *testing.T) {
	f := newFixture(t)
	id := f.propose("fill", nil)
	f.cycle()
	key := *f.ack(id).RunKey
	f.exec.DriveRun(f.ctx, key)
	var status, stepStatus string
	var stepKey int64
	if err := f.pool.QueryRow(f.ctx, `SELECT r.status, s.status, s.key FROM jetsapi.runbook_run r
		JOIN jetsapi.runbook_step_run s ON s.run_key = r.key WHERE r.key = $1`, key).Scan(&status, &stepStatus, &stepKey); err != nil {
		t.Fatal(err)
	}
	if status != runbook.RunPaused || stepStatus != runbook.StepAwaitingConfirmation {
		t.Fatalf("the ddl's run is %s, its step %s; want paused, awaiting_confirmation", status, stepStatus)
	}
	if n := f.count(`SELECT count(*) FROM public.ctl_target`); n != 2 {
		t.Fatalf("the ddl ran before a person accepted it: %d rows", n)
	}
	if _, err := f.exec.Accept(f.ctx, tKE, key, stepKey, ""); err != nil {
		t.Fatal(err)
	}
	f.exec.DriveRun(f.ctx, key)
	var actor string
	if err := f.pool.QueryRow(f.ctx, `SELECT actor FROM jetsapi.runbook_step_run WHERE key = $1`, stepKey).Scan(&actor); err != nil ||
		actor != tKE {
		t.Fatalf("the ddl ran as %q (%v), want the person who accepted it", actor, err)
	}
}

func (f *fixture) completedRun() (string, int64) {
	f.t.Helper()
	id := f.propose("health", nil)
	f.cycle()
	a := f.ack(id)
	if a == nil || a.RunKey == nil {
		f.t.Fatalf("no accepted ack: %s", refusalOf(a))
	}
	f.exec.DriveRun(f.ctx, *a.RunKey)
	return id, *a.RunKey
}

// A released result carries the steps' ids, types, statuses, counts and
// assert outcomes and the releaser's role: no SQL, no preview, no email, and
// rows only when the releaser chose to send them.
func TestAReleasedResultCarriesNoSQLPreviewOrEmail(t *testing.T) {
	f := newFixture(t)
	for _, sendRows := range []bool{false, true} {
		id, key := f.completedRun()
		woken := make(chan struct{}, 1)
		f.exec.SetReleaseHook(func(int64) { woken <- struct{}{} })
		if _, err := f.exec.Release(f.ctx, tKE, key, datatable.ReleaseOptions{SendRowsToHub: sendRows}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-woken:
		default:
			t.Fatal("the release did not call the hook")
		}
		f.cycle()
		data, res := f.result(id)
		if res == nil {
			t.Fatalf("send rows %v: no result", sendRows)
		}
		for _, banned := range []string{"SELECT", "ctl_target", "preview", "statements", "bound", tKE, "@", ServiceUser} {
			if bytes.Contains(data, []byte(banned)) {
				t.Errorf("send rows %v: the result carries %q:\n%s", sendRows, banned, data)
			}
		}
		if res.ReleasedByRole == nil || *res.ReleasedByRole != "knowledge_engineer" {
			t.Errorf("released_by_role %v, want knowledge_engineer", res.ReleasedByRole)
		}
		if res.Status != runbook.RunCompleted || res.RunKey != key || res.Runbook != "health" || len(res.Steps) != 3 {
			t.Fatalf("result %+v", res)
		}
		count, listing, enough := res.Steps[0], res.Steps[1], res.Steps[2]
		if count.StepID != "count" || count.Type != "query" || count.RowCount == nil || !count.RowCount.Suppressed() {
			t.Errorf("count step %+v: one row, suppressed", count)
		}
		if enough.AssertOutcome == nil || *enough.AssertOutcome != contract.AssertHeld || count.AssertOutcome != nil {
			t.Errorf("assert outcomes %v, %v", enough.AssertOutcome, count.AssertOutcome)
		}
		for _, s := range res.Steps {
			if s.Type == "query" && sendRows != (s.Rows != nil) {
				t.Errorf("send rows %v: step %s rows %v", sendRows, s.StepID, s.Rows)
			}
		}
		if sendRows {
			rows := listing.Rows.Rows()
			if len(rows) != 2 || rows[0]["label"] != "a" || rows[1]["n"] != json.Number("2") {
				t.Errorf("rows %v", rows)
			}
		}
		// Queued once, however many cycles run.
		f.cycle()
		if n := f.count(`SELECT count(*) FROM jetsapi.spoke_outbox WHERE kind = 'runbook_result'`); n != map[bool]int{false: 1, true: 2}[sendRows] {
			t.Errorf("%d results queued", n)
		}
	}
}

// A run no hub requested is never sent, released or not, and cannot be
// released with its rows to a hub.
func TestARunNoHubRequestedIsNeverExported(t *testing.T) {
	f := newFixture(t)
	called := false
	f.exec.SetReleaseHook(func(int64) { called = true })
	res, err := f.exec.StartRun(f.ctx, tKE, tWorkspace, "health", map[string]json.RawMessage{})
	if err != nil {
		t.Fatal(err)
	}
	key := (*res)["run"].(map[string]any)["run_key"].(int64)
	if (*res)["run"].(map[string]any)["hub_requested"] != false {
		t.Errorf("a person's run reads hub_requested")
	}
	f.exec.DriveRun(f.ctx, key)
	if _, err = f.exec.Release(f.ctx, tKE, key, datatable.ReleaseOptions{SendRowsToHub: true}); datatable.RunbookErrorStatus(err) != 400 {
		t.Fatalf("releasing a person's run with its rows to a hub: %v, want 400", err)
	}
	if _, err = f.exec.Release(f.ctx, tKE, key, datatable.ReleaseOptions{}); err != nil {
		t.Fatal(err)
	}
	// Even recorded as if a request had started it, it is not the hub control
	// user's run, and is not sent.
	if _, err = f.pool.Exec(f.ctx, `INSERT INTO jetsapi.spoke_request_seen (request_id, object_key, outcome, run_key)
		VALUES ('20261220T000000.000Z-000000000000', 'spokes/spoke-a/requests/20261220T000000.000Z-000000000000.json', 'accepted', $1)`, key); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	if called {
		t.Error("the release hook was called for a person's run")
	}
	keys, _, err := f.store.List(f.ctx, "spokes/"+tAccount+"/"+tSpoke+"/results/", "", 0)
	if err != nil || len(keys) != 0 {
		t.Fatalf("results written: %v %v", keys, err)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.spoke_outbox`); n != 0 {
		t.Fatalf("%d objects queued", n)
	}
}

// A put that fails stays in the outbox and is put by the next cycle.
func TestTheOutboxRetries(t *testing.T) {
	f := newFixture(t)
	id := f.propose("health", nil)
	f.store.failPuts = 1
	if err := f.spoke.Cycle(f.ctx); err == nil {
		t.Fatal("a cycle whose put failed reported nothing")
	}
	if f.ack(id) != nil {
		t.Fatal("the ack was put")
	}
	var attempts int
	var body *string
	if err := f.pool.QueryRow(f.ctx, `SELECT attempts, body FROM jetsapi.spoke_outbox WHERE put_at IS NULL`).Scan(&attempts, &body); err != nil ||
		attempts != 1 || body == nil {
		t.Fatalf("the outbox row: %d %v %v", attempts, body, err)
	}
	f.cycle()
	if got := refusalOf(f.ack(id)); got != contract.AckAccepted {
		t.Fatalf("after the retry: %s", got)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.spoke_outbox WHERE put_at IS NULL OR body IS NOT NULL`); n != 0 {
		t.Fatalf("%d rows still queued or holding their body", n)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.runbook_run`); n != 1 {
		t.Fatalf("%d runs, want 1", n)
	}
}

// The hub's intake stores the ack and the result and moves the request on;
// an object that answers nothing is refused without its content.
func TestTheHubsIntakeUpdatesTheRequest(t *testing.T) {
	f := newFixture(t)
	statusOf := func(id string) string {
		var s string
		if err := f.pool.QueryRow(f.ctx, `SELECT status FROM jetsapi.hub_request WHERE request_id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	id, key := f.completedRun()
	refused := f.propose("unlisted", nil)
	if err := f.hub.Cycle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if statusOf(id) != StatusAccepted {
		t.Fatalf("after the ack: %s", statusOf(id))
	}
	if statusOf(refused) != StatusSent {
		t.Fatalf("a request whose ack was not yet written: %s", statusOf(refused))
	}
	f.cycle()
	if _, err := f.exec.Release(f.ctx, tKE, key, datatable.ReleaseOptions{}); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	if err := f.hub.Cycle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if statusOf(id) != StatusCompleted || statusOf(refused) != StatusRefused {
		t.Fatalf("after the result: %s, %s", statusOf(id), statusOf(refused))
	}
	var role, steps string
	if err := f.pool.QueryRow(f.ctx, `SELECT released_by_role, steps::text FROM jetsapi.hub_runbook_result
		WHERE origin = $1 AND request_id = $2`, tSpoke, id).Scan(&role, &steps); err != nil || role != "knowledge_engineer" ||
		!strings.Contains(steps, `"step_id": "enough"`) {
		t.Fatalf("the stored result: %q %s %v", role, steps, err)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_ack WHERE origin = $1`, tSpoke); n != 2 {
		t.Fatalf("%d acks stored, want 2", n)
	}
	listed, err := f.hub.ListRequests(f.ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	reqs := listed["requests"].([]map[string]any)
	if len(reqs) != 2 || reqs[1]["request_id"] != id || reqs[1]["result"] == nil || reqs[0]["ack"] == nil {
		t.Fatalf("list_requests: %v", reqs)
	}
	// Again: nothing new.
	if err := f.hub.Cycle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_ack`); n != 2 {
		t.Fatalf("%d acks after a second intake", n)
	}

	// An ack for no request of this hub, and one that does not decode.
	open := f.propose("health", nil)
	stray := transport.NewRequestID(time.Now())
	env, _ := contract.NewEnvelope(tSpoke, &contract.Ack{RequestID: stray, Outcome: contract.AckAccepted, AckedAt: time.Now()}, time.Now())
	body, _ := contract.EncodeEnvelope(env, contract.SuppressSmallCounts)
	k, _ := transport.AckKey(tAddr, stray)
	if err := f.store.Put(f.ctx, k, body); err != nil {
		t.Fatal(err)
	}
	bad, _ := transport.AckKey(tAddr, open)
	if err := f.store.Put(f.ctx, bad, []byte(`{"secret": "a member's name"}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.hub.Cycle(f.ctx); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{k: RefusedUnknownRequest, bad: string(contract.RefusedUnsupportedVersion)} {
		var class string
		if err := f.pool.QueryRow(f.ctx, `SELECT refusal_class FROM jetsapi.hub_ingest_refusal WHERE batch = $1`, k).Scan(&class); err != nil ||
			class != want {
			t.Errorf("%s refused as %q (%v), want %s", k, class, err, want)
		}
	}
	if statusOf(open) != StatusSent {
		t.Errorf("a request whose ack was refused moved to %s", statusOf(open))
	}
}

// Only a direct spoke can be addressed: control is one hop.
func TestOnlyADirectSpokeCanBeAddressed(t *testing.T) {
	f := newFixture(t)
	_, err := f.hub.Propose(f.ctx, tHubUser, "spoke-of-a-spoke", "health", nil)
	if ErrorStatus(err) != 400 {
		t.Fatalf("a spoke that is not direct: %v", err)
	}
	if _, err = f.hub.Propose(f.ctx, tHubUser, tSpoke, "../x", nil); ErrorStatus(err) != 400 {
		t.Fatalf("a name that is not a runbook's: %v", err)
	}
	if _, err = f.hub.Propose(f.ctx, tHubUser, tSpoke, "health",
		map[string]json.RawMessage{"x": json.RawMessage(`{"nested": 1}`)}); ErrorStatus(err) != 400 {
		t.Fatalf("a parameter that is an object: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_request`); n != 0 {
		t.Fatalf("%d requests recorded", n)
	}
	// A request names its requester by role, and the hub's row keeps the email.
	id := f.propose("health", nil)
	key, _ := transport.RequestKey(tAddr, id)
	data, err := f.store.Get(f.ctx, key)
	if err != nil || bytes.Contains(data, []byte(tHubUser)) || !bytes.Contains(data, []byte(`"requested_by_role":"designated_admin"`)) {
		t.Fatalf("the request: %s %v", data, err)
	}
	var by string
	if err = f.pool.QueryRow(f.ctx, `SELECT requested_by FROM jetsapi.hub_request WHERE request_id = $1`, id).Scan(&by); err != nil || by != tHubUser {
		t.Fatalf("requested_by %q %v", by, err)
	}
	// A put that fails records nothing.
	f.store.failPuts = 1
	if _, err = f.hub.Propose(f.ctx, tHubUser, tSpoke, "health", nil); err == nil {
		t.Fatal("a request whose put failed was answered")
	}
	if n := f.count(`SELECT count(*) FROM jetsapi.hub_request`); n != 1 {
		t.Fatalf("%d requests recorded, want 1", n)
	}
}

// With every hub setting unset, nothing starts: no poll, no intake, no store
// opened, no release hook, no hub for the route, and no hub control user or
// role. When the poll starts they are created, once; a deactivated user stays
// deactivated and roles the installation gave it are kept.
func TestNothingStartsWithTheSettingsUnset(t *testing.T) {
	pool := purgetest.DB(t, "hub_control_start_test")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	script, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(script)); err != nil {
		t.Fatalf("applying jets_init_db.sql: %v", err)
	}
	for _, name := range append(transport.HubSettingNames(), append(transport.SpokeSettingNames(), transport.EnvHubSelfBucket, transport.EnvHubSelfAccount)...) {
		t.Setenv(name, "")
	}
	setHub(nil)
	opened := 0
	factory := func(context.Context, string, string) (transport.Store, error) {
		opened++
		return transport.NewDirStore(t.TempDir())
	}
	identity := func() string {
		var out string
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM jetsapi.roles WHERE role = 'hub_control') || '|' ||
			(SELECT coalesce(string_agg(capability, ',' ORDER BY capability COLLATE "C"), '') FROM jetsapi.role_capability WHERE role = 'hub_control') || '|' ||
			coalesce((SELECT password || '/' || array_to_string(encrypted_roles, ',') || '/' || is_active
				FROM jetsapi.users WHERE user_email = 'hub_control'), 'no user')`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	exec := datatable.NewRunbookExecutor(pool, noJetStore{}, func(context.Context, string, string) error { return nil })
	if got := start(ctx, exec, factory); got != (Started{}) || opened != 0 || CurrentHub() != nil {
		t.Fatalf("with the settings unset: %+v, %d stores opened, hub %v", got, opened, CurrentHub())
	}
	if got := identity(); got != "0||no user" {
		t.Fatalf("with the settings unset the identity is %q, want none", got)
	}
	// A spoke that does not set the poll interval does not poll either.
	t.Setenv(transport.EnvHubStackID, tSpoke)
	t.Setenv(transport.EnvHubBucket, "hub-bucket")
	if got := start(ctx, exec, factory); got != (Started{}) || opened != 0 || identity() != "0||no user" {
		t.Fatalf("a spoke with no poll interval: %+v, %d stores opened, identity %q", got, opened, identity())
	}
	// A hub whose own bucket is not set (the template sets it) has no intake.
	t.Setenv(transport.EnvHubStackID, "")
	t.Setenv(transport.EnvHubBucket, "")
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, `[{"stack_id": "`+tSpoke+`", "account": "111111111111"}]`)
	if got := start(ctx, exec, factory); got != (Started{}) || opened != 0 || CurrentHub() != nil || identity() != "0||no user" {
		t.Fatalf("a hub with no bucket of its own: %+v, %d stores opened, identity %q", got, opened, identity())
	}
	// A hub alone creates no identity: only a polling spoke runs requests.
	t.Setenv(transport.EnvHubSelfBucket, "hub-self")
	defer setHub(nil)
	if got := start(ctx, exec, factory); got != (Started{Intake: true}) || identity() != "0||no user" {
		t.Fatalf("a hub that is not a spoke: %+v, identity %q", got, identity())
	}
	// A spoke without the account its template sets (JETS_HUB_SELF_ACCOUNT)
	// has no keys, and does not poll.
	t.Setenv(transport.EnvHubStackID, tSpoke+"-parent")
	t.Setenv(transport.EnvHubBucket, "grand-hub")
	t.Setenv(transport.EnvHubPollIntervalMin, "5")
	opened = 0
	if got := start(ctx, exec, factory); got != (Started{Intake: true}) || opened != 1 || identity() != "0||no user" {
		t.Fatalf("a spoke with no account: %+v, %d stores opened, identity %q", got, opened, identity())
	}
	// Set, each starts, and the identity is created.
	t.Setenv(transport.EnvHubSelfAccount, "222222222222")
	opened = 0
	if got := start(ctx, exec, factory); got != (Started{Poll: true, Intake: true}) || opened != 2 || CurrentHub() == nil {
		t.Fatalf("with the settings set: %+v, %d stores opened", got, opened)
	}
	const created = "1|jetstore_read,runbook_execute|invalid/hub_control/1"
	if got := identity(); got != created {
		t.Fatalf("after the poll started: %q, want %q", got, created)
	}
	// A second start changes nothing.
	start(ctx, exec, factory)
	if got := identity(); got != created {
		t.Fatalf("after a second start: %q", got)
	}
	// The installation deactivates the user, gives it a second role and the
	// role a third capability; a start, and a deployment, keep all three.
	if _, err = pool.Exec(ctx, `UPDATE jetsapi.users SET is_active = 0, encrypted_roles = '{hub_control,ops_user}'
		WHERE user_email = 'hub_control';
		INSERT INTO jetsapi.role_capability (role, capability) VALUES ('hub_control', 'run_pipelines')`); err != nil {
		t.Fatal(err)
	}
	start(ctx, exec, factory)
	if _, err = pool.Exec(ctx, string(script)); err != nil {
		t.Fatalf("applying jets_init_db.sql again: %v", err)
	}
	const changed = "1|jetstore_read,run_pipelines,runbook_execute|invalid/hub_control,ops_user/0"
	if got := identity(); got != changed {
		t.Fatalf("after the installation's changes, a start and a deployment: %q, want %q", got, changed)
	}
	// A capability the installation withdrew is added back by the next start.
	if _, err = pool.Exec(ctx, `DELETE FROM jetsapi.role_capability WHERE role = 'hub_control' AND capability = 'jetstore_read'`); err != nil {
		t.Fatal(err)
	}
	start(ctx, exec, factory)
	if got := identity(); got != changed {
		t.Fatalf("after a start: %q, want %q", got, changed)
	}
	// A start that cannot create the identity does not poll.
	if got := start(ctx, datatable.NewRunbookExecutor(nil, noJetStore{}, nil), factory); got.Poll {
		t.Fatal("the poll started without its identity")
	}
}
