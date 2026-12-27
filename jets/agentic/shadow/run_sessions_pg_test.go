package shadow

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/runcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Several sessions triaged by one call (RunSessions), against a real Postgres.

// rowsAt reads the rows of a query as text, sorted.
func rowsAt(t *testing.T, pool *pgxpool.Pool, q string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// Triaging the sessions together leaves every feed incident as triaging them
// one at a time in the order selected does, to the row: the incidents at the
// delivery loci, their transitions and hypotheses, and the feed joins. Here the
// order selected decides two incidents (two findings detected after a verdict),
// and every delivery is a failed run as well, whose own incident is on the
// first run in the one case and on the last in the other.
func TestRunSessionsLeavesFeedIncidentsAsTheyAre(t *testing.T) {
	ctx := context.Background()
	verdictAt := feedfixture.Clock.Add(time.Hour)
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	last := ws[len(ws)-1]
	judged := IncidentIdFor(ws[0], departs)

	type outcome struct {
		feed      [][]string
		run       []string
		sessions  []string
		proposals []string
	}
	triaged := func(t *testing.T, name string, together bool) outcome {
		pool := detectedFixture(t, name)
		w := testWriter()
		w.Now = func() time.Time { return feedfixture.Clock }
		all := func() []string {
			t.Helper()
			sel, err := SelectSessions(ctx, pool, feedfixture.Clock.Add(-400*24*time.Hour), "", "", 1000, false, true)
			if err != nil {
				t.Fatal(err)
			}
			if together {
				var finished []string
				if err := w.RunSessions(ctx, pool, sel.Sessions, func(r *SessionResult) {
					finished = append(finished, r.SessionId)
				}); err != nil {
					t.Fatal(err)
				}
				want := slices.Clone(sel.Sessions)
				slices.Sort(want)
				slices.Sort(finished)
				if !slices.Equal(finished, want) {
					t.Errorf("finished %v, want each of %v once", finished, want)
				}
				return sel.Sessions
			}
			for _, s := range sel.Sessions {
				run(t, pool, &w, s)
			}
			return sel.Sessions
		}
		all()
		if _, err := audit.RecordIncidentTransition(ctx, pool, &audit.IncidentTransition{
			IncidentEventId: "ie_person_benign", IncidentRef: judged,
			FromStatus: audit.IncidentDiagnosed, ToStatus: audit.IncidentSuppressedAsBenign,
			Actor: "reviewer@example.com", ActorKind: audit.ActorHuman, TransitionedAt: verdictAt,
			Rationale: "the repeat is expected",
		}); err != nil {
			t.Fatal(err)
		}
		base := departsAnomalyOn(t, pool, last)
		plantAfter(t, pool, base, last, 1000, verdictAt.Add(time.Minute), "after")
		plantAfter(t, pool, base, last, 2000, verdictAt.Add(2*time.Minute), "later")
		// Every delivery with a finding is a failed run too, one a day.
		for i, s := range rowsAt(t, pool, `SELECT DISTINCT anomaly_session_id FROM jetsapi.anomaly`) {
			start := feedfixture.Clock.Add(time.Duration(i-300) * 24 * time.Hour)
			k := header(t, pool, "client2", "loader", "claims", s, "failed", start)
			workerRow(t, pool, k, "client2", "loader", s, "reducing01", 0, "failed", 1000, 0, "boom", start)
		}
		w.Now = func() time.Time { return verdictAt.Add(time.Hour) }
		out := outcome{sessions: all()}
		drafts, err := w.DraftFeedProposals(ctx, pool, out.sessions)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range drafts.Drafts {
			out.proposals = append(out.proposals, d.Proposal.ProposalId+" "+d.Proposal.TriggerRef)
		}
		for _, q := range []string{
			`SELECT row_to_json(i)::text FROM jetsapi.incident i WHERE incident_locus = ANY($1)`,
			`SELECT row_to_json(e)::text FROM jetsapi.incident_event e JOIN jetsapi.incident i
			     ON i.incident_id = e.event_incident_ref WHERE incident_locus = ANY($1)`,
			`SELECT row_to_json(h)::text FROM jetsapi.hypothesis h WHERE hypothesis_locus = ANY($1)`,
			`SELECT row_to_json(j)::text FROM jetsapi.incident_join j WHERE locus = ANY($1)`,
		} {
			out.feed = append(out.feed, rowsAt(t, pool, q, triage.DeliveryLoci))
		}
		out.run = incidentsAt(t, pool, triage.LocusWorkerFailed, "")
		return out
	}
	one := triaged(t, "shadow_sessions_one", false)
	all := triaged(t, "shadow_sessions_all", true)
	if len(one.feed[0]) != 10 || len(one.proposals) == 0 {
		t.Errorf("%d feed incidents and %d proposals; want the fixture's 8 and one on each delivery after the "+
			"verdict, and a proposal", len(one.feed[0]), len(one.proposals))
	}
	for i, what := range []string{"incidents", "transitions", "hypotheses", "joins"} {
		if len(one.feed[i]) == 0 || !slices.Equal(one.feed[i], all.feed[i]) {
			t.Errorf("the feed %s differ:\none at a time:\n%s\ntogether:\n%s", what, strings.Join(one.feed[i], "\n"),
				strings.Join(all.feed[i], "\n"))
		}
	}
	if !slices.Equal(one.sessions, all.sessions) || !slices.Equal(one.proposals, all.proposals) {
		t.Errorf("the selections or the proposals differ: %v and %v", one.proposals, all.proposals)
	}
	if first := IncidentIdFor(all.sessions[len(all.sessions)-1], triage.LocusWorkerFailed); !slices.Equal(all.run,
		[]string{first}) || slices.Equal(one.run, all.run) {
		t.Errorf("the runs' incident is %v together and %v one at a time; want it on the first run, %s, together only",
			all.run, one.run, first)
	}
}

// A run selected for its feed anomaly alone, which started before the window,
// is a run all the same: it takes its place among the runs selected.
func TestRunSessionsOrdersARunSelectedForItsDelivery(t *testing.T) {
	pool := runConditionDB(t, "shadow_sessions_order")
	w := testWriter()
	// The first two started together, so their session ids order them.
	for s, hours := range map[string]float64{"run-01": 1, "run-02": 1, "run-03": 2} {
		plantRun(t, pool, s, hours, true, 0, 1)
	}
	var finished []string
	if err := w.RunSessions(context.Background(), pool, []string{"run-03", "run-02", "not-a-run", "run-01"},
		func(r *SessionResult) { finished = append(finished, r.SessionId) }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"run-01", "run-02", "run-03", "not-a-run"}; !slices.Equal(finished, want) {
		t.Errorf("finished in the order %v, want %v", finished, want)
	}
	for locus, code := range map[string]string{triage.LocusWorkerFailed: "",
		triage.LocusPerRecordFailuresReported: codeMapping} {
		if got := incidentsAt(t, pool, locus, code); !slices.Equal(got, []string{IncidentIdForCode("run-01", locus, code)}) {
			t.Errorf("incidents at %s %v, want one, on run-01", locus, got)
		}
	}
}

// countingDB counts the statements that write jetsapi.run_finding.
type countingDB struct {
	DB
	findings int
}

func (c *countingDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "INSERT INTO jetsapi.run_finding") {
		c.findings++
	}
	return c.DB.Exec(ctx, sql, args...)
}

