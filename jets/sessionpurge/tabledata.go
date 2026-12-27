package sessionpurge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/detectrun"
	"github.com/jackc/pgx/v5"
)

// The table-data purge: a second retention clock, shorter than the session's,
// for the rows a session loaded or produced. A session past it keeps its
// registration, its runs, their details, its agentic rows and its summary, and
// loses its rows in every domain table (every input_registry.table_name,
// resolved and guarded as the session deletion resolves them) and in
// jetsapi.process_errors, which stores the encoded rules session and messages
// that can quote a value. session_registry.table_data_purged_at then records
// that it is done, so the session is never selected again.
//
// No pipeline reads a table (its input channels are memory, input, stage or
// generator), so what depends on these rows is a report run again later, a
// person reading them, and the agentic layer's claim-set summary, which is
// computed from them once and judged from thereafter (claimSetHold).

// ProcessErrorsTable is the key in TableDataReport.Rows for jetsapi.process_errors.
const ProcessErrorsTable = "jetsapi.process_errors"

// TableDataReport says what a table-data purge did, or for a dry run what it
// would have done.
type TableDataReport struct {
	// Candidates is the sessions selected: registered, past the table-data clock,
	// not past the session's own, not queued for deletion and not yet purged.
	// Held sessions are among them.
	Candidates int
	// Held is the sessions whose claim rows a claim-set summary may still need
	// (claimSetHold); they are left unmarked and selected again by the next run.
	Held int
	// Done is the sessions whose table data was deleted and which were marked.
	Done int
	// Refused is the sessions with a run on them, or reading them, pending or
	// submitted; they are left unmarked and selected again by the next run.
	Refused int
	// Failed is the sessions whose purge failed and was rolled back; they are
	// selected again by the next run.
	Failed int
	// NotReached is the sessions not started because the deadline passed.
	NotReached int
	// Skipped is the sessions found deleted, queued for deletion or already
	// marked by the time their turn came.
	Skipped                                       int
	RefusedSessions, FailedSessions, HeldSessions []string
	FailedErrors                                  map[string]string
	// Rows is the rows deleted per table: domain tables by their
	// input_registry.table_name, process_errors as ProcessErrorsTable.
	Rows map[string]int64
}

func newTableDataReport() TableDataReport {
	return TableDataReport{Rows: map[string]int64{}, FailedErrors: map[string]string{}}
}

// Summary is the report in a line, for a log.
func (r *TableDataReport) Summary() string {
	return fmt.Sprintf("%d sessions' table data deleted of %d due, %d refused (a run pending or submitted), "+
		"%d held (claim rows not yet summarised), %d failed, %d not reached before the deadline, "+
		"%d deleted or queued meanwhile", r.Done, r.Candidates, r.Refused, r.Held, r.Failed, r.NotReached, r.Skipped)
}

// TxBeginner is a pool, whose Begin starts a transaction, or a transaction,
// whose Begin starts a savepoint.
type TxBeginner interface {
	Querier
	Begin(ctx context.Context) (pgx.Tx, error)
}

// tableDataCandidatesStmt selects the sessions due: registered on or before $1
// (the table-data clock), after $2 (the session's own clock, so a session the
// purge deletes whole this run is not selected), not yet purged, and with no
// deletion queued or failed. Oldest first. Beside each it reads when its rows
// were last loaded (tableDataCandidate.loaded) and the claim tables that may hold
// it (claimSetHold.tablesExpr).
func tableDataCandidatesStmt(claimTables string) string {
	return `SELECT sr.session_id, greatest(sr.last_update, (SELECT max(pe.last_update)
			FROM jetsapi.pipeline_execution_status pe WHERE pe.session_id = sr.session_id))::timestamptz, ` + claimTables + `
	FROM jetsapi.session_registry sr
	WHERE sr.last_update <= $1::timestamptz AND sr.last_update > $2::timestamptz
		AND sr.table_data_purged_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM jetsapi.session_deletion d
			WHERE d.session_id = sr.session_id AND d.status <> 'done')
	ORDER BY sr.last_update, sr.session_id`
}

