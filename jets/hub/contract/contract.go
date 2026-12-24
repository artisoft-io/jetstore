// Package contract is the hub's telemetry contract: the only thing that may
// cross from a spoke to its hub, from a hub to its own parent, and from a hub
// to a spoke.
//
// **The contract is a list of named fields, each reviewed** (Fields, in
// registry.go). Nothing else crosses. Three mechanisms hold that, and none of
// them depends on a caller remembering:
//
//   - Encoding refuses a value carrying a field the registry does not name, a
//     field it names with a value of the wrong shape, and a required field left
//     empty (EncodeBatch, EncodeEnvelope). The check runs on the JSON the typed
//     value produces, so a field added to a struct without a registry row is
//     refused at run time as well as by the test below.
//   - Decoding refuses an unknown field, an unknown contract version and an
//     unknown kind (DecodeBatch, DecodeEnvelope), and says only which rule was
//     broken (RefusalClass), never what the refused content was.
//   - TestEveryStructFieldIsRegistered walks every struct reachable from the
//     record types and fails on a JSON field with no registry row, a registry
//     row no struct carries, and a struct type the registry gives no scope.
//
// Free text never crosses: no field holds failure details, an error message, a
// file key, a user email, an input span's dates, an alarm's reason or an
// incident's evidence statement. A field that holds a name (FieldName) refuses
// '/', '@' and '=', which every file key and every email carries.
//
// Counts from 1 to 10 are replaced by a marker before encoding (Suppression),
// unless the publisher's deployment turned that off. A hub forwards records as
// it received them and computes no new total from them, so the package has no
// aggregate function: a sum over a suppressed count would undo the suppression.
//
// A hop may narrow what it forwards (Narrow, with JETS_HUB_FORWARD_KINDS) and
// never widen it: Narrow only drops envelopes, and Forward changes a record's
// path and sender and nothing else.
package contract

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"
)

// ContractVersion is the version this package encodes, and the only one it
// decodes. A change to the registry that a decoder of the previous version
// would refuse is a new version. A value added to a FieldEnum's vocabulary is
// one; a value added to a FieldOpenEnum's is not, since a decoder reads an open
// enum as any token and only its origin's encoder holds it to the vocabulary.
//
// Four fields stay FieldEnum because their reader acts on the value rather
// than storing, forwarding or showing it: envelope.kind names the record's
// fields; detection.detection_kind decides the detection's other fields (the
// crossChecks); ack.outcome moves the hub's request to accepted or refused
// (ackStatus, jets/hub/control, which has a case for each outcome and refuses
// an acknowledgement whose outcome it has none for); and alarm_state.state is what the hub counts as a firing
// alarm (transport.MetricFiringAlarms). A value added to one of them is a new version, and
// its readers are upgraded first: the hubs, and the spokes for a new kind of
// record a hub sends them.
// TestEveryEnumIsOpenOrNamed holds that list.
const ContractVersion = 1

// Kind names a record kind. The vocabulary is closed: Kinds lists it.
type Kind string

const (
	// KindFleetState is a stack's versions, published every cycle: it doubles
	// as the heartbeat.
	KindFleetState Kind = "fleet_state"
	// KindPipelineRun is one row of jetsapi.pipeline_execution_status, narrowed.
	KindPipelineRun Kind = "pipeline_run"
	// KindAlarmState is one of the stack's CloudWatch alarms and its state.
	KindAlarmState Kind = "alarm_state"
	// KindDetection is an anomaly or a causal hypothesis of the agentic layer,
	// narrowed to its closed vocabularies and its numbers.
	KindDetection Kind = "detection"
	// KindRunbookResult is the envelope of a released runbook result, written
	// by a spoke for a request its hub sent.
	KindRunbookResult Kind = "runbook_result"
	// KindRequest is written by a hub for one of its spokes.
	KindRequest Kind = "request"
	// KindAck is a spoke's answer to a request.
	KindAck Kind = "ack"
)

// kindSpec is what the package knows about a kind.
type kindSpec struct {
	// up is true for a record a spoke writes and its hub reads, false for a
	// record a hub writes and a spoke reads (a request).
	up bool
	// telemetry is true for the kinds a batch carries and a hub may forward
	// to its own parent. The control kinds (request, ack, runbook_result) are
	// one object each and go one hop only: control relayed through more than
	// one hop is not built.
	telemetry bool
	// identity names the fields that, with the origin, identify the subject
	// of a record: the hub keeps one row per identity (UNIQUE constraint on its
	// table), the latest received.
	identity []string
	// newRecord returns a zero record of the kind, to decode into.
	newRecord func() Record
}

