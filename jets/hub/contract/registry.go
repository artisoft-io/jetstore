package contract

import (
	"reflect"
	"strings"
)

// FieldType is the shape a field's value must have. Encoding and decoding
// check every value against it (validate.go).
type FieldType string

const (
	// FieldName is a configuration name (a client, a process, an object
	// type, a version): 1 to 128 printable characters, none of them '/', '@'
	// or '=', which every file key and every email carries.
	FieldName FieldType = "name"
	// FieldToken is a code with no space: 1 to 128 of A-Z a-z 0-9 . _ - : + * $.
	FieldToken FieldType = "token"
	// FieldEnum is one value of the field's Vocabulary.
	FieldEnum FieldType = "enum"
	// FieldOpenEnum is one value of the field's Vocabulary when its origin
	// encodes it, and a FieldToken when it is decoded or forwarded. A hub on
	// an older release then reads a value added to the vocabulary later, as it
	// would read any token, rather than refusing the batch that carries it
	// (checkOriginVocabularies).
	FieldOpenEnum FieldType = "open_enum"
	// FieldCommit is a git commit's hex sha, 7 to 64 digits.
	FieldCommit FieldType = "commit"
	// FieldStackID is a stack_id (ValidStackID).
	FieldStackID FieldType = "stack_id"
	// FieldStackIDs is a list of distinct stack_ids.
	FieldStackIDs FieldType = "stack_id_list"
	// FieldSender is a stack_id, or empty for a request (Envelope.Sender).
	FieldSender FieldType = "sender"
	// FieldID is a batch id or a request id (ValidID).
	FieldID FieldType = "id"
	// FieldRef is a detection's reference (RefOf): 64 hex digits.
	FieldRef FieldType = "ref"
	// FieldTimestamp is an RFC 3339 time, encoded in UTC.
	FieldTimestamp FieldType = "timestamp"
	// FieldInteger is a JSON integer.
	FieldInteger FieldType = "integer"
	// FieldNumber is a JSON number.
	FieldNumber FieldType = "number"
	// FieldCount is a Count.
	FieldCount FieldType = "count"
	// FieldValue is a Value.
	FieldValue FieldType = "value"
	// FieldParameters is Parameters.
	FieldParameters FieldType = "parameters"
	// FieldRows is ReleasedRows.
	FieldRows FieldType = "rows"
	// FieldList is a list of objects of the scope Of.
	FieldList FieldType = "list"
	// FieldRecord is an envelope's record, whose scope is the envelope's kind.
	FieldRecord FieldType = "record"
)

// FieldTypes is every field type, in declaration order.
func FieldTypes() []FieldType {
	return []FieldType{FieldName, FieldToken, FieldEnum, FieldOpenEnum, FieldCommit, FieldStackID, FieldStackIDs, FieldSender,
		FieldID, FieldRef, FieldTimestamp, FieldInteger, FieldNumber, FieldCount, FieldValue, FieldParameters,
		FieldRows, FieldList, FieldRecord}
}

// Field is one field of the contract: a JSON name in one scope, what it may
// hold, and its PHI review.
type Field struct {
	// Scope is a record kind, "envelope", "batch", or a nested object's scope
	// ("runbook_result.step").
	Scope string
	// Name is the JSON name and, for a record kind with a hub table, the
	// table's column.
	Name string
	Type FieldType
	// Vocabulary is an enum's values.
	Vocabulary []string
	// Of is a list's scope.
	Of string
	// Required fields may not be null.
	Required bool
	// Suppressed fields are counts subject to small-count suppression: a
	// count, or a value that is an integer, from 1 to 10 is sent as
	// SuppressedMarker.
	Suppressed bool
	// ReleaserDecision marks the one field whose content is the decision of
	// the person who released a runbook result, rather than reviewed here.
	ReleaserDecision bool
	// Meaning says what the field holds, in one sentence.
	Meaning string
	// Review says why the field is safe to send, or what was checked, in one
	// sentence.
	Review string
}

// The scopes that are not record kinds.
const (
	ScopeBatch      = "batch"
	ScopeEnvelope   = "envelope"
	ScopeResultStep = "runbook_result.step"
)

