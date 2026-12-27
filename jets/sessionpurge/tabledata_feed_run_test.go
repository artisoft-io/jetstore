package sessionpurge

// The hold of the table-data purge against feed_detect itself: the runs here
// are the feed process over the feed fixture's claims, and the purge reads the
// summary each records. The property every test checks is one: the purge deletes
// no claims a later run would still have summarised (unsummarised).

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// feedRunDB is a database holding the feed fixture with its claims under the
// sessions of the pipeline runs that read the registrations, each such session
// registered as a status update registers it, one hour after its delivery
// arrived, and with the agentic layer's tables. Every source configuration was
// saved before the first delivery.
func feedRunDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := purgetest.DB(t, testDB)
	if _, err := feedfixture.InstallUnderPipelineRuns(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := audit.InstallSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET last_update = '2020-01-01'`)
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status
		SET last_update = to_timestamp(input_session_id::bigint / 1000.0) + interval '1 hour'`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.session_registry
		(session_id, source_type, client, source_period_key, month_period, week_period, day_period, last_update)
		SELECT pe.session_id, 'domain_table', pe.client, 1, 313, 1357, 9497, pe.last_update
		FROM jetsapi.pipeline_execution_status pe`)
	for _, f := range feedfixture.Feeds() {
		if f.ClaimTable != "" { // the run's output, which makes it a domain table the purge deletes from
			purgetest.Exec(t, pool, `INSERT INTO jetsapi.input_registry
				(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
				VALUES ($1, 'ObjectA', 'k', 1, $2, 'domain_table', $2, 'system')`, f.Client, f.ClaimTable)
		}
	}
	return pool
}

// runFeedDetect does what feed_detect does in a window ending at asOf, for the
// clients named or all, and records the run ok as started at started.
func runFeedDetect(t *testing.T, pool *pgxpool.Pool, ref string, asOf, started time.Time, clients ...string) observe.FeedProcessResult {
	t.Helper()
	res := feedProcess(t, pool, asOf, clients...)
	w, err := observe.WriteFeedProcess(ctx, pool, res)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(res.Summary(false, w))
	if err != nil {
		t.Fatal(err)
	}
	runWithSummary(t, pool, ref, started, string(doc))
	return res
}

func feedProcess(t *testing.T, pool *pgxpool.Pool, asOf time.Time, clients ...string) observe.FeedProcessResult {
	t.Helper()
	o := observe.DefaultFeedProcessOptions(asOf)
	o.Since, o.LateWithin = asOf.Add(-26*time.Hour), 30*24*time.Hour
	feeds, err := observe.ReadFeedProcessFeeds(ctx, pool, clients, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := observe.RunFeedProcess(ctx, pool, feeds, o)
	if err != nil {
		t.Fatal(err)
	}
	if err = res.Err(); err != nil {
		t.Fatal(err)
	}
	return res
}

// unsummarised are the sessions an unlimited run would summarise now, sorted.
func unsummarised(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	var ids []string
	for _, s := range feedProcess(t, pool, feedfixture.Clock).Summaries {
		ids = append(ids, s.SessionID)
	}
	slices.Sort(ids)
	return ids
}

// purgeAll runs the table-data purge over every session and returns the ones it
// held, sorted, having checked that it held everything unsummarised.
func purgeAll(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	wanted := unsummarised(t, pool)
	report, err := PurgeTableData(ctx, pool, time.Now(), time.Unix(0, 0), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Done+report.Held != report.Candidates || report.Candidates == 0 {
		t.Errorf("report %+v; want every candidate held or done", report)
	}
	slices.Sort(report.HeldSessions)
	lost := 0
	for _, id := range wanted {
		if _, held := slices.BinarySearch(report.HeldSessions, id); !held {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("the purge deleted the claims of %d sessions of the %d the next run would have summarised", lost, len(wanted))
	}
	return report.HeldSessions
}

// A run given an -as-of in the past read the deliveries registered by then and
// no later one, so it releases those alone, though it started after them all.
// The next daily run releases the rest, whether or not it summarised them.
func TestTableDataPurgeAfterARunAsOfThePast(t *testing.T) {
	pool := feedRunDB(t)
	all := unsummarised(t, pool)
	asOf := feedfixture.Clock.AddDate(0, 0, -45)
	res := runFeedDetect(t, pool, "past", asOf, feedfixture.Clock.Add(time.Hour))
	left := unsummarised(t, pool)
	if len(res.Summaries) == 0 || len(left) == 0 || len(res.Summaries)+len(left) != len(all) {
		t.Fatalf("the past run summarised %d of %d and left %d; the test needs some of each", len(res.Summaries), len(all), len(left))
	}
	if held := purgeAll(t, pool); len(held) < len(left) {
		t.Errorf("%d sessions held, want the %d the past run did not read at least", len(held), len(left))
	}
	runFeedDetect(t, pool, "daily", feedfixture.Clock.AddDate(0, 0, 1), feedfixture.Clock.AddDate(0, 0, 1).Add(time.Second))
	if held := purgeAll(t, pool); len(held) != 0 {
		t.Errorf("%v held after the daily run, want none", held)
	}
}

// A delivery is of the feed its registration names by table_name, whatever
// client it is registered and mapped under. Where that client has a feed of its
// own on the same claim table, a run limited to the client reads that feed and
// not the delivery's, and does not release it.
func TestTableDataPurgeAfterARunOfAnotherClient(t *testing.T) {
	pool := feedRunDB(t)
	feed, _ := feedfixture.FeedByTable(feedfixture.SiblingIncremental)
	// client_x has a feed on the same claim table, and the deliveries of feed
	// were registered and mapped under it.
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.source_config (object_type, client, org, table_name, domain_keys,
			input_format, is_cumulative, user_email, feed_profile_json, last_update)
		SELECT object_type, 'client_x', org, 'feed_x', domain_keys, input_format, is_cumulative, user_email, feed_profile_json, last_update
		FROM jetsapi.source_config WHERE table_name = $1`, feed.TableName)
	var want []string
	for _, d := range feed.Deliveries {
		s := feedfixture.RunSessionOf(d.SessionID)
		want = append(want, s)
		purgetest.Exec(t, pool, `UPDATE jetsapi.input_registry SET client = 'client_x' WHERE session_id = $1`, d.SessionID)
		purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET client = 'client_x' WHERE session_id = $1`, s)
		purgetest.Exec(t, pool, `UPDATE jetsapi.session_registry SET client = 'client_x' WHERE session_id = $1`, s)
	}
	slices.Sort(want)
	runFeedDetect(t, pool, "client_x", feedfixture.Clock, feedfixture.Clock.Add(time.Second), "client_x")
	held := purgeAll(t, pool)
	for _, id := range want {
		if !slices.Contains(held, id) {
			t.Errorf("%s was released by a run that did not read its feed", id)
		}
	}
	// The run of the feed's own client releases them, and only that client's.
	runFeedDetect(t, pool, "own", feedfixture.Clock, feedfixture.Clock.Add(time.Second), feed.Client)
	for _, id := range purgeAll(t, pool) {
		if slices.Contains(want, id) {
			t.Errorf("%s is held after its feed's client's run", id)
		}
	}
}

// Claims a failed run loaded are judged by feed_detect and never summarised:
// the run's status is final once its session is registered, and running it again
// is another session. So a run releases them, and the summary of the delivery is
// the resubmitted run's, whose claims are held until it is written.
func TestTableDataPurgeReleasesTheClaimsOfAFailedRun(t *testing.T) {
	pool := feedRunDB(t)
	feed, _ := feedfixture.FeedByTable(feedfixture.SiblingIncremental)
	d := feed.Deliveries[len(feed.Deliveries)-1]
	failed := feedfixture.RunSessionOf(d.SessionID)
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET status = 'failed' WHERE session_id = $1`, failed)
	asOf := d.Registered.Add(2 * time.Hour)
	res := runFeedDetect(t, pool, "first", asOf, asOf.Add(time.Second))
	judged := slices.ContainsFunc(res.ClaimSets, func(v observe.ClaimSetVerdict) bool {
		return v.SessionID == d.SessionID && v.Aggregates != nil && v.Aggregates.ClaimSession != nil &&
			*v.Aggregates.ClaimSession == failed
	})
	if !judged {
		t.Fatal("the failed run's claims were not judged; the test does not hold what it means to")
	}
	if slices.Contains(unsummarised(t, pool), failed) {
		t.Fatal("a run would summarise a failed run's claims, so the purge must hold them")
	}

	// Resubmitted: the same run in another session, completed after the first run.
	again := failed + "-again"
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, client, process_name, main_object_type, input_session_id, session_id, source_period_key,
		 status, user_email, last_update)
		SELECT pipeline_config_key, client, process_name, main_object_type, input_session_id, $2, source_period_key,
		 'completed', user_email, $3::timestamptz FROM jetsapi.pipeline_execution_status WHERE session_id = $1`,
		failed, again, asOf.Add(time.Hour))
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.session_registry
		(session_id, source_type, client, source_period_key, month_period, week_period, day_period, last_update)
		VALUES ($1, 'domain_table', $2, 1, 313, 1357, 9497, $3::timestamptz)`, again, feed.Client, asOf.Add(time.Hour))
	table := pgx.Identifier{"public", feed.ClaimTable}.Sanitize()
	copyClaims(t, pool, table, failed, again)

	held := purgeAll(t, pool)
	if slices.Contains(held, failed) {
		t.Error("the failed run's claims are held; no summary can come from them")
	}
	if !slices.Contains(held, again) {
		t.Error("the resubmitted run's claims are not held before a run summarised them")
	}
	res = runFeedDetect(t, pool, "second", asOf.AddDate(0, 0, 1), asOf.AddDate(0, 0, 1).Add(time.Second))
	if !slices.ContainsFunc(res.Summaries, func(s observe.ClaimSetSummary) bool {
		return s.DeliverySessionID == d.SessionID && s.SessionID == again
	}) {
		t.Error("the delivery's summary was not written from the resubmitted run's claims")
	}
}

