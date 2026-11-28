package datatable

// A coordinator map registered with the request id of a map whose row is still
// there is refused by pipeline_coordinator_map's primary key. The error was the
// driver's, "while inserting into pipeline_coordinator_map: ... duplicate key
// value violates unique constraint"; it now names the request id, the existing
// map's status and when it was registered, and why the request id cannot be
// used again.
//
// Uses the fixture of pipeline_coordinator_count_test.go; needs JETS_TEST_DSN.

import (
	"context"
	"strings"
	"testing"
)

func TestACoordinatorRequestIdInUseIsRefusedByName(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/reuse-a.csv": 1})
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, countedMap("req-reuse", "in/reuse-a.csv"), ""); err != nil {
		t.Fatal(err)
	}
	before := len(runs())
	err := ctx.RegisterSchemaEvent(ctx.Dbpool, countedMap("req-reuse", "in/reuse-a.csv"), "")
	if err == nil {
		t.Fatal("a second map with the request id of a registered one was accepted")
	}
	for _, want := range []string{`"req-reuse"`, "already registered", "status in_progress", "registered 20",
		"RETENTION_DAYS", "new request_id"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "duplicate key") {
		t.Errorf("the error is still the driver's: %v", err)
	}
	if n := len(runs()); n != before {
		t.Errorf("the refused map started %d runs", n-before)
	}
	var maps int
	if err := ctx.Dbpool.QueryRow(context.Background(),
		`SELECT count(*) FROM jetsapi.pipeline_coordinator_map WHERE request_id = 'req-reuse'`).Scan(&maps); err != nil {
		t.Fatal(err)
	}
	if maps != 1 {
		t.Errorf("%d map rows for the request id, want 1", maps)
	}

	// A schema before release 4.1.26 has no created_at: the error names the
	// status without the date.
	if _, err := ctx.Dbpool.Exec(context.Background(),
		`ALTER TABLE jetsapi.pipeline_coordinator_map DROP COLUMN created_at`); err != nil {
		t.Fatal(err)
	}
	err = ctx.RegisterSchemaEvent(ctx.Dbpool, countedMap("req-reuse", "in/reuse-a.csv"), "")
	if err == nil || !strings.Contains(err.Error(), "(status in_progress)") {
		t.Errorf("on a schema with no created_at: %v", err)
	}
}
