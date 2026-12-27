package shadow

// The record of joins (jetsapi.incident_join): what a triage writes in it, that
// a second one keeps the first time, and that nothing decides anything by it.

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/feedcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/retention"
	"github.com/artisoft-io/jetstore/jets/agentic/runcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/jackc/pgx/v5/pgxpool"
)

type joinRow struct {
	Incident, Session, Locus string
	At                       time.Time
	Dated                    time.Time
}

func (j joinRow) String() string {
	return fmt.Sprintf("%s <- %s at %s, joined %s, dated %s", j.Incident, j.Session, j.Locus,
		j.At.UTC().Format(time.RFC3339), j.Dated.UTC().Format(time.RFC3339))
}

// readJoins reads the record, by incident, session and locus; "" reads every
// session's.
func readJoins(t *testing.T, pool *pgxpool.Pool, session string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT incident_ref, session_id, locus, joined_at, finding_dated_at
		FROM jetsapi.incident_join WHERE $1 = '' OR session_id = $1 ORDER BY 1, 2, 3`, session)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var j joinRow
		if err := rows.Scan(&j.Incident, &j.Session, &j.Locus, &j.At, &j.Dated); err != nil {
			t.Fatal(err)
		}
		out = append(out, j.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func at(when time.Time) func() time.Time { return func() time.Time { return when } }

// Every feed finding joined is recorded once, with the time triage joined it and
// the date the finding carries, and the delivery the incident is written on is
// not. A dry run records none, and a later run keeps the rows as they are.
func TestAFeedJoinIsRecordedOnceWithItsFirstTime(t *testing.T) {
	pool := detectedFixture(t, "shadow_join_feed")
	ctx := context.Background()
	w := testWriter()

	w.DryRun = true
	w.Now = at(feedfixture.Clock)
	triageAll(t, pool, &w)
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.incident_join`); n != 0 {
		t.Errorf("the dry run recorded %d joins", n)
	}

	w = testWriter()
	// The fixture's findings are dated at its clock; triage runs six hours on.
	first := feedfixture.Clock.Add(6 * time.Hour)
	w.Now = at(first)
	sessions, err := RecentFeedSessions(ctx, pool, feedfixture.Clock.Add(-time.Hour), "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	joined, recorded := 0, 0
	for _, s := range sessions {
		res := run(t, pool, &w, s)
		joined += len(res.Grouped)
		recorded += res.JoinsRecorded
		if len(res.JoinsNotRecorded) != 0 {
			t.Errorf("%s: %v", s, res.JoinsNotRecorded)
		}
	}
	all := readJoins(t, pool, "")
	if joined == 0 || recorded != joined || len(all) != joined {
		t.Errorf("%d findings joined, %d counted as recorded, %d rows; want the three equal", joined, recorded, len(all))
	}

	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	inc := IncidentIdFor(ws[0], departs)
	if got := readJoins(t, pool, ws[0]); len(got) != 0 {
		t.Errorf("the delivery the incident is written on has a join: %v", got)
	}
	for _, s := range ws[1:] {
		dated := departsAnomalyOn(t, pool, s).DetectedAt
		if !dated.Before(first) {
			t.Fatalf("the finding on %s is dated %s, not before the triage; the two times would not be told apart", s, dated)
		}
		want := []string{joinRow{inc, s, departs, first, dated}.String()}
		if got := readJoins(t, pool, s); !slices.Equal(got, want) {
			t.Errorf("the record of %s is %v, want %v", s, got, want)
		}
	}

	w.Now = at(first.Add(24 * time.Hour))
	for _, s := range sessions {
		if res := run(t, pool, &w, s); res.JoinsRecorded != 0 {
			t.Errorf("triaging %s again recorded %d joins", s, res.JoinsRecorded)
		}
	}
	if again := readJoins(t, pool, ""); !slices.Equal(again, all) {
		t.Errorf("the second triage changed the record:\n%s\nwas\n%s", strings.Join(again, "\n"), strings.Join(all, "\n"))
	}

	// A dry run whose findings join incidents that are there records none either.
	if _, err := pool.Exec(ctx, `DELETE FROM jetsapi.incident_join`); err != nil {
		t.Fatal(err)
	}
	w.DryRun = true
	if res := run(t, pool, &w, ws[1]); !grouped(res, inc) || res.JoinsRecorded != 0 || len(readJoins(t, pool, "")) != 0 {
		t.Errorf("the dry run joined %v, counted %d recorded and left %v", res.Grouped, res.JoinsRecorded, readJoins(t, pool, ""))
	}
}

