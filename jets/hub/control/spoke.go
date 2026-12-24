package control

// The spoke's side: the poll for requests, the acks, and the released results.
//
// # One cycle
//
//  1. Requests left unanswered by a cycle that stopped between starting a run
//     and recording it are answered (recoverUnanswered).
//  2. The results of the runs released since the last cycle are queued
//     (queueResults), and the outbox is flushed.
//  3. The requests under requests/ are listed, from a little before the last
//     one seen, and each one not seen before is read, recorded in
//     jetsapi.spoke_request_seen, acted on, and answered with an ack queued in
//     jetsapi.spoke_outbox. The outbox is flushed again.
//
// **A request is started at most once.** It is recorded as seen before the
// run is started, and a request already recorded is not read again; a cycle
// that stops in between leaves the row unanswered, and the next cycle finds
// the run it started, or answers failed_to_start (recoverUnanswered).
//
// **A key is read only after it was listed in this cycle** (a spoke may Get
// only what it has just listed, jets/hub/transport/s3store), and a listed key
// is parsed before it is read.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/control/allowed"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/artisoft-io/jetstore/jets/runbook"
	"github.com/jackc/pgx/v5"
)

// Runner starts a runbook run: the runbook executor (datatable.RunbookExecutor.StartRun).
type Runner interface {
	StartRun(ctx context.Context, actor, workspaceName, name string, given map[string]json.RawMessage) (*map[string]any, error)
}

// relistMargin is how far before the last request seen a cycle lists again.
// A request's name is the time the hub made it, and two hub tasks can write
// requests a little out of the order of their names; one already seen is not
// read again.
const relistMargin = 15 * time.Minute

// flushBatch bounds the outbox rows one flush tries.
const flushBatch = 100

// Spoke is a spoke's control: its poll for requests and its outbox.
type Spoke struct {
	pool    PoolFunc
	store   transport.Store
	stackID string
	// account is the spoke's own AWS account, the first segment of its keys.
	account string
	runner  Runner
	now     func() time.Time
	wake    chan struct{}
	// allowedLog reports what the allowed list's check finds, once for each
	// distinct list and findings (startRequested).
	allowedLog allowed.Reporter
}

// NewSpoke returns the control of the spoke at addr, reading requests from store.
func NewSpoke(pool PoolFunc, store transport.Store, addr transport.Address, runner Runner) *Spoke {
	return &Spoke{pool: pool, store: store, stackID: addr.StackID, account: addr.Account, runner: runner,
		now: time.Now, wake: make(chan struct{}, 1)}
}

// address is where the spoke's objects are in its hub's bucket.
func (s *Spoke) address() transport.Address {
	return transport.Address{Account: s.account, StackID: s.stackID}
}

// Wake makes the poll run a cycle now: a run a hub requested was released.
func (s *Spoke) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Cycle runs one cycle under the poll's advisory lock; it does nothing when
// another task holds it.
func (s *Spoke) Cycle(ctx context.Context) error {
	_, err := withLock(ctx, s.pool(), transport.LockSpokePoll, func() error {
		var errs []error
		if err := s.recoverUnanswered(ctx); err != nil {
			errs = append(errs, fmt.Errorf("while answering the requests a stopped cycle left: %v", err))
		}
		if err := s.queueResults(ctx); err != nil {
			errs = append(errs, fmt.Errorf("while queueing released results: %v", err))
		}
		if err := s.flush(ctx); err != nil {
			errs = append(errs, err)
		}
		if err := s.readRequests(ctx); err != nil {
			errs = append(errs, fmt.Errorf("while reading requests: %v", err))
		}
		if err := s.flush(ctx); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	})
	return err
}

// --- requests -----------------------------------------------------------------

func (s *Spoke) readRequests(ctx context.Context) error {
	db := s.pool()
	prefix, err := transport.Prefix(s.address(), transport.Requests)
	if err != nil {
		return err
	}
	after := ""
	var last *string
	if err = db.QueryRow(ctx, `SELECT max(request_id) FROM jetsapi.spoke_request_seen`).Scan(&last); err != nil {
		return err
	}
	if last != nil {
		if t, err := transport.NameTime(*last); err == nil {
			after = prefix + t.Add(-relistMargin).UTC().Format("20060102T150405.000Z")
		}
	}
	for {
		keys, more, err := s.store.List(ctx, prefix, after, 0)
		if err != nil {
			return err
		}
		for _, key := range keys {
			if err := s.readRequest(ctx, key); err != nil {
				return err
			}
		}
		if !more || len(keys) == 0 {
			return nil
		}
		after = keys[len(keys)-1]
	}
}

