package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// EncodeBatch encodes a batch for spokes/<account>/<stack_id>/telemetry/, applying
// suppression first. It refuses a batch that does not satisfy the contract:
// a field the registry does not name, a value of the wrong shape, a required
// field empty, a control kind, envelopes from more than one sender, or no
// envelope at all.
func EncodeBatch(b Batch, s Suppression) ([]byte, error) {
	for i := range b.Envelopes {
		if err := checkTyped(&b.Envelopes[i]); err != nil {
			return nil, err
		}
	}
	return encode(b, s, validateBatch, ScopeBatch)
}

// EncodeEnvelope encodes one envelope as an object of its own: a request, an
// ack or a runbook result. Suppression is applied first.
func EncodeEnvelope(e Envelope, s Suppression) ([]byte, error) {
	if err := checkTyped(&e); err != nil {
		return nil, err
	}
	return encode(e, s, validateEnvelope, ScopeEnvelope)
}

// checkTyped catches, before marshalling, what the JSON would not show: a nil
// record, and a record whose type is not the envelope's kind.
func checkTyped(e *Envelope) error {
	if e.Record == nil {
		return refuse(RefusedMissingField, ScopeEnvelope, "record")
	}
	if e.Record.Kind() != e.Kind {
		return refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
	}
	return nil
}

// encode marshals v, reads it back as JSON, checks it against the registry
// and, in an envelope at its origin, every open enum against its vocabulary,
// suppresses small counts, and marshals the checked tree. The check runs on
// what the typed value produced, so a struct field with no registry row is
// refused here even if the test that forbids it were skipped.
func encode(v any, s Suppression, validate func(any) error, scope string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		// A Count, Value or ReleasedRows refused its own content, or a value
		// json cannot encode (a NaN confidence).
		return nil, refuse(RefusedInvalidValue, scope, "")
	}
	tree, err := readTree(raw)
	if err != nil {
		return nil, err
	}
	normaliseTimes(scope, tree)
	if err := validate(tree); err != nil {
		return nil, err
	}
	if err := checkOriginVocabularies(scope, tree); err != nil {
		return nil, err
	}
	s.apply(scope, tree)
	return json.Marshal(tree)
}

// readTree decodes one JSON value, numbers kept as json.Number, refusing
// trailing data.
func readTree(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var tree any
	if err := d.Decode(&tree); err != nil {
		return nil, refuse(RefusedMalformed, "", "")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, refuse(RefusedMalformed, "", "")
	}
	return tree, nil
}

// DecodeBatch decodes a batch read from spokes/<account>/<stack_id>/telemetry/. It
// refuses anything EncodeBatch would refuse, an unknown field at any depth, an
// unknown kind and a contract version other than ContractVersion. An error is
// an *Error, whose Class is what jetsapi.hub_ingest_refusal records.
func DecodeBatch(data []byte) (*Batch, error) {
	tree, err := readTree(data)
	if err != nil {
		return nil, err
	}
	if err := validateBatch(tree); err != nil {
		return nil, err
	}
	var wire struct {
		BatchID   string            `json:"batch_id"`
		Envelopes []json.RawMessage `json:"envelopes"`
	}
	if err := strict(data, &wire); err != nil {
		return nil, err
	}
	b := &Batch{BatchID: wire.BatchID}
	for _, raw := range wire.Envelopes {
		e, err := decodeEnvelope(raw)
		if err != nil {
			return nil, err
		}
		b.Envelopes = append(b.Envelopes, *e)
	}
	return b, nil
}

// DecodeEnvelope decodes one envelope written as an object of its own, and
// refuses it unless its kind is want: the reader of a spoke's acks/ prefix
// says it expects an ack.
func DecodeEnvelope(data []byte, want Kind) (*Envelope, error) {
	tree, err := readTree(data)
	if err != nil {
		return nil, err
	}
	if err := validateEnvelope(tree); err != nil {
		return nil, err
	}
	if Kind(tree.(map[string]any)["kind"].(string)) != want {
		return nil, refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
	}
	return decodeEnvelope(data)
}

// decodeEnvelope decodes an envelope the registry check already passed into
// its typed form, with DisallowUnknownFields at both levels: the check and the
// types are two statements of the contract, and either refuses what the other
// would let through.
func decodeEnvelope(raw []byte) (*Envelope, error) {
	var wire struct {
		ContractVersion int             `json:"contract_version"`
		Kind            Kind            `json:"kind"`
		Origin          string          `json:"origin"`
		Path            []string        `json:"path"`
		Sender          string          `json:"sender"`
		SentAt          time.Time       `json:"sent_at"`
		Record          json.RawMessage `json:"record"`
	}
	if err := strict(raw, &wire); err != nil {
		return nil, err
	}
	spec, ok := kindSpecs[wire.Kind]
	if !ok {
		return nil, refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
	}
	rec := spec.newRecord()
	if err := strict(wire.Record, rec); err != nil {
		return nil, err
	}
	path := wire.Path
	if path == nil {
		path = []string{}
	}
	return &Envelope{
		ContractVersion: wire.ContractVersion,
		Kind:            wire.Kind,
		Origin:          wire.Origin,
		Path:            path,
		Sender:          wire.Sender,
		SentAt:          wire.SentAt,
		Record:          rec,
	}, nil
}

func strict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return refuse(RefusedMalformed, "", "")
	}
	return nil
}

// normaliseTimes rewrites every timestamp of the tree in UTC, so a caller
// that passed a local time encodes the instant it meant. A value that is not
// a time is left for the check to refuse.
func normaliseTimes(scope string, v any) {
	walk(scope, v, func(f Field, obj map[string]any) {
		if f.Type != FieldTimestamp {
			return
		}
		s, ok := obj[f.Name].(string)
		if !ok {
			return
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			obj[f.Name] = t.UTC().Format(time.RFC3339Nano)
		}
	})
}

// walk calls fn for every registered field of every object of the tree,
// descending into lists, envelopes' records and batches' envelopes.
func walk(scope string, v any, fn func(Field, map[string]any)) {
	obj, ok := v.(map[string]any)
	if !ok {
		return
	}
	for _, f := range FieldsOf(scope) {
		if _, present := obj[f.Name]; !present {
			continue
		}
		fn(f, obj)
		switch f.Type {
		case FieldList:
			if items, ok := obj[f.Name].([]any); ok {
				for _, item := range items {
					walk(f.Of, item, fn)
				}
			}
		case FieldRecord:
			if kind, ok := obj["kind"].(string); ok && Kind(kind).Known() {
				walk(kind, obj[f.Name], fn)
			}
		}
	}
}
