// A run whose state machine execution timed out or was aborted, recorded from the
// execution's status change event (execution_status_event.go).
//
// The first tests need no database. The last drives runs through CoordinateWork, so it
// needs JETS_TEST_DSN and is skipped otherwise.
package datatable

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

const testExecutionArn = "arn:aws:states:us-east-2:999999999999:execution:cpipesSM:session-1"

// executionEvent is the event Step Functions sends EventBridge when an execution ends
// with status, whose input is smInput, as startStateMachine builds it.
func executionEvent(t *testing.T, status string, smInput map[string]any) map[string]any {
	t.Helper()
	detail := map[string]any{
		"executionArn":    testExecutionArn,
		"stateMachineArn": "arn:aws:states:us-east-2:999999999999:stateMachine:cpipesSM",
		"name":            "session-1",
		"status":          status,
		"startDate":       1766246400000,
		"stopDate":        1766250000000,
		"inputDetails":    map[string]any{"included": true},
		"output":          nil,
		"error":           nil,
		"cause":           nil,
	}
	if smInput != nil {
		b, err := json.Marshal(smInput)
		if err != nil {
			t.Fatal(err)
		}
		detail["input"] = string(b)
	}
	// Through JSON, as the Lambda receives it.
	b, err := json.Marshal(map[string]any{
		"version":     "0",
		"id":          "315c1398-40ff-a850-213b-158f73e60175",
		"detail-type": ExecutionStatusChangeDetailType,
		"source":      "aws.states",
		"account":     "999999999999",
		"region":      "us-east-2",
		"resources":   []string{testExecutionArn},
		"detail":      detail,
	})
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(b, &event); err != nil {
		t.Fatal(err)
	}
	return event
}

// cpipesInput and reportsInput are the inputs startStateMachine gives each state machine.
func cpipesInput(peKey int) map[string]any {
	return map[string]any{
		"startSharding": map[string]any{"pipeline_execution_key": peKey, "file_key": "in/example.csv", "session_id": "session-1"},
		"errorUpdate": map[string]any{
			"-peKey":                      strconv.Itoa(peKey),
			"-status":                     "failed",
			"file_key":                    "in/example.csv",
			"cpipesMode":                  true,
			"notify_api_gateway_override": "no_notifications",
			"failureDetails":              "",
		},
	}
}

func reportsInput(peKey int) map[string]any {
	return map[string]any{
		"reportsCommand": []string{"-client", "acme", "-processName", "myprocess", "-sessionId", "session-1"},
		"successUpdate": map[string]any{"-peKey": strconv.Itoa(peKey), "-status": "completed",
			"file_key": "in/example.csv", "failureDetails": ""},
		"errorUpdate": map[string]any{"-peKey": strconv.Itoa(peKey), "-status": "failed",
			"file_key": "in/example.csv", "failureDetails": ""},
	}
}

// A state machine task's argument is not an event; the event is.
func TestIsExecutionStatusEvent(t *testing.T) {
	if IsExecutionStatusEvent(cpipesInput(7)["errorUpdate"].(map[string]any)) {
		t.Error("a state machine task's errorUpdate is read as an execution status event")
	}
	if !IsExecutionStatusEvent(executionEvent(t, "TIMED_OUT", cpipesInput(7))) {
		t.Error("an execution status change event is not read as one")
	}
}

// The arguments are the execution input's errorUpdate, with -status failed and no
// failureDetails; the failure says which end it was and names the execution.
func TestStatusUpdateArgumentsFromExecutionEvent(t *testing.T) {
	cases := []struct {
		name, status string
		input        map[string]any
		wantWhat     string
		cpipes       bool
	}{
		{"cpipes timed out", "TIMED_OUT", cpipesInput(7), "timed out", true},
		{"cpipes aborted", "ABORTED", cpipesInput(7), "was aborted", true},
		{"reports timed out", "TIMED_OUT", reportsInput(7), "timed out", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args, failure, err := StatusUpdateArgumentsFromExecutionEvent(executionEvent(t, c.status, c.input))
			if err != nil {
				t.Fatal(err)
			}
			if args["-peKey"] != "7" || args["-status"] != "failed" || args["file_key"] != "in/example.csv" {
				t.Errorf("arguments %v, want -peKey 7, -status failed and the file key", args)
			}
			if _, ok := args["failureDetails"]; ok {
				t.Errorf("arguments %v carry the input's failureDetails", args)
			}
			if got := args["cpipesMode"] != nil; got != c.cpipes {
				t.Errorf("cpipesMode present %v, want %v", got, c.cpipes)
			}
			if c.cpipes && args["notify_api_gateway_override"] != "no_notifications" {
				t.Errorf("notify_api_gateway_override %v, want the input's", args["notify_api_gateway_override"])
			}
			if failure.Source != FailureSourceExecutionStatus || failure.Class != "" {
				t.Errorf("failure source %q class %q, want %q and none", failure.Source, failure.Class, FailureSourceExecutionStatus)
			}
			if !strings.Contains(failure.Details, c.wantWhat) || !strings.Contains(failure.Details, testExecutionArn) {
				t.Errorf("failure details %q, want %q and the execution's ARN", failure.Details, c.wantWhat)
			}
		})
	}

	// The status is failed whatever the errorUpdate says, or when it says nothing.
	noStatus := reportsInput(7)
	delete(noStatus["errorUpdate"].(map[string]any), "-status")
	if args, _, err := StatusUpdateArgumentsFromExecutionEvent(executionEvent(t, "ABORTED", noStatus)); err != nil || args["-status"] != "failed" {
		t.Errorf("an errorUpdate with no -status: arguments %v, error %v, want -status failed", args, err)
	}

	// The event's error and cause, when it carries them, are kept.
	event := executionEvent(t, "ABORTED", cpipesInput(7))
	event["detail"].(map[string]any)["error"] = "Operator.Stop"
	event["detail"].(map[string]any)["cause"] = "stopped for the database upgrade"
	_, failure, err := StatusUpdateArgumentsFromExecutionEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	if failure.Class != "Operator.Stop" || !strings.HasSuffix(failure.Details, ": stopped for the database upgrade") {
		t.Errorf("failure %+v, want class Operator.Stop and the cause at the end of the details", failure)
	}
}