// tableDataCandidate is a row of tableDataCandidatesStmt.
type tableDataCandidate struct {
	id string
	// loaded is when the session's rows were last loaded: its registration's
	// last_update or, where later, its latest run's. A session is registered when
	// its run ends, so the two are one; but it can hold several runs, and is
	// registered when the first ends, while another may still be loading.
	loaded time.Time
	// claimTables are the claim tables the session has rows in, as positions in
	// claimSetHold.tables; empty when a summary names the session.
	claimTables []int32
}

// claimSetHoldPrerequisitesStmt says whether the claim-set summary is deployed:
// its table, and the record of the feed_detect runs that write it.
const claimSetHoldPrerequisitesStmt = `SELECT to_regclass('jetsapi.claim_set_summary') IS NOT NULL,
	to_regclass('jetsapi.agentic_detection_run') IS NOT NULL`

// claimSetFeedsStmt reads the feeds whose profile names a claim table and when
// each one's source configuration was last saved. The profile is read through
// to_jsonb of the row, as jets/agentic/feedprofile reads it, so it runs against a
// database whose source_config has no feed_profile_json.
const claimSetFeedsStmt = `SELECT sc.client, sc.table_name, sc.last_update::timestamptz,
		to_jsonb(sc) -> 'feed_profile_json' -> 'claim_set' ->> 'table'
	FROM jetsapi.source_config sc
	WHERE jsonb_typeof(to_jsonb(sc) -> 'feed_profile_json' -> 'claim_set') = 'object'
		AND (to_jsonb(sc) -> 'feed_profile_json' -> 'claim_set' ->> 'table') <> ''
	ORDER BY 4, 1, 2`

// claimSetRunsStmt reads the feed_detect runs that ended ok ($1 the command, $2
// the status) and started after $3. The summary is read as text and parsed here
// (claimSetRunOf), so one that is not JSON cannot fail the statement. The start
// is read as an instant, as every time the hold compares is: the columns are in
// the database's zone, and the as-of time in the summary carries its own.
const claimSetRunsStmt = `SELECT r.started_at::timestamptz, coalesce(r.summary, '') FROM jetsapi.agentic_detection_run r
	WHERE r.command = $1 AND r.status = $2 AND r.started_at > $3::timestamptz
	ORDER BY r.started_at DESC`

// claimSetDeliveredFeedsStmt reads, for the sessions of $1, the feeds of the
// deliveries whose claims the session's rows can be: the table_name of the file
// registrations it reads, its own, its runs' by input_session_id or by their main
// input, which are the links feed_detect follows from a delivery to its claims
// (observe.claimSetSessionOf). A feed is known by its table_name alone, unique in
// source_config, and not by the client a delivery is registered or mapped under.
const claimSetDeliveredFeedsStmt = `SELECT DISTINCT d.id, ir.table_name
	FROM (SELECT s.id, s.id AS registration FROM unnest($1::text[]) AS s(id)
		UNION SELECT pe.session_id, pe.input_session_id FROM jetsapi.pipeline_execution_status pe
			WHERE pe.session_id = ANY($1::text[])
		UNION SELECT pe.session_id, m.session_id FROM jetsapi.pipeline_execution_status pe
			JOIN jetsapi.input_registry m ON m.key = pe.main_input_registry_key AND m.source_type = 'file'
			WHERE pe.session_id = ANY($1::text[])) d
	JOIN jetsapi.input_registry ir ON ir.session_id = d.registration AND ir.source_type = 'file'
	WHERE ir.table_name IS NOT NULL`

// claimSetFeed is a feed whose stored profile names a claim table.
type claimSetFeed struct {
	client, tableName string
	// saved is its source configuration's last_update; zero where it has none,
	// which is before every run.
	saved time.Time
}

// claimSetTable is a claim table, its quoted identifier, and the feeds naming it.
type claimSetTable struct {
	ident string
	feeds []claimSetFeed
}

// claimSetRun is a feed_detect run that ended ok, and what limited it.
type claimSetRun struct {
	// readTo is the time it read deliveries to: its start, or its as-of time
	// where that is earlier, as when it was given one in the past.
	readTo time.Time
	scope  *detectrun.Scope
}