// scopeTypes maps every scope to the Go type that carries it.
// TestEveryStructFieldIsRegistered walks from these types and fails on a
// struct it reaches that is not here.
var scopeTypes = map[string]reflect.Type{
	ScopeBatch:                reflect.TypeOf(Batch{}),
	ScopeEnvelope:             reflect.TypeOf(Envelope{}),
	string(KindFleetState):    reflect.TypeOf(FleetState{}),
	string(KindPipelineRun):   reflect.TypeOf(PipelineRun{}),
	string(KindAlarmState):    reflect.TypeOf(AlarmState{}),
	string(KindDetection):     reflect.TypeOf(Detection{}),
	string(KindRunbookResult): reflect.TypeOf(RunbookResult{}),
	ScopeResultStep:           reflect.TypeOf(ResultStep{}),
	string(KindRequest):       reflect.TypeOf(Request{}),
	string(KindAck):           reflect.TypeOf(Ack{}),
}

// The closed vocabularies. Those copied from the agentic layer's CHECK
// constraints (jets/agentic/audit/agent_audit.sql) and from jets/runbook are
// held equal to their source by TestVocabulariesMatchTheirSource;
// vocabFailureSources, the FailureSource constants of jets/datatable, by
// TestTheHubContractsFailureSourceNamesEveryValue, in that package.
var (
	vocabKinds = func() []string {
		var out []string
		for _, k := range Kinds() {
			out = append(out, string(k))
		}
		return out
	}()
	vocabAlarmStates     = []string{"OK", "ALARM", "INSUFFICIENT_DATA"}
	vocabDetectionKinds  = []string{DetectionAnomaly, DetectionHypothesis}
	vocabSignalTypes     = []string{"volume", "freshness", "schema", "distribution", "rule_breach", "cost", "duration", "rejection_rate", "cardinality", "referential", "step_regression", "worker_stall", "arrival"}
	vocabSubjectTypes    = []string{"feed", "pipeline", "stage", "run", "table", "column", "worker", "edge"}
	vocabCauseCategories = []string{"source_delivery_failure", "source_content_change", "transport_failure", "parse_failure", "validation_breach", "transformation_defect", "infrastructure_failure", "dependency_failure", "capacity_or_cost_deviation", "benign_variation"}
	vocabLoci            = []string{"run_not_started", "step_never_started", "worker_not_terminated", "worker_failed", "sink_failed_under_completed_worker", "rows_lost_silently", "per_record_failures_reported", "per_record_failures_unreportable", "written_not_arrived", "delivery_overdue", "delivery_departs_profile", "job_failed", "main_input_empty", "run_error_reported"}
	vocabFailureSources  = []string{"lambda_error_message", "ecs_stopped_reason", "cause_text", "plain_string", "unstructured", "none", "node_error_message", "job", "execution_status"}
	vocabRunStatuses     = []string{"running", "paused", "completed", "failed", "aborted"}
	vocabStepStatuses    = []string{"pending", "running", "waiting", "awaiting_confirmation", "awaiting_input", "completed", "failed", "skipped", "denied", "interrupted"}
	vocabStepTypes       = []string{"query", "ddl", "assert", "wait", "repeat", "pause", "manual", "start_pending", "start_pipeline", "put_schema_event", "compile"}
	vocabAssertOutcomes  = []string{AssertHeld, AssertFailed}
	vocabRequestKinds    = []string{RequestRunRunbook, RequestReportVersions}
	vocabAckOutcomes     = []string{AckAccepted, AckRefused}
	vocabRefusalClasses  = []string{AckRefusedMalformed, AckRefusedUnsupportedKind, AckRefusedUnknownRunbook, AckRefusedInvalidParameters, AckRefusedAlreadyRunning, AckRefusedNotPermitted, AckRefusedFailedToStart}
)