// readRequest reads, records and answers one listed key. An error is one of
// the database or of the bucket, and stops the cycle; a request that cannot be
// read as a request is refused as malformed.
func (s *Spoke) readRequest(ctx context.Context, key string) error {
	k, err := transport.ParseKey(key)
	if err != nil || k.Address() != s.address() || k.Folder != transport.Requests {
		// Not a key the hub's Propose makes: nothing to answer, since an ack
		// is named by a request id.
		log.Printf("hub control: a key under this spoke's requests is not a request's; skipped")
		return nil
	}
	db := s.pool()
	var seen bool
	if err = db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.spoke_request_seen WHERE request_id = $1)`,
		k.Name).Scan(&seen); err != nil || seen {
		return err
	}
	data, err := s.store.Get(ctx, key)
	if errors.Is(err, transport.ErrTooLarge) {
		return s.answer(ctx, key, k.Name, nil, contract.AckRefusedMalformed, nil)
	}
	if err != nil {
		// Read again at the next cycle.
		return fmt.Errorf("while reading request %s: %v", k.Name, err)
	}
	env, err := contract.DecodeEnvelope(data, contract.KindRequest)
	var req *contract.Request
	if err == nil {
		req, _ = env.Record.(*contract.Request)
	}
	if err != nil || req == nil || env.Origin != s.stackID || req.RequestID != k.Name {
		return s.answer(ctx, key, k.Name, nil, contract.AckRefusedMalformed, nil)
	}
	switch req.RequestKind {
	case contract.RequestRunRunbook:
		return s.startRequested(ctx, key, req)
	default:
		// report_versions is reserved: refused until it is built.
		return s.answer(ctx, key, req.RequestID, req, contract.AckRefusedUnsupportedKind, nil)
	}
}

// startRequested checks a run_runbook request against the allowed list and
// starts it as the hub control user.
func (s *Spoke) startRequested(ctx context.Context, key string, req *contract.Request) error {
	root, workspace := workspaceRoot()
	name := *req.Runbook
	// The list's check against the workspace, as its save makes it, logged
	// once for each distinct list and findings rather than at every request: a
	// list written in the workspace repository is never saved in the IDE.
	list, content, findings, err := allowed.ReadInWorkspace(root)
	if err != nil {
		log.Printf("hub control: the allowed list does not read, so every request is refused: %v", err)
	} else {
		s.allowedLog.Report(content, findings, log.Printf)
	}
	if err != nil || !list.Allows(name) {
		return s.answer(ctx, key, req.RequestID, req, contract.AckRefusedNotPermitted, nil)
	}
	db := s.pool()
	var active int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM jetsapi.runbook_run
		WHERE workspace_name = $1 AND runbook = $2 AND status IN ('running', 'paused')`, workspace, name).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return s.answer(ctx, key, req.RequestID, req, contract.AckRefusedAlreadyRunning, nil)
	}
	// Recorded before the start: a request is started at most once.
	if _, err = db.Exec(ctx, `INSERT INTO jetsapi.spoke_request_seen (request_id, object_key, request_kind, runbook)
		VALUES ($1, $2, $3, $4)`, req.RequestID, key, req.RequestKind, name); err != nil {
		return err
	}
	params := map[string]json.RawMessage(req.Parameters)
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	res, err := s.runner.StartRun(ctx, ServiceUser, workspace, name, params)
	if err != nil {
		log.Printf("hub control: request %s: runbook %s did not start: %v", req.RequestID, name, err)
		return s.answer(ctx, key, req.RequestID, req, startRefusal(err), nil)
	}
	runKey, ok := runKeyOf(res)
	if !ok {
		return s.answer(ctx, key, req.RequestID, req, contract.AckRefusedFailedToStart, nil)
	}
	log.Printf("hub control: request %s started run %d of runbook %s", req.RequestID, runKey, name)
	return s.answer(ctx, key, req.RequestID, req, "", &runKey)
}

// startRefusal is the ack's class for StartRun's refusal.
func startRefusal(err error) string {
	switch datatable.RunbookErrorStatus(err) {
	case http.StatusNotFound:
		return contract.AckRefusedUnknownRunbook
	case http.StatusBadRequest:
		// The name was checked against the allowed list, and the workspace is
		// the active one: what is left is the parameters.
		return contract.AckRefusedInvalidParameters
	case http.StatusConflict:
		// Another run started between the check and the start.
		if strings.Contains(err.Error(), "another run of runbook") {
			return contract.AckRefusedAlreadyRunning
		}
	}
	return contract.AckRefusedFailedToStart
}

func runKeyOf(res *map[string]any) (int64, bool) {
	if res == nil {
		return 0, false
	}
	run, ok := (*res)["run"].(map[string]any)
	if !ok {
		return 0, false
	}
	k, ok := run["run_key"].(int64)
	return k, ok
}