// claimSetHold is the hold of the table-data purge. A session is held, its
// table data kept, when all of:
//
//  1. it has rows in a claim table, a table some source_config.feed_profile_json
//     names as claim_set.table (a bare name in public, "schema.table" naming
//     both, as observe.ClaimSetTable reads it), that exists and has a
//     session_id column;
//  2. no jetsapi.claim_set_summary row has its session_id, so feed_detect has not
//     summarised the rows yet;
//  3. no feed_detect run recorded in jetsapi.agentic_detection_run started after
//     the session's rows were loaded (tableDataCandidate.loaded), read the
//     deliveries registered since then (claimSetRun.readTo), ended ok, was not a
//     dry run, and covered the session: its feed was in the run's scope, and its
//     feed's source configuration was not saved since (covers). A run that did
//     and wrote no summary of the session never will, so the session is released:
//     another run had loaded the delivery it read, its feed has no valid profile,
//     or its own run failed. A feed saved since the run may have been given its
//     profile, or a corrected one, and the next run summarises from it the
//     deliveries this one could not. feed_detect judges a failed
//     run's claims and never summarises them, since they may be part of a load;
//     and no later run finds them complete, because a run's status is final once
//     its session is registered and resubmitting it makes another session, which
//     is held on its own account.
//
// The unlimited daily run reads to its start, less the seconds between reading
// its clock and recording itself; a session loaded within them waits for the next.
//
// Any save of a source configuration counts, since the row does not say whether
// its profile changed: loading a client's configuration deletes the rows and
// inserts them again, so its feeds' sessions wait for the next run. The save is
// known by last_update, which the Source Configuration screen and that load both
// move; a statement that updates feed_profile_json and leaves last_update alone
// is not seen, and its feed's sessions are released as before it.
//
// Deleting a held session's claim rows would leave its delivery with no summary
// to be judged from, ever. The hold never outlasts RETENTION_DAYS: the session
// deletion, which deletes the session whole, claim rows and summary with it, is
// unchanged, and the candidates are only sessions it has not reached.
//
// Where claim_set_summary or agentic_detection_run does not exist, the feature
// is not deployed and nothing is held; nor where no profile names a claim table.
// Each table is an identifier quoted by pgx.Identifier and guarded by
// to_regclass; one that does not resolve, or has no session_id, is skipped and
// logged. Each is indexed on session_id, as the purge already assumes.
type claimSetHold struct{ tables []claimSetTable }

// readClaimSetHold reads the claim tables the hold looks in; none, when nothing
// is to be held.
func readClaimSetHold(ctx context.Context, db Querier) (hold claimSetHold, err error) {
	var summaries, runs bool
	if err := db.QueryRow(ctx, claimSetHoldPrerequisitesStmt).Scan(&summaries, &runs); err != nil {
		return hold, fmt.Errorf("while looking for the claim-set summary: %w", err)
	}
	if !summaries || !runs {
		return hold, nil
	}
	rows, err := db.Query(ctx, claimSetFeedsStmt)
	if err != nil {
		return hold, fmt.Errorf("while reading the claim tables of the feed profiles: %w", err)
	}
	var tables []claimSetTable
	var skipped []string
	at := map[string]int{} // position in tables, by identifier
	var client, tableName, name string
	var saved *time.Time
	_, err = pgx.ForEachRow(rows, []any{&client, &tableName, &saved, &name}, func() error {
		var ident string
		switch parts := strings.Split(name, "."); len(parts) {
		case 1:
			ident = pgx.Identifier{"public", parts[0]}.Sanitize()
		case 2:
			ident = pgx.Identifier{parts[0], parts[1]}.Sanitize()
		default:
			if !slices.Contains(skipped, name) {
				skipped = append(skipped, name)
			}
			return nil
		}
		i, ok := at[ident]
		if !ok {
			i = len(tables)
			at[ident] = i
			tables = append(tables, claimSetTable{ident: ident})
		}
		feed := claimSetFeed{client: client, tableName: tableName}
		if saved != nil {
			feed.saved = *saved
		}
		tables[i].feeds = append(tables[i].feeds, feed)
		return nil
	})
	if err != nil {
		return hold, fmt.Errorf("while reading the claim tables of the feed profiles: %w", err)
	}
	found := map[string]bool{}
	if len(tables) > 0 {
		idents := make([]string, len(tables))
		for i, t := range tables {
			idents[i] = t.ident
		}
		rows, err = db.Query(ctx, `SELECT t.ident FROM unnest($1::text[]) AS t(ident)
			JOIN pg_class c ON c.oid = to_regclass(t.ident) AND c.relkind IN ('r', 'p')
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'session_id' AND NOT a.attisdropped`, idents)
		if err != nil {
			return hold, fmt.Errorf("while resolving the claim tables: %w", err)
		}
		resolved, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return hold, fmt.Errorf("while resolving the claim tables: %w", err)
		}
		for _, ident := range resolved {
			found[ident] = true
		}
	}
	for _, t := range tables {
		if found[t.ident] {
			hold.tables = append(hold.tables, t)
		} else {
			skipped = append(skipped, t.ident)
		}
	}
	if len(skipped) > 0 {
		log.Printf("sessionpurge: %d claim tables named by a feed profile skipped, not a table or no session_id: %s",
			len(skipped), strings.Join(skipped, ", "))
	}
	return hold, nil
}

