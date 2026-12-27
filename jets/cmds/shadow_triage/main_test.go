package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
)

// The summary counts the findings that joined a feed condition's incident and
// those that joined a run condition's under keys of their own, and the log names
// the kind of condition each joined.
func TestFeedAndRunJoinsAreCountedApart(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	sum := &summary{}
	sum.addJoins("s1", &shadow.SessionResult{Grouped: []string{
		triage.LocusDeliveryDepartsProfile + " (into inc-feed)",
		triage.LocusWorkerFailed + " (into inc-run)",
		triage.LocusPerRecordFailuresReported + " [a code with spaces] (into inc-code)",
	}})
	sum.addJoins("s2", &shadow.SessionResult{Grouped: []string{triage.LocusJobFailed + " (into inc-job)"}})

	b, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["groupedIntoABurst"] != 1.0 || got["joinedToARunCondition"] != 3.0 {
		t.Errorf("groupedIntoABurst %v, joinedToARunCondition %v; want 1 and 3",
			got["groupedIntoABurst"], got["joinedToARunCondition"])
	}

	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d log lines, want one per join, 4:\n%s", len(lines), logged.String())
	}
	for _, l := range lines {
		want := "another run of a run condition"
		if strings.Contains(l, "inc-feed") {
			want = "a later delivery of a feed condition"
		}
		if !strings.Contains(l, want) {
			t.Errorf("the log line does not say %q: %s", want, l)
		}
	}
}

// A join that could not be recorded is counted in the summary and logged as a
// warning, beside the join itself.
func TestAJoinNotRecordedIsCountedAndLogged(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	entry := triage.LocusWorkerFailed + " (into inc-run)"
	sum := &summary{}
	sum.addJoins("s1", &shadow.SessionResult{Grouped: []string{entry}, JoinsNotRecorded: []string{entry + ": no such table"}})
	b, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["joinsNotRecorded"] != 1.0 || got["joinedToARunCondition"] != 1.0 {
		t.Errorf("joinsNotRecorded %v, joinedToARunCondition %v; want 1 and 1", got["joinsNotRecorded"],
			got["joinedToARunCondition"])
	}
	if !strings.Contains(logged.String(), "Warning: s1 locus "+entry+": no such table") {
		t.Errorf("the log does not name the join and why:\n%s", logged.String())
	}
}

// An incident raised on another session is logged as its condition's, a feed's
// on the first delivery and a run's on the first run.
func TestAConditionsIncidentIsLoggedByItsKind(t *testing.T) {
	for _, c := range []struct {
		wr        shadow.IncidentWritten
		has, lack string
	}{
		{shadow.IncidentWritten{IncidentId: "i", SessionId: "s0", Locus: triage.LocusDeliveryDepartsProfile},
			"the incident of the feed condition s1 belongs to, raised on the condition's first delivery, session s0", "run condition"},
		{shadow.IncidentWritten{IncidentId: "i", SessionId: "s0", Locus: triage.LocusWorkerFailed},
			"the incident of the run condition s1 belongs to, raised on the condition's first run, session s0", "delivery"},
		{shadow.IncidentWritten{IncidentId: "i", SessionId: "s1", Locus: triage.LocusWorkerFailed},
			"s1 i locus worker_failed", "condition"},
	} {
		var logged bytes.Buffer
		log.SetOutput(&logged)
		logWritten("s1", &c.wr)
		log.SetOutput(os.Stderr)
		if l := logged.String(); !strings.Contains(l, c.has) || strings.Contains(l, c.lack) {
			t.Errorf("the log line for %s on %s says %q; want %q and no %q", c.wr.Locus, c.wr.SessionId, l, c.has, c.lack)
		}
	}
}
