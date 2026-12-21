// An execution status change event whose input is too large for the event: the status
// update reads the input with DescribeExecution (FillExecutionEventInput). No database.
package datatable

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// withoutInput returns an event as Step Functions sends it for an input larger than an event
// may carry: no detail.input, and detail.inputDetails.included false.
func withoutInput(t *testing.T, status string, smInput map[string]any) map[string]any {
	t.Helper()
	event := executionEvent(t, status, smInput)
	detail := event["detail"].(map[string]any)
	delete(detail, "input")
	detail["inputDetails"] = map[string]any{"included": false}
	return event
}

// inputReader returns a reader giving smInput as JSON, and the ARNs it was asked for.
func inputReader(t *testing.T, smInput map[string]any, err error) (ExecutionInputReader, *[]string) {
	t.Helper()
	b, jerr := json.Marshal(smInput)
	if jerr != nil {
		t.Fatal(jerr)
	}
	var asked []string
	return func(_ context.Context, executionArn string) (string, error) {
		asked = append(asked, executionArn)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}, &asked
}

// The event that did not include its input is given it, read by the execution's ARN, and
// is then read as one that did.
func TestFillExecutionEventInputReadsTheInput(t *testing.T) {
	event := withoutInput(t, "TIMED_OUT", cpipesInput(7))
	if _, _, err := StatusUpdateArgumentsFromExecutionEvent(event); err == nil {
		t.Fatal("an event with no input is read, before its input was filled")
	}
	read, asked := inputReader(t, cpipesInput(7), nil)
	if err := FillExecutionEventInput(context.Background(), event, read); err != nil {
		t.Fatalf("FillExecutionEventInput: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != testExecutionArn {
		t.Errorf("read the input of %v, want [%s]", *asked, testExecutionArn)
	}
	args, failure, err := StatusUpdateArgumentsFromExecutionEvent(event)
	if err != nil {
		t.Fatalf("StatusUpdateArgumentsFromExecutionEvent after the input was read: %v", err)
	}
	if args["-peKey"] != "7" || args["-status"] != "failed" || failure.Source != FailureSourceExecutionStatus {
		t.Errorf("arguments %v, failure %+v; want -peKey 7, -status failed, source %s", args, failure,
			FailureSourceExecutionStatus)
	}
}

// An event that includes its input, or that says nothing of it, and an argument that is not
// an event, are left as they are, and nothing is read.
func TestFillExecutionEventInputLeavesTheRest(t *testing.T) {
	saysNothing := executionEvent(t, "TIMED_OUT", nil)
	delete(saysNothing["detail"].(map[string]any), "inputDetails")
	for _, c := range []struct {
		name  string
		event map[string]any
	}{
		{"an event that includes its input", executionEvent(t, "ABORTED", cpipesInput(7))},
		{"an event that says nothing of its input", saysNothing},
		{"a state machine task's argument", cpipesInput(7)["errorUpdate"].(map[string]any)},
	} {
		t.Run(c.name, func(t *testing.T) {
			before, err := json.Marshal(c.event)
			if err != nil {
				t.Fatal(err)
			}
			read, asked := inputReader(t, reportsInput(9), nil)
			if err := FillExecutionEventInput(context.Background(), c.event, read); err != nil {
				t.Fatalf("FillExecutionEventInput: %v", err)
			}
			after, _ := json.Marshal(c.event)
			if len(*asked) != 0 || string(after) != string(before) {
				t.Errorf("read %v and changed the event to %s; want nothing read or changed", *asked, after)
			}
		})
	}
}

// An input that cannot be read is an error, which the Lambda returns, so that Lambda retries
// the event; the event is left without its input.
func TestFillExecutionEventInputReportsAReadError(t *testing.T) {
	event := withoutInput(t, "TIMED_OUT", cpipesInput(7))
	read, _ := inputReader(t, nil, errors.New("AccessDeniedException"))
	if err := FillExecutionEventInput(context.Background(), event, read); err == nil {
		t.Error("an input DescribeExecution refused: want an error")
	}
	if _, ok := event["detail"].(map[string]any)["input"]; ok {
		t.Error("the event was given an input though none was read")
	}
}
