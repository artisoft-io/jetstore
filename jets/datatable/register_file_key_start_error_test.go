package datatable

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A pipeline that does not start is logged once, naming the file key, and the
// registration still answers 200 with the file registered. Until 2026-12-20
// RegisterFileKeys discarded the error startPipelinesForInputRegistry returned
// without logging it, so only the per-pipeline lines of the start said anything.
func TestRegisterFileKeysLogsAPipelineThatDidNotStart(t *testing.T) {
	t.Setenv("JETS_SENTINEL_FILE_NAME", testSentinel)
	ctx := registerFileKeysFixture(t)
	const refusal = "pipeline 7 (process map_records) did not start: no such state machine"
	startPipelinesOverride = func(*DataTableContext, int, int, string, string, string, string, string, bool) error {
		return errors.New(refusal)
	}
	t.Cleanup(func() { startPipelinesOverride = nil })

	action := &RegisterFileKeyAction{
		Action:        "register_keys",
		Data:          []map[string]any{schemaEventData("T0601", int64(0), true)},
		IsSchemaEvent: true,
	}
	var results *map[string]any
	var status int
	var err error
	out := captureLog(t, func() { results, status, err = ctx.RegisterFileKeys(action, "") })
	if err != nil || status != http.StatusOK {
		t.Fatalf("RegisterFileKeys: status %d, err %v; a pipeline that did not start must not fail the registration", status, err)
	}
	if got := (*results)["registered"]; got != 1 {
		t.Errorf("registered = %v, want 1", got)
	}
	if n := strings.Count(out, refusal); n != 1 {
		t.Errorf("the start's error is logged %d times, want once:\n%s", n, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, refusal) && !strings.Contains(line, testFolder+"T0601") {
			t.Errorf("the line logging the start's error does not name the file key:\n%s", line)
		}
	}
}