// An event the rule should not send, or whose execution was not started by
// startStateMachine, is refused rather than recorded against some run.
func TestStatusUpdateArgumentsFromExecutionEventRefuses(t *testing.T) {
	badKey := cpipesInput(7)
	badKey["errorUpdate"].(map[string]any)["-peKey"] = "seven"
	noKey := cpipesInput(7)
	delete(noKey["errorUpdate"].(map[string]any), "-peKey")
	cases := []struct {
		name  string
		event map[string]any
	}{
		{"a status the rule does not match", executionEvent(t, "FAILED", cpipesInput(7))},
		{"a running execution", executionEvent(t, "RUNNING", cpipesInput(7))},
		{"no input", executionEvent(t, "TIMED_OUT", nil)},
		{"no errorUpdate", executionEvent(t, "TIMED_OUT", map[string]any{"startSharding": map[string]any{}})},
		{"no -peKey", executionEvent(t, "TIMED_OUT", noKey)},
		{"a -peKey that is not a key", executionEvent(t, "TIMED_OUT", badKey)},
		{"no detail", map[string]any{"detail-type": ExecutionStatusChangeDetailType}},
	}
	for _, c := range cases {
		if args, _, err := StatusUpdateArgumentsFromExecutionEvent(c.event); err == nil {
			t.Errorf("%s: arguments %v, want a refusal", c.name, args)
		}
	}
	event := executionEvent(t, "TIMED_OUT", nil)
	event["detail"].(map[string]any)["input"] = "not json"
	if _, _, err := StatusUpdateArgumentsFromExecutionEvent(event); err == nil {
		t.Error("an input that is not JSON: want a refusal")
	}
}

// Through CoordinateWork, as the status update Lambda drives it: a submitted run whose
// execution timed out is recorded failed, with the failure details, class and source
// the event gave, and writes the failed-run metric; a run already recorded is left as it
// is and writes nothing.
func TestCoordinateWorkRecordsAnExecutionEnd(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	ctx := context.Background()
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	statusUpdateOf := func(t *testing.T, peKey int, status string) *StatusUpdate {
		t.Helper()
		args, failure, err := StatusUpdateArgumentsFromExecutionEvent(executionEvent(t, status, cpipesInput(peKey)))
		if err != nil {
			t.Fatal(err)
		}
		return &StatusUpdate{
			Status:                   args["-status"].(string),
			CpipesMode:               args["cpipesMode"] != nil,
			NotifyApiGatewayOverride: args["notify_api_gateway_override"].(string),
			Dbpool:                   pool,
			PeKey:                    peKey,
			FileKey:                  args["file_key"].(string),
			FailureDetails:           failure.Details,
			FailureClass:             failure.Class,
			FailureSource:            failure.Source,
			OnlyIfSubmitted:          true,
		}
	}
	read := func(t *testing.T, peKey int) (status, details, source string) {
		t.Helper()
		var d, s *string
		if err := pool.QueryRow(ctx, `SELECT status, failure_details, failure_source
			FROM jetsapi.pipeline_execution_status WHERE key = $1`, peKey).Scan(&status, &d, &s); err != nil {
			t.Fatal(err)
		}
		if d != nil {
			details = *d
		}
		if s != nil {
			source = *s
		}
		return
	}

	for _, end := range []struct{ status, what string }{{"TIMED_OUT", "timed out"}, {"ABORTED", "was aborted"}} {
		t.Run(end.status, func(t *testing.T) {
			written := recordFailedRunMetrics(t, nil)
			// Workers still running when the execution ended.
			peKey := seedRun(t, pool, "exec-end-"+end.status, []string{"completed", "submitted"})
			if err := statusUpdateOf(t, peKey, end.status).CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			status, details, source := read(t, peKey)
			if status != "failed" || source != FailureSourceExecutionStatus ||
				!strings.Contains(details, end.what) || !strings.Contains(details, testExecutionArn) {
				t.Errorf("recorded %q, %q, %q; want failed, %s, and details saying it %s", status, source, details,
					FailureSourceExecutionStatus, end.what)
			}
			if len(*written) != 1 || (*written)[0] != "autoServerFailedTwo" {
				t.Errorf("wrote %v, want [autoServerFailedTwo]", *written)
			}
		})
	}

	for _, already := range []string{"completed", "failed", "timed_out"} {
		t.Run("already "+already, func(t *testing.T) {
			written := recordFailedRunMetrics(t, nil)
			peKey := seedRun(t, pool, "exec-end-already-"+already, []string{"completed"})
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status
				SET status = $1, failure_details = 'as it was' WHERE key = $2`, already, peKey); err != nil {
				t.Fatal(err)
			}
			if err := statusUpdateOf(t, peKey, "TIMED_OUT").CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			if status, details, _ := read(t, peKey); status != already || details != "as it was" {
				t.Errorf("a run already %s is now %q, %q; want it unchanged", already, status, details)
			}
			if len(*written) != 0 {
				t.Errorf("wrote %v, want nothing", *written)
			}
		})
	}

	t.Run("no run", func(t *testing.T) {
		if err := statusUpdateOf(t, 987654, "TIMED_OUT").CoordinateWork(); err != nil {
			t.Errorf("CoordinateWork for a run that is not there: %v, want nothing done", err)
		}
	})
}
