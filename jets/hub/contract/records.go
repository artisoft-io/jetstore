package contract

import "time"

// The record types. Every JSON field here has a row in Fields (registry.go),
// and TestEveryStructFieldIsRegistered fails the day one does not. A nullable
// column is a pointer, and every field is always written: null, never absent.

// FleetState is a stack's versions at one time. Published every cycle, it is
// also the heartbeat.
type FleetState struct {
	JetstoreVersion          string    `json:"jetstore_version"`
	WorkspaceName            string    `json:"workspace_name"`
	WorkspaceVersion         *string   `json:"workspace_version"`
	WorkspaceCommit          *string   `json:"workspace_commit"`
	PublisherContractVersion int       `json:"publisher_contract_version"`
	ObservedAt               time.Time `json:"observed_at"`
}

// PipelineRun is a row of jetsapi.pipeline_execution_status, narrowed. Its
// failure details, main input file key, user email, session ids and input span
// are not fields, and so cannot be sent.
type PipelineRun struct {
	RunKey                int64     `json:"run_key"`
	Client                string    `json:"client"`
	Org                   *string   `json:"org"`
	ProcessName           string    `json:"process_name"`
	MainObjectType        string    `json:"main_object_type"`
	Status                string    `json:"status"`
	FailureClass          *string   `json:"failure_class"`
	FailureSource         *string   `json:"failure_source"`
	StartTime             time.Time `json:"start_time"`
	LastUpdate            time.Time `json:"last_update"`
	WorkspaceVersion      *string   `json:"workspace_version"`
	MainInputRecordsCount *Count    `json:"main_input_records_count"`
	DroppedRecordsCount   *Count    `json:"dropped_records_count"`
}

// AlarmState is one CloudWatch alarm of the stack. Its state reason is not a
// field.
type AlarmState struct {
	AlarmName string    `json:"alarm_name"`
	State     string    `json:"state"`
	ChangedAt time.Time `json:"changed_at"`
}

// Detection values of DetectionKind.
const (
	DetectionAnomaly    = "anomaly"
	DetectionHypothesis = "hypothesis"
)

// Detection is an anomaly (jetsapi.anomaly) or a causal hypothesis
// (jetsapi.hypothesis), narrowed to its closed vocabularies and its numbers.
// An anomaly carries SignalType, SubjectType and the three values; a
// hypothesis carries CauseCategory, Locus and Confidence. Neither carries an
// expected basis, a cause sentence or any evidence.
type Detection struct {
	DetectionKind string    `json:"detection_kind"`
	DetectionRef  string    `json:"detection_ref"`
	RunKey        *int64    `json:"run_key"`
	SignalType    *string   `json:"signal_type"`
	SubjectType   *string   `json:"subject_type"`
	ObservedValue *Value    `json:"observed_value"`
	ExpectedMin   *Value    `json:"expected_min"`
	ExpectedMax   *Value    `json:"expected_max"`
	CauseCategory *string   `json:"cause_category"`
	Locus         *string   `json:"locus"`
	Confidence    *float64  `json:"confidence"`
	DetectedAt    time.Time `json:"detected_at"`
}

// RunbookResult is the envelope of a released runbook run, for the request
// that started it. It carries the releaser's role, never an email.
type RunbookResult struct {
	RequestID      string       `json:"request_id"`
	Runbook        string       `json:"runbook"`
	RunKey         int64        `json:"run_key"`
	Status         string       `json:"status"`
	StartedAt      time.Time    `json:"started_at"`
	FinishedAt     *time.Time   `json:"finished_at"`
	ReleasedAt     time.Time    `json:"released_at"`
	ReleasedByRole *string      `json:"released_by_role"`
	Steps          []ResultStep `json:"steps"`
}

// Assert outcomes of ResultStep.AssertOutcome.
const (
	AssertHeld   = "held"
	AssertFailed = "failed"
)

// ResultStep is one execution of one step of a released run.
type ResultStep struct {
	StepID        string  `json:"step_id"`
	Iteration     int     `json:"iteration"`
	Type          string  `json:"type"`
	Status        string  `json:"status"`
	RowCount      *Count  `json:"row_count"`
	AssertOutcome *string `json:"assert_outcome"`
	// Rows is the one field whose content is the releaser's decision: it is
	// set only through ReleaseRows, when the person releasing the result chose
	// to send the step's rows.
	Rows *ReleasedRows `json:"rows"`
}

// Request kinds of Request.RequestKind.
const (
	RequestRunRunbook = "run_runbook"
	// RequestReportVersions is reserved: a spoke refuses it until it is built.
	RequestReportVersions = "report_versions"
)

// Request is what a hub asks of one of its spokes. It names who asked by role,
// never by email; the hub keeps the email in its own jetsapi.hub_request.
type Request struct {
	RequestID       string     `json:"request_id"`
	RequestKind     string     `json:"request_kind"`
	Runbook         *string    `json:"runbook"`
	Parameters      Parameters `json:"parameters"`
	RequestedByRole string     `json:"requested_by_role"`
	RequestedAt     time.Time  `json:"requested_at"`
}

// Ack outcomes and refusal classes.
const (
	AckAccepted = "accepted"
	AckRefused  = "refused"

	AckRefusedMalformed         = "malformed"
	AckRefusedUnsupportedKind   = "unsupported_kind"
	AckRefusedUnknownRunbook    = "unknown_runbook"
	AckRefusedInvalidParameters = "invalid_parameters"
	AckRefusedAlreadyRunning    = "already_running"
	AckRefusedNotPermitted      = "not_permitted"
	AckRefusedFailedToStart     = "failed_to_start"
)

// Ack is a spoke's answer to a request: accepted with the run it started, or
// refused with a class.
type Ack struct {
	RequestID    string    `json:"request_id"`
	Outcome      string    `json:"outcome"`
	RefusalClass *string   `json:"refusal_class"`
	RunKey       *int64    `json:"run_key"`
	AckedAt      time.Time `json:"acked_at"`
}
