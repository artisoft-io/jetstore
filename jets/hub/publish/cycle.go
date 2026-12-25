package publish

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
	"github.com/jackc/pgx/v5"
)

// windowLag keeps a forwarded stream's watermark this far behind the
// database's clock. A hub_<kind> row's received_at is the ingestion's
// transaction time, so a transaction that began before a cycle's read and
// commits after it would otherwise land behind the watermark and never be
// forwarded. That transaction is the ingestion's store of one batch
// (jets/hub/ingest, Ingestor.store), so it is short. The read itself runs to
// the clock, and the ledger keeps the overlap from being sent twice
// (forwardStream).
const windowLag = 2 * time.Minute

// runLookBack is how far behind the last cycle's start a cycle reads runs
// again. A run's last_update is the column default, now(), so its writer's
// transaction start; a run whose transaction outlasts a cycle commits with a
// last_update the cycle has passed. Such a run is read by the next cycle as
// long as its transaction was shorter than runLookBack, and the ledger
// (LedgerTable, stream pipeline_run) keeps a run already sent from being sent
// again until a field sent changes. The writers are single statements in
// autocommit (updateStatus, StartPendingTasks's and UpdateRunInputSummary's
// updates in jets/datatable, RecordJobFailure's insert), except
// insertStatusRow and the resubmit copy, whose transaction waits for the
// input session's advisory lock (sessionpurge.LockSession) while a deletion
// of that session holds it. A day is far longer than any of them, and the
// cost is a cycle's read of a day's runs by pipeline_execution_status's
// last_update index, of which it sends only those that changed.
const runLookBack = 24 * time.Hour

// horizon bounds what a first cycle sends, and the detections the publisher
// considers: a stack that turns the publisher on sends the last week, not its
// whole history.
const horizon = 7 * 24 * time.Hour

// alarmResendAfter is how long an alarm whose state has not changed goes before
// it is sent again: so every alarm is sent at least once a day, whatever the
// interval (up to a day).
const alarmResendAfter = 23 * time.Hour

// maxDetectionsPerCycle bounds the detections one cycle reads; the rest are
// read by the next.
const maxDetectionsPerCycle = 10000

// batchTarget is what a batch is packed to: under transport.MaxObjectBytes, with
// room for the batch's own fields.
const batchTarget = transport.MaxObjectBytes - 4096

// Streams. A stream is a record kind, or forward.<kind> for what a hub that is
// a spoke forwards; each has one row of jetsapi.spoke_publish_state.
const (
	streamFleet     = "fleet_state"
	streamRuns      = "pipeline_run"
	streamAlarms    = "alarm_state"
	streamDetection = "detection"
	forwardPrefix   = "forward."
)

// Error classes recorded on a stream that sent nothing for a reason of its own.
const (
	// ClassNotConfigured: alarm_state with no alarm names (JETS_HUB_ALARM_NAMES).
	ClassNotConfigured = "not_configured"
	// ClassSourceAbsent: detection where the agentic tables are not installed.
	ClassSourceAbsent = "source_absent"
)

// Result is what a cycle did.
type Result struct {
	// Skipped is true when another apiserver task held the lock.
	Skipped bool
	// Batches are the keys written, in order.
	Batches []string
	// Sent counts the records written, by stream.
	Sent map[string]int
	// Dropped counts the records the contract refused, by stream; each was
	// logged by its kind and refusal class.
	Dropped map[string]int
	// StreamErrors are the error classes recorded on streams that could not be
	// read this cycle.
	StreamErrors map[string]string
}