// answer records the request's outcome and queues its ack, in one
// transaction. refusal is empty for an accepted request, whose run is runKey.
// The seen row is inserted when the request was refused before its start.
func (s *Spoke) answer(ctx context.Context, key, requestID string, req *contract.Request, refusal string, runKey *int64) error {
	ack := contract.Ack{RequestID: requestID, Outcome: contract.AckAccepted, RunKey: runKey, AckedAt: s.now().UTC()}
	if refusal != "" {
		ack.Outcome, ack.RefusalClass, ack.RunKey = contract.AckRefused, &refusal, nil
	}
	body, err := s.encode(&ack)
	if err != nil {
		return err
	}
	ackKey, err := transport.AckKey(s.address(), requestID)
	if err != nil {
		return err
	}
	var kind, rb *string
	if req != nil {
		kind, rb = &req.RequestKind, req.Runbook
	}
	tx, err := s.pool().Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `INSERT INTO jetsapi.spoke_request_seen (request_id, object_key, request_kind, runbook)
		VALUES ($1, $2, $3, $4) ON CONFLICT ON CONSTRAINT spoke_request_seen_request_id_unique DO NOTHING`,
		requestID, key, kind, rb); err != nil {
		return err
	}
	var refusalClass any
	if refusal != "" {
		refusalClass = refusal
	}
	if _, err = tx.Exec(ctx, `UPDATE jetsapi.spoke_request_seen SET outcome = $2, refusal_class = $3, run_key = $4
		WHERE request_id = $1`, requestID, ack.Outcome, refusalClass, ack.RunKey); err != nil {
		return err
	}
	if err = enqueue(ctx, tx, ackKey, contract.KindAck, body); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Spoke) encode(rec contract.Record) ([]byte, error) {
	env, err := contract.NewEnvelope(s.stackID, rec, s.now())
	if err != nil {
		return nil, err
	}
	return contract.EncodeEnvelope(env, contract.SuppressionFromEnv())
}

