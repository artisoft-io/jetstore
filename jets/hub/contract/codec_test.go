package contract

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 20, 15, 30, 12, 123000000, time.UTC)

func ptr[T any](v T) *T { return &v }

func val(s string) *Value {
	v, ok := ValueOf(s)
	if !ok {
		panic("not a value: " + s)
	}
	return v
}

// sampleRecords is one record of every kind, every field set where it may be.
func sampleRecords() map[Kind]Record {
	return map[Kind]Record{
		KindFleetState: &FleetState{JetstoreVersion: "1767225600", WorkspaceName: "jets_ws",
			WorkspaceVersion: ptr("2026-12-20 10:11:12"), WorkspaceCommit: ptr("0123456789abcdef0123456789abcdef01234567"),
			PublisherContractVersion: ContractVersion, ObservedAt: t0},
		KindPipelineRun: &PipelineRun{RunKey: 42, Client: "client_a", Org: ptr("org_b"), ProcessName: "Sample Process",
			MainObjectType: "SampleObject", Status: "failed", FailureClass: ptr("States.TaskFailed"),
			FailureSource: ptr("lambda_error_message"), StartTime: t0, LastUpdate: t0.Add(time.Minute),
			WorkspaceVersion: ptr("2026-12-20 10:11:12"), MainInputRecordsCount: CountOf(1200),
			DroppedRecordsCount: CountOf(0)},
		KindAlarmState: &AlarmState{AlarmName: "jetstore-apiserver-errors", State: "ALARM", ChangedAt: t0},
		KindDetection: &Detection{DetectionKind: DetectionAnomaly, DetectionRef: RefOf("detect.volume/42"),
			RunKey: ptr(int64(42)), SignalType: ptr("volume"), SubjectType: ptr("run"),
			ObservedValue: val("1200"), ExpectedMin: val("1500"), ExpectedMax: val("2500"), DetectedAt: t0},
		KindRunbookResult: &RunbookResult{RequestID: NewID(t0), Runbook: "weekly-checks", RunKey: 7,
			Status: "completed", StartedAt: t0, FinishedAt: ptr(t0.Add(time.Hour)), ReleasedAt: t0.Add(2 * time.Hour),
			ReleasedByRole: ptr("designated_admin"),
			Steps: []ResultStep{
				{StepID: "count_rows", Iteration: 0, Type: "query", Status: "completed", RowCount: CountOf(250),
					Rows: ReleaseRows([]map[string]any{{"n": json.Number("250")}})},
				{StepID: "rows_present", Iteration: 0, Type: "assert", Status: "completed", AssertOutcome: ptr(AssertHeld)},
			}},
		KindRequest: &Request{RequestID: NewID(t0), RequestKind: RequestRunRunbook, Runbook: ptr("weekly-checks"),
			Parameters:      Parameters{"period": json.RawMessage(`"2026-11"`), "limit": json.RawMessage(`10`)},
			RequestedByRole: "designated_admin", RequestedAt: t0},
		KindAck: &Ack{RequestID: NewID(t0), Outcome: AckAccepted, RunKey: ptr(int64(7)), AckedAt: t0},
	}
}

func envelopeOf(t *testing.T, origin string, rec Record) Envelope {
	t.Helper()
	e, err := NewEnvelope(origin, rec, t0)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func refusalClass(err error) RefusalClass {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Class
	}
	return ""
}

// Every kind encodes and decodes back to what was encoded, with no
// suppression in the way.
func TestEveryKindRoundTrips(t *testing.T) {
	recs := sampleRecords()
	var envs []Envelope
	for _, k := range TelemetryKinds() {
		envs = append(envs, envelopeOf(t, "spoke-a", recs[k]))
	}
	data, err := EncodeBatch(NewBatch(t0, envs), NoSuppression)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Envelopes) != len(envs) {
		t.Fatalf("decoded %d envelopes, want %d", len(b.Envelopes), len(envs))
	}
	for i := range envs {
		if !reflect.DeepEqual(b.Envelopes[i], envs[i]) {
			t.Errorf("envelope %d (%s):\n got %#v\nwant %#v", i, envs[i].Kind, b.Envelopes[i].Record, envs[i].Record)
		}
	}
	for _, k := range []Kind{KindRunbookResult, KindRequest, KindAck} {
		e := envelopeOf(t, "spoke-a", recs[k])
		data, err := EncodeEnvelope(e, NoSuppression)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		got, err := DecodeEnvelope(data, k)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if !reflect.DeepEqual(*got, e) {
			t.Errorf("%s:\n got %#v\nwant %#v", k, got.Record, e.Record)
		}
	}
}

