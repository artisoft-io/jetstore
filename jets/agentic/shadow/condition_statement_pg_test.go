package shadow

// A feed's conditions are read two ways: by feedcondition.ReadAll, and by one
// SQL statement for a database that can only be reached with a query. The two
// must agree, or a count taken with the statement describes a rule JetStore
// does not apply. This test holds one to the other, over the feed fixture and
// the cases planted below, and fails when either moves alone.
//
//	docker run -d --rm --name shadow-feed-pg -e POSTGRES_PASSWORD=pw -p 55892:5432 postgres:16-alpine
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:55892/postgres \
//	  go test -count=1 -run TestTheConditionStatement ./jets/agentic/shadow/
//
// testdata/feed_conditions.sql.part is the statement's condition part: the
// common table expressions from the feed anomalies (fa) to one row per
// condition (cn). It is a fragment, kept byte for byte as the statements that
// use it hold it, so a copy elsewhere can be compared with it. It starts after
// a first expression, pr, holding the time a condition is active from (d_ms).
//
// **When this test fails after a change to the reader, change the fragment
// too, and every statement that carries it.**

import (
	"context"
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/feedcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed testdata/feed_conditions.sql.part
var feedConditionsSQL string

const (
	statementHead = `WITH pr AS (SELECT CAST($1 AS bigint) AS d_ms `
	statementTail = `)
SELECT cn.feed, cn.locus, cs.fs, cs.ls, cn.n, cn.en, cn.stratum, cn.dets, cn.act, cn.jdg, COALESCE(cn.iid, ''),
       cn.ni, cn.nav,
       (SELECT string_agg(m.s, ' ' ORDER BY m.ms, m.s COLLATE "C") FROM mb m
         WHERE m.feed = cn.feed AND m.locus = cn.locus AND m.ck = cn.ck),
       COALESCE((SELECT string_agg(hv.iid, ' ' ORDER BY hv.io) FROM hv
         WHERE hv.feed = cn.feed AND hv.locus = cn.locus AND hv.ck = cn.ck), '')
  FROM cn JOIN cs ON cs.feed = cn.feed AND cs.locus = cn.locus AND cs.ck = cn.ck`
)

// statementRow is one condition, as either side reads it.
type statementRow struct {
	Feed, Locus, First, Last string
	Members                  int
	End                      string
	// Stratum is the first detector, by name without its generation, to have
	// fired on the first member; Detectors every detector on any member.
	Stratum, Detectors string
	// Active is a member registered at or after the given time, and Judged a
	// person's verdict on any incident the condition holds.
	Active, Judged bool
	// Incident is the first incident the condition holds, Incidents how many,
	// and AfterVerdict how many were raised after a verdict on an earlier one.
	Incident                string
	Incidents, AfterVerdict int
	Sessions, Held          string
}

func (r statementRow) key() string { return r.Feed + " " + r.Locus + " " + r.First }

func readStatement(t *testing.T, pool *pgxpool.Pool, since time.Time) map[string]statementRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), statementHead+feedConditionsSQL+statementTail, since.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]statementRow{}
	for rows.Next() {
		var r statementRow
		if err := rows.Scan(&r.Feed, &r.Locus, &r.First, &r.Last, &r.Members, &r.End, &r.Stratum, &r.Detectors,
			&r.Active, &r.Judged, &r.Incident, &r.Incidents, &r.AfterVerdict, &r.Sessions, &r.Held); err != nil {
			t.Fatal(err)
		}
		if _, ok := out[r.key()]; ok {
			t.Errorf("the statement returns %s twice", r.key())
		}
		out[r.key()] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// readReader is the same rows from ReadAll. A condition on a session id that
// is not a time has no arrival, so it is never active and the statement leaves
// it out; unordered counts those.
func readReader(t *testing.T, pool *pgxpool.Pool, since time.Time) (out map[string]statementRow, unordered int) {
	t.Helper()
	ctx := context.Background()
	detected := map[string]time.Time{}
	rows, err := pool.Query(ctx, `SELECT incident_id, incident_detected_at FROM jetsapi.incident`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		detected[id] = at
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	feeds, err := feedcondition.ReadAll(ctx, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	out = map[string]statementRow{}
	for _, f := range feeds {
		for i := range f.Conditions {
			c := &f.Conditions[i]
			if c.Unordered {
				unordered++
				continue
			}
			r := statementRow{Feed: c.Feed, Locus: c.Locus, First: c.First().SessionId, Last: c.Last().SessionId,
				Members: len(c.Members), End: c.End, Sessions: strings.Join(c.Sessions(), " ")}
			if c.Open() {
				r.End = "open"
			}
			var detectors []string
			for _, m := range c.Members {
				detectors = append(detectors, m.Detectors...)
				r.Active = r.Active || !m.Arrival.Before(since)
			}
			slices.Sort(detectors)
			r.Detectors = strings.Join(slices.Compact(detectors), " ")
			for _, d := range c.First().Detectors {
				name, _, _ := strings.Cut(d, "@")
				if r.Stratum == "" || name < r.Stratum {
					r.Stratum = name
				}
			}
			var held []string
			var verdicts []time.Time
			for _, inc := range f.IncidentsOn(c) {
				held = append(held, inc.IncidentId)
				if slices.ContainsFunc(verdicts, func(v time.Time) bool { return v.Before(detected[inc.IncidentId]) }) {
					r.AfterVerdict++
				}
				if inc.Verdict != nil {
					r.Judged = true
					verdicts = append(verdicts, inc.Verdict.TransitionedAt)
				}
			}
			r.Incidents, r.Held = len(held), strings.Join(held, " ")
			if len(held) > 0 {
				r.Incident = held[0]
			}
			out[r.key()] = r
		}
	}
	return out, unordered
}

// compareReadings fails on every condition the two sides do not read alike.
func compareReadings(t *testing.T, pool *pgxpool.Pool, stage string, since time.Time) (map[string]statementRow, int) {
	t.Helper()
	got := readStatement(t, pool, since)
	want, unordered := readReader(t, pool, since)
	keys := map[string]bool{}
	for k := range got {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		g, inStatement := got[k]
		w, inReader := want[k]
		switch {
		case !inStatement:
			t.Errorf("%s: only the reader has %+v", stage, w)
		case !inReader:
			t.Errorf("%s: only the statement has %+v", stage, g)
		case g != w:
			t.Errorf("%s: %s\n statement %+v\n reader    %+v", stage, k, g, w)
		}
	}
	return want, unordered
}

// planted writes the rows a feed's conditions are read from.
type planted struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func (p planted) exec(sql string, args ...any) {
	p.t.Helper()
	if _, err := p.pool.Exec(context.Background(), sql, args...); err != nil {
		p.t.Fatalf("%v\n%s", err, sql)
	}
}

func sessionAt(at time.Time) string { return strconv.FormatInt(at.UnixMilli(), 10) }

// register registers a file of a feed. A feed's file with no key is "".
func (p planted) register(feed, session, fileKey string, deleted bool) {
	p.t.Helper()
	p.exec(`INSERT INTO jetsapi.input_registry (client, org, object_type, file_key, source_period_key, table_name,
			source_type, session_id, user_email, deleted_at)
		SELECT 'planted', '', 'Claim', $3, (SELECT min(source_period_key) FROM jetsapi.input_registry), $1, 'file', $2,
			'system', CASE WHEN $4 THEN now() END`, feed, session, fileKey, deleted)
}

func (p planted) finding(feed, session, signal, detector string) {
	p.t.Helper()
	a := observe.Anomaly{AnomalyId: strings.Join([]string{"planted", feed, session, signal, detector}, "/"),
		DetectedAt: feedfixture.Clock, SessionId: session, SubjectType: observe.SubjectFeed, SubjectRef: feed,
		SignalType: signal, ObservedValue: "1", ExpectedBasis: "planted", DetectorRef: detector}
	if err := observe.InsertAnomaly(context.Background(), p.pool, &a); err != nil {
		p.t.Fatal(err)
	}
}

func (p planted) event(id, incident, to, kind string, at time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO jetsapi.incident_event (incident_event_id, event_incident_ref, from_status, to_status,
			event_actor, event_actor_kind, transitioned_at) VALUES ($1, $2, 'diagnosed', $3, 'someone', $4, $5)`,
		id, incident, to, kind, at)
}

// signalTypes is the vocabulary jetsapi.anomaly accepts, so a signal added
// later is planted here without an edit.
func signalTypes(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	var def string
	if err := pool.QueryRow(context.Background(), `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'jetsapi.anomaly'::regclass AND contype = 'c'
		  AND pg_get_constraintdef(oid) LIKE '%anomaly_signal_type%'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`'([a-z_]+)'`).FindAllStringSubmatch(def, -1) {
		out = append(out, m[1])
	}
	if !slices.Contains(out, observe.SignalArrival) || !slices.Contains(out, observe.SignalVolume) {
		t.Fatalf("the signal vocabulary read from the table is %v", out)
	}
	return out
}

func TestTheConditionStatementReadsAsTheReader(t *testing.T) {
	pool := detectedFixture(t, "shadow_condition_statement")
	ctx := context.Background()
	p := planted{t, pool}
	const volume, size = observe.SignalVolume, "delivery_size@1"
	hour := func(d, h int) string {
		return sessionAt(time.Date(2026, 3, d, h, 0, 0, 0, time.UTC))
	}

	// Before the feed's earliest surviving delivery, two findings are one
	// condition only on one UTC day.
	for _, s := range []string{hour(1, 9), hour(1, 15), hour(2, 9), hour(2, 10)} {
		p.finding("planted_boundary", s, volume, size)
	}
	p.register("planted_boundary", hour(5, 9), "b5", false)
	p.finding("planted_boundary", hour(5, 9), volume, size)
	p.register("planted_boundary", hour(6, 9), "b6", false)

	// A session carrying two feeds' findings at a locus is a condition of one
	// of each.
	for i := 1; i <= 3; i++ {
		for _, feed := range []string{"planted_shared_a", "planted_shared_b"} {
			if feed == "planted_shared_b" && i != 2 {
				continue
			}
			p.register(feed, hour(i, 1), fmt.Sprintf("s%d", i), false)
			p.finding(feed, hour(i, 1), volume, size)
		}
	}

	// Every signal, each on a delivery of its own; two detectors, one in two
	// generations, on the first.
	for i, s := range signalTypes(t, pool) {
		session := sessionAt(time.Date(2026, 3, 1, 2, i, 0, 0, time.UTC))
		p.register("planted_signals", session, fmt.Sprintf("g%d", i), false)
		p.finding("planted_signals", session, s, "service_span@1")
		if i == 0 {
			p.finding("planted_signals", session, s, "delivery_size@2")
			p.finding("planted_signals", session, s, "delivery_size@1")
		}
	}

	// Whether a registration is a delivery shows only where it carries no
	// finding: a delivery then ends the condition around it, and anything else
	// is no position. Each case is a feed with a finding on days 1 and 9 and
	// the registrations between them.
	purge := func(feed, fileKey, firstSession string) {
		p.exec(`INSERT INTO jetsapi.purged_delivery (table_name, file_key, first_session_id, first_arrival,
			deletion_reason) VALUES ($1, $2, $3, now(), 'retention')`, feed, fileKey, firstSession)
	}
	registrations := []struct {
		feed string
		// conditions is how many the feed has: two where a registration between
		// the findings is a delivery.
		conditions int
		between    func(feed string, day func(int) string)
	}{
		{"planted_again", 1, func(f string, day func(int) string) { p.register(f, day(3), "first", false) }},
		{"planted_marked", 1, func(f string, day func(int) string) { p.register(f, day(3), "m", true) }},
		{"planted_marked_again", 1, func(f string, day func(int) string) {
			p.register(f, day(3), "m", true)
			p.register(f, day(4), "m", false)
		}},
		{"planted_purged", 1, func(f string, day func(int) string) {
			p.register(f, day(3), "p", false)
			purge(f, "p", day(2))
		}},
		{"planted_purged_itself", 2, func(f string, day func(int) string) {
			p.register(f, day(3), "p", false)
			purge(f, "p", day(3))
		}},
		{"planted_purged_later", 2, func(f string, day func(int) string) {
			p.register(f, day(3), "p", false)
			purge(f, "p", day(5))
		}},
		{"planted_no_file_key", 3, func(f string, day func(int) string) {
			p.register(f, day(3), "", false)
			p.finding(f, day(4), volume, size)
			p.register(f, day(5), "", false)
		}},
	}
	for i, c := range registrations {
		// Sessions of its own: two feeds on one would be the shared case.
		day := func(d int) string { return sessionAt(time.Date(2026, 3, d, 12, i, 0, 0, time.UTC)) }
		p.register(c.feed, day(1), "first", false)
		p.finding(c.feed, day(1), volume, size)
		c.between(c.feed, day)
		p.register(c.feed, day(9), "last", false)
		p.finding(c.feed, day(9), volume, size)
	}

	// Two conditions with a clean delivery between them; the second's first
	// delivery is deleted below, so its incident lies after the first's end.
	for d := 1; d <= 6; d++ {
		p.register("planted_after_end", hour(d, 13), fmt.Sprintf("a%d", d), false)
		if d != 3 {
			p.finding("planted_after_end", hour(d, 13), volume, size)
		}
	}

	// An agent's move to a status that is a verdict when a person makes it.
	p.register("planted_agent", hour(7, 6), "a1", false)
	p.finding("planted_agent", hour(7, 6), volume, size)

	// A session id that is not a time has no place in the feed's order.
	p.finding("planted_unordered", "not-a-time", volume, size)

	since := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	detected, _ := compareReadings(t, pool, "detected", since)
	for _, c := range registrations {
		n := 0
		for _, r := range detected {
			if r.Feed == c.feed {
				n++
			}
		}
		if n != c.conditions {
			t.Errorf("%s has %d conditions, want %d", c.feed, n, c.conditions)
		}
	}

	w := testWriter()
	w.Now = func() time.Time { return feedfixture.Clock }
	triageAll(t, pool, &w)
	compareReadings(t, pool, "triaged", since)

	// Verdicts: one of each status by a person, the earliest counting; the same
	// status by an agent and another status by a person are none.
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	judged := IncidentIdFor(ws[0], departs)
	verdictAt := feedfixture.Clock.Add(time.Hour)
	p.event("e1", judged, audit.IncidentSuppressedAsBenign, audit.ActorHuman, verdictAt)
	p.event("e2", judged, audit.IncidentVerified, audit.ActorHuman, verdictAt.Add(48*time.Hour))
	p.event("e3", IncidentIdFor(hour(7, 6), departs), audit.IncidentVerified, audit.ActorAgent, verdictAt)
	p.event("e4", IncidentIdFor(hour(5, 9), departs), audit.IncidentResolved, audit.ActorHuman, verdictAt)
	p.event("e5", IncidentIdFor(hour(1, 9), departs), audit.IncidentVerified, audit.ActorHuman, verdictAt)
	p.exec(`INSERT INTO jetsapi.incident_event (incident_event_id, event_incident_ref, from_status, to_status,
			event_actor, event_actor_kind, transitioned_at, classification_after, transition_rationale)
		VALUES ('e6', $1, 'diagnosed', 'reclassified', 'someone', 'human', $2, 'benign_variation', 'planted')`,
		IncidentIdFor(hour(2, 1), departs), verdictAt)

	// A finding after the verdict opens a second incident, and one on a
	// condition nothing has triaged yet holds none.
	last := ws[len(ws)-1]
	after := plantAfter(t, pool, departsAnomalyOn(t, pool, last), last, 1000, verdictAt.Add(time.Hour), "after")
	w.Now = func() time.Time { return verdictAt.Add(2 * time.Hour) }
	if res, err := w.Run(ctx, pool, after); err != nil || len(res.Written) != 1 {
		t.Fatalf("the finding after the verdict wrote %+v: %v", res, err)
	}
	p.register("planted_untriaged", hour(7, 7), "u1", false)
	p.finding("planted_untriaged", hour(7, 7), volume, size)
	compareReadings(t, pool, "judged", since)

	// Deliveries deleted with their session leave their incident, which its
	// condition holds by position: at the start of a condition, before a day
	// boundary and after one, and after an earlier condition's end; one incident written before incidents carried a
	// key is held by none.
	deleteDelivery(t, pool, ws[0])
	deleteDelivery(t, pool, hour(1, 9))
	deleteDelivery(t, pool, hour(2, 9))
	deleteDelivery(t, pool, hour(4, 13))
	p.register("planted_legacy", hour(1, 5), "l1", false)
	p.finding("planted_legacy", hour(1, 5), volume, size)
	p.register("planted_legacy", hour(2, 5), "l2", false)
	p.finding("planted_legacy", hour(2, 5), volume, size)
	for _, s := range []string{hour(1, 5), hour(2, 5)} {
		legacyRaise(t, pool, &w, s, departs)
	}
	p.exec(`UPDATE jetsapi.incident SET incident_feed = NULL, incident_anchor_start_time = NULL
		WHERE incident_session_id = ANY($1)`, []string{hour(1, 5), hour(2, 5)})
	deleteDelivery(t, pool, hour(1, 5))
	rows, unordered := compareReadings(t, pool, "deleted", since)

	// The plants took effect: a case that is no longer reached proves nothing.
	ends, counts := map[string]int{}, map[string]int{}
	for _, r := range rows {
		ends[r.End]++
		for name, holds := range map[string]bool{
			"active": r.Active, "not active": !r.Active, "judged": r.Judged, "not judged": !r.Judged,
			"no incident": r.Incidents == 0, "several incidents": r.Incidents > 1,
			"raised after a verdict": r.AfterVerdict > 0,
			"overdue":                r.Locus == triage.LocusDeliveryOverdue,
			"several detectors":      strings.Contains(r.Detectors, " "),
			"holds a deleted delivery's incident": r.Incident != "" && !slices.ContainsFunc(strings.Fields(r.Sessions),
				func(s string) bool { return IncidentIdFor(s, r.Locus) == r.Incident }),
		} {
			if holds {
				counts[name]++
			} else if _, ok := counts[name]; !ok {
				counts[name] = 0
			}
		}
	}
	for _, e := range []string{"open", triage.EndNoFinding, triage.EndOtherFeed, triage.EndDayBoundary} {
		if ends[e] == 0 {
			t.Errorf("no condition ends as %q", e)
		}
	}
	for name, n := range counts {
		if n == 0 {
			t.Errorf("no condition is %q", name)
		}
	}
	if unordered != 1 {
		t.Errorf("%d conditions on a session id that is not a time, want 1", unordered)
	}
	t.Logf("%d conditions agree; ends %v, cases %v", len(rows), ends, counts)
}
