package contract

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// ForwardKindsEnv names the record kinds a hub that is also a spoke forwards
// to its parent, comma-separated. Unset forwards every telemetry kind.
const ForwardKindsEnv = "JETS_HUB_FORWARD_KINDS"

// NewEnvelope makes the envelope of a record at its origin: path empty, and
// the origin as sender. For a request, origin is the spoke it is addressed to
// and there is no sender: the hub writes it into its own bucket.
func NewEnvelope(origin string, rec Record, now time.Time) (Envelope, error) {
	if rec == nil {
		return Envelope{}, refuse(RefusedMissingField, ScopeEnvelope, "record")
	}
	if !ValidStackID(origin) {
		return Envelope{}, refuse(RefusedInvalidValue, ScopeEnvelope, "origin")
	}
	sender := origin
	if !rec.Kind().IsUp() {
		sender = ""
	}
	return Envelope{
		ContractVersion: ContractVersion,
		Kind:            rec.Kind(),
		Origin:          origin,
		Path:            []string{},
		Sender:          sender,
		SentAt:          now.UTC(),
		Record:          rec,
	}, nil
}

// Forward returns the envelope a hub writes to its own parent for a record it
// received: hub appended to the path and made the sender, the origin and the
// record kept as they were. It refuses a control kind (control goes one hop),
// an invalid stack_id, and a hub already on the record's path or its origin,
// which would make a cycle.
func Forward(e Envelope, hub string, now time.Time) (Envelope, error) {
	if !e.Kind.IsTelemetry() {
		return Envelope{}, refuse(RefusedUnknownKind, ScopeEnvelope, "kind")
	}
	if !ValidStackID(hub) {
		return Envelope{}, refuse(RefusedInvalidValue, ScopeEnvelope, "sender")
	}
	if hub == e.Origin || slices.Contains(e.Path, hub) {
		return Envelope{}, refuse(RefusedInvalidPath, ScopeEnvelope, "path")
	}
	path := make([]string, 0, len(e.Path)+1)
	path = append(append(path, e.Path...), hub)
	return Envelope{
		ContractVersion: ContractVersion,
		Kind:            e.Kind,
		Origin:          e.Origin,
		Path:            path,
		Sender:          hub,
		SentAt:          now.UTC(),
		Record:          e.Record,
	}, nil
}

// NewBatch makes a batch of envelopes with a new id for the time now.
func NewBatch(now time.Time, envelopes []Envelope) Batch {
	return Batch{BatchID: NewID(now), Envelopes: envelopes}
}

// KindSet is the kinds a hop forwards. Make one with ParseForwardKinds or
// ForwardKindsFromEnv; the zero value forwards nothing.
type KindSet struct {
	kinds map[Kind]bool
}

// Has reports whether k is in the set.
func (s KindSet) Has(k Kind) bool { return s.kinds[k] }

// Kinds lists the set, in the registry's order.
func (s KindSet) Kinds() []Kind {
	var out []Kind
	for _, k := range Kinds() {
		if s.kinds[k] {
			out = append(out, k)
		}
	}
	return out
}

// ParseForwardKinds reads a JETS_HUB_FORWARD_KINDS value: kinds separated by
// commas, each a telemetry kind. Empty means every telemetry kind. A name that
// is not a telemetry kind is an error rather than ignored, so a typo does not
// silently forward less than the operator meant, and a control kind is refused
// because control goes one hop.
func ParseForwardKinds(value string) (KindSet, error) {
	set := KindSet{kinds: map[Kind]bool{}}
	if strings.TrimSpace(value) == "" {
		for _, k := range TelemetryKinds() {
			set.kinds[k] = true
		}
		return set, nil
	}
	for _, part := range strings.Split(value, ",") {
		k := Kind(strings.TrimSpace(part))
		if k == "" {
			continue
		}
		if !k.IsTelemetry() {
			return KindSet{}, fmt.Errorf("%s: %q is not a kind a hub forwards (want one of %v)",
				ForwardKindsEnv, k, TelemetryKinds())
		}
		set.kinds[k] = true
	}
	return set, nil
}

// ForwardKindsFromEnv reads JETS_HUB_FORWARD_KINDS when called.
func ForwardKindsFromEnv() (KindSet, error) {
	return ParseForwardKinds(os.Getenv(ForwardKindsEnv))
}

// Narrow returns the envelopes of b whose kind is in kinds, in order, each
// unchanged. It can only drop: it adds no envelope and changes no record, so a
// hop narrows the contract and never widens it.
func Narrow(b Batch, kinds KindSet) Batch {
	out := Batch{BatchID: b.BatchID}
	for _, e := range b.Envelopes {
		if kinds.Has(e.Kind) {
			out.Envelopes = append(out.Envelopes, e)
		}
	}
	return out
}