// copyClaims copies the rows of session from in table to session to.
func copyClaims(t *testing.T, pool *pgxpool.Pool, table, from, to string) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO `+table+` SELECT (r).* FROM (
		SELECT jsonb_populate_record(NULL::`+table+`, to_jsonb(x) || jsonb_build_object('session_id', $2::text)) AS r
		FROM `+table+` x WHERE x.session_id = $1) y`, from, to)
}

// A session can hold several runs, and it is registered when the first of them
// ends. Claims another run of it loaded after a feed_detect run are held from
// that run, which did not read them.
func TestTableDataPurgeHoldsWhatALaterRunOfTheSessionLoaded(t *testing.T) {
	pool := feedRunDB(t)
	feed, _ := feedfixture.FeedByTable(feedfixture.SiblingIncremental)
	d := feed.Deliveries[len(feed.Deliveries)-1]
	id := feedfixture.RunSessionOf(d.SessionID)
	table := pgx.Identifier{"public", feed.ClaimTable}.Sanitize()
	// The session's first run ended and wrote no claims; the second, still
	// running, is the one that loads them.
	copyClaims(t, pool, table, id, "loading")
	purgetest.Exec(t, pool, `DELETE FROM `+table+` WHERE session_id = $1`, id)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, client, process_name, main_object_type, input_session_id, session_id, source_period_key,
		 status, user_email, last_update)
		SELECT 7, client, process_name, main_object_type, input_session_id, session_id, source_period_key,
		 'submitted', user_email, last_update FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, id)
	asOf := d.Registered.Add(2 * time.Hour)
	runFeedDetect(t, pool, "while running", asOf, asOf.Add(time.Second))
	purgetest.Exec(t, pool, `UPDATE `+table+` SET session_id = $1 WHERE session_id = 'loading'`, id)
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET status = 'completed', last_update = $2::timestamptz
		WHERE session_id = $1 AND pipeline_config_key = 7`, id, asOf.Add(time.Hour))
	if !slices.Contains(unsummarised(t, pool), id) {
		t.Fatal("the next run would not summarise the session; the test does not hold what it means to")
	}
	if held := purgeAll(t, pool); !slices.Contains(held, id) {
		t.Error("the claims the second run loaded were released by a run that did not read them")
	}
	runFeedDetect(t, pool, "after", asOf.AddDate(0, 0, 1), asOf.AddDate(0, 0, 1).Add(time.Second))
	if held := purgeAll(t, pool); slices.Contains(held, id) {
		t.Error("the session is held after a run that read it")
	}
}