// registry is the contract: every field that may cross, in scope order. A
// field that is not here cannot be encoded, and a struct field that is not here
// fails TestEveryStructFieldIsRegistered. It is unexported so that nothing
// outside this file can widen it at run time; Fields returns a copy.
var registry = []Field{
	// batch
	{Scope: ScopeBatch, Name: "batch_id", Type: FieldID, Required: true,
		Meaning: "The batch's id, its sent time to the millisecond then a random suffix, so batch names sort by time.",
		Review:  "A time and random digits."},
	{Scope: ScopeBatch, Name: "envelopes", Type: FieldList, Of: ScopeEnvelope, Required: true,
		Meaning: "The batch's envelopes, all from one sender and all of telemetry kinds.",
		Review:  "Each envelope is checked field by field."},

	// envelope
	{Scope: ScopeEnvelope, Name: "contract_version", Type: FieldInteger, Required: true,
		Meaning: "The contract version the envelope was encoded with; a decoder refuses any other.",
		Review:  "A constant of the publisher's code."},
	{Scope: ScopeEnvelope, Name: "kind", Type: FieldEnum, Vocabulary: vocabKinds, Required: true,
		Meaning: "The record's kind, which names its fields.",
		Review:  "A closed vocabulary."},
	{Scope: ScopeEnvelope, Name: "origin", Type: FieldStackID, Required: true,
		Meaning: "The stack the record describes; for a request, the spoke it is addressed to.",
		Review:  "A stack_id, chosen by the fleet's operator when the stack was deployed."},
	{Scope: ScopeEnvelope, Name: "path", Type: FieldStackIDs, Required: true,
		Meaning: "The hubs the record passed through, in order; empty at the origin.",
		Review:  "Stack_ids, as origin."},
	{Scope: ScopeEnvelope, Name: "sender", Type: FieldSender, Required: true,
		Meaning: "The stack that wrote the object: the last of path, or the origin when path is empty; empty for a request.",
		Review:  "A stack_id, as origin."},
	{Scope: ScopeEnvelope, Name: "sent_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the sender encoded the envelope.",
		Review:  "A time of the platform, not of the data."},
	{Scope: ScopeEnvelope, Name: "record", Type: FieldRecord, Required: true,
		Meaning: "The record, whose fields are its kind's.",
		Review:  "Checked field by field against its kind."},

	// fleet_state
	{Scope: string(KindFleetState), Name: "jetstore_version", Type: FieldName, Required: true,
		Meaning: "The JetStore release the stack runs (JETS_VERSION).",
		Review:  "A release stamp of the platform."},
	{Scope: string(KindFleetState), Name: "workspace_name", Type: FieldName, Required: true,
		Meaning: "The active workspace's name (WORKSPACE).",
		Review:  "A configuration name chosen by the deployment."},
	{Scope: string(KindFleetState), Name: "workspace_version", Type: FieldName,
		Meaning: "The latest compiled version of the workspace (jetsapi.workspace_version.version).",
		Review:  "A version stamp the compile writes."},
	{Scope: string(KindFleetState), Name: "workspace_commit", Type: FieldCommit,
		Meaning: "The workspace commit that version was compiled from (jetsapi.workspace_version.workspace_commit).",
		Review:  "A hex sha."},
	{Scope: string(KindFleetState), Name: "publisher_contract_version", Type: FieldInteger, Required: true,
		Meaning: "The contract version the origin's publisher speaks, kept as received when a hub forwards the record.",
		Review:  "A constant of the publisher's code."},
	{Scope: string(KindFleetState), Name: "observed_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the publisher read these versions; the hub's heartbeat.",
		Review:  "A time of the platform."},

	// pipeline_run
	{Scope: string(KindPipelineRun), Name: "run_key", Type: FieldInteger, Required: true,
		Meaning: "The run's key at the origin (pipeline_execution_status.key), used instead of its session id.",
		Review:  "A serial number; the session id is not sent because a caller may supply it."},
	{Scope: string(KindPipelineRun), Name: "client", Type: FieldName, Required: true,
		Meaning: "The run's client code (pipeline_execution_status.client).",
		Review:  "A configuration name from client_registry, not a person."},
	{Scope: string(KindPipelineRun), Name: "org", Type: FieldName,
		Meaning: "The org code of the run's main input (input_registry.org), null when it has none.",
		Review:  "A configuration name from client_org_registry, not a person."},
	{Scope: string(KindPipelineRun), Name: "process_name", Type: FieldName, Required: true,
		Meaning: "The run's process (pipeline_execution_status.process_name).",
		Review:  "A configuration name of the workspace."},
	{Scope: string(KindPipelineRun), Name: "main_object_type", Type: FieldName, Required: true,
		Meaning: "The run's main object type (pipeline_execution_status.main_object_type).",
		Review:  "A domain key of the workspace."},
	{Scope: string(KindPipelineRun), Name: "status", Type: FieldToken, Required: true,
		Meaning: "The run's status (pipeline_execution_status.status).",
		Review:  "A status the platform sets."},
	{Scope: string(KindPipelineRun), Name: "failure_class", Type: FieldToken,
		Meaning: "The Step Functions error class of a failed run (pipeline_execution_status.failure_class).",
		Review:  "An error type name the platform computes, with no space; failure_details, the prose beside it, is not sent."},
	{Scope: string(KindPipelineRun), Name: "failure_source", Type: FieldOpenEnum, Vocabulary: vocabFailureSources,
		Meaning: "Where the run's failure details came from, one of: lambda_error_message, ecs_stopped_reason, cause_text, plain_string, unstructured, none, node_error_message, job, execution_status. The first five are the arm of the status-update decoder that produced them; none, a run that carried no failure object; node_error_message, the error of the run's first failed node, put ahead of the decoded text; job, the error a job that is not a pipeline recorded itself; execution_status, a run whose state machine execution timed out or was aborted, recorded from the execution's status change event (pipeline_execution_status.failure_source).",
		Review:  "A closed vocabulary of the platform (the FailureSource constants of jets/datatable)."},
	{Scope: string(KindPipelineRun), Name: "start_time", Type: FieldTimestamp, Required: true,
		Meaning: "When the run was submitted, in UTC.",
		Review:  "A time of the platform; the input span's dates are not sent."},
	{Scope: string(KindPipelineRun), Name: "last_update", Type: FieldTimestamp, Required: true,
		Meaning: "When the run's status last changed, in UTC.",
		Review:  "A time of the platform."},
	{Scope: string(KindPipelineRun), Name: "workspace_version", Type: FieldName,
		Meaning: "The compiled workspace version the run was submitted under (pipeline_execution_status.workspace_version).",
		Review:  "A version stamp the compile writes."},
	{Scope: string(KindPipelineRun), Name: "main_input_records_count", Type: FieldCount, Suppressed: true,
		Meaning: "The records read from the run's main input, null until the run ends.",
		Review:  "A count, suppressed from 1 to 10."},
	{Scope: string(KindPipelineRun), Name: "dropped_records_count", Type: FieldCount, Suppressed: true,
		Meaning: "The records the run's retain window dropped, null when no step names one.",
		Review:  "A count, suppressed from 1 to 10."},

	// alarm_state
	{Scope: string(KindAlarmState), Name: "alarm_name", Type: FieldName, Required: true,
		Meaning: "The CloudWatch alarm's name.",
		Review:  "A name the stack's template gives; the alarm's state reason is not sent."},
	{Scope: string(KindAlarmState), Name: "state", Type: FieldEnum, Vocabulary: vocabAlarmStates, Required: true,
		Meaning: "The alarm's state.",
		Review:  "A closed vocabulary of CloudWatch."},
	{Scope: string(KindAlarmState), Name: "changed_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the alarm last changed state.",
		Review:  "A time of the platform."},

	// detection
	{Scope: string(KindDetection), Name: "detection_kind", Type: FieldEnum, Vocabulary: vocabDetectionKinds, Required: true,
		Meaning: "An anomaly (jetsapi.anomaly) or a causal hypothesis (jetsapi.hypothesis).",
		Review:  "A closed vocabulary."},
	{Scope: string(KindDetection), Name: "detection_ref", Type: FieldRef, Required: true,
		Meaning: "The SHA-256 of the spoke's anomaly_id or hypothesis_id, so the hub tells detections apart.",
		Review:  "A digest; the id's text, which embeds a table name and a session id, is not sent."},
	{Scope: string(KindDetection), Name: "run_key", Type: FieldInteger,
		Meaning: "The run the detection is about, when it is about one (the pipeline_run's run_key).",
		Review:  "A serial number."},
	{Scope: string(KindDetection), Name: "signal_type", Type: FieldOpenEnum, Vocabulary: vocabSignalTypes,
		Meaning: "An anomaly's signal (anomaly_signal_type).",
		Review:  "The closed vocabulary of anomaly_signal_type_ck."},
	{Scope: string(KindDetection), Name: "subject_type", Type: FieldOpenEnum, Vocabulary: vocabSubjectTypes,
		Meaning: "What an anomaly is about (anomaly_subject_type); its subject_ref, a name, is not sent.",
		Review:  "The closed vocabulary of anomaly_subject_type_ck."},
	{Scope: string(KindDetection), Name: "observed_value", Type: FieldValue, Suppressed: true,
		Meaning: "An anomaly's observed value, when it is a number or a date (anomaly_observed_value).",
		Review:  "A number or a delivery period's date, never prose; an integer from 1 to 10 is suppressed as a count."},
	{Scope: string(KindDetection), Name: "expected_min", Type: FieldValue, Suppressed: true,
		Meaning: "An anomaly's expected minimum, when it is a number or a date (anomaly_expected_min).",
		Review:  "As observed_value; the expected basis, a sentence, is not sent."},
	{Scope: string(KindDetection), Name: "expected_max", Type: FieldValue, Suppressed: true,
		Meaning: "An anomaly's expected maximum, when it is a number or a date (anomaly_expected_max).",
		Review:  "As observed_value; the deviation magnitude is not sent, because with an expected value it would give back a suppressed count."},
	{Scope: string(KindDetection), Name: "cause_category", Type: FieldOpenEnum, Vocabulary: vocabCauseCategories,
		Meaning: "A hypothesis's cause class (hypothesis.cause_category); null when it names none.",
		Review:  "The closed vocabulary of hypothesis_cause_category_ck; the cause sentence and all evidence are not sent."},
	{Scope: string(KindDetection), Name: "locus", Type: FieldOpenEnum, Vocabulary: vocabLoci,
		Meaning: "Where in the execution record a hypothesis was raised (hypothesis_locus).",
		Review:  "The closed vocabulary of hypothesis_locus_ck."},
	{Scope: string(KindDetection), Name: "confidence", Type: FieldNumber,
		Meaning: "A hypothesis's confidence, from 0 to 1.",
		Review:  "A number the ranker computes."},
	{Scope: string(KindDetection), Name: "detected_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the anomaly was detected, or the hypothesis's incident was.",
		Review:  "A time of the platform."},

	// runbook_result
	{Scope: string(KindRunbookResult), Name: "request_id", Type: FieldID, Required: true,
		Meaning: "The hub's request the run was started for.",
		Review:  "An id the hub made."},
	{Scope: string(KindRunbookResult), Name: "runbook", Type: FieldToken, Required: true,
		Meaning: "The runbook's name, its file name without .rb.json.",
		Review:  "A file name of the workspace, with no path."},
	{Scope: string(KindRunbookResult), Name: "run_key", Type: FieldInteger, Required: true,
		Meaning: "The run's key at the spoke (runbook_run.key).",
		Review:  "A serial number."},
	{Scope: string(KindRunbookResult), Name: "status", Type: FieldOpenEnum, Vocabulary: vocabRunStatuses, Required: true,
		Meaning: "The run's status (runbook_run.status).",
		Review:  "The closed vocabulary of jets/runbook."},
	{Scope: string(KindRunbookResult), Name: "started_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the run started.",
		Review:  "A time of the platform."},
	{Scope: string(KindRunbookResult), Name: "finished_at", Type: FieldTimestamp,
		Meaning: "When the run finished.",
		Review:  "A time of the platform."},
	{Scope: string(KindRunbookResult), Name: "released_at", Type: FieldTimestamp, Required: true,
		Meaning: "When a person released the result.",
		Review:  "A time of the platform."},
	{Scope: string(KindRunbookResult), Name: "released_by_role", Type: FieldToken,
		Meaning: "The role of the person who released the result.",
		Review:  "A role name; the releaser's email is not sent."},
	{Scope: string(KindRunbookResult), Name: "steps", Type: FieldList, Of: ScopeResultStep, Required: true,
		Meaning: "Each execution of each step, in order.",
		Review:  "Each step is checked field by field; its SQL, bound values, outputs, decision and error are not sent."},

	// runbook_result.step
	{Scope: ScopeResultStep, Name: "step_id", Type: FieldToken, Required: true,
		Meaning: "The step's id in the runbook.",
		Review:  "An identifier the runbook's author wrote."},
	{Scope: ScopeResultStep, Name: "iteration", Type: FieldInteger, Required: true,
		Meaning: "The repeat iteration, from 0.",
		Review:  "A number."},
	{Scope: ScopeResultStep, Name: "type", Type: FieldOpenEnum, Vocabulary: vocabStepTypes, Required: true,
		Meaning: "The step's type.",
		Review:  "The closed vocabulary of jets/runbook."},
	{Scope: ScopeResultStep, Name: "status", Type: FieldOpenEnum, Vocabulary: vocabStepStatuses, Required: true,
		Meaning: "The step's status.",
		Review:  "The closed vocabulary of jets/runbook."},
	{Scope: ScopeResultStep, Name: "row_count", Type: FieldCount, Suppressed: true,
		Meaning: "Every row a query or wait step returned (runbook_step_run.row_count).",
		Review:  "A count, suppressed from 1 to 10."},
	{Scope: ScopeResultStep, Name: "assert_outcome", Type: FieldOpenEnum, Vocabulary: vocabAssertOutcomes,
		Meaning: "An assert step's outcome: held, or failed (which includes a condition that could not be evaluated); null for other steps.",
		Review:  "A closed vocabulary; the assert's message is not sent."},
	{Scope: ScopeResultStep, Name: "rows", Type: FieldRows, ReleaserDecision: true,
		Meaning: "The step's rows, null unless the person releasing the result chose to send them.",
		Review:  "The releaser's decision, made with the rows in front of them; the only field not reviewed here."},

	// request
	{Scope: string(KindRequest), Name: "request_id", Type: FieldID, Required: true,
		Meaning: "The request's id, made by the hub.",
		Review:  "A time and random digits."},
	{Scope: string(KindRequest), Name: "request_kind", Type: FieldOpenEnum, Vocabulary: vocabRequestKinds, Required: true,
		Meaning: "What is asked: run_runbook, or report_versions (reserved).",
		Review:  "A closed vocabulary."},
	{Scope: string(KindRequest), Name: "runbook", Type: FieldToken,
		Meaning: "The runbook to run, for run_runbook.",
		Review:  "A file name of the spoke's workspace, with no path."},
	{Scope: string(KindRequest), Name: "parameters", Type: FieldParameters, Required: true,
		Meaning: "The runbook's parameters by name, as scalars or lists of scalars.",
		Review:  "Flows from the hub to the spoke and holds what a hub user typed; nothing in it comes from a spoke."},
	{Scope: string(KindRequest), Name: "requested_by_role", Type: FieldToken, Required: true,
		Meaning: "The role of the hub user who asked.",
		Review:  "A role name; the hub keeps the user's email in jetsapi.hub_request."},
	{Scope: string(KindRequest), Name: "requested_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the hub user asked.",
		Review:  "A time of the platform."},

	// ack
	{Scope: string(KindAck), Name: "request_id", Type: FieldID, Required: true,
		Meaning: "The request answered.",
		Review:  "An id the hub made."},
	{Scope: string(KindAck), Name: "outcome", Type: FieldEnum, Vocabulary: vocabAckOutcomes, Required: true,
		Meaning: "Accepted or refused.",
		Review:  "A closed vocabulary."},
	{Scope: string(KindAck), Name: "refusal_class", Type: FieldOpenEnum, Vocabulary: vocabRefusalClasses,
		Meaning: "Why a request was refused; null when it was accepted.",
		Review:  "A closed vocabulary; no error message is sent."},
	{Scope: string(KindAck), Name: "run_key", Type: FieldInteger,
		Meaning: "The runbook run the request started (runbook_run.key), null when refused.",
		Review:  "A serial number."},
	{Scope: string(KindAck), Name: "acked_at", Type: FieldTimestamp, Required: true,
		Meaning: "When the spoke answered.",
		Review:  "A time of the platform."},
}