func (r Result) summary() string {
	var parts []string
	for _, name := range sortedKeys(r.Sent) {
		parts = append(parts, fmt.Sprintf("%s %d", name, r.Sent[name]))
	}
	for _, name := range sortedKeys(r.Dropped) {
		parts = append(parts, fmt.Sprintf("%s %d refused", name, r.Dropped[name]))
	}
	for _, name := range sortedKeys(r.StreamErrors) {
		parts = append(parts, fmt.Sprintf("%s not read (%s)", name, r.StreamErrors[name]))
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// stream is one stream's part of a cycle.
type stream struct {
	name      string
	envelopes []contract.Envelope
	// windowEnd is set for a stream read by window, or by look-back: its
	// watermark moves there when the cycle's batches are written.
	windowEnd *time.Time
	// ledger is written when the cycle's batches are written.
	ledger []ledgerEntry
	// pruneBefore is set for a stream read whole whose ledger entries before
	// it no cycle reads again: they are deleted when the ledger is written.
	pruneBefore *time.Time
	// errClass is set when the stream could not be read: it is recorded, and
	// its watermark stays.
	errClass string
	// lastBatch is the id of the last batch carrying one of its envelopes.
	lastBatch string
	dropped   int
}

// Cycle runs one cycle: it builds the records, writes them in batches, and
// advances the watermarks once every batch is written. It returns an error when
// it could not run, or could not write a batch; the error's class (ErrorClass)
// is then recorded on every stream.
func (p *Publisher) Cycle(ctx context.Context) (Result, error) {
	res := Result{Sent: map[string]int{}, Dropped: map[string]int{}, StreamErrors: map[string]string{}}
	conn, ok, err := p.lock(ctx)
	if err != nil {
		return res, err
	}
	if !ok {
		res.Skipped = true
		return res, nil
	}
	defer unlock(conn)

	var dbNow time.Time
	if err := p.DB().QueryRow(ctx, `SELECT now()`).Scan(&dbNow); err != nil {
		return res, err
	}
	windowEnd := dbNow.Add(-windowLag)
	now := p.now()
	states, err := readStates(ctx, p.DB())
	if err != nil {
		return res, err
	}
	windowStart := func(name string) time.Time {
		if s, ok := states[name]; ok && s.watermark != nil {
			return *s.watermark
		}
		return windowEnd.Add(-horizon)
	}
	// Runs are read from runLookBack before the last cycle that read them, and
	// never from further back than the horizon: the first cycle, or one after
	// the publisher was stopped for a week, sends the last week.
	runsFrom := dbNow.Add(-horizon)
	if s, ok := states[streamRuns]; ok && s.watermark != nil && s.watermark.Add(-runLookBack).After(runsFrom) {
		runsFrom = s.watermark.Add(-runLookBack)
	}

	streams := []*stream{p.fleetStream(ctx, now)}
	streams = append(streams, p.runStream(ctx, now, runsFrom, dbNow))
	streams = append(streams, p.alarmStream(ctx, now))
	streams = append(streams, p.detectionStream(ctx, now, dbNow.Add(-horizon)))
	if p.Forward != nil {
		for _, k := range p.Forward.Kinds() {
			name := forwardPrefix + string(k)
			streams = append(streams, p.forwardStream(ctx, now, k, windowStart(name), windowEnd, dbNow))
		}
	}

	supp := contract.SuppressionFromEnv
	if p.Suppression != nil {
		supp = p.Suppression
	}
	s := supp()
	batches, err := p.pack(streams, s, now)
	if err != nil {
		return res, err
	}
	for _, st := range streams {
		if st.dropped > 0 {
			res.Dropped[st.name] = st.dropped
		}
		if st.errClass != "" {
			res.StreamErrors[st.name] = st.errClass
		}
	}
	for _, b := range batches {
		key, err := transport.TelemetryKey(transport.Address{Account: p.Account, StackID: p.StackID}, b.id)
		if err == nil {
			err = p.Store.Put(ctx, key, b.data)
		}
		if err != nil {
			class := ErrorClass(err)
			if rerr := recordFailure(context.WithoutCancel(ctx), p.DB(), streams, class, now); rerr != nil {
				log.Printf("hub publisher: the failure was not recorded (%s)", ErrorClass(rerr))
			}
			return res, err
		}
		res.Batches = append(res.Batches, key)
		for name, n := range b.counts {
			res.Sent[name] += n
		}
	}
	if err := recordSuccess(ctx, p.DB(), streams, now); err != nil {
		// The batches are written; the next cycle sends the same window again,
		// and the hub upserts what it receives twice.
		return res, err
	}
	return res, nil
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// lock takes the cycle's advisory lock on a connection of its own, taken out of
// the pool so that the lock is released with it; ok is false when another
// session holds the lock.
func (p *Publisher) lock(ctx context.Context) (*pgx.Conn, bool, error) {
	c, err := p.DB().Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	conn := c.Hijack()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1::int, $2::int)`, transport.LockClass, transport.LockPublish).Scan(&locked); err != nil || !locked {
		closeConn(conn)
		return nil, false, err
	}
	return conn, true, nil
}

// unlock releases the lock explicitly, then closes the connection: a closed
// connection's session locks are released only when its backend exits.
func unlock(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1::int, $2::int)`, transport.LockClass, transport.LockPublish)
	conn.Close(ctx)
}

func closeConn(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn.Close(ctx)
}

// batch is one encoded batch.
type batch struct {
	id     string
	data   []byte
	counts map[string]int
}

// pending is an envelope that the contract accepted, with its stream and the
// size of a batch holding it alone.
type pending struct {
	stream *stream
	env    contract.Envelope
	size   int
}

// pack checks every envelope against the contract on its own, drops the ones it
// refuses, and packs the rest into batches under batchTarget, fleet_state first.
func (p *Publisher) pack(streams []*stream, s contract.Suppression, now time.Time) ([]batch, error) {
	var all []pending
	for _, st := range streams {
		for _, e := range st.envelopes {
			data, err := contract.EncodeBatch(contract.NewBatch(now, []contract.Envelope{e}), s)
			if err == nil && len(data) > batchTarget {
				err = transport.ErrTooLarge
			}
			if err != nil {
				st.dropped++
				log.Printf("hub publisher: a %s record was not sent (%s)", e.Kind, ErrorClass(err))
				continue
			}
			all = append(all, pending{stream: st, env: e, size: len(data)})
		}
	}
	var out []batch
	for start := 0; start < len(all); {
		end, size := start, 0
		for end < len(all) && (end == start || size+all[end].size <= batchTarget) {
			size += all[end].size
			end++
		}
		bs, err := p.encodeBatches(all[start:end], s, now)
		if err != nil {
			return nil, err
		}
		out = append(out, bs...)
		start = end
	}
	return out, nil
}

// encodeBatches encodes items as one batch, or as two halves when the batch is
// over transport.MaxObjectBytes, which the size of each alone bounds.
func (p *Publisher) encodeBatches(items []pending, s contract.Suppression, now time.Time) ([]batch, error) {
	envs := make([]contract.Envelope, len(items))
	for i, it := range items {
		envs[i] = it.env
	}
	b := contract.NewBatch(now, envs)
	data, err := contract.EncodeBatch(b, s)
	if err != nil {
		return nil, err
	}
	if len(data) > transport.MaxObjectBytes && len(items) > 1 {
		half := len(items) / 2
		first, err := p.encodeBatches(items[:half], s, now)
		if err != nil {
			return nil, err
		}
		second, err := p.encodeBatches(items[half:], s, now)
		if err != nil {
			return nil, err
		}
		return append(first, second...), nil
	}
	out := batch{id: b.BatchID, data: data, counts: map[string]int{}}
	for _, it := range items {
		out.counts[it.stream.name]++
		it.stream.lastBatch = b.BatchID
	}
	return []batch{out}, nil
}

// ErrorClass is a short class for err that quotes nothing of what it was about:
// the contract's refusal class, the transport's refusal, an AWS error code, a
// PostgreSQL SQLSTATE, a timeout, unreachable, or error.
func ErrorClass(err error) string {
	var ce *contract.Error
	var pgErr interface{ SQLState() string }
	var apiErr interface{ ErrorCode() string }
	var netErr interface{ Timeout() bool }
	switch {
	case err == nil:
		return ""
	case errors.As(err, &ce):
		return "contract:" + string(ce.Class)
	case errors.Is(err, transport.ErrExists):
		return "exists"
	case errors.Is(err, transport.ErrTooLarge):
		return "too_large"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &pgErr) && codePattern(pgErr.SQLState()):
		return "db:" + pgErr.SQLState()
	case errors.As(err, &apiErr) && codePattern(apiErr.ErrorCode()):
		return "aws:" + apiErr.ErrorCode()
	case errors.As(err, &netErr):
		return "unreachable"
	}
	return "error"
}

// codePattern reports whether s is a code (letters, digits and dots, at most
// 64), so a class never carries a message.
func codePattern(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.') {
			return false
		}
	}
	return true
}
