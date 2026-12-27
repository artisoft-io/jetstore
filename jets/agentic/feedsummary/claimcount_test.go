package feedsummary

import (
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/feedprofile"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/rca"
)

func countedIn(draft string, in *Input, cat string) []string {
	for _, c := range CountUntrue(draft, in).Categories {
		if c.Name == cat {
			return c.Findings
		}
	}
	return []string{"no such category"}
}

// lags is a delivery departing by a lag, a span and a completeness, whose
// size is above a declared range.
func lags() *Input {
	in := departs()
	in.Findings = []Finding{
		{Detector: feedprofile.DeliverySize, Generation: 1, Signal: observe.SignalVolume, Observed: f64(188111),
			ObservedUnit: UnitBytes, Bound: f64(5000), BoundIsMin: true, Upper: f64(40000), BoundUnit: UnitBytes},
		{Detector: feedprofile.ServiceDateStale, Generation: 1, Signal: observe.SignalFreshness, Observed: f64(808),
			ObservedUnit: UnitDays, Bound: f64(30), BoundUnit: UnitDays},
		{Detector: feedprofile.ServiceDateSpan, Generation: 1, Signal: observe.SignalDistribution, Observed: f64(395),
			ObservedUnit: UnitDays, Bound: f64(120), BoundUnit: UnitDays},
		{Detector: feedprofile.FieldCompleteness, Generation: 1, Signal: observe.SignalRuleBreach, Column: "paid_amount",
			Observed: f64(0.123), ObservedUnit: UnitShare, Bound: f64(0.95), BoundIsMin: true, BoundUnit: UnitShare},
	}
	in.Condition = nil
	in.Declaration.OverdueAfterDays = i(3)
	return in
}

// A hyphen that joins two numbers is not a sign, and a count of something per
// delivery is not a count of deliveries; a number or a count that is wrong is
// still found beside each.
func TestTheCounterReadsHyphensAndRates(t *testing.T) {
	in := lags()
	several, _ := severalDeliveries(t, 3,
		found("1", feedprofile.DeliverySize, "1200", sp("40000"), sp("90000"), nil),
		found("2", feedprofile.DeliverySize, "1900", sp("40000"), sp("90000"), nil),
		found("3", feedprofile.DeliveryUnchanged, "equal", nil, nil, nil))
	for _, tc := range []struct {
		in    *Input
		draft string
		cat   string
		want  int
	}{
		{in, "The size is above the range 5,000-40,000 bytes.", CatNumber, 0},
		{in, "The size is above the range 5,000-41,000 bytes.", CatRange, 1},
		{in, "Above 95%-95%.", CatNumber, 0},
		{in, "The balance is -40,000.", CatNumber, 1},
		{in, "The balance is (-40,000).", CatNumber, 1},
		{in, "Weekly, with 1 period per delivery.", CatDeliveries, 0},
		{in, "Weekly, with one period for each delivery.", CatDeliveries, 0},
		{in, "It covers 1 week a delivery.", CatDeliveries, 0},
		{several, "It stands for 5 late deliveries.", CatDeliveries, 1},
		{several, "It stands for 5 deliveries, with 1 period per delivery.", CatDeliveries, 1},
		{several, "The size ranged from 1,200 to 1,900 bytes, 1 per delivery.", CatRange, 0},
		{several, "The size ranged from 1,200 to 1,900 bytes in 1 delivery.", CatRange, 1},
	} {
		if got := countedIn(tc.draft, tc.in, tc.cat); len(got) != tc.want {
			t.Errorf("%q: %q in %s, want %d", tc.draft, got, tc.cat, tc.want)
		}
	}
}

// The render with a confidence moved to another reading.
func TestTheCounterReadsAMovedConfidenceInTheRender(t *testing.T) {
	in := departs()
	s, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(s.Text, "confidence 0.55", "confidence 0.30", 1)
	if got := allFindings(CountUntrue(moved, in)); len(got) != 1 || !strings.HasPrefix(got[0], CatConfidence) {
		t.Errorf("%q", got)
	}
}