// A run made while a feed had no profile read none of its claims. Once the feed
// is given one, the next run summarises every delivery still in the database, so
// the claims are held from the earlier run until then, and no other feed's are.
func TestTableDataPurgeHoldsAFeedGivenItsProfileAfterTheRun(t *testing.T) {
	pool := feedRunDB(t)
	feed, _ := feedfixture.FeedByTable(feedfixture.SiblingIncremental)
	purgetest.Exec(t, pool, `CREATE TABLE public.declared AS SELECT feed_profile_json AS profile
		FROM jetsapi.source_config WHERE table_name = $1`, feed.TableName)
	purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET feed_profile_json = NULL WHERE table_name = $1`, feed.TableName)
	at := feedfixture.Clock
	runFeedDetect(t, pool, "before", at, at.Add(time.Second))
	purgetest.Exec(t, pool, `UPDATE jetsapi.source_config SET feed_profile_json = (SELECT profile FROM public.declared),
		last_update = $2::timestamptz WHERE table_name = $1`, feed.TableName, at.Add(time.Hour))
	var want []string
	for _, d := range feed.Deliveries {
		want = append(want, feedfixture.RunSessionOf(d.SessionID))
	}
	slices.Sort(want)
	if got := unsummarised(t, pool); !slices.Equal(got, want) {
		t.Fatalf("the next run would summarise %v, want the feed's %d", got, len(want))
	}
	if held := purgeAll(t, pool); !slices.Equal(held, want) {
		t.Errorf("%d sessions held, want the feed's %d and no other", len(held), len(want))
	}
	runFeedDetect(t, pool, "after", at.AddDate(0, 0, 1), at.AddDate(0, 0, 1).Add(time.Second))
	if held := purgeAll(t, pool); len(held) != 0 {
		t.Errorf("%v held after the next run, want none", held)
	}
}