// A run's joins, one per key: a run triaged before its condition's first raises
// that incident and joins it; two codes of one run join two incidents. When a
// later triage places the same finding on another incident, that join is
// recorded too, and the first is kept.
func TestARunJoinIsRecordedPerIncident(t *testing.T) {
	pool := runConditionDB(t, "shadow_join_run")
	wf, pr := triage.LocusWorkerFailed, triage.LocusPerRecordFailuresReported
	w := testWriter()
	t1 := fixtureNow
	for i, s := range []string{"run-01", "run-02", "run-03"} {
		plantRun(t, pool, s, float64(i+1), true, 3, 1)
	}
	// run-01 is a member of its conditions only once its verdicts are stored, so it
	// is triaged and its incidents deleted: the state a later run raises them from.
	w.Now = at(t1)
	run(t, pool, &w, "run-01")
	for _, table := range []string{"incident", "incident_event", "hypothesis"} {
		if _, err := pool.Exec(context.Background(), "DELETE FROM jetsapi."+table); err != nil {
			t.Fatal(err)
		}
	}
	res := run(t, pool, &w, "run-03")
	i1 := IncidentIdFor("run-01", wf)
	if !slices.Contains(atKeys(res.Written), i1) || !grouped(res, i1) {
		t.Fatalf("run-03 wrote %v and joined %v; want it to raise and join %s", res.Written, res.Grouped, i1)
	}
	want := []string{
		joinRow{i1, "run-03", wf, t1, t1}.String(),
		joinRow{IncidentIdForCode("run-01", pr, codeAmount), "run-03", pr, t1, t1}.String(),
		joinRow{IncidentIdForCode("run-01", pr, codeMapping), "run-03", pr, t1, t1}.String(),
	}
	slices.Sort(want)
	atKey := func(session string) (out []string) {
		for _, j := range readJoins(t, pool, session) {
			if strings.Contains(j, wf) || strings.Contains(j, pr) {
				out = append(out, j)
			}
		}
		slices.Sort(out)
		return out
	}
	if got := atKey("run-03"); !slices.Equal(got, want) {
		t.Errorf("run-03's joins are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := readJoins(t, pool, "run-01"); len(got) != 0 {
		t.Errorf("the run the incidents are written on has joins: %v", got)
	}

	// A person judges the worker incident; run-02, between the two, is triaged
	// only then, so its finding is new evidence with an incident of its own, and
	// run-03's nearest incident is now that one.
	planted{t, pool}.event("e1", i1, audit.IncidentSuppressedAsBenign, audit.ActorHuman, t1.Add(time.Hour))
	w.Now = at(t1.Add(2 * time.Hour))
	i2 := IncidentIdFor("run-02", wf)
	if res = run(t, pool, &w, "run-02"); !slices.Contains(atKeys(res.Written), i2) {
		t.Fatalf("run-02, found after the verdict, wrote %v; want %s", res.Written, i2)
	}
	t3 := t1.Add(3 * time.Hour)
	w.Now = at(t3)
	if res = run(t, pool, &w, "run-03"); !grouped(res, i2) || res.JoinsRecorded != 1 {
		t.Fatalf("run-03 joined %v, recording %d; want it placed on %s, one new join", res.Grouped, res.JoinsRecorded, i2)
	}
	want = append(want, joinRow{i2, "run-03", wf, t3, t1}.String())
	slices.Sort(want)
	if got := atKey("run-03"); !slices.Equal(got, want) {
		t.Errorf("run-03's joins are\n%s\nwant both the first and the later:\n%s", strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
}

// A join that cannot be recorded is still a join: the triage goes on, says so,
// and one after the table is there records it, at its own time.
func TestAJoinThatCannotBeRecordedStopsNothing(t *testing.T) {
	pool := runConditionDB(t, "shadow_join_failed")
	ctx := context.Background()
	wf := triage.LocusWorkerFailed
	if _, err := pool.Exec(ctx, `DROP TABLE jetsapi.incident_join`); err != nil {
		t.Fatal(err)
	}
	for i, s := range []string{"run-01", "run-02"} {
		plantRun(t, pool, s, float64(i+1), true, 0, 0)
	}
	w := testWriter()
	run(t, pool, &w, "run-01")
	res := run(t, pool, &w, "run-02")
	inc := IncidentIdFor("run-01", wf)
	if !grouped(res, inc) || res.JoinsRecorded != 0 || len(res.JoinsNotRecorded) != len(res.Grouped) ||
		!strings.Contains(strings.Join(res.JoinsNotRecorded, "\n"), wf+" (into "+inc+")") {
		t.Errorf("joined %v, recorded %d, not recorded %v; want every join made and reported as not recorded",
			res.Grouped, res.JoinsRecorded, res.JoinsNotRecorded)
	}
	if err := audit.InstallSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	later := fixtureNow.Add(time.Hour)
	w.Now = at(later)
	if res = run(t, pool, &w, "run-02"); len(res.JoinsNotRecorded) != 0 || res.JoinsRecorded != len(res.Grouped) {
		t.Errorf("after the install: recorded %d of %v, not recorded %v", res.JoinsRecorded, res.Grouped,
			res.JoinsNotRecorded)
	}
	if got, want := readJoins(t, pool, "run-02"), (joinRow{inc, "run-02", wf, later, fixtureNow}).String(); !slices.Contains(got, want) {
		t.Errorf("the record is %v, want %s in it", got, want)
	}
}

// A join of an incident the retention sweep has deleted meanwhile is not left
// behind with no incident to go with.
func TestAJoinToADeletedIncidentIsNotRecorded(t *testing.T) {
	pool := freshDB(t, "shadow_join_gone", nil, true)
	recorded, err := recordJoin(context.Background(), pool, "inc_gone_worker_failed", "s1", triage.LocusWorkerFailed,
		fixtureNow, fixtureNow)
	if err != nil || recorded {
		t.Errorf("recorded %v, %v; want nothing recorded and no error", recorded, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM jetsapi.incident_join`); n != 0 {
		t.Errorf("%d rows for an incident that does not exist", n)
	}
}

// The record goes with the finding's session, and with the incident.
func TestTheJoinRecordGoesWithItsSessionAndItsIncident(t *testing.T) {
	tables := slices.Concat(runConditionTables, purgeTables, []string{"input_registry"})
	pool := freshDB(t, "shadow_join_purge", tables, true)
	w := testWriter()
	for i, s := range []string{"run-01", "run-02", "run-03"} {
		plantRun(t, pool, s, float64(i+1), true, 0, 0)
		run(t, pool, &w, s)
	}
	inc := IncidentIdFor("run-01", triage.LocusWorkerFailed)
	n := len(readJoins(t, pool, "run-02"))
	if n == 0 || len(readJoins(t, pool, "run-03")) != n {
		t.Fatalf("the joins are %v", readJoins(t, pool, ""))
	}
	if r := purgeSession(t, pool, "run-02", "client2", sessionpurge.ReasonUser); r.Rows["jetsapi.incident_join"] != int64(n) {
		t.Errorf("the deletion of run-02 reports %d joins, want %d", r.Rows["jetsapi.incident_join"], n)
	}
	if got := readJoins(t, pool, "run-02"); len(got) != 0 {
		t.Errorf("joins of a deleted session left: %v", got)
	}
	// The incident's own run goes: the incident stays, for run-03, and so do
	// run-03's joins to it.
	purgeSession(t, pool, "run-01", "client2", sessionpurge.ReasonRetention)
	if s := sweep(t, pool); s.Deleted != 0 || len(readJoins(t, pool, "run-03")) != n {
		t.Errorf("sweep %+v, run-03's joins %v", s, readJoins(t, pool, "run-03"))
	}
	// run-03 leaves without the purge's executor, as a triage racing a deletion
	// would leave a join behind; the incident's deletion takes it.
	deleteRun(t, pool, "run-03")
	s := sweep(t, pool)
	if !slices.Contains(s.DeletedIncidents, inc) || s.Rows[retention.IncidentJoinTable] != int64(n) {
		t.Errorf("sweep %+v, want %s deleted with run-03's %d joins", s, inc, n)
	}
	if got := readJoins(t, pool, ""); len(got) != 0 {
		t.Errorf("joins of deleted incidents left: %v", got)
	}
}

// Conditions, incidents and what the retention sweep keeps are the same whether
// the record is as triage wrote it, absent, or wrong. Each case is one database
// taken through the same history: every feed finding and three runs triaged, a
// verdict, a delivery after it, the first delivery purged, a second triage.
func TestTheJoinRecordChangesNothing(t *testing.T) {
	tables := slices.Concat(runConditionTables, purgeTables)
	ctx := context.Background()
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)

	history := func(t *testing.T, name string, disturb func(pool *pgxpool.Pool)) []string {
		pool := freshDB(t, name, tables, true)
		if _, err := feedfixture.Install(ctx, pool); err != nil {
			t.Fatal(err)
		}
		detectFeeds(t, pool)
		runs := []string{"run-01", "run-02", "run-03"}
		for i, s := range runs {
			plantRun(t, pool, s, float64(i+1), true, 0, 0)
		}
		w := testWriter()
		w.Now = at(feedfixture.Clock)
		var out []string
		note := func(what string, v any) { out = append(out, fmt.Sprintf("%s: %v", what, v)) }
		pass := func(sessions ...string) {
			for _, s := range sessions {
				res := run(t, pool, &w, s)
				note(s, fmt.Sprint(res.Written, res.AlreadyRaised, res.Grouped))
			}
		}
		disturb(pool)
		sessions, err := RecentFeedSessions(ctx, pool, feedfixture.Clock.Add(-time.Hour), "", 1000)
		if err != nil {
			t.Fatal(err)
		}
		pass(append(sessions, runs...)...)
		disturb(pool)

		verdictAt := feedfixture.Clock.Add(time.Hour)
		planted{t, pool}.event("e1", IncidentIdFor(ws[0], departs), audit.IncidentSuppressedAsBenign, audit.ActorHuman, verdictAt)
		last := ws[len(ws)-1]
		base := departsAnomalyOn(t, pool, last)
		before := plantAfter(t, pool, base, last, 1000, verdictAt.Add(-time.Minute), "before")
		after := plantAfter(t, pool, base, last, 2000, verdictAt.Add(time.Hour), "after")
		next := plantAfter(t, pool, base, last, 3000, verdictAt.Add(2*time.Hour), "next")
		w.Now = at(verdictAt.Add(3 * time.Hour))
		pass(before, after, next)
		disturb(pool)

		for _, s := range []string{ws[0], "run-01"} {
			client := weekly.Client
			if s == "run-01" {
				client = "client2"
			}
			purgeSession(t, pool, s, client, sessionpurge.ReasonRetention)
		}
		s := sweep(t, pool)
		note("sweep", fmt.Sprint(s.Candidates, s.Held, s.Deleted, s.DeletedIncidents))
		pass(ws[1], after, next, "run-02", "run-03")
		disturb(pool)

		feeds, err := feedcondition.ReadAll(ctx, pool, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range feeds {
			for i := range f.Conditions {
				c := &f.Conditions[i]
				note("condition of "+f.Feed, c.Describe())
				for _, m := range c.Members {
					p := f.Resolve(m.SessionId, c.Locus)
					note(m.SessionId+" "+c.Locus, string(p.Kind)+" "+p.Why)
				}
			}
		}
		hist, err := runcondition.Read(ctx, pool, runcondition.Key{Client: "client2", Process: "loader",
			Locus: triage.LocusWorkerFailed})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range hist.Conditions() {
			note("run condition", c.Describe())
			for _, m := range c.Members {
				p := hist.Resolve(m.SessionId)
				note(m.SessionId, string(p.Kind)+" "+p.Why)
			}
		}
		for _, table := range []string{"incident", "incident_event", "hypothesis"} {
			rows, err := pool.Query(ctx, "SELECT row_to_json(x)::text FROM jetsapi."+table+" x ORDER BY 1")
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					t.Fatal(err)
				}
				note(table, s)
				n++
			}
			rows.Close()
			if n == 0 {
				t.Errorf("no %s row, so the comparison proves nothing of it", table)
			}
		}
		return out
	}

	exec := func(pool *pgxpool.Pool, stmt string) {
		t.Helper()
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	want := history(t, "shadow_join_present", func(*pgxpool.Pool) {})
	for _, c := range []struct {
		name    string
		disturb func(pool *pgxpool.Pool)
	}{
		{"absent", func(pool *pgxpool.Pool) { exec(pool, `DROP TABLE IF EXISTS jetsapi.incident_join`) }},
		{"empty", func(pool *pgxpool.Pool) { exec(pool, `DELETE FROM jetsapi.incident_join`) }},
		// Every session with a finding on every incident but the right ones, and
		// on incidents that do not exist, at a date long past.
		{"wrong", func(pool *pgxpool.Pool) {
			exec(pool, `DELETE FROM jetsapi.incident_join`)
			exec(pool, `INSERT INTO jetsapi.incident_join
				SELECT x.id, s.id, l.locus, '1999-01-01', '1999-01-01'
				  FROM (SELECT anomaly_session_id AS id FROM jetsapi.anomaly
				        UNION SELECT session_id FROM jetsapi.pipeline_execution_status) s
				 CROSS JOIN (VALUES ('delivery_departs_profile'), ('delivery_overdue'), ('worker_failed')) l(locus)
				 CROSS JOIN LATERAL (SELECT incident_id FROM jetsapi.incident WHERE incident_locus <> l.locus
				        UNION SELECT 'inc_' || s.id || '_' || l.locus) x(id)`)
		}},
	} {
		got := history(t, "shadow_join_"+c.name, c.disturb)
		if !slices.Equal(got, want) {
			for i := range max(len(got), len(want)) {
				g, w := "(none)", "(none)"
				if i < len(got) {
					g = got[i]
				}
				if i < len(want) {
					w = want[i]
				}
				if g != w {
					t.Errorf("with the record %s, line %d is\n%s\nwith it as written\n%s", c.name, i, g, w)
					break
				}
			}
		}
	}
	t.Logf("%d lines compared", len(want))
}

// Nothing reads the record: outside the DDL, its writer and the two deletions,
// no production source names the table, the web client's included. A reader
// arriving is a change of the rule that membership is derived, and is to be
// argued for here.
func TestNothingReadsTheJoinRecord(t *testing.T) {
	root := repoRoot(t)
	table := "incident" + "_join"
	allowed := []string{
		"jets/agentic/audit/agent_audit.sql",     // the DDL
		"jets/agentic/retention/retention.go",    // deleted with the incident
		"jets/agentic/shadow/shadow.go",          // asks whether it is there
		"jets/agentic/shadow/write.go",           // writes it
		"jets/apiserver/api_purgedata.go",        // a comment
		"jets/cmds/shadow_triage/main.go",        // a comment
		"jets/sessionpurge/execute.go",           // deleted with the session
		"tools/jets_agentic/jets_agentic/ddl.py", // the DDL's source
	}
	var found []string
	for _, dir := range []string{"jets", "tools", "cdk", "jetsclient_ide"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || strings.HasPrefix(d.Name(), "dist") {
					return filepath.SkipDir
				}
				return nil
			}
			if !slices.Contains([]string{".go", ".sql", ".py", ".ts", ".tsx", ".json", ".part"}, filepath.Ext(path)) ||
				strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), table) {
				rel, _ := filepath.Rel(root, path)
				found = append(found, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(found)
	if !slices.Equal(found, allowed) {
		t.Errorf("the sources naming jetsapi.%s are %v, want %v", table, found, allowed)
	}
	b, err := os.ReadFile(filepath.Join(root, "jets/agentic/shadow/write.go"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "jetsapi."+table+"\n"); n != 1 {
		t.Errorf("write.go has %d statements on jetsapi.%s, want its one INSERT", n, table)
	}
}