// A run's verdicts are stored by one statement, each once: triaging it again
// stores none, a verdict that says more replaces the one held, and one that says
// less leaves it, the counts of a code with it.
func TestARunsVerdictsAreStoredTogether(t *testing.T) {
	pool := runConditionDB(t, "shadow_run_findings")
	ctx := context.Background()
	w := testWriter()
	plantRun(t, pool, "run-01", 1, true, 1, 2)
	db := &countingDB{DB: pool}
	res, err := w.Run(ctx, db, "run-01")
	if err != nil {
		t.Fatal(err)
	}
	stored := count(t, pool, `SELECT count(*) FROM jetsapi.run_finding`)
	if res.RunFindings != stored || stored != 13 || db.findings != 1 {
		t.Errorf("%d verdicts reported, %d stored, in %d statements; want 13, the eleven run loci and two codes, in one",
			res.RunFindings, stored, db.findings)
	}
	if res = run(t, pool, &w, "run-01"); res.RunFindings != 0 {
		t.Errorf("triaging the run again stored %d verdicts, want none", res.RunFindings)
	}

	n, seven := int64(5), int64(7)
	later := fixtureNow.Add(time.Hour)
	pr := triage.LocusPerRecordFailuresReported
	got, err := storeRunFindings(ctx, pool, []runcondition.Row{
		{SessionId: "run-01", Locus: pr, ErrorCode: codeAmount, Verdict: runcondition.VerdictPresent, StoredRows: &n,
			TotalErrors: &seven, ClassifierRef: "triage@2", ClassifiedAt: later}, // held quiet
		{SessionId: "run-01", Locus: pr, ErrorCode: codeMapping, Verdict: runcondition.VerdictQuiet, StoredRows: &n,
			ClassifierRef: "triage@2", ClassifiedAt: later}, // held present
		{SessionId: "run-01", Locus: triage.LocusWorkerFailed, Verdict: runcondition.VerdictNotEvaluable,
			ClassifierRef: "triage@2", ClassifiedAt: later}, // held present
	})
	if err != nil || got != 1 {
		t.Errorf("%d verdicts upgraded (%v), want 1", got, err)
	}
	want := []string{
		pr + "/" + codeAmount + "/present/5/7",
		pr + "/" + codeMapping + "/present/2/-",
		triage.LocusWorkerFailed + "//present/-/-",
	}
	slices.Sort(want)
	if held := rowsAt(t, pool, `SELECT concat_ws('/', locus, error_code, verdict, coalesce(stored_rows::text, '-'),
		coalesce(total_errors::text, '-')) FROM jetsapi.run_finding WHERE error_code <> '' OR locus = $1`,
		triage.LocusWorkerFailed); !slices.Equal(held, want) {
		t.Errorf("held %v, want %v", held, want)
	}
}
