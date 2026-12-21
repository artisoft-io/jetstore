package control

// The hub's side: proposing a request, and the intake of the spokes' acks and
// results.
//
// **A request is proposed to a direct spoke only**: one of JETS_HUB_SPOKES_JSON.
// A spoke of a spoke is not addressed, because control goes one hop.
//
// **The intake reads only what answers an open request.** An ack and a result
// are named by their request's id, not by when they were written, so a
// watermark on their names would miss a result released after a later
// request's. The intake lists each folder from the oldest request of the spoke
// still waiting (sent, or accepted with no result yet) and skips what it has
// stored. An object that does not decode, or that does not answer one of the
// spoke's requests, is recorded in jetsapi.hub_ingest_refusal with its key,
// sender and class, and never its content.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/jackc/pgx/v5"
)

// The statuses of jetsapi.hub_request.
const (
	StatusSent      = "sent"
	StatusAccepted  = "accepted"
	StatusRefused   = "refused"
	StatusCompleted = "completed"
)

// The intake's own refusal classes, beside the contract's (contract.RefusalClasses).
const (
	// RefusedWrongOrigin: the object's envelope names another stack than the
	// spoke whose prefix it was written under, or its record another request
	// than its name.
	RefusedWrongOrigin = "wrong_origin"
	// RefusedUnknownRequest: the object answers no request this hub sent to
	// the spoke.
	RefusedUnknownRequest = "unknown_request"
)

// Error is a refusal of a hub user's action, with the HTTP status it answers.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func hubErr(status int, format string, args ...any) *Error {
	return &Error{Status: status, Message: fmt.Sprintf(format, args...)}
}

// ErrorStatus is the HTTP status an error of this file's actions answers.
func ErrorStatus(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return http.StatusInternalServerError
}

// Hub is a hub's control: proposing requests, and the intake.
type Hub struct {
	pool   PoolFunc
	store  transport.Store
	spokes []transport.Spoke
	now    func() time.Time
}

// NewHub returns the control of a hub whose direct spokes are spokes, over its
// own bucket.
func NewHub(pool PoolFunc, store transport.Store, spokes []transport.Spoke) *Hub {
	return &Hub{pool: pool, store: store, spokes: spokes, now: time.Now}
}

// address is where the direct spoke stackID's objects are, and false when
// stackID is not a direct spoke.
func (h *Hub) address(stackID string) (transport.Address, bool) {
	for _, s := range h.spokes {
		if s.StackID == stackID {
			return s.Address(), true
		}
	}
	return transport.Address{}, false
}

var runbookNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ListSpokes is the spokes a request may be addressed to.
func (h *Hub) ListSpokes() map[string]any {
	out := make([]map[string]any, 0, len(h.spokes))
	for _, s := range h.spokes {
		out = append(out, map[string]any{"stack_id": s.StackID, "group": s.Group})
	}
	return map[string]any{"spokes": out}
}

// Propose records a request to run a runbook on a direct spoke and writes it
// to the spoke's requests/ prefix. The request names the user by role; the
// hub's own row keeps the email, which does not leave the hub.
func (h *Hub) Propose(ctx context.Context, email, stackID, name string, params map[string]json.RawMessage) (map[string]any, error) {
	addr, direct := h.address(stackID)
	if !direct {
		return nil, hubErr(http.StatusBadRequest,
			"%q is not a spoke of this hub (JETS_HUB_SPOKES_JSON); a request goes to a direct spoke only", stackID)
	}
	if !runbookNamePattern.MatchString(name) {
		return nil, hubErr(http.StatusBadRequest, "%q is not a runbook name", name)
	}
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	db := h.pool()
	role := roleOf(ctx, db, email)
	if role == nil {
		return nil, hubErr(http.StatusForbidden, "your account has no role a request can name")
	}
	now := h.now().UTC()
	id := transport.NewRequestID(now)
	rec := &contract.Request{RequestID: id, RequestKind: contract.RequestRunRunbook, Runbook: &name,
		Parameters: contract.Parameters(params), RequestedByRole: *role, RequestedAt: now}
	env, err := contract.NewEnvelope(stackID, rec, now)
	if err != nil {
		return nil, err
	}
	body, err := contract.EncodeEnvelope(env, contract.SuppressionFromEnv())
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Field == "parameters" {
			return nil, hubErr(http.StatusBadRequest,
				"the parameters must be named by letters, digits and . _ : + * $ -, each a string, number, boolean or null, or a list of those")
		}
		return nil, hubErr(http.StatusBadRequest, "the request does not satisfy the hub contract: %v", err)
	}
	key, err := transport.RequestKey(addr, id)
	if err != nil {
		return nil, err
	}
	pj, _ := json.Marshal(params)
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `INSERT INTO jetsapi.hub_request (request_id, stack_id, request_kind, runbook, parameters,
		requested_by, requested_at, status) VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8)`,
		id, stackID, contract.RequestRunRunbook, name, string(pj), email, now, StatusSent); err != nil {
		return nil, err
	}
	// The put before the commit: a request the spoke cannot read is not
	// recorded as sent.
	if err = h.store.Put(ctx, key, body); err != nil {
		return nil, hubErr(http.StatusBadGateway, "the request could not be written to the hub's bucket: %v", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"request_id": id, "stack_id": stackID, "runbook": name, "status": StatusSent}, nil
}

