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