// A measurement said to be on the declared side of the limit it departs from is
// untrue; any other sentence about the two is not counted.
func TestTheCounterReadsALimitSaidToBeMet(t *testing.T) {
	in := lags()
	for draft, want := range map[string]int{
		"service_date_stale observed value 808 within 30 days bound, and service_date_span observed value 395 within 120 days bound.": 2,
		"The lag is 808 days, within the declared 30 days.":                                                                           1,
		"The newest date of service is 808 days behind the arrival, within the limit of 30 days.":                                     1,
		"The span of 395 days is within its 120-day limit.":                                                                           1,
		"The size, 188,111 bytes, is within the maximum of 40,000 bytes.":                                                             1,
		"The size of 188,111 bytes is below the maximum of 40,000 bytes.":                                                             1,
		"paid_amount is present in 12.3%, above the minimum of 95.0%.":                                                                1,

		"The lag is 808 days, above the limit of 30 days.":                    0,
		"The lag of 808 days is not within the 30 days limit.":                0,
		"The lag should be within the 30 days limit; it is 808 days.":         0,
		"A lag of 808 days, where within 30 days is allowed.":                 0,
		"If 808 days were within the 30 days limit nothing would be found.":   0,
		"The size of 188,111 bytes is above the minimum of 5,000 bytes.":      0,
		"paid_amount is present in 12.3%, below the minimum of 95.0%.":        0,
		"The lag of 808 days was found within 92 days of the declaration.":    0,
		"The lag is 808 days, within 30 days of the longest found.":           0,
		"The declaration's 92 days are within the 120 days limit.":            0,
		"The lag was 808 days. Within the limit of 30 days nothing is found.": 0,
	} {
		if got := countedIn(draft, in, CatLimit); len(got) != want {
			t.Errorf("%q: %q, want %d", draft, got, want)
		}
	}
}

// A confidence given to a reading that has another is untrue, whichever way it
// is written beside the cause; one that could be the confidence of either of
// two causes is not counted, nor a true one.
func TestTheCounterReadsWhoseConfidence(t *testing.T) {
	in := lags()
	in.Readings = []Reading{
		{Rank: 1, Cause: rca.CauseSourceContentChange, Confidence: 0.75, Evidenceability: string(rca.Conditional)},
		{Rank: 2, Cause: rca.CauseTransformationDefect, Confidence: 0.5, Evidenceability: string(rca.Coarse)},
		{Rank: 3, Cause: rca.CauseBenignVariation, Confidence: 0.4, Evidenceability: string(rca.Asymmetric)},
	}
	for draft, want := range map[string]int{
		"1) delivery_overlap detected '11' keys absent (confidence 0.75, rank 1), 2) source_content_change (confidence 0.50, rank 2), 3) benign_variation (confidence 0.40, rank 3).": 1,
		"source_content_change (confidence 0.50), transformation_defect (confidence 0.75).":                                                                                           2,
		"source_content_change (0.50), transformation_defect (0.75).":                                                                                                                 2,
		"source_content_change has a confidence of 0.4; the next is transformation_defect.":                                                                                           1,
		"Cause: source_content_change, Confidence: 40%.":                                                                                                                              1,
		"Rank 1 reading has 50% confidence supporting source_content_change.":                                                                                                         1,
		"Reading 1 (confidence 0.40) is attributed to source_content_change.":                                                                                                         1,
		"source_content_change, confidence 0.50, transformation_defect, confidence 0.75, and benign_variation":                                                                        1,

		"source_content_change (confidence 0.75), transformation_defect (confidence 0.50), benign_variation (confidence 0.40).":   0,
		"source_content_change (0.75), transformation_defect (0.5), benign_variation (40%).":                                      0,
		"source_content_change, confidence 0.75, transformation_defect, confidence 0.50, benign_variation, confidence 0.40.":      0,
		"Confidence 0.75: source_content_change, confidence 0.50: transformation_defect, confidence 0.40: benign_variation.":      0,
		"(0.75) source_content_change (0.50) transformation_defect (0.40) benign_variation.":                                      0,
		"(confidence 0.75) source_content_change (confidence 0.50) transformation_defect.":                                        0,
		"0.75 confidence - rank 1 - source_content_change, 0.50 confidence - rank 2 - transformation_defect.":                     0,
		"75% confidence supporting source_content_change, 50% confidence for transformation_defect.":                              0,
		"The readings run from source_content_change (confidence 0.75) to benign_variation (confidence 0.40).":                    0,
		"The readings are source_content_change, transformation_defect and benign_variation with confidence 0.75, 0.50 and 0.40.": 0,
		"The first two, then benign_variation, with confidence 0.75, 0.50 and 0.40.":                                              0,
		"The ranking puts source_content_change before transformation_defect with confidence 0.75.":                               0,
		"Rank 1 (confidence 0.75) is attributed to source_content_change, Rank 2 (confidence 0.50) to transformation_defect.":     0,
		"Ranked by confidence: 1. source_content_change 2. transformation_defect.":                                                0,
		// Not a reading's confidence at all: the number category's.
		"source_content_change (confidence 0.99).": 0,
		// Not among the readings: the cause category's.
		"parse_failure (confidence 0.75).": 0,
	} {
		if got := countedIn(draft, in, CatConfidence); len(got) != want {
			t.Errorf("%q: %q, want %d", draft, got, want)
		}
	}
}