var kindSpecs = map[Kind]kindSpec{
	KindFleetState:    {up: true, telemetry: true, identity: nil, newRecord: func() Record { return &FleetState{} }},
	KindPipelineRun:   {up: true, telemetry: true, identity: []string{"run_key"}, newRecord: func() Record { return &PipelineRun{} }},
	KindAlarmState:    {up: true, telemetry: true, identity: []string{"alarm_name"}, newRecord: func() Record { return &AlarmState{} }},
	KindDetection:     {up: true, telemetry: true, identity: []string{"detection_kind", "detection_ref"}, newRecord: func() Record { return &Detection{} }},
	KindRunbookResult: {up: true, telemetry: false, identity: []string{"request_id"}, newRecord: func() Record { return &RunbookResult{} }},
	KindRequest:       {up: false, telemetry: false, identity: []string{"request_id"}, newRecord: func() Record { return &Request{} }},
	KindAck:           {up: true, telemetry: false, identity: []string{"request_id"}, newRecord: func() Record { return &Ack{} }},
}

// Kinds is every record kind, in the order the registry lists them.
func Kinds() []Kind {
	return []Kind{KindFleetState, KindPipelineRun, KindAlarmState, KindDetection,
		KindRunbookResult, KindRequest, KindAck}
}

// TelemetryKinds are the kinds a batch carries and a hub may forward.
func TelemetryKinds() []Kind {
	var out []Kind
	for _, k := range Kinds() {
		if kindSpecs[k].telemetry {
			out = append(out, k)
		}
	}
	return out
}

// IsTelemetry reports whether k is a kind a batch carries.
func (k Kind) IsTelemetry() bool { return kindSpecs[k].telemetry }

// IsUp reports whether k is written by a spoke for its hub.
func (k Kind) IsUp() bool { return kindSpecs[k].up }

// Known reports whether k is in the vocabulary.
func (k Kind) Known() bool { _, ok := kindSpecs[k]; return ok }

// Identity names the fields that, with the record's origin, identify its
// subject.
func (k Kind) Identity() []string { return append([]string(nil), kindSpecs[k].identity...) }

// Record is one record of the contract. The interface is sealed: only the
// record types of this package implement it, so nothing else can be put in an
// envelope.
type Record interface {
	Kind() Kind
	isRecord()
}

func (*FleetState) Kind() Kind    { return KindFleetState }
func (*PipelineRun) Kind() Kind   { return KindPipelineRun }
func (*AlarmState) Kind() Kind    { return KindAlarmState }
func (*Detection) Kind() Kind     { return KindDetection }
func (*RunbookResult) Kind() Kind { return KindRunbookResult }
func (*Request) Kind() Kind       { return KindRequest }
func (*Ack) Kind() Kind           { return KindAck }

func (*FleetState) isRecord()    {}
func (*PipelineRun) isRecord()   {}
func (*AlarmState) isRecord()    {}
func (*Detection) isRecord()     {}
func (*RunbookResult) isRecord() {}
func (*Request) isRecord()       {}
func (*Ack) isRecord()           {}

// Envelope carries one record. Make one with NewEnvelope at the origin, or with
// Forward at a hub passing a record on; encoding checks every field either way.
type Envelope struct {
	ContractVersion int  `json:"contract_version"`
	Kind            Kind `json:"kind"`
	// Origin is the stack the record describes. For a request it is the
	// spoke the request is addressed to.
	Origin string `json:"origin"`
	// Path is the hubs the record passed through, in order, each appending
	// its own stack_id when it forwarded the record. Empty at the origin.
	Path []string `json:"path"`
	// Sender is the stack that wrote the object: the last of Path, or the
	// origin when Path is empty. Empty for a request, which a hub writes into
	// its own bucket.
	Sender string    `json:"sender"`
	SentAt time.Time `json:"sent_at"`
	Record Record    `json:"record"`
}

// Batch is what a spoke writes under spokes/<account>/<stack_id>/telemetry/: telemetry
// envelopes, all from one sender.
type Batch struct {
	BatchID   string     `json:"batch_id"`
	Envelopes []Envelope `json:"envelopes"`
}

var (
	stackIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	// idPattern is a batch id's and a request id's: an RFC 3339 basic UTC
	// timestamp with milliseconds, then 12 random hex digits, so ids sort by
	// time and are safe in an object name. It is the object name of
	// jets/hub/transport (NewName), held equal by TestIDsAreTransportNames.
	idPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[0-9a-f]{12}$`)
)

// ValidStackID reports whether s is a stack_id: ^[a-z0-9][a-z0-9-]{0,39}$.
func ValidStackID(s string) bool { return stackIDPattern.MatchString(s) }

// ValidID reports whether s is a batch id or a request id as NewID makes them.
func ValidID(s string) bool { return idPattern.MatchString(s) }

// NewID returns a batch id or a request id for the time now: its UTC time as
// 20060102T150405.000Z, a dash, and 12 random hex digits. Ids made later sort
// later, to the millisecond.
func NewID(now time.Time) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on the platforms JetStore runs on.
		panic(fmt.Sprintf("hub contract: crypto/rand: %v", err))
	}
	return now.UTC().Format("20060102T150405.000Z") + "-" + hex.EncodeToString(b[:])
}