// tablesExpr is the expression of the candidate sr that lists the claim tables
// it has rows in and no summary was written from, as positions in h.tables:
// conditions 1 and 2 of the hold.
func (h claimSetHold) tablesExpr() string {
	if len(h.tables) == 0 {
		return `'{}'::int[]`
	}
	has := make([]string, len(h.tables))
	for i, t := range h.tables {
		has[i] = fmt.Sprintf(`CASE WHEN EXISTS (SELECT 1 FROM %s x WHERE x.session_id = sr.session_id) THEN %d END`,
			t.ident, i)
	}
	return `CASE WHEN EXISTS (SELECT 1 FROM jetsapi.claim_set_summary s WHERE s.session_id = sr.session_id)
		THEN '{}'::int[]
		ELSE array_remove(ARRAY[` + strings.Join(has, `,
			`) + `]::int[], NULL) END`
}

// held returns the ids of the candidates that are held: condition 3 over those
// the statement found claim rows for. The runs are read once, after the
// candidates, so a run that ended between the two reads had written its
// summaries before it is taken to release anything.
func (h claimSetHold) held(ctx context.Context, db Querier, cands []tableDataCandidate) (map[string]bool, error) {
	var with []tableDataCandidate
	for _, c := range cands {
		if len(c.claimTables) > 0 {
			with = append(with, c)
		}
	}
	if len(with) == 0 {
		return nil, nil
	}
	ids := make([]string, len(with))
	oldest := with[0].loaded
	for i, c := range with {
		ids[i] = c.id
		if c.loaded.Before(oldest) {
			oldest = c.loaded
		}
	}
	rows, err := db.Query(ctx, claimSetRunsStmt, detectrun.CommandFeedDetect, detectrun.StatusOk, oldest)
	if err != nil {
		return nil, fmt.Errorf("while reading the feed_detect runs: %w", err)
	}
	var runs []claimSetRun
	var started time.Time
	var summary string
	_, err = pgx.ForEachRow(rows, []any{&started, &summary}, func() error {
		if run, ok := claimSetRunOf(started, summary); ok {
			runs = append(runs, run)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("while reading the feed_detect runs: %w", err)
	}
	feeds := map[string][]string{} // the feeds each session's deliveries are of
	if len(runs) > 0 {
		if rows, err = db.Query(ctx, claimSetDeliveredFeedsStmt, ids); err != nil {
			return nil, fmt.Errorf("while reading the feeds of the sessions' deliveries: %w", err)
		}
		var id, feed string
		_, err = pgx.ForEachRow(rows, []any{&id, &feed}, func() error {
			feeds[id] = append(feeds[id], feed)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("while reading the feeds of the sessions' deliveries: %w", err)
		}
	}
	held := map[string]bool{}
	for _, c := range with {
		held[c.id] = !slices.ContainsFunc(runs, func(r claimSetRun) bool {
			return r.readTo.After(c.loaded) && h.covers(r, c, feeds[c.id])
		})
	}
	return held, nil
}

// claimSetRunOf reads what limited a run from the summary its row records
// (observe.FeedProcessSummary); ok is false when the run releases nothing: a dry
// run, which writes no summary of a session, or a summary that cannot be read,
// which does not say what the run covered. The next run that covers the session
// releases it. A run with no summary, or whose summary names no scope, read
// every feed; one that records no as-of time read to its start, and an as-of time
// after its start adds nothing to what it read.
func claimSetRunOf(started time.Time, summary string) (run claimSetRun, ok bool) {
	run.readTo = started
	if summary == "" {
		return run, true
	}
	var s struct {
		DryRun bool             `json:"dryRun"`
		AsOf   time.Time        `json:"asOf"`
		Scope  *detectrun.Scope `json:"scope"`
	}
	if err := json.Unmarshal([]byte(summary), &s); err != nil || s.DryRun {
		return run, false
	}
	if !s.AsOf.IsZero() && s.AsOf.Before(started) {
		run.readTo = s.AsOf
	}
	run.scope = s.Scope
	return run, true
}

// covers reports whether the run read every feed the session's claim rows may be
// of, as its source configuration stands: the feed was in the run's scope, and
// was last saved before the time the run read to. In each claim table holding its
// rows, those are the feeds naming the table that its deliveries are of
// (claimSetDeliveredFeedsStmt), or, where they are of none of them, every feed
// that names it: a claim table can be shared by several clients' feeds, and its
// rows do not name theirs. The session's own client is not read: a delivery can
// be registered and mapped under a client that is not its feed's and has a feed
// on the same table.
func (h claimSetHold) covers(run claimSetRun, c tableDataCandidate, delivered []string) bool {
	read := func(f claimSetFeed) bool {
		return run.readTo.After(f.saved) && run.scope.Covers(f.client, f.tableName)
	}
	for _, i := range c.claimTables {
		feeds := h.tables[i].feeds
		of := func(f claimSetFeed) bool { return slices.Contains(delivered, f.tableName) }
		known := slices.ContainsFunc(feeds, of)
		for _, f := range feeds {
			if (!known || of(f)) && !read(f) {
				return false
			}
		}
	}
	return true
}

// PurgeTableData deletes the table data of the sessions registered on or before
// before and after wholeBefore, which is the session deletion's own cutoff, so
// the sessions it deletes whole are left to it. Each session is one transaction
// of db: its rows in every domain table and in process_errors are deleted, then
// its session_registry row is marked. A session with a run pending or submitted
// on it or reading it is refused, as the session deletion refuses it, and left
// unmarked. A session whose claim rows a claim-set summary may still need is
// held (claimSetHold): counted, not touched, left unmarked, and selected again
// by the next run. A session that fails is rolled back, counted and logged; it
// is selected again by the next run. The deadline and the context are checked
// before each session.
//
// In a real run (opts.DryRun false) db is the pool, and each session takes the
// session lock (LockSession) first, so it is ordered against a pipeline start
// and against a deletion of the same session. In a dry run db is the dry run's
// transaction, read after its session deletions: each session is a savepoint of
// it, no lock is taken, and the caller rolls the whole of it back.
//
// It returns an error only when it cannot read its work: the tables, the hold
// or the candidates, as on a database whose session_registry has no
// table_data_purged_at yet.
func PurgeTableData(ctx context.Context, db TxBeginner, before, wholeBefore time.Time, opts Options) (TableDataReport, error) {
	report := newTableDataReport()
	hold, err := readClaimSetHold(ctx, db)
	if err != nil {
		return report, err
	}
	rows, err := db.Query(ctx, tableDataCandidatesStmt(hold.tablesExpr()), before, wholeBefore)
	if err != nil {
		return report, fmt.Errorf("while reading the sessions whose table data is due: %w", err)
	}
	cands, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (tableDataCandidate, error) {
		var c tableDataCandidate
		err := row.Scan(&c.id, &c.loaded, &c.claimTables)
		return c, err
	})
	if err != nil {
		return report, fmt.Errorf("while reading the sessions whose table data is due: %w", err)
	}
	held, err := hold.held(ctx, db, cands)
	if err != nil {
		return report, err
	}
	report.Candidates = len(cands)
	var ids []string
	for _, c := range cands {
		if held[c.id] {
			report.Held++
			report.HeldSessions = append(report.HeldSessions, c.id)
		} else {
			ids = append(ids, c.id)
		}
	}
	if len(ids) == 0 {
		return report, nil
	}
	all, err := resolveTables(ctx, db)
	if err != nil {
		return report, err
	}
	var tables []table
	for _, t := range all {
		if t.domain || t.name == ProcessErrorsTable {
			tables = append(tables, t)
		}
	}
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			report.NotReached += len(ids) - i
			return report, err
		}
		if !opts.Deadline.IsZero() && !time.Now().Before(opts.Deadline) {
			report.NotReached += len(ids) - i
			log.Printf("sessionpurge: deadline %s passed, the table data of %d sessions is left for the next run",
				opts.Deadline.Format(time.RFC3339), len(ids)-i)
			break
		}
		res, err := purgeSessionTableData(ctx, db, id, tables, !opts.DryRun)
		switch {
		case errors.Is(err, errDryRunBroken):
			report.NotReached += len(ids) - i
			return report, err
		case err != nil:
			report.Failed++
			report.FailedSessions = append(report.FailedSessions, id)
			report.FailedErrors[id] = err.Error()
			log.Printf("sessionpurge: the table data of session %s failed to delete and was rolled back: %v", id, err)
		case res.held:
			report.Skipped++
		case res.refused:
			report.Refused++
			report.RefusedSessions = append(report.RefusedSessions, id)
		default:
			report.Done++
			for name, n := range res.rows {
				report.Rows[name] += n
			}
		}
	}
	return report, nil
}

