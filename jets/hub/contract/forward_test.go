package contract

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Forward appends the forwarding hub to the path and makes it the sender,
// and keeps the origin and the record.
func TestForwardKeepsTheOrigin(t *testing.T) {
	rec := sampleRecords()[KindPipelineRun]
	e := envelopeOf(t, "spoke-a", rec)
	f1, err := Forward(e, "hub-1", t0)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := Forward(f1, "hub-2", t0)
	if err != nil {
		t.Fatal(err)
	}
	if f2.Origin != "spoke-a" || !slices.Equal(f2.Path, []string{"hub-1", "hub-2"}) || f2.Sender != "hub-2" || f2.Record != rec {
		t.Errorf("forwarded twice: %+v", f2)
	}
	if len(e.Path) != 0 || len(f1.Path) != 1 {
		t.Errorf("forwarding changed the envelope it was given: %v, %v", e.Path, f1.Path)
	}
	data, err := EncodeBatch(NewBatch(t0, []Envelope{f2}), SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBatch(data); err != nil {
		t.Errorf("a forwarded envelope does not decode: %v", err)
	}
}

func TestForwardRefuses(t *testing.T) {
	recs := sampleRecords()
	e := envelopeOf(t, "spoke-a", recs[KindPipelineRun])
	f1, _ := Forward(e, "hub-1", t0)
	for name, c := range map[string]struct {
		e   Envelope
		hub string
	}{
		"the origin as the hub":   {e, "spoke-a"},
		"a hub already on path":   {f1, "hub-1"},
		"an invalid stack_id":     {e, "Hub_1"},
		"a control kind (ack)":    {envelopeOf(t, "spoke-a", recs[KindAck]), "hub-1"},
		"a control kind (result)": {envelopeOf(t, "spoke-a", recs[KindRunbookResult]), "hub-1"},
	} {
		if _, err := Forward(c.e, c.hub, t0); err == nil {
			t.Errorf("%s: forwarded", name)
		}
	}
}

func TestParseForwardKinds(t *testing.T) {
	all, err := ParseForwardKinds("")
	if err != nil || !slices.Equal(all.Kinds(), TelemetryKinds()) {
		t.Errorf("unset: %v, %v; want every telemetry kind", all.Kinds(), err)
	}
	some, err := ParseForwardKinds(" pipeline_run , alarm_state,")
	if err != nil || !slices.Equal(some.Kinds(), []Kind{KindPipelineRun, KindAlarmState}) {
		t.Errorf("two kinds: %v, %v", some.Kinds(), err)
	}
	for _, bad := range []string{"pipeline_runs", "ack", "request", "runbook_result"} {
		if _, err := ParseForwardKinds(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	t.Setenv(ForwardKindsEnv, "fleet_state")
	if s, err := ForwardKindsFromEnv(); err != nil || !slices.Equal(s.Kinds(), []Kind{KindFleetState}) {
		t.Errorf("from the environment: %v, %v", s.Kinds(), err)
	}
	var zero KindSet
	if len(zero.Kinds()) != 0 {
		t.Error("the zero KindSet forwards something")
	}
}

// fieldPaths is every key path of an encoded envelope, with its kind:
// what a hop could widen.
func fieldPaths(t *testing.T, e Envelope) []string {
	t.Helper()
	data, err := EncodeBatch(NewBatch(t0, []Envelope{e}), SuppressSmallCounts)
	if err != nil {
		t.Fatal(err)
	}
	tree, _ := readTree(data)
	var out []string
	var walkKeys func(prefix string, v any)
	walkKeys = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				out = append(out, prefix+"."+k)
				walkKeys(prefix+"."+k, c)
			}
		case []any:
			for _, c := range x {
				walkKeys(prefix+"[]", c)
			}
		}
	}
	walkKeys(string(e.Kind), tree.(map[string]any)["envelopes"].([]any)[0])
	return out
}

// Narrow only drops. For random batches and random kind sets: every envelope
// it returns is one it was given, unchanged and in order, of a kind in the
// set; it adds no kind and no field.
func TestNarrowOnlyDrops(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	recs := sampleRecords()
	kinds := TelemetryKinds()
	for trial := 0; trial < 200; trial++ {
		var in []Envelope
		for i := rng.Intn(8); i >= 0; i-- {
			in = append(in, envelopeOf(t, "spoke-a", recs[kinds[rng.Intn(len(kinds))]]))
		}
		var names []string
		for _, k := range kinds {
			if rng.Intn(2) == 0 {
				names = append(names, string(k))
			}
		}
		set, err := ParseForwardKinds(strings.Join(names, ","))
		if err != nil {
			t.Fatal(err)
		}
		b := Batch{BatchID: NewID(t0), Envelopes: in}
		before, _ := json.Marshal(b)
		out := Narrow(b, set)
		after, _ := json.Marshal(b)
		if !bytes.Equal(before, after) {
			t.Fatal("Narrow changed the batch it was given")
		}
		inPaths := map[string]bool{}
		for _, e := range in {
			for _, p := range fieldPaths(t, e) {
				inPaths[p] = true
			}
		}
		j := 0
		for _, e := range out.Envelopes {
			if !set.Has(e.Kind) {
				t.Fatalf("Narrow kept a %s outside %v", e.Kind, set.Kinds())
			}
			for j < len(in) && !reflect.DeepEqual(in[j], e) {
				j++
			}
			if j == len(in) {
				t.Fatalf("Narrow returned an envelope it was not given, or out of order")
			}
			j++
			for _, p := range fieldPaths(t, e) {
				if !inPaths[p] {
					t.Fatalf("Narrow added the field %s", p)
				}
			}
		}
		want := 0
		for _, e := range in {
			if set.Has(e.Kind) {
				want++
			}
		}
		if len(out.Envelopes) != want {
			t.Fatalf("Narrow kept %d of the %d envelopes in the set", len(out.Envelopes), want)
		}
	}
}

// A request has no sender and no path, and is addressed to its origin.
func TestARequestEnvelope(t *testing.T) {
	e, err := NewEnvelope("spoke-a", sampleRecords()[KindRequest], t0.In(time.FixedZone("x", 3600)))
	if err != nil {
		t.Fatal(err)
	}
	if e.Sender != "" || len(e.Path) != 0 || e.Origin != "spoke-a" || e.SentAt.Location() != time.UTC {
		t.Errorf("request envelope %+v", e)
	}
	if _, err := NewEnvelope("Spoke A", sampleRecords()[KindRequest], t0); err == nil {
		t.Error("an invalid origin was accepted")
	}
}
