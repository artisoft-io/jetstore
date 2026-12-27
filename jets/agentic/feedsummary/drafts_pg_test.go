package feedsummary

// The counter over the drafts a small model wrote of the fixture's incidents,
// against the incidents read from a real Postgres. Run as fixture_pg_test.go
// says.

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// untrueInDrafts is every statement the counter finds in the drafts of
// testdata/drafts.json, by incident, each read against its incident and untrue.
var untrueInDrafts = map[string][]string{
	// 120-670 is the limit and the measurement given as one range.
	"inc_1775455680000_delivery_departs_profile": {CatRange + ": Service_date_span detector found value 670 days " +
		"(above range 120-670 days: not what the input gives for the measurement named"},
	// Three of the six carry the lag.
	"inc_1776664800000_delivery_departs_profile": {CatRange + ": 6 of 6 deliveries with values between 31 and 45 " +
		"days: the input gives it in 3 of 6 deliveries"},
	// The first reading, given the second's confidence.
	"inc_1777874820000_delivery_departs_profile": {CatConfidence + ": source_content_change: confidence 0.50"},
	"inc_1779170700000_delivery_departs_profile": {CatLimit + ": 808 within 30 days bound",
		CatLimit + ": 395 within 120 days bound"},
}

func modelDrafts(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/drafts.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Drafts []struct{ Incident, Text string }
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range file.Drafts {
		out[d.Incident] = d.Text
	}
	return out
}

func allFindings(c *Count) []string {
	var out []string
	for _, cat := range c.Categories {
		for _, f := range cat.Findings {
			out = append(out, cat.Name+": "+f)
		}
	}
	return out
}

// Of the eight drafts the counter finds the untrue statements listed and
// nothing else: every other sentence of them is either true or one the
// category it would belong to says it does not read.
func TestTheCounterOverModelDrafts(t *testing.T) {
	pool, incs := fixtureIncidents(t, "feedsummary_drafts")
	drafts := modelDrafts(t)
	if len(drafts) != 8 || len(incs) != 8 {
		t.Fatalf("%d drafts and %d incidents", len(drafts), len(incs))
	}
	untrue, with := 0, 0
	for _, inc := range incs {
		in, err := Read(context.Background(), pool, inc)
		if err != nil {
			t.Fatal(err)
		}
		text, ok := drafts[inc.IncidentId]
		if !ok {
			t.Fatalf("no draft of %s", inc.IncidentId)
		}
		got := allFindings(CountUntrue(text, in))
		if !slices.Equal(got, untrueInDrafts[inc.IncidentId]) {
			t.Errorf("%s: %s\nwant %s\n%s", inc.IncidentId, strings.Join(got, "\n  "),
				strings.Join(untrueInDrafts[inc.IncidentId], "\n  "), text)
		}
		if untrue += len(got); len(got) > 0 {
			with++
		}
	}
	t.Logf("%d of %d drafts carry an untrue statement, %d statements in all", with, len(incs), untrue)
}
