package contract

import (
	"strings"
	"testing"
)

func encodeRun(t *testing.T, s Suppression, in, dropped int64) *PipelineRun {
	t.Helper()
	r := *sampleRecords()[KindPipelineRun].(*PipelineRun)
	r.MainInputRecordsCount, r.DroppedRecordsCount = CountOf(in), CountOf(dropped)
	data, err := EncodeBatch(NewBatch(t0, []Envelope{envelopeOf(t, "spoke-a", &r)}), s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	return b.Envelopes[0].Record.(*PipelineRun)
}

// Counts from 1 to 10 are withheld; 0 and 11 are not.
func TestSmallCountsAreSuppressed(t *testing.T) {
	for _, c := range []struct {
		n          int64
		suppressed bool
	}{{0, false}, {1, true}, {5, true}, {10, true}, {11, false}, {1200, false}} {
		got := encodeRun(t, SuppressSmallCounts, c.n, c.n)
		for _, cnt := range []*Count{got.MainInputRecordsCount, got.DroppedRecordsCount} {
			if cnt.Suppressed() != c.suppressed {
				t.Errorf("count %d: suppressed %v, want %v", c.n, cnt.Suppressed(), c.suppressed)
			}
			if v, ok := cnt.Value(); !c.suppressed && (!ok || v != c.n) {
				t.Errorf("count %d decoded as %d", c.n, v)
			}
		}
	}
	if got := encodeRun(t, NoSuppression, 3, 3); got.MainInputRecordsCount.Suppressed() {
		t.Error("NoSuppression suppressed a count")
	}
}

// The zero value suppresses: a caller that chose nothing gets the safe policy.
func TestTheZeroPolicySuppresses(t *testing.T) {
	var s Suppression
	if !s.Suppresses() {
		t.Fatal("the zero Suppression does not suppress")
	}
	if got := encodeRun(t, s, 4, 0); !got.MainInputRecordsCount.Suppressed() {
		t.Error("the zero Suppression sent a count of 4")
	}
}

// A value is suppressed when it is an integer from 1 to 10, the shape of a
// count; a share, a date and a larger number are not.
func TestSmallIntegerValuesAreSuppressed(t *testing.T) {
	d := *sampleRecords()[KindDetection].(*Detection)
	d.ObservedValue, d.ExpectedMin, d.ExpectedMax = val("7"), val("1.0000"), val("2026-11-01")
	data, err := EncodeBatch(NewBatch(t0, []Envelope{envelopeOf(t, "spoke-a", &d)}), SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	got := b.Envelopes[0].Record.(*Detection)
	if *got.ObservedValue != SuppressedMarker || *got.ExpectedMin != "1.0000" || *got.ExpectedMax != "2026-11-01" {
		t.Errorf("got %s, %s, %s", *got.ObservedValue, *got.ExpectedMin, *got.ExpectedMax)
	}
}

// A step's row count is suppressed; its released rows are the releaser's
// decision and are sent as released.
func TestResultRowCountsAreSuppressed(t *testing.T) {
	r := *sampleRecords()[KindRunbookResult].(*RunbookResult)
	r.Steps = []ResultStep{{StepID: "s", Type: "query", Status: "completed", RowCount: CountOf(3),
		Rows: ReleaseRows([]map[string]any{{"n": 3}})}}
	data, err := EncodeEnvelope(envelopeOf(t, "spoke-a", &r), SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"row_count":"1-10"`) || !strings.Contains(string(data), `"rows":[{"n":3}]`) {
		t.Errorf("got %s", data)
	}
}

// Suppressing what was suppressed changes nothing, so a hub re-encoding a
// spoke's record can only narrow it.
func TestSuppressionIsIdempotent(t *testing.T) {
	first := encodeRun(t, SuppressSmallCounts, 3, 0)
	data, err := EncodeBatch(NewBatch(t0, []Envelope{envelopeOf(t, "spoke-a", first)}), SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	got := b.Envelopes[0].Record.(*PipelineRun)
	if !got.MainInputRecordsCount.Suppressed() {
		t.Error("a suppressed count came back unsuppressed")
	}
	if v, ok := got.DroppedRecordsCount.Value(); !ok || v != 0 {
		t.Errorf("0 became %d (%v)", v, ok)
	}
}

// The deployment's choice is read when the publisher asks, not when the
// package loads, and only "true" turns suppression off.
func TestSuppressionFromEnvIsReadWhenCalled(t *testing.T) {
	for value, suppresses := range map[string]bool{"": true, "false": true, "1": true, "yes": true, "true": false, "TRUE": false} {
		t.Setenv(NoACODataEnv, value)
		if got := SuppressionFromEnv().Suppresses(); got != suppresses {
			t.Errorf("%s=%q: suppresses %v, want %v", NoACODataEnv, value, got, suppresses)
		}
	}
}