// recoverUnanswered answers the requests a cycle recorded as seen and did not
// answer, because it stopped between the start and the answer: the run the
// hub control user started for the runbook since, which no other request
// claims, or failed_to_start. The cycle holds the poll's lock, so no other
// cycle is between the two.
func (s *Spoke) recoverUnanswered(ctx context.Context) error {
	db := s.pool()
	rows, err := db.Query(ctx, `SELECT request_id, object_key, request_kind, runbook, seen_at
		FROM jetsapi.spoke_request_seen WHERE outcome IS NULL ORDER BY key`)
	if err != nil {
		return err
	}
	type pending struct {
		id, key    string
		kind, name *string
		seenAt     time.Time
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err = rows.Scan(&p.id, &p.key, &p.kind, &p.name, &p.seenAt); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, p)
	}
	rows.Close()
	for _, p := range todo {
		var req *contract.Request
		if p.kind != nil {
			req = &contract.Request{RequestKind: *p.kind, Runbook: p.name}
		}
		var runKey int64
		found := false
		if p.name != nil {
			err = db.QueryRow(ctx, `SELECT key FROM jetsapi.runbook_run r
				WHERE r.started_by = $1 AND r.runbook = $2 AND r.started_at >= $3
				  AND NOT EXISTS (SELECT 1 FROM jetsapi.spoke_request_seen s WHERE s.run_key = r.key)
				ORDER BY key LIMIT 1`, ServiceUser, *p.name, p.seenAt).Scan(&runKey)
			switch {
			case err == nil:
				found = true
			case !errors.Is(err, pgx.ErrNoRows):
				return err
			}
		}
		if found {
			err = s.answer(ctx, p.key, p.id, req, "", &runKey)
		} else {
			err = s.answer(ctx, p.key, p.id, req, contract.AckRefusedFailedToStart, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// --- released results -----------------------------------------------------------

// queueResults builds the result of every run a hub requested that a person
// has released since, and queues it. **Only such a run**: a run is found
// through the request that started it, and must have been started by the hub
// control user.
func (s *Spoke) queueResults(ctx context.Context) error {
	db := s.pool()
	rows, err := db.Query(ctx, `SELECT s.request_id, s.run_key, s.send_rows
		FROM jetsapi.spoke_request_seen s JOIN jetsapi.runbook_run r ON r.key = s.run_key
		WHERE s.outcome = 'accepted' AND s.result_queued_at IS NULL
		  AND r.released_at IS NOT NULL AND r.started_by = $1
		ORDER BY s.key`, ServiceUser)
	if err != nil {
		return err
	}
	type released struct {
		requestID string
		runKey    int64
		sendRows  bool
	}
	var todo []released
	for rows.Next() {
		var r released
		if err = rows.Scan(&r.requestID, &r.runKey, &r.sendRows); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, r)
	}
	rows.Close()
	for _, r := range todo {
		res, err := buildResult(ctx, db, r.requestID, r.runKey, r.sendRows)
		if err != nil {
			return fmt.Errorf("run %d: %v", r.runKey, err)
		}
		body, err := s.encode(res)
		if err == nil && len(body) > transport.MaxObjectBytes && r.sendRows {
			log.Printf("hub control: run %d: its result with its rows is over %d bytes; sent without its rows",
				r.runKey, transport.MaxObjectBytes)
			if res, err = buildResult(ctx, db, r.requestID, r.runKey, false); err == nil {
				body, err = s.encode(res)
			}
		}
		if err != nil {
			return fmt.Errorf("run %d: %v", r.runKey, err)
		}
		key, err := transport.ResultKey(s.address(), r.requestID)
		if err != nil {
			return err
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			return err
		}
		if err = enqueue(ctx, tx, key, contract.KindRunbookResult, body); err == nil {
			_, err = tx.Exec(ctx, `UPDATE jetsapi.spoke_request_seen SET result_queued_at = now() WHERE request_id = $1`, r.requestID)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		tx.Rollback(context.Background())
		if err != nil {
			return err
		}
	}
	return nil
}

// buildResult is the contract's runbook_result for a released run: its
// status and times, the releaser's role, and each step's id, iteration, type,
// status, row count and assert outcome. Rows only when sendRows. Nothing else
// is read: not the SQL, the statements, the bound values, the outputs, the
// preview, the decision, the actor or the error.
func buildResult(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}, requestID string, runKey int64, sendRows bool) (*contract.RunbookResult, error) {
	res := &contract.RunbookResult{RequestID: requestID, RunKey: runKey, Steps: []contract.ResultStep{}}
	var releasedAt *time.Time
	var releasedBy *string
	err := q.QueryRow(ctx, `SELECT runbook, status, started_at, finished_at, released_at, released_by
		FROM jetsapi.runbook_run WHERE key = $1 AND started_by = $2`, runKey, ServiceUser).
		Scan(&res.Runbook, &res.Status, &res.StartedAt, &res.FinishedAt, &releasedAt, &releasedBy)
	if err != nil {
		return nil, err
	}
	if releasedAt == nil {
		return nil, fmt.Errorf("run %d has not been released", runKey)
	}
	res.StartedAt, res.ReleasedAt = res.StartedAt.UTC(), releasedAt.UTC()
	if res.FinishedAt != nil {
		f := res.FinishedAt.UTC()
		res.FinishedAt = &f
	}
	if releasedBy != nil {
		res.ReleasedByRole = roleOf(ctx, q, *releasedBy)
	}
	rowsCol := "NULL::jsonb"
	if sendRows {
		rowsCol = "rows"
	}
	rows, err := q.Query(ctx, `SELECT step_id, iteration, type, status, row_count, `+rowsCol+`
		FROM jetsapi.runbook_step_run WHERE run_key = $1 ORDER BY sequence`, runKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st contract.ResultStep
		var rowCount *int64
		var stepRows []byte
		if err = rows.Scan(&st.StepID, &st.Iteration, &st.Type, &st.Status, &rowCount, &stepRows); err != nil {
			return nil, err
		}
		if rowCount != nil {
			st.RowCount = contract.CountOf(*rowCount)
		}
		if st.Type == string(runbook.StepAssert) {
			switch st.Status {
			case runbook.StepCompleted:
				o := contract.AssertHeld
				st.AssertOutcome = &o
			case runbook.StepFailed:
				o := contract.AssertFailed
				st.AssertOutcome = &o
			}
		}
		if sendRows && len(stepRows) > 0 && string(stepRows) != "null" {
			r, err := scalarRows(stepRows)
			if err != nil {
				return nil, fmt.Errorf("step %s: its rows: %v", st.StepID, err)
			}
			st.Rows = contract.ReleaseRows(r)
		}
		res.Steps = append(res.Steps, st)
	}
	return res, rows.Err()
}

// scalarRows reads a step's rows, each a column-to-value object, with every
// value a JSON scalar: a list or an object in a cell is sent as its JSON text,
// which is what the contract's rows allow.
func scalarRows(b []byte) ([]map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	var rows []map[string]any
	if err := d.Decode(&rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		for col, v := range row {
			switch v.(type) {
			case []any, map[string]any:
				text, _ := json.Marshal(v)
				row[col] = string(text)
			}
		}
	}
	return rows, nil
}
