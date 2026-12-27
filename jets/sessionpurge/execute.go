package sessionpurge

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Options govern one Execute or ExecuteRequests.
type Options struct {
	Deadline time.Time // stop starting sessions after this; zero for none
	DryRun   bool      // every transaction rolled back; nothing written
	// Reasons limits the queued rows taken to those with one of these reasons;
	// empty takes every reason. The apiserver passes ReasonUser, so a user's
	// Delete never waits behind a retention backlog; the purge lambda passes none.
	Reasons []Reason
	// AfterDryRun, when set, is called at the end of a dry run with the dry
	// run's transaction, before it is rolled back: it sees every deletion the
	// dry run made, so work that follows the session deletions (the purge's
	// agentic retention sweep) can report what it would do after a real run.
	// It is called even when the dry run has no session to delete. Whatever it
	// writes is rolled back with the rest; an error it returns is returned by
	// ExecuteRequests. A real run never calls it.
	AfterDryRun func(ctx context.Context, tx pgx.Tx) error
}

// Report says what a run did, or for a dry run what it would have done.
type Report struct {
	Done, Failed, Refused int
	// NotReached is the sessions not started because the deadline passed. They
	// stay queued for the next run.
	NotReached int
	// Skipped is the queued sessions another executor held when this one reached
	// them.
	Skipped int
	// ByReason is Done by the deletion's reason.
	ByReason map[Reason]int
	// RefusedSessions and FailedSessions name the sessions behind Refused and
	// Failed.
	RefusedSessions, FailedSessions []string
	// FailedErrors is the error each of FailedSessions failed with, by session,
	// so the purge can record its failures with their causes (a dry run has no
	// session_deletion row to read them from).
	FailedErrors map[string]string
	// Rows is the rows deleted per table, and under ArchiveTable the
	// pipeline_execution_status rows archived. Domain tables are keyed by their
	// input_registry.table_name, the fixed tables by their qualified name.
	Rows map[string]int64
	// PurgedDeliveries is the first registrations of files the deleted
	// sessions held, recorded in jetsapi.purged_delivery (purged_delivery.go).
	PurgedDeliveries int64
	// Marked is the rows marked deleted rather than deleted, per table, keyed
	// as Rows is: jetsapi.input_registry's, whose deleted_at a deletion sets
	// (see fixedTables). On a database without that column the registrations
	// are deleted and counted in Rows instead.
	Marked map[string]int64
}

func newReport() Report {
	return Report{ByReason: map[Reason]int{}, Rows: map[string]int64{}, Marked: map[string]int64{},
		FailedErrors: map[string]string{}}
}

// ArchiveTable is the key in Report.Rows for the status rows archived.
const ArchiveTable = "jetsapi.pipeline_execution_status_archive"

// fixedTables are deleted from by their session column after the domain
// tables, in this order. session_registry is not among them: it is deleted last
// of all, after the coordinator tables and the archive move. Each is guarded as a
// domain table is, so a database not yet migrated skips the tables it lacks.
var fixedTables = []fixedTable{
	// Marked, not deleted, where the table has deleted_at (registryTable): a
	// run that read the session still resolves its input's registration, and a
	// file registered again is still known to have arrived before. The marked
	// rows are kept; nothing deletes them but a reset of the domain tables.
	{"input_registry", "session_id"},
	{"input_loader_status", "session_id"},
	{"process_errors", "session_id"},
	// What a component reported about the session's run (jets/reportedevent):
	// it goes with the run it is about. Events with no session (a migration's)
	// are not a session's to delete.
	{"reported_event", "session_id"},
	// The verdicts shadow triage stores per run locus (jets/agentic/audit's
	// DDL): a deleted run is no position of any run condition, so nothing
	// reads its verdict once its session is gone.
	{"run_finding", "session_id"},
	// The detectors' readings of a delivery or a run (jets/agentic/audit's
	// DDL). Their evidence is the session's registration and data, deleted
	// here, so a deleted delivery is no position of any feed condition. The
	// incidents raised on them are not deleted with the session: a condition
	// still open keeps its incident, and the agentic retention sweep deletes
	// an incident once no session it stands for is held.
	{"anomaly", "anomaly_session_id"},
	// The record of the session's findings joined to an incident on another
	// session (jets/agentic/audit's DDL): it is about a finding deleted here.
	// The incident's own deletion takes the rows of its other sessions.
	{"incident_join", "session_id"},
	{"pipeline_execution_details", "session_id"},
	{"pipeline_execution_channel_details", "session_id"},
	{"cpipes_execution_status", "session_id"},
	{"cpipes_execution_status_details", "session_id"},
	{"report_execution_status", "session_id"},
	{"compute_pipes_shard_registry", "session_id"},
	{"compute_pipes_partitions_registry", "session_id"},
	{"cpipes_results", "session_id"},
	{"cpipes_metrics", "session_id"},
	{"session_reservation", "session_id"},
	{"pipeline_lock", "session_id"},
	{"s3_object_event", "session_id"},
	// The summary of a delivery the agentic layer computes from a session's
	// rows (jetsapi.claim_set_summary, created by jets-agentic). It holds no
	// member-level value and goes with the session it summarises, never with
	// its table data (PurgeTableData), which it outlives by design.
	{"claim_set_summary", "session_id"},
}