// decodeRefusal decodes a batch after edit has changed its JSON tree, and
// returns the refusal.
func decodeRefusal(t *testing.T, edit func(batch map[string]any)) error {
	t.Helper()
	recs := sampleRecords()
	var envs []Envelope
	for _, k := range TelemetryKinds() {
		envs = append(envs, envelopeOf(t, "spoke-a", recs[k]))
	}
	data, err := EncodeBatch(NewBatch(t0, envs), NoSuppression)
	if err != nil {
		t.Fatal(err)
	}
	tree, _ := readTree(data)
	edit(tree.(map[string]any))
	data, err = json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodeBatch(data)
	return err
}

func envAt(b map[string]any, i int) map[string]any {
	return b["envelopes"].([]any)[i].(map[string]any)
}

func recAt(b map[string]any, i int) map[string]any { return envAt(b, i)["record"].(map[string]any) }

func TestDecodeRefuses(t *testing.T) {
	const secret = "MEMBER-12345"
	cases := []struct {
		name string
		want RefusalClass
		edit func(b map[string]any)
	}{
		{"an unknown field on the batch", RefusedUnknownField, func(b map[string]any) { b[secret] = 1 }},
		{"an unknown field on an envelope", RefusedUnknownField, func(b map[string]any) { envAt(b, 0)[secret] = 1 }},
		{"an unknown field on a record", RefusedUnknownField, func(b map[string]any) { recAt(b, 1)["failure_details"] = secret }},
		{"another contract version", RefusedUnsupportedVersion, func(b map[string]any) { envAt(b, 0)["contract_version"] = 2 }},
		{"an unknown kind", RefusedUnknownKind, func(b map[string]any) { envAt(b, 0)["kind"] = "patient" }},
		{"a control kind in a batch", RefusedUnknownKind, func(b map[string]any) {
			envAt(b, 0)["kind"] = string(KindAck)
			envAt(b, 0)["record"] = map[string]any{"request_id": NewID(t0), "outcome": "accepted",
				"refusal_class": nil, "run_key": 1, "acked_at": t0.Format(time.RFC3339)}
		}},
		{"a field missing", RefusedMissingField, func(b map[string]any) { delete(recAt(b, 1), "org") }},
		{"a required field null", RefusedMissingField, func(b map[string]any) { recAt(b, 1)["client"] = nil }},
		{"a file key in a name", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["client"] = "client=client_a/" + secret }},
		{"a path in a name", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["main_object_type"] = "inbound/" + secret + ".csv" }},
		{"an email in a name", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["process_name"] = secret + "@example.com" }},
		{"prose in a token", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["failure_class"] = "member " + secret + " failed" }},
		{"prose in a value", RefusedInvalidValue, func(b map[string]any) { recAt(b, 3)["observed_value"] = "0 records outside" }},
		{"a negative count", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["dropped_records_count"] = -1 }},
		{"a word for a count", RefusedInvalidValue, func(b map[string]any) { recAt(b, 1)["dropped_records_count"] = secret }},
		{"an enum value outside the vocabulary", RefusedInvalidValue, func(b map[string]any) { recAt(b, 2)["state"] = secret }},
		{"a hypothesis field on an anomaly", RefusedInvalidValue, func(b map[string]any) { recAt(b, 3)["confidence"] = 0.5 }},
		{"a stack_id of the wrong shape", RefusedInvalidValue, func(b map[string]any) {
			envAt(b, 0)["origin"] = "Spoke_A"
			envAt(b, 0)["sender"] = "Spoke_A"
		}},
		{"a sender that is not the origin", RefusedInvalidPath, func(b map[string]any) { envAt(b, 0)["sender"] = "spoke-b" }},
		{"two senders in one batch", RefusedInvalidPath, func(b map[string]any) {
			envAt(b, 0)["origin"] = "spoke-b"
			envAt(b, 0)["sender"] = "spoke-b"
		}},
		{"a path that repeats a stack_id", RefusedInvalidPath, func(b map[string]any) {
			for i := range b["envelopes"].([]any) {
				envAt(b, i)["path"] = []any{"hub-1", "spoke-a"}
				envAt(b, i)["sender"] = "spoke-a"
			}
		}},
		{"no envelope", RefusedEmptyBatch, func(b map[string]any) { b["envelopes"] = []any{} }},
		{"a bad batch id", RefusedInvalidValue, func(b map[string]any) { b["batch_id"] = secret }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := decodeRefusal(t, c.edit)
			if err == nil {
				t.Fatal("decoded")
			}
			if got := refusalClass(err); got != c.want {
				t.Errorf("refused as %q (%v), want %q", got, err, c.want)
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "example.com") {
				t.Errorf("the refusal quotes the refused content: %v", err)
			}
		})
	}
}

