package contract

import (
	"encoding/json"
	"testing"
)

// newValue stands for a value a newer release added to an open enum's
// vocabulary: a well-formed token this release does not know.
const newValue = "a_value_added_later"

func runWithFailureSource(source *string) *PipelineRun {
	r := *sampleRecords()[KindPipelineRun].(*PipelineRun)
	r.FailureSource = source
	return &r
}

// At its origin, an open enum is closed: a spoke never sends a value its own
// code does not know, and every value of the vocabulary, or none, is sent.
func TestAnOpenEnumIsClosedAtItsOrigin(t *testing.T) {
	e := envelopeOf(t, "spoke-a", runWithFailureSource(ptr(newValue)))
	_, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression)
	if refusalClass(err) != RefusedInvalidValue {
		t.Fatalf("a value outside the vocabulary encoded at its origin: %v", err)
	}
	if ce := err.(*Error); ce.Scope != string(KindPipelineRun) || ce.Field != "failure_source" {
		t.Errorf("refused at %s.%s, want pipeline_run.failure_source", ce.Scope, ce.Field)
	}
	for _, v := range vocabFailureSources {
		e := envelopeOf(t, "spoke-a", runWithFailureSource(ptr(v)))
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	e = envelopeOf(t, "spoke-a", runWithFailureSource(nil))
	if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); err != nil {
		t.Errorf("no failure source: %v", err)
	}
}

// A decoder takes any token for an open enum, as it did when the field was a
// token: a hub on an older release reads a batch carrying a value a newer
// release added, and the rest of the batch with it. It still refuses what a
// token refuses.
func TestAnOpenEnumIsOpenWhenDecoded(t *testing.T) {
	if err := decodeRefusal(t, func(b map[string]any) { recAt(b, 1)["failure_source"] = newValue }); err != nil {
		t.Errorf("a batch carrying a new value refused: %v", err)
	}
	if err := decodeRefusal(t, func(b map[string]any) { recAt(b, 1)["failure_source"] = "two words" }); refusalClass(err) != RefusedInvalidValue {
		t.Errorf("prose in an open enum: %v", err)
	}
	if err := decodeRefusal(t, func(b map[string]any) { recAt(b, 1)["failure_source"] = 7 }); refusalClass(err) != RefusedInvalidValue {
		t.Errorf("a number in an open enum: %v", err)
	}
}

// A hub forwards a record it received as it was written: an envelope with a
// path is not at its origin, so its open enums are not checked against this
// release's vocabulary, and the record is decoded at the next hop unchanged.
func TestAnOpenEnumIsForwardedAsReceived(t *testing.T) {
	e := envelopeOf(t, "spoke-a", runWithFailureSource(ptr(newValue)))
	fwd, err := Forward(e, "hub-1", t0)
	if err != nil {
		t.Fatal(err)
	}
	data, err := EncodeBatch(NewBatch(t0, []Envelope{fwd}), NoSuppression)
	if err != nil {
		t.Fatalf("a received value was not forwarded: %v", err)
	}
	b, err := DecodeBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Envelopes[0].Record.(*PipelineRun).FailureSource; got == nil || *got != newValue {
		t.Errorf("forwarded as %v", got)
	}
}

// One envelope's refusal at its origin refuses nothing else: encoded alone,
// as the publisher checks each envelope, the other kinds still encode.
func TestAnOpenEnumRefusesOnlyItsEnvelope(t *testing.T) {
	recs := sampleRecords()
	recs[KindPipelineRun] = runWithFailureSource(ptr(newValue))
	for _, k := range TelemetryKinds() {
		_, err := EncodeBatch(NewBatch(t0, []Envelope{envelopeOf(t, "spoke-a", recs[k])}), NoSuppression)
		if (err != nil) != (k == KindPipelineRun) {
			t.Errorf("%s: %v", k, err)
		}
	}
}

// The check reads one envelope, as EncodeEnvelope passes it, by its path as a
// batch's envelopes are read, and leaves a tree of the wrong shape to the
// shape check that runs before it.
func TestTheOriginCheckReadsThePath(t *testing.T) {
	if err := checkOriginVocabularies(ScopeEnvelope, map[string]any{
		"kind": string(KindPipelineRun), "path": []any{},
		"record": map[string]any{"failure_source": newValue},
	}); refusalClass(err) != RefusedInvalidValue {
		t.Errorf("one envelope at its origin: %v", err)
	}
	if err := checkOriginVocabularies(ScopeEnvelope, map[string]any{
		"kind": string(KindPipelineRun), "path": []any{"hub-1"},
		"record": map[string]any{"failure_source": newValue},
	}); err != nil {
		t.Errorf("one envelope forwarded: %v", err)
	}
	var tree any
	_ = json.Unmarshal([]byte(`{"envelopes": "not a list"}`), &tree)
	if err := checkOriginVocabularies(ScopeBatch, tree); err != nil {
		t.Errorf("a batch of the wrong shape, which validateBatch refuses first: %v", err)
	}
}