// fixedTable is a jetsapi table the purge deletes from, and the column holding
// the session id in it.
type fixedTable struct {
	name, column string
}

// statusColumns are pipeline_execution_status's columns, every one, in
// jets_schema.json's order. The archive has them all, with the same names and
// types; TestStatusColumnsAgree fails until this list, the two tables in
// jets_schema.json and the view pipeline_execution_history agree.
var statusColumns = []string{
	"key", "pipeline_config_key", "main_input_registry_key", "main_input_file_key",
	"merged_input_registry_keys", "client", "process_name", "main_object_type", "input_session_id", "request_id",
	"session_id", "source_period_key", "status", "failure_details", "user_email", "start_time", "last_update",
	"failure_class", "failure_source", "workspace_name", "workspace_version",
	"main_input_records_count", "input_span_days", "input_core_span_days", "dropped_records_count",
	"skipped_steps",
}

var archiveStmt = func() string {
	cols := strings.Join(statusColumns, ", ")
	return fmt.Sprintf(`INSERT INTO jetsapi.pipeline_execution_status_archive (%s, archive_reason)
		SELECT %s, $2 FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, cols, cols)
}()

// table is one table deleted from by its session column.
type table struct {
	name   string // the key in Report.Rows
	ident  string // quoted, for the statement and for to_regclass
	column string // the column holding the session id, unquoted
	domain bool   // a table named in input_registry.table_name, not a fixed one
	// mark: the session's rows are marked deleted (deleted_at set) rather than
	// deleted. Only jetsapi.input_registry, and only where it has the column.
	mark bool
}

// registryTable is the key in Report.Rows and Report.Marked of
// jetsapi.input_registry.
const registryTable = "jetsapi.input_registry"

// markStmt marks a session's live registrations deleted. A row already marked
// keeps its first deleted_at.
const markStmt = `UPDATE jetsapi.input_registry SET deleted_at = now() WHERE session_id = $1 AND deleted_at IS NULL`

// resolveTables returns the tables to delete from: every table_name of a live
// registration (jetsapi.input_registry_live, inputregistry.LiveRelation), then
// the fixed tables, each kept only if it resolves to a table with its session
// column (session_id for a domain table). A name that does not is logged and
// skipped. input_registry is marked rather than deleted from where it has
// deleted_at (inputregistry.HasDeletedAt).
//
// A table whose registrations are all marked is not resolved, as a table whose
// registrations were all deleted was not: a session's rows are in the tables it
// is registered in, and its registrations are live until it is deleted.
func resolveTables(ctx context.Context, db Querier) ([]table, error) {
	mark, err := inputregistry.HasDeletedAt(ctx, db)
	if err != nil {
		return nil, err
	}
	live, err := inputregistry.LiveRelation(ctx, db)
	if err != nil {
		return nil, err
	}
	var candidates []table
	rows, err := db.Query(ctx, `SELECT DISTINCT table_name FROM `+live+` ORDER BY table_name`)
	if err != nil {
		return nil, fmt.Errorf("while reading the domain tables from input_registry: %w", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		// An unqualified name, quoted as today's purge quoted it, so it resolves
		// through the search path to the same table.
		candidates = append(candidates, table{name: name, ident: pgx.Identifier{name}.Sanitize(), column: "session_id",
			domain: true})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, f := range fixedTables {
		name := "jetsapi." + f.name
		candidates = append(candidates, table{name: name,
			ident: pgx.Identifier{"jetsapi", f.name}.Sanitize(), column: f.column, mark: mark && name == registryTable})
	}

	idents, columns := make([]string, len(candidates)), make([]string, len(candidates))
	for i := range candidates {
		idents[i], columns[i] = candidates[i].ident, candidates[i].column
	}
	// to_regclass returns NULL for a name that does not resolve, rather than
	// raising, so one statement sorts the whole list.
	rows, err = db.Query(ctx, `SELECT t.ident
		FROM unnest($1::text[], $2::text[]) AS t(ident, col)
		JOIN pg_class c ON c.oid = to_regclass(t.ident) AND c.relkind IN ('r', 'p')
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = t.col AND NOT a.attisdropped`, idents, columns)
	if err != nil {
		return nil, fmt.Errorf("while resolving the tables to purge: %w", err)
	}
	found := map[string]bool{}
	for rows.Next() {
		var ident string
		if err := rows.Scan(&ident); err != nil {
			rows.Close()
			return nil, err
		}
		found[ident] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]table, 0, len(candidates))
	var skipped []string
	for _, t := range candidates {
		if found[t.ident] {
			out = append(out, t)
		} else {
			skipped = append(skipped, t.ident)
		}
	}
	if len(skipped) > 0 {
		log.Printf("sessionpurge: %d registered tables skipped, not a table or no session column: %s",
			len(skipped), strings.Join(skipped, ", "))
	}
	return out, nil
}

// Execute works through the pending and failed rows of session_deletion, oldest
// first, one session per transaction (see the package comment). It returns an
// error only when it cannot read its work; a session that fails is counted, logged
// and marked failed. With opts.DryRun it is ExecuteRequests with no requests.
func Execute(ctx context.Context, db *pgxpool.Pool, opts Options) (Report, error) {
	if opts.DryRun {
		return ExecuteRequests(ctx, db, nil, opts)
	}
	queued, err := queuedRequests(ctx, db, opts.Reasons)
	if err != nil {
		return newReport(), fmt.Errorf("while reading session_deletion: %w", err)
	}
	return run(ctx, db, queued, opts, true)
}

// ExecuteRequests is Execute for a dry run: it does what Queue(reqs) followed by
// Execute would do, on requests held in memory, and rolls every transaction back.
// The rows already pending or failed in session_deletion come first, as Execute
// would take them, and reqs are merged in by Queue's rule, so the report predicts
// a real run's. It refuses opts.DryRun false: a real run queues first.
func ExecuteRequests(ctx context.Context, db *pgxpool.Pool, reqs []Request, opts Options) (Report, error) {
	if !opts.DryRun {
		return newReport(), errors.New("sessionpurge.ExecuteRequests is for a dry run only; Queue the requests and Execute them")
	}
	for i := range reqs {
		if err := reqs[i].validate(); err != nil {
			return newReport(), err
		}
	}
	queued, err := queuedRequests(ctx, db, opts.Reasons)
	if err != nil {
		return newReport(), fmt.Errorf("while reading session_deletion: %w", err)
	}
	return run(ctx, db, merge(queued, reqs), opts, false)
}

// run works through reqs. A real run gives each session a transaction of its own,
// committed when the session is done. A dry run (opts.DryRun) runs every session
// in one transaction, each under a savepoint that is released when the session
// would be done and rolled back to when it fails or is refused, and rolls the
// whole transaction back at the end. So each session sees what the sessions
// before it deleted, as in a real run, and the report predicts a real run's for
// rows shared between sessions, such as a coordinator request's map row.
//
// The price is that a dry run holds the row locks it takes until it ends. They are
// the locks a real run would take one session at a time, and they touch only rows
// of the sessions it deletes: their rows in every table, and, by the coordinator
// rule in deleteRows, the map and lock rows of a request of which nothing is left
// once they are gone, never one that still has a live session or a running run. A
// pipeline start inserts new rows and touches none of them, so a start never waits
// on a dry run.
//
// A dry run takes no session lock (LockSession) and no coordinator map-row lock,
// both of which a real run takes. It writes nothing, so it has nothing to order
// against a start, and its savepoints still see its own earlier deletions, so its
// prediction for a request shared between sessions stays exact. Holding
// them would have cost three things: it would have held many session locks, in
// queue order rather than sorted, until it ended; so a start or a Resubmit reading
// a session it had reached would wait up to the purge lambda's fifteen minutes,
// every day while PURGE_DRY_RUN is unset; and a delete_sessions or the apiserver's
// executor could form a deadlock cycle with it.
func run(ctx context.Context, db *pgxpool.Pool, reqs []Request, opts Options, claim bool) (Report, error) {
	report := newReport()
	if len(reqs) == 0 && !(opts.DryRun && opts.AfterDryRun != nil) {
		return report, nil
	}
	tables, err := resolveTables(ctx, db)
	if err != nil {
		return report, err
	}
	var dry pgx.Tx
	if opts.DryRun {
		claim = false
		if dry, err = db.Begin(ctx); err != nil {
			return report, fmt.Errorf("while starting the dry run's transaction: %w", err)
		}
		// Nothing a dry run did is ever committed.
		defer dry.Rollback(context.Background())
	}
	for i := range reqs {
		if err := ctx.Err(); err != nil {
			report.NotReached += len(reqs) - i
			return report, err
		}
		if !opts.Deadline.IsZero() && !time.Now().Before(opts.Deadline) {
			report.NotReached += len(reqs) - i
			log.Printf("sessionpurge: deadline %s passed, %d sessions left queued for the next run",
				opts.Deadline.Format(time.RFC3339), len(reqs)-i)
			break
		}
		r := &reqs[i]
		var res result
		if opts.DryRun {
			res, err = dryRunSession(ctx, dry, r, tables)
			if errors.Is(err, errDryRunBroken) {
				report.NotReached += len(reqs) - i
				return report, err
			}
		} else {
			res, err = deleteSession(ctx, db, r, tables, claim)
		}
		switch {
		case err != nil:
			report.Failed++
			report.FailedSessions = append(report.FailedSessions, r.SessionID)
			report.FailedErrors[r.SessionID] = err.Error()
			log.Printf("sessionpurge: session %s (%s) failed and was rolled back: %v", r.SessionID, r.Reason, err)
			if claim {
				markFailed(db, r.SessionID, err)
			}
		case res.held:
			report.Skipped++
		case res.refused:
			report.Refused++
			report.RefusedSessions = append(report.RefusedSessions, r.SessionID)
			log.Printf("sessionpurge: session %s (%s) refused, a run on it or reading it is pending or submitted",
				r.SessionID, r.Reason)
		default:
			report.Done++
			report.ByReason[r.Reason]++
			for name, n := range res.rows {
				report.Rows[name] += n
			}
			for name, n := range res.marked {
				report.Marked[name] += n
			}
			report.PurgedDeliveries += res.purgedDeliveries
		}
	}
	if opts.DryRun && opts.AfterDryRun != nil {
		if err := opts.AfterDryRun(ctx, dry); err != nil {
			return report, fmt.Errorf("after the dry run's sessions: %w", err)
		}
	}
	return report, nil
}

type result struct {
	held, refused    bool
	rows, marked     map[string]int64
	purgedDeliveries int64
}

// errDryRunBroken: the dry run's transaction cannot go on, so the run stops.
var errDryRunBroken = errors.New("the dry run's transaction cannot continue")

// deleteSession deletes one session in a transaction of its own, committed when
// the session is done and rolled back otherwise. With claim, the session's
// deletion row is locked first and marked done last; a row another executor holds
// is left to it.
func deleteSession(ctx context.Context, db *pgxpool.Pool, r *Request, tables []table, claim bool) (res result, err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return res, err
	}
	// After a commit this is a no-op; otherwise it is the rollback, on every path.
	defer tx.Rollback(context.Background())
	res, err = deleteRows(ctx, tx, r, tables, claim)
	if err != nil || res.held || res.refused {
		return res, err
	}
	if err = tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("while committing: %w", err)
	}
	return res, nil
}

// dryRunSession does one session's work under a savepoint of the dry run's
// transaction: released when the session would be done, so the sessions after it
// see its rows gone, and rolled back to otherwise, so a failure leaves the dry run
// going as it leaves a real run going.
func dryRunSession(ctx context.Context, dry pgx.Tx, r *Request, tables []table) (res result, err error) {
	sp, err := dry.Begin(ctx) // a SAVEPOINT
	if err != nil {
		return res, fmt.Errorf("%w: savepoint: %v", errDryRunBroken, err)
	}
	res, err = deleteRows(ctx, sp, r, tables, false)
	if err != nil || res.refused {
		if rbErr := sp.Rollback(context.Background()); rbErr != nil {
			return res, fmt.Errorf("%w: rolling back to the savepoint after %v: %v", errDryRunBroken, err, rbErr)
		}
		return res, err
	}
	if err = sp.Commit(ctx); err != nil { // RELEASE SAVEPOINT
		return res, fmt.Errorf("%w: releasing the savepoint: %v", errDryRunBroken, err)
	}
	return res, nil
}

// deleteRows does one session's work in tx, which the caller commits or rolls
// back: with claim, take the session lock (LockSession) and claim the deletion
// row; refuse the session if a run on it or reading it is active; otherwise
// delete it from every table, archive its runs, delete session_registry last and,
// with claim, mark its deletion row done.
//
// claim is false only in a dry run, which takes no session lock and no map-row
// lock (see run). In a real run the lock is taken first, before the claim and so
// before the refusal. A pipeline start takes the same lock before it inserts its
// status row (jets/datatable, InsertPipelineExecutionStatus), so the two are
// ordered: a start that holds it commits its pending or submitted row before the
// refusal below reads, and a start that waits for it finds the session queued.
func deleteRows(ctx context.Context, tx pgx.Tx, r *Request, tables []table, claim bool) (res result, err error) {
	if claim {
		// The session lock first, before any row lock: see LockSession for the
		// order every taker keeps. A second executor on the same session waits
		// here, and then finds the deletion row done and counts the session held.
		if err = LockSession(ctx, tx, r.SessionID); err != nil {
			return res, err
		}

		var status string
		err = tx.QueryRow(ctx, `SELECT status FROM jetsapi.session_deletion
			WHERE session_id = $1 AND status <> 'done' FOR UPDATE SKIP LOCKED`, r.SessionID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			res.held = true
			return res, nil
		}
		if err != nil {
			return res, fmt.Errorf("while claiming the deletion row: %w", err)
		}
	}

	var active bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.pipeline_execution_status
		WHERE `+activeRunWhere("$1")+`)`, r.SessionID).Scan(&active)
	if err != nil {
		return res, fmt.Errorf("while checking for an active run: %w", err)
	}
	if active {
		res.refused = true
		return res, nil
	}

	res.rows = map[string]int64{}
	exec := func(name, stmt string, args ...any) error {
		tag, err := tx.Exec(ctx, stmt, args...)
		if err != nil {
			return fmt.Errorf("on %s: %w", name, err)
		}
		res.rows[name] += tag.RowsAffected()
		return nil
	}

	// Before input_registry's rows of the session are marked or deleted: the
	// files it first registered, so a later registration of one stays
	// re-processing.
	if res.purgedDeliveries, err = recordPurgedDeliveries(ctx, tx, r); err != nil {
		return res, err
	}
	// Before they are marked or deleted: the coordinator requests the session's
	// registrations name, whose map and lock may go with them (below).
	registered, err := registeredRequests(ctx, tx, r.SessionID)
	if err != nil {
		return res, err
	}
	res.marked = map[string]int64{}
	for _, t := range tables {
		if t.mark {
			tag, err := tx.Exec(ctx, markStmt, r.SessionID)
			if err != nil {
				return res, fmt.Errorf("on %s: %w", t.name, err)
			}
			res.marked[t.name] += tag.RowsAffected()
			continue
		}
		if err = exec(t.name, "DELETE FROM "+t.ident+" WHERE "+pgx.Identifier{t.column}.Sanitize()+" = $1",
			r.SessionID); err != nil {
			return res, err
		}
	}
	// The coordinator tables. The session's lock and item rows go; a request's map
	// row, and a lock row no session holds, go only once the request is finished
	// and nothing of it is left (finishedRequestsStmt), so a request shared with a
	// live session, or with a run still running, keeps its map row, and one whose
	// sessions are all deleted loses it with the last of them.
	requests, err := touchedRequests(ctx, tx, r.SessionID, registered)
	if err != nil {
		return res, err
	}
	// The map and lock rows of the requests the session touches are locked before
	// its rows go, in request order, so that two executors deleting the last two
	// sessions of one request take them one after the other: the second waits here,
	// and its NOT EXISTS below, a new statement, sees the first one's rows gone.
	// Without the lock each saw the other's item, or registration, still there and
	// both kept the map row. Not in a dry run (claim false), which commits nothing
	// for another to miss.
	if claim && len(requests) > 0 {
		for _, stmt := range []string{
			`SELECT request_id FROM jetsapi.pipeline_coordinator_map WHERE request_id = ANY($1::text[])
				ORDER BY request_id FOR UPDATE`,
			`SELECT request_id FROM jetsapi.pipeline_coordinator_lock WHERE request_id = ANY($1::text[])
				ORDER BY request_id FOR UPDATE`,
		} {
			if _, err = tx.Exec(ctx, stmt, requests); err != nil {
				return res, fmt.Errorf("while locking the coordinator rows: %w", err)
			}
		}
	}
	if err = exec("jetsapi.pipeline_coordinator_lock",
		`DELETE FROM jetsapi.pipeline_coordinator_lock WHERE session_id = $1`, r.SessionID); err != nil {
		return res, err
	}
	// The map row no longer goes with the request's last item, as it did until
	// release 4.1.26: a run of the map still running needs it (coordinator.go).
	if err = exec("jetsapi.pipeline_coordinator_map_items",
		`DELETE FROM jetsapi.pipeline_coordinator_map_items WHERE session_id = $1`, r.SessionID); err != nil {
		return res, err
	}
	res.rows["jetsapi.pipeline_coordinator_map"] += 0 // reported, as every table is, when nothing goes
	if len(requests) > 0 {
		stmt, err := finishedRequestsStmt(ctx, tx)
		if err != nil {
			return res, err
		}
		var locks, maps int64
		if err = tx.QueryRow(ctx, stmt, requests).Scan(&locks, &maps); err != nil {
			return res, fmt.Errorf("while deleting the finished coordinator requests: %w", err)
		}
		res.rows["jetsapi.pipeline_coordinator_lock"] += locks
		res.rows["jetsapi.pipeline_coordinator_map"] += maps
	}
	// The session's runs move to the archive with their key.
	if err = exec(ArchiveTable, archiveStmt, r.SessionID, string(r.Reason)); err != nil {
		return res, err
	}
	if err = exec("jetsapi.pipeline_execution_status",
		`DELETE FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, r.SessionID); err != nil {
		return res, err
	}
	// Last: once this row is gone the session is no longer a retention candidate,
	// so nothing may be left behind it.
	if err = exec("jetsapi.session_registry",
		`DELETE FROM jetsapi.session_registry WHERE session_id = $1`, r.SessionID); err != nil {
		return res, err
	}
	if claim {
		if _, err = tx.Exec(ctx, `UPDATE jetsapi.session_deletion
			SET status = 'done', completed_at = now(), error = NULL WHERE session_id = $1`, r.SessionID); err != nil {
			return res, fmt.Errorf("while marking the deletion done: %w", err)
		}
	}
	return res, nil
}

// markFailed records a session's failure in a transaction of its own, after its
// work was rolled back. It runs on a fresh context so a cancelled run still
// records why. A failure to record is logged: the row stays as it was and is
// retried.
func markFailed(db *pgxpool.Pool, sessionID string, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, `UPDATE jetsapi.session_deletion
		SET status = 'failed', error = $2 WHERE session_id = $1 AND status <> 'done'`, sessionID, cause.Error())
	if err != nil {
		log.Printf("sessionpurge: while marking session %s failed: %v", sessionID, err)
	}
}
