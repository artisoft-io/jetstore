package datatable

// Recording a run whose state machine execution timed out or was aborted.
//
// Each task of the cpipes, native cpipes and reports state machines routes its own
// failure to the status update (MkCatchProps, cdk/jetstore_one/stack), but an execution
// that runs past its state machine's timeout, or that is stopped (StopExecution), ends
// where it is: no task catches the end of the execution, so the status update never
// runs and the run stays submitted. The stack has an EventBridge rule on those two ends
// of the three state machines' executions (AddExecutionEndRule,
// cdk/jetstore_one/stack/execution_end_rule.go) whose target is the status update
// Lambda itself, so the run is recorded failed, with the failure details and the
// failed-run metric any other failure gets.
//
// The event is Step Functions' "Step Functions Execution Status Change". Its detail
// carries the execution's ARN, its status and its input, as a JSON string. The input is
// what startStateMachine (pipeline_execution.go) passed, and its errorUpdate is the
// argument the state machine's own error task would have passed the Lambda: the run's
// pipeline_execution_status key (-peKey), its file key and, for a compute pipes run,
// cpipesMode. So the event maps back to its run with no lookup.
//
// **What the input does not carry is the run's cpipes env**, which the sharding starter
// computes and puts in the errorUpdate a task's catch passes. Until 2026-12-20 the status
// update could then not tell a loader run from another: a loader run wrote the server's
// failed-run metric and its input_loader_status row was not updated. It now reads a loader
// run's env from the run's main input schema provider, where the starter's began
// (StatusUpdate.recoverLoaderEnv, status_update.go), so a loader run takes the path its own
// failed status update takes. The input's notify_api_gateway_override, no_notifications for
// a compute pipes run, holds, so no failure notification is sent, as none was before the
// rule.
//
// **An input too large for the event** (detail.inputDetails.included false) is read with
// DescribeExecution (FillExecutionEventInput), which the stack allows the status update
// Lambda on the executions of its state machines alone (AddExecutionEndRule).
//
// **The update applies only to a run still submitted** (StatusUpdate.OnlyIfSubmitted), and
// its status write is the claim (claimStatus): of it and the run's own status update,
// running at once when the execution ends while its last task runs, one records the run
// and the other records nothing. The sweep in StartPendingTasks (timeOutSubmittedSQL) stays
// as the backstop, for a stack deployed before the rule or an event the Lambda could not
// record: a run the rule recorded failed is not submitted, so the sweep leaves it alone,
// and a run the sweep already marked timed_out is not submitted either, so a late event
// leaves it alone.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// ExecutionStatusChangeDetailType is the detail-type of the events the stack's execution
// status rule sends the status update Lambda.
const ExecutionStatusChangeDetailType = "Step Functions Execution Status Change"

// ExecutionEndStatuses are the execution statuses the rule matches: the two ends of an
// execution that no task of the state machine sees.
var ExecutionEndStatuses = []string{"TIMED_OUT", "ABORTED"}

// IsExecutionStatusEvent reports whether the status update Lambda's argument is an
// execution status change event rather than a state machine task's argument, which
// carries -peKey and -status and no detail-type.
func IsExecutionStatusEvent(arguments map[string]any) bool {
	dt, _ := arguments["detail-type"].(string)
	return dt == ExecutionStatusChangeDetailType
}

// ExecutionInputReader returns the input of the execution executionArn, as a JSON string:
// the status update Lambda reads it with Step Functions' DescribeExecution.
type ExecutionInputReader func(ctx context.Context, executionArn string) (string, error)

// FillExecutionEventInput puts the execution's input in an execution status change event
// that did not include it, detail.inputDetails.included false because the input is larger
// than an event may carry, reading it with read. An event that includes its input, or that
// says nothing of it, is left as it is, and so is anything that is not such an event.
func FillExecutionEventInput(ctx context.Context, event map[string]any, read ExecutionInputReader) error {
	if !IsExecutionStatusEvent(event) {
		return nil
	}
	detail, ok := event["detail"].(map[string]any)
	if !ok {
		return nil
	}
	inputDetails, _ := detail["inputDetails"].(map[string]any)
	if included, ok := inputDetails["included"].(bool); !ok || included {
		return nil
	}
	executionArn, _ := detail["executionArn"].(string)
	if executionArn == "" {
		return fmt.Errorf("the event of an execution whose input it does not include names no execution")
	}
	input, err := read(ctx, executionArn)
	if err != nil {
		return fmt.Errorf("while reading the input of execution %s, which its event does not include: %v",
			executionArn, err)
	}
	detail["input"] = input
	return nil
}

// StatusUpdateArgumentsFromExecutionEvent returns, for an execution status change event,
// the status update's arguments and the failure to record. The arguments are the
// execution input's errorUpdate, with -status failed; the failure says whether the
// execution timed out or was aborted, and names it, its source FailureSourceExecutionStatus
// and its class the event's error, verbatim, when it carries one.
//
// It refuses an event whose status is not one of ExecutionEndStatuses, and one whose
// execution input carries no errorUpdate with a -peKey: an execution not started by
// startStateMachine, or an input the event did not include (detail.inputDetails.included
// false, for an input larger than an event may carry) and FillExecutionEventInput did not
// put in it.
func StatusUpdateArgumentsFromExecutionEvent(event map[string]any) (map[string]any, FailureInfo, error) {
	detail, ok := event["detail"].(map[string]any)
	if !ok {
		return nil, FailureInfo{}, fmt.Errorf("execution status event has no detail")
	}
	executionArn, _ := detail["executionArn"].(string)
	status, _ := detail["status"].(string)
	var what string
	switch status {
	case "TIMED_OUT":
		what = "timed out"
	case "ABORTED":
		what = "was aborted"
	default:
		return nil, FailureInfo{}, fmt.Errorf("execution %s has status %q, not one of %v", executionArn, status, ExecutionEndStatuses)
	}
	inputText, ok := detail["input"].(string)
	if !ok || inputText == "" {
		return nil, FailureInfo{}, fmt.Errorf("the event of execution %s carries no input", executionArn)
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(inputText), &input); err != nil {
		return nil, FailureInfo{}, fmt.Errorf("the input of execution %s is not a JSON object: %v", executionArn, err)
	}
	errorUpdate, ok := input["errorUpdate"].(map[string]any)
	if !ok {
		return nil, FailureInfo{}, fmt.Errorf("the input of execution %s has no errorUpdate", executionArn)
	}
	peKey, ok := errorUpdate["-peKey"].(string)
	if !ok {
		return nil, FailureInfo{}, fmt.Errorf("the errorUpdate of execution %s has no -peKey", executionArn)
	}
	if _, err := strconv.Atoi(peKey); err != nil {
		return nil, FailureInfo{}, fmt.Errorf("the errorUpdate of execution %s has -peKey %q, not a key", executionArn, peKey)
	}

	args := make(map[string]any, len(errorUpdate))
	for k, v := range errorUpdate {
		args[k] = v
	}
	args["-status"] = "failed"
	delete(args, "failureDetails")

	details := fmt.Sprintf("The state machine execution %s, so the run was stopped where it was (execution %s)", what, executionArn)
	if cause, _ := detail["cause"].(string); cause != "" {
		details = fmt.Sprintf("%s: %s", details, cause)
	}
	failure := FailureInfo{Details: details, Source: FailureSourceExecutionStatus}
	if errorClass, ok := detail["error"].(string); ok {
		failure.Class = errorClass
	}
	return args, failure, nil
}