// ListRequests is the hub's requests, newest first, each with its ack and its
// result as received.
func (h *Hub) ListRequests(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := h.pool().Query(ctx, `SELECT r.request_id, r.stack_id, r.request_kind, r.runbook, r.parameters,
			r.requested_by, r.requested_at, r.status,
			a.outcome, a.refusal_class, a.run_key, a.acked_at,
			res.status, res.started_at, res.finished_at, res.released_at, res.released_by_role, res.steps
		FROM jetsapi.hub_request r
		LEFT JOIN jetsapi.hub_ack a ON a.origin = r.stack_id AND a.request_id = r.request_id
		LEFT JOIN jetsapi.hub_runbook_result res ON res.origin = r.stack_id AND res.request_id = r.request_id
		ORDER BY r.requested_at DESC, r.key DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, stackID, kind, by, status string
		var runbook, outcome, refusal, resStatus, role *string
		var params, steps []byte
		var at time.Time
		var runKey *int64
		var ackedAt, startedAt, finishedAt, releasedAt *time.Time
		if err = rows.Scan(&id, &stackID, &kind, &runbook, &params, &by, &at, &status,
			&outcome, &refusal, &runKey, &ackedAt,
			&resStatus, &startedAt, &finishedAt, &releasedAt, &role, &steps); err != nil {
			return nil, err
		}
		r := map[string]any{"request_id": id, "stack_id": stackID, "request_kind": kind, "runbook": runbook,
			"parameters": json.RawMessage(params), "requested_by": by, "requested_at": at.UTC().Format(time.RFC3339Nano),
			"status": status, "ack": nil, "result": nil}
		if outcome != nil {
			r["ack"] = map[string]any{"outcome": *outcome, "refusal_class": refusal, "run_key": runKey,
				"acked_at": timeOrNil(ackedAt)}
		}
		if resStatus != nil {
			r["result"] = map[string]any{"status": *resStatus, "started_at": timeOrNil(startedAt),
				"finished_at": timeOrNil(finishedAt), "released_at": timeOrNil(releasedAt),
				"released_by_role": role, "steps": json.RawMessage(steps)}
		}
		out = append(out, r)
	}
	return map[string]any{"requests": out}, rows.Err()
}

func timeOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// --- intake ----------------------------------------------------------------------

// Cycle reads every direct spoke's acks and results under the intake's
// advisory lock; it does nothing when another task holds it. A spoke whose
// objects cannot be listed is logged and the others are read.
func (h *Hub) Cycle(ctx context.Context) error {
	_, err := withLock(ctx, h.pool(), transport.LockHubIntake, func() error {
		var errs []error
		for _, s := range h.spokes {
			for _, folder := range []transport.Folder{transport.Acks, transport.Results} {
				if err := h.intake(ctx, s.Address(), folder); err != nil {
					errs = append(errs, fmt.Errorf("spoke %s, %s: %v", s.StackID, folder, err))
				}
			}
		}
		return errors.Join(errs...)
	})
	return err
}

func (h *Hub) intake(ctx context.Context, addr transport.Address, folder transport.Folder) error {
	stackID := addr.StackID
	db := h.pool()
	open := []string{StatusSent}
	if folder == transport.Results {
		open = append(open, StatusAccepted)
	}
	var oldest *string
	if err := db.QueryRow(ctx, `SELECT min(request_id) FROM jetsapi.hub_request WHERE stack_id = $1 AND status = ANY($2)`,
		stackID, open).Scan(&oldest); err != nil {
		return err
	}
	if oldest == nil {
		return nil
	}
	prefix, err := transport.Prefix(addr, folder)
	if err != nil {
		return err
	}
	// The request's own key sorts after this, so it is listed.
	after := prefix + *oldest
	for {
		keys, more, err := h.store.List(ctx, prefix, after, 0)
		if err != nil {
			return err
		}
		for _, key := range keys {
			if err := h.intakeOne(ctx, addr, folder, key); err != nil {
				return err
			}
		}
		if !more || len(keys) == 0 {
			return nil
		}
		after = keys[len(keys)-1]
	}
}

func (h *Hub) intakeOne(ctx context.Context, addr transport.Address, folder transport.Folder, key string) error {
	stackID := addr.StackID
	db := h.pool()
	kind, table := contract.KindAck, contract.TableName(contract.KindAck)
	if folder == transport.Results {
		kind, table = contract.KindRunbookResult, contract.TableName(contract.KindRunbookResult)
	}
	var done bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.`+table+` WHERE batch = $1)
		OR EXISTS (SELECT 1 FROM jetsapi.hub_ingest_refusal WHERE batch = $1)`, key).Scan(&done); err != nil || done {
		return err
	}
	k, err := transport.ParseKey(key)
	if err != nil || k.Address() != addr || k.Folder != folder {
		return h.refuse(ctx, key, stackID, string(contract.RefusedMalformed))
	}
	data, err := h.store.Get(ctx, key)
	if errors.Is(err, transport.ErrTooLarge) {
		return h.refuse(ctx, key, stackID, string(contract.RefusedMalformed))
	}
	if err != nil {
		return err
	}
	env, err := contract.DecodeEnvelope(data, kind)
	if err != nil {
		class := string(contract.RefusedMalformed)
		var ce *contract.Error
		if errors.As(err, &ce) {
			class = string(ce.Class)
		}
		return h.refuse(ctx, key, stackID, class)
	}
	var requestID, next string
	known := true
	switch r := env.Record.(type) {
	case *contract.Ack:
		requestID = r.RequestID
		next, known = ackStatus(r.Outcome)
	case *contract.RunbookResult:
		requestID = r.RequestID
	}
	if env.Origin != stackID || env.Sender != stackID || requestID != k.Name {
		return h.refuse(ctx, key, stackID, RefusedWrongOrigin)
	}
	var status string
	err = db.QueryRow(ctx, `SELECT status FROM jetsapi.hub_request WHERE request_id = $1 AND stack_id = $2`,
		requestID, stackID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return h.refuse(ctx, key, stackID, RefusedUnknownRequest)
	}
	if err != nil {
		return err
	}
	if !known {
		return h.refuse(ctx, key, stackID, string(contract.RefusedInvalidValue))
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if err = storeRecord(ctx, tx, kind, data, key); err != nil {
		return err
	}
	switch env.Record.(type) {
	case *contract.Ack:
		_, err = tx.Exec(ctx, `UPDATE jetsapi.hub_request SET status = $2 WHERE request_id = $1 AND status = $3`,
			requestID, next, StatusSent)
	case *contract.RunbookResult:
		_, err = tx.Exec(ctx, `UPDATE jetsapi.hub_request SET status = $2 WHERE request_id = $1 AND status = ANY($3)`,
			requestID, StatusCompleted, []string{StatusSent, StatusAccepted})
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ackStatus is the request status an acknowledgement's outcome moves its
// request to. Every outcome has its own case, so an outcome added to the
// contract is not read as one of these: until it gains a case here the intake
// refuses the acknowledgement, and the request stays sent.
func ackStatus(outcome string) (string, bool) {
	switch outcome {
	case contract.AckAccepted:
		return StatusAccepted, true
	case contract.AckRefused:
		return StatusRefused, true
	}
	return "", false
}

// refuse records an object the intake refused: its key, sender and class.
func (h *Hub) refuse(ctx context.Context, key, sender, class string) error {
	log.Printf("hub control: refused an object of spoke %s: %s", sender, class)
	_, err := h.pool().Exec(ctx, `INSERT INTO jetsapi.hub_ingest_refusal (batch, sender, refusal_class) VALUES ($1, $2, $3)`,
		key, sender, class)
	return err
}

// storeRecord upserts the decoded object's record into its kind's table, with
// the bookkeeping columns: the envelope's origin, path and sender, and the
// object's key as batch. The record's JSON is the encoder's, which the table's
// columns equal (contract.TableColumns), so it is stored as it is.
func storeRecord(ctx context.Context, tx pgx.Tx, kind contract.Kind, data []byte, key string) error {
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.UseNumber()
	var env map[string]any
	if err := d.Decode(&env); err != nil {
		return err
	}
	row, ok := env["record"].(map[string]any)
	if !ok {
		return fmt.Errorf("the object has no record")
	}
	row["origin"], row["path"], row["sender"], row["batch"] = env["origin"], env["path"], env["sender"], key
	js, err := json.Marshal(row)
	if err != nil {
		return err
	}
	var cols []string
	for _, c := range contract.TableColumns(kind) {
		if c.Name != "key" && c.Name != "received_at" {
			cols = append(cols, c.Name)
		}
	}
	list := strings.Join(cols, ", ")
	sets := make([]string, 0, len(cols))
	for _, c := range cols {
		sets = append(sets, c+" = EXCLUDED."+c)
	}
	table := contract.Schema + "." + contract.TableName(kind)
	_, err = tx.Exec(ctx, `INSERT INTO `+table+` (`+list+`)
		SELECT `+list+` FROM jsonb_populate_record(NULL::`+table+`, $1::jsonb)
		ON CONFLICT ON CONSTRAINT `+contract.UniqueConstraintName(kind)+` DO UPDATE SET `+strings.Join(sets, ", ")+`, received_at = now()`,
		string(js))
	return err
}
