package feedsummary

// The summary of an incident whose own delivery has been deleted, end to end
// against a real Postgres. Run as fixture_pg_test.go says.

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/jackc/pgx/v5/pgxpool"
)

// deleteDelivery removes a delivery as the session purge removes its session:
// its findings, and its registration.
func deleteDelivery(t *testing.T, pool *pgxpool.Pool, session string) {
	t.Helper()
	for _, q := range []string{`DELETE FROM jetsapi.anomaly WHERE anomaly_session_id = $1`,
		`DELETE FROM jetsapi.input_registry WHERE session_id = $1`} {
		if _, err := pool.Exec(context.Background(), q, session); err != nil {
			t.Fatal(err)
		}
	}
}

// sizeOf is the size the size check found on a session.
func sizeOf(t *testing.T, pool *pgxpool.Pool, session string) float64 {
	t.Helper()
	lo, hi, n := sizesOf(t, pool, []string{session})
	if n != 1 || lo != hi {
		t.Fatalf("session %s carries %d size findings", session, n)
	}
	return lo
}

const deletedSaid = "The delivery this incident was written on is no longer held: it was deleted with its findings."

// Once the delivery an incident is written on is deleted with its session, the
// findings the summary gives are those of the earliest delivery the incident
// still holds, and the summary, the prompt and the counter's facts say so and
// name that delivery. While it is held, nothing of this is said.
func TestTheSummaryNamesWhoseFindingsItGives(t *testing.T) {
	pool, _ := fixtureIncidents(t, "feedsummary_deleted")
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	id := shadow.IncidentIdFor(ws[0], departsLocus)
	own, next := sizeOf(t, pool, ws[0]), sizeOf(t, pool, ws[1])
	if own == next {
		t.Fatal("the first two deliveries measured alike, so whose size is given is not tested")
	}

	in, flat := summaryOf(t, pool, id)
	if in.FindingsOf != nil {
		t.Fatalf("the findings are said to be of %+v while the incident's own delivery is held", in.FindingsOf)
	}
	says(t, id, flat, "The delivery is "+formatCount(own)+" bytes",
		"The findings above are those of the delivery the incident is written on, followed by")
	wantUnsaid(t, flat, "no longer held", ws[1])
	held, _, err := Prompt(in)
	if err != nil {
		t.Fatal(err)
	}

	deleteDelivery(t, pool, ws[0])
	in, flat = summaryOf(t, pool, id)
	if in.FindingsOf == nil || in.FindingsOf.SessionID != ws[1] || !in.FindingsOf.Registered.Equal(arrival(t, ws[1])) {
		t.Fatalf("the findings are said to be of %+v, want session %s", in.FindingsOf, ws[1])
	}
	says(t, id, flat, "The delivery is "+formatCount(next)+" bytes",
		deletedSaid+" The findings below are those of the earliest delivery the incident still stands for, session "+
			ws[1]+", registered on "+dmy(arrival(t, ws[1]))+".",
		"The readings were ranked when the incident was raised, from the deleted delivery's findings.",
		"The findings above are those of the earliest of them, followed by the range each measurement took",
		"This incident stands for seven deliveries")
	wantUnsaid(t, flat, "those of the delivery the incident is written on")

	system, user, err := Prompt(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Findings_Session": "` + ws[1] + `"`,
		`"Findings_Registered": "` + arrival(t, ws[1]).Format("2006-01-02") + `"`} {
		if !strings.Contains(user, want) {
			t.Errorf("the prompt does not carry %s", want)
		}
	}
	if !strings.HasPrefix(system, held) || !strings.Contains(system, "Findings_Session") ||
		strings.Contains(held, "Findings_Session") {
		t.Error("the instruction says whose findings they are on the wrong incident")
	}
	f := factsOf(in)
	if y, m, d := arrival(t, ws[1]).Date(); !f.hasDate(day(y, m, d)) {
		t.Error("the counter's facts do not carry the delivery's registration")
	}
	// The session is a fact of the counter, and another is not.
	for session, want := range map[string]int{ws[1]: 0, ws[2]: 1} {
		if c := CountUntrue("The findings are those of session "+session+".", in); c.Untrue() != want {
			t.Errorf("session %s: %d findings, want %d\n%s", session, c.Untrue(), want, c)
		}
	}
}

// An incident holding one delivery that is not its own says so too.
func TestTheSummaryOfTheLastDeliveryLeft(t *testing.T) {
	pool, _ := fixtureIncidents(t, "feedsummary_deleted_last")
	weekly, _ := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	ws := sessionsOf(weekly)
	id := shadow.IncidentIdFor(ws[0], departsLocus)
	for _, s := range ws[:len(ws)-1] {
		deleteDelivery(t, pool, s)
	}
	in, flat := summaryOf(t, pool, id)
	last := ws[len(ws)-1]
	if in.Condition.Held != 1 || in.FindingsOf == nil || in.FindingsOf.SessionID != last {
		t.Fatalf("%+v, %+v", in.Condition, in.FindingsOf)
	}
	says(t, id, flat, deletedSaid, "session "+last+", registered on "+dmy(arrival(t, last)),
		"This incident stands for one delivery")
	wantUnsaid(t, flat, "The findings above")

	deleteDelivery(t, pool, last)
	inc, err := audit.ReadIncident(context.Background(), pool, id, audit.RedactPHI)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(context.Background(), pool, inc); err == nil {
		t.Error("an incident with no delivery left was summarised")
	}
}

// How long the feed was overdue before the incident was found is a figure of
// the incident's own finding, so it is not given beside another delivery's.
func TestADeletedOverdueDeliveryLeavesNoDaysOverdue(t *testing.T) {
	pool, incs := fixtureIncidents(t, "feedsummary_deleted_overdue")
	ctx := context.Background()
	for _, inc := range incs {
		if inc.Locus != "delivery_overdue" {
			continue
		}
		_, flat := summaryOf(t, pool, inc.IncidentId)
		says(t, inc.IncidentId, flat, "days before this was found. The declaration expects")
		as, err := observe.ReadAnomalies(ctx, pool, inc.SessionId)
		if err != nil || len(as) != 1 {
			t.Fatalf("%d findings, %v", len(as), err)
		}
		plant(t, pool, as[0], inc.SessionId, 1000, feedfixture.Clock, "later")
		deleteDelivery(t, pool, inc.SessionId)
		in, flat := summaryOf(t, pool, inc.IncidentId)
		if in.FindingsOf == nil {
			t.Fatal("the findings are not said to be another delivery's")
		}
		says(t, inc.IncidentId, flat, deletedSaid, "under the declared cadence the next became overdue on")
		wantUnsaid(t, flat, "days before this was found. The declaration expects")
		return
	}
	t.Fatal("no overdue incident in the fixture")
}
