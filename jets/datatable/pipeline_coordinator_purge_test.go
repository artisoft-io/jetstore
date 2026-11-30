package datatable

// A coordinator map whose finished run's session is deleted while another run of
// the map is still running. The purge deleted the map row with the map's last
// item, so deleting the session of the only run that had finished took the map
// row while the second run was still submitted; when that run completed,
// updatePipelineCoordinator found no map row and returned, and the post map
// pipeline never started. The purge now keeps a map row while a registration
// naming the map is live (sessionpurge, finishedRequestsStmt), which the running
// run's input is.
//
// Uses the fixture of pipeline_coordinator_count_test.go with the tables the
// session purge writes; needs JETS_TEST_DSN.

import (
	"context"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge"
)

// purgeRunSession deletes session id as a user's Delete does, and fails unless
// the purge did it.
func purgeRunSession(t *testing.T, ctx *DataTableContext, id string) {
	t.Helper()
	bg := context.Background()
	if _, err := sessionpurge.Queue(bg, ctx.Dbpool, []sessionpurge.Request{
		{SessionID: id, Client: testClient, Reason: sessionpurge.ReasonUser, RequestedBy: "someone@example.com"}}); err != nil {
		t.Fatal(err)
	}
	report, err := sessionpurge.Execute(bg, ctx.Dbpool, sessionpurge.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Done != 1 || report.Failed != 0 || report.Refused != 0 {
		t.Fatalf("deleting %s: %+v", id, report)
	}
}

func TestCoordinatorMapStartsAfterAFinishedRunIsDeleted(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/purged-a.csv": 1, "in/purged-b.csv": 1})
	widenedTestPool(t, "session_deletion", "session_registry", "pipeline_execution_status_archive")
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, countedMap("req-purged", "in/purged-a.csv", "in/purged-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	if len(r) != 2 {
		t.Fatalf("%d runs started, want 2", len(r))
	}
	complete(t, ctx, r[0])
	// The first run's session, its only item: the second run is still submitted.
	purgeRunSession(t, ctx, "in/purged-a.csv#1")
	var maps int
	if err := ctx.Dbpool.QueryRow(context.Background(),
		`SELECT count(*) FROM jetsapi.pipeline_coordinator_map WHERE request_id = 'req-purged'`).Scan(&maps); err != nil {
		t.Fatal(err)
	}
	if maps != 1 {
		t.Errorf("the purge deleted the map row with a run of the map still running")
	}
	complete(t, ctx, r[1])
	if !lockTaken(t, ctx.Dbpool, "req-purged") {
		t.Errorf("every run left completed and the post map pipeline did not start")
	}
}