// purgeSessionTableData does one session's table-data purge in a transaction
// (or savepoint) of db, committed (or released) when the session is done and
// rolled back otherwise. With lock, the session lock is taken first.
func purgeSessionTableData(ctx context.Context, db TxBeginner, id string, tables []table, lock bool) (res result, err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		if !lock {
			return res, fmt.Errorf("%w: savepoint: %v", errDryRunBroken, err)
		}
		return res, err
	}
	done := false
	defer func() {
		if done {
			return
		}
		if rbErr := tx.Rollback(context.Background()); rbErr != nil && !lock {
			err = fmt.Errorf("%w: rolling back to the savepoint after %v: %v", errDryRunBroken, err, rbErr)
		}
	}()
	res, err = tableDataRows(ctx, tx, id, tables, lock)
	if err != nil || res.held || res.refused {
		return res, err
	}
	if err = tx.Commit(ctx); err != nil {
		if !lock {
			return res, fmt.Errorf("%w: releasing the savepoint: %v", errDryRunBroken, err)
		}
		return res, fmt.Errorf("while committing: %w", err)
	}
	done = true
	return res, nil
}

// tableDataRows does the work of purgeSessionTableData in tx.
func tableDataRows(ctx context.Context, tx pgx.Tx, id string, tables []table, lock bool) (res result, err error) {
	if lock {
		if err = LockSession(ctx, tx, id); err != nil {
			return res, err
		}
	}
	// Read again under the lock: a deletion that ran meanwhile removed the
	// registration, queued one, or another purge marked it.
	var due bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.session_registry sr
		WHERE sr.session_id = $1 AND sr.table_data_purged_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM jetsapi.session_deletion d
				WHERE d.session_id = sr.session_id AND d.status <> 'done'))`, id).Scan(&due)
	if err != nil {
		return res, fmt.Errorf("while reading the session's registration: %w", err)
	}
	if !due {
		res.held = true
		return res, nil
	}
	var active bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM jetsapi.pipeline_execution_status
		WHERE `+activeRunWhere("$1")+`)`, id).Scan(&active)
	if err != nil {
		return res, fmt.Errorf("while checking for an active run: %w", err)
	}
	if active {
		res.refused = true
		return res, nil
	}
	res.rows = map[string]int64{}
	for _, t := range tables {
		tag, err := tx.Exec(ctx, "DELETE FROM "+t.ident+" WHERE "+pgx.Identifier{t.column}.Sanitize()+" = $1", id)
		if err != nil {
			return res, fmt.Errorf("on %s: %w", t.name, err)
		}
		res.rows[t.name] += tag.RowsAffected()
	}
	if _, err = tx.Exec(ctx, `UPDATE jetsapi.session_registry SET table_data_purged_at = now()
		WHERE session_id = $1`, id); err != nil {
		return res, fmt.Errorf("while marking the session's table data purged: %w", err)
	}
	return res, nil
}