// Fields returns the contract's fields, in the registry's order.
func Fields() []Field {
	out := make([]Field, len(registry))
	copy(out, registry)
	for i := range out {
		out[i].Vocabulary = append([]string(nil), out[i].Vocabulary...)
	}
	return out
}

// Scopes is every scope, in the registry's order.
func Scopes() []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range registry {
		if !seen[f.Scope] {
			seen[f.Scope] = true
			out = append(out, f.Scope)
		}
	}
	return out
}

// FieldsOf returns the fields of scope, in the registry's order.
func FieldsOf(scope string) []Field {
	var out []Field
	for _, f := range registry {
		if f.Scope == scope {
			out = append(out, f)
		}
	}
	return out
}

var fieldIndex = func() map[string]map[string]Field {
	idx := map[string]map[string]Field{}
	for _, f := range registry {
		if idx[f.Scope] == nil {
			idx[f.Scope] = map[string]Field{}
		}
		idx[f.Scope][f.Name] = f
	}
	return idx
}()

// lookup returns scope's field name.
func lookup(scope, name string) (Field, bool) {
	f, ok := fieldIndex[scope][name]
	return f, ok
}

// jsonName is a struct field's JSON name, "" when it has none or is "-".
func jsonName(sf reflect.StructField) string {
	tag, ok := sf.Tag.Lookup("json")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "-" {
		return ""
	}
	return name
}