func TestDecodeRefusesMalformedInput(t *testing.T) {
	recs := sampleRecords()
	data, err := EncodeBatch(NewBatch(t0, []Envelope{envelopeOf(t, "spoke-a", recs[KindFleetState])}), NoSuppression)
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string][]byte{
		"not json":      []byte("member 12345"),
		"trailing data": append(append([]byte{}, data...), []byte(` {"x":1}`)...),
		"a list":        []byte(`[]`),
	} {
		if _, err := DecodeBatch(in); refusalClass(err) != RefusedMalformed {
			t.Errorf("%s: refused as %v, want malformed", name, err)
		}
	}
}

// A single object is decoded only as the kind its reader expects.
func TestDecodeEnvelopeRefusesAnotherKind(t *testing.T) {
	e := envelopeOf(t, "spoke-a", sampleRecords()[KindAck])
	data, err := EncodeEnvelope(e, NoSuppression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeEnvelope(data, KindRunbookResult); refusalClass(err) != RefusedUnknownKind {
		t.Errorf("an ack read as a result: %v", err)
	}
}

func TestEncodeRefuses(t *testing.T) {
	recs := sampleRecords()
	t.Run("a record of another kind", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", recs[KindFleetState])
		e.Kind = KindPipelineRun
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); refusalClass(err) != RefusedUnknownKind {
			t.Errorf("got %v", err)
		}
	})
	t.Run("no record", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", recs[KindFleetState])
		e.Record = nil
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); refusalClass(err) != RefusedMissingField {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a required field empty", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", &AlarmState{AlarmName: "a", State: "OK"})
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); refusalClass(err) != RefusedInvalidValue {
			t.Errorf("a zero time encoded: %v", err)
		}
	})
	t.Run("a file key in a name", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", &AlarmState{AlarmName: "client=a/org=b/x.csv", State: "OK", ChangedAt: t0})
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); refusalClass(err) != RefusedInvalidValue {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a released row holding an object", func(t *testing.T) {
		r := *recs[KindRunbookResult].(*RunbookResult)
		r.Steps = []ResultStep{{StepID: "s", Type: "query", Status: "completed",
			Rows: ReleaseRows([]map[string]any{{"nested": map[string]any{"a": 1}}})}}
		e := envelopeOf(t, "spoke-a", &r)
		if _, err := EncodeEnvelope(e, NoSuppression); refusalClass(err) != RefusedInvalidValue {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a control kind in a batch", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", recs[KindAck])
		if _, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression); refusalClass(err) != RefusedUnknownKind {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a request with a sender", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", recs[KindRequest])
		e.Sender = "hub-1"
		if _, err := EncodeEnvelope(e, NoSuppression); refusalClass(err) != RefusedInvalidPath {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a refused ack without a class", func(t *testing.T) {
		e := envelopeOf(t, "spoke-a", &Ack{RequestID: NewID(t0), Outcome: AckRefused, AckedAt: t0})
		if _, err := EncodeEnvelope(e, NoSuppression); refusalClass(err) != RefusedInvalidValue {
			t.Errorf("got %v", err)
		}
	})
}

// The registry check refuses a key it does not name even when the typed
// structs could not produce one: it is the run-time half of
// TestEveryStructFieldIsRegistered.
func TestTheCheckRefusesAnUnregisteredKey(t *testing.T) {
	e := envelopeOf(t, "spoke-a", sampleRecords()[KindPipelineRun])
	raw, _ := json.Marshal(e)
	tree, _ := readTree(raw)
	tree.(map[string]any)["record"].(map[string]any)["main_input_file_key"] = "client=a/x.csv"
	if err := validateEnvelope(tree); refusalClass(err) != RefusedUnknownField {
		t.Errorf("got %v", err)
	}
}

// A local time encodes as the instant it names, in UTC.
func TestTimesEncodeInUTC(t *testing.T) {
	local := time.FixedZone("EST", -5*3600)
	e := envelopeOf(t, "spoke-a", &AlarmState{AlarmName: "a", State: "OK", ChangedAt: t0.In(local)})
	data, err := EncodeBatch(NewBatch(t0, []Envelope{e}), NoSuppression)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"changed_at":"2026-12-20T15:30:12.123Z"`) {
		t.Errorf("not in UTC: %s", data)
	}
}

func TestIDs(t *testing.T) {
	a, b := NewID(t0), NewID(t0.Add(time.Millisecond))
	if !ValidID(a) || !ValidID(b) || !(a < b) {
		t.Errorf("ids %q and %q: valid and in time order expected", a, b)
	}
	if !strings.HasPrefix(a, "20261220T153012.123Z-") {
		t.Errorf("id %q does not start with its time", a)
	}
	for _, s := range []string{"spoke-a", "a", "0abc-def", strings.Repeat("a", 40)} {
		if !ValidStackID(s) {
			t.Errorf("%q refused as a stack_id", s)
		}
	}
	for _, s := range []string{"", "-a", "Spoke", "a_b", "a.b", strings.Repeat("a", 41), "a/b"} {
		if ValidStackID(s) {
			t.Errorf("%q accepted as a stack_id", s)
		}
	}
}
