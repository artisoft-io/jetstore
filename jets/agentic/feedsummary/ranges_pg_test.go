package feedsummary

// The ranges across a condition, end to end against a real Postgres, each
// expected value computed here from the anomaly table. Run as
// fixture_pg_test.go says.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sizesOf is the least and greatest size the size check found on the sessions,
// and on how many.
func sizesOf(t *testing.T, pool *pgxpool.Pool, sessions []string) (lo, hi float64, n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT min(anomaly_observed_value::float8),
		max(anomaly_observed_value::float8), count(DISTINCT anomaly_session_id) FROM jetsapi.anomaly
		WHERE anomaly_detector_ref LIKE 'delivery_size@%' AND anomaly_session_id = ANY($1)`, sessions).
		Scan(&lo, &hi, &n); err != nil {
		t.Fatal(err)
	}
	return lo, hi, n
}

func sizeSentence(lo, hi float64, n, held int) string {
	in := wordsOf(n) + " of the " + wordsOf(held)
	if n == held {
		in = "each of the " + wordsOf(held)
	}
	return fmt.Sprintf("the size ranged from %s to %s bytes in %s deliveries", formatCount(lo), formatCount(hi), in)
}

// The ranges are over the deliveries the incident holds: the ones found before
// a person's verdict and joined to it, not the condition's later ones, which
// are another incident's; and a delivery deleted with its findings is out of
// them.
func TestTheRangesOfTheDeliveriesHeld(t *testing.T) {
	pool, _ := fixtureIncidents(t, "feedsummary_ranges")
	ctx := context.Background()
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	last := ws[len(ws)-1]
	judged := shadow.IncidentIdFor(ws[0], departsLocus)

	lo, hi, n := sizesOf(t, pool, ws)
	if n != 8 || lo == hi {
		t.Fatalf("the fixture's sizes %v to %v on %d deliveries test no range", lo, hi, n)
	}
	_, flat := summaryOf(t, pool, judged)
	says(t, judged, flat, sizeSentence(lo, hi, 8, 8))

	verdictAt := feedfixture.Clock.Add(time.Hour)
	if _, err := audit.RecordIncidentTransition(ctx, pool, &audit.IncidentTransition{
		IncidentEventId: "ie_person_benign", IncidentRef: judged,
		FromStatus: audit.IncidentDiagnosed, ToStatus: audit.IncidentSuppressedAsBenign,
		Actor: "reviewer@example.com", ActorKind: audit.ActorHuman, TransitionedAt: verdictAt,
		Rationale: "the repeat is expected",
	}); err != nil {
		t.Fatal(err)
	}
	var base observe.Anomaly
	as, err := observe.ReadAnomalies(ctx, pool, last)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if d, _ := splitRef(a.DetectorRef); d == "delivery_size" {
			base = a
		}
	}
	if base.AnomalyId == "" {
		t.Fatal("the last delivery carries no size finding")
	}
	sized := func(size string) observe.Anomaly { a := base; a.ObservedValue = size; return a }
	before := plant(t, pool, sized("900000000"), last, 1000, verdictAt.Add(-time.Minute), "before")
	plant(t, pool, sized("50000"), last, 2000, verdictAt.Add(time.Minute), "after")
	plant(t, pool, sized("60000"), last, 3000, verdictAt.Add(2*time.Minute), "later")

	in, flat := summaryOf(t, pool, judged)
	if in.Condition.Held != 9 || in.Condition.Total != 11 {
		t.Fatalf("%+v", in.Condition)
	}
	says(t, judged, flat, sizeSentence(lo, 900000000, 9, 9))

	// The first delivery is deleted with its session, and the largest: the
	// incident stands for the seven that are left.
	for _, s := range []string{ws[0], before} {
		for _, q := range []string{`DELETE FROM jetsapi.anomaly WHERE anomaly_session_id = $1`,
			`DELETE FROM jetsapi.input_registry WHERE session_id = $1`} {
			if _, err := pool.Exec(ctx, q, s); err != nil {
				t.Fatal(err)
			}
		}
	}
	lo, hi, n = sizesOf(t, pool, ws[1:])
	in, flat = summaryOf(t, pool, judged)
	if in.Condition.Held != 7 || n != 7 {
		t.Fatalf("%d findings, %+v", n, in.Condition)
	}
	says(t, judged, flat, sizeSentence(lo, hi, 7, 7))
}
