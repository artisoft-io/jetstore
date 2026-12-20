package contract

import (
	"encoding/json"
	"slices"
	"testing"
)

// closedEnums are the enums whose reader acts on the value, so that a value
// it does not know is refused rather than read (the ContractVersion comment
// says why each). Every other enum of the registry is open.
var closedEnums = []string{"envelope.kind", "alarm_state.state", "detection.detection_kind", "ack.outcome"}

// The registry's enums are open, or named here: closing one, or opening one
// that is named, is a decision this test makes visible.
func TestEveryEnumIsOpenOrNamed(t *testing.T) {
	var closed []string
	for _, f := range Fields() {
		key := f.Scope + "." + f.Name
		switch f.Type {
		case FieldEnum:
			closed = append(closed, key)
		case FieldOpenEnum:
			if slices.Contains(closedEnums, key) {
				t.Errorf("%s is open, and named as closed", key)
			}
		}
	}
	slices.Sort(closed)
	want := slices.Sorted(slices.Values(closedEnums))
	if !slices.Equal(closed, want) {
		t.Errorf("the closed enums are %v, want %v", closed, want)
	}
}

// enumSamples are records of every kind holding a value in every enum field:
// sampleRecords, with a hypothesis and a refused ack beside its anomaly and
// its accepted ack.
func enumSamples() []Record {
	var out []Record
	for _, k := range Kinds() {
		out = append(out, sampleRecords()[k])
	}
	return append(out,
		&Detection{DetectionKind: DetectionHypothesis, DetectionRef: RefOf("rca/42"), RunKey: ptr(int64(42)),
			CauseCategory: ptr("parse_failure"), Locus: ptr("worker_failed"), Confidence: ptr(0.8), DetectedAt: t0},
		&Ack{RequestID: NewID(t0), Outcome: AckRefused, RefusalClass: ptr(AckRefusedNotPermitted), AckedAt: t0})
}

// withValue encodes rec as one envelope at its origin, sets the first non-null
// value of field (scope, name) to value in the encoded tree, and returns the
// tree, or nil when rec holds no value of that field.
func withValue(t *testing.T, rec Record, scope, name, value string) map[string]any {
	t.Helper()
	data, err := EncodeEnvelope(envelopeOf(t, "spoke-a", rec), NoSuppression)
	if err != nil {
		t.Fatalf("%s: %v", rec.Kind(), err)
	}
	tree, err := readTree(data)
	if err != nil {
		t.Fatal(err)
	}
	set := false
	walk(ScopeEnvelope, tree, func(f Field, obj map[string]any) {
		if !set && f.Scope == scope && f.Name == name && obj[f.Name] != nil {
			obj[f.Name], set = value, true
		}
	})
	if !set {
		return nil
	}
	return tree.(map[string]any)
}

// Every open enum is read as any token, a value its vocabulary does not have
// included, and is still closed where its record starts.
func TestEveryOpenEnumIsReadAsAnyToken(t *testing.T) {
	for _, f := range Fields() {
		if f.Type != FieldOpenEnum {
			continue
		}
		key := f.Scope + "." + f.Name
		found := false
		for _, rec := range enumSamples() {
			tree := withValue(t, rec, f.Scope, f.Name, newValue)
			if tree == nil {
				continue
			}
			found = true
			data, err := json.Marshal(tree)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeEnvelope(data, rec.Kind()); err != nil {
				t.Errorf("%s: a value added later is refused when decoded: %v", key, err)
			}
			err = checkOriginVocabularies(ScopeEnvelope, tree)
			if ce, ok := err.(*Error); !ok || ce.Class != RefusedInvalidValue || ce.Scope != f.Scope || ce.Field != f.Name {
				t.Errorf("%s: a value added later is not refused at its origin: %v", key, err)
			}
		}
		if !found {
			t.Errorf("%s: no sample holds a value of it", key)
		}
	}
}

// Every closed enum refuses a value its vocabulary does not have when it is
// decoded.
func TestEveryClosedEnumRefusesAnUnknownValue(t *testing.T) {
	for _, f := range Fields() {
		if f.Type != FieldEnum {
			continue
		}
		key := f.Scope + "." + f.Name
		found := false
		for _, rec := range enumSamples() {
			tree := withValue(t, rec, f.Scope, f.Name, newValue)
			if tree == nil {
				continue
			}
			found = true
			data, err := json.Marshal(tree)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeEnvelope(data, rec.Kind()); err == nil {
				t.Errorf("%s: a value outside the vocabulary decoded", key)
			}
		}
		if !found {
			t.Errorf("%s: no sample holds a value of it", key)
		}
	}
}
