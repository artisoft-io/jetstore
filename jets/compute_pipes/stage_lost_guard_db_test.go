// The guard that refuses to skip a step whose input stage was written to and
// lost (stage_lost_guard.go). Its decision is SQL over the writers' own record,
// so it is tested against PostgreSQL.
//
// Needs JETS_TEST_DSN (any throwaway database; the tests install the table they
// name and drop it after); skipped otherwise.
package compute_pipes

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// recordedStageLocation is the destination a partition writer records for a
// stage channel with a write_step_id, built as the writer builds it: its base
// path, less the jets_partition segment, under s3://<bucket>/.
func recordedStageLocation(processName, sessionId, stepId string) string {
	const label = "0003P"
	base := fmt.Sprintf("%s/%s/jets_partition=%s", "jetstore/stage", stageStepFolder(processName, sessionId, stepId), label)
	return "s3://jetstore-bucket/" + partitionPathPrefix(base, label)
}

func insertChannelDetail(t *testing.T, pool *pgxpool.Pool, sessionId, outputType, location string, rows any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO jetsapi.pipeline_execution_channel_details
		(pipeline_execution_details_key, session_id, input_channel, output_channel, output_channel_spec,
		 output_type, output_entity, output_location, output_sinks_count, output_records_count, parts_count, error_message)
		VALUES (1, $1, 'in', 'out', 'spec', $2, '', $3, 1, $4, 1, '')`, sessionId, outputType, location, rows)
	if err != nil {
		t.Fatalf("inserting a channel detail: %v", err)
	}
}

func stageInput(readStepId string) *InputChannelConfig {
	return &InputChannelConfig{Type: "stage", ReadStepId: readStepId}
}

func TestCheckEmptyStageNotLost(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_channel_details")
	ctx := context.Background()
	const process, session = "proc", "1793492891636"

	// The stage of claims.sharded was written to: 236 rows over two writers.
	lost := recordedStageLocation(process, session, "claims.sharded")
	insertChannelDetail(t, pool, session, SinkJetsPartition, lost, 200)
	insertChannelDetail(t, pool, session, SinkJetsPartition, lost+"/", 36)
	// A namesake a LIKE pattern would match (the underscore and the dot are
	// wildcards there): a different step id, so it must not count.
	insertChannelDetail(t, pool, session, SinkJetsPartition, recordedStageLocation(process, session, "claimsXsharded"), 99)
	insertChannelDetail(t, pool, session, SinkJetsPartition, recordedStageLocation(process, session, "a_b"), 5)
	// The same folder in another session, and a merge step's NULL count.
	insertChannelDetail(t, pool, "999", SinkJetsPartition, recordedStageLocation(process, "999", "empty.step"), 7)
	insertChannelDetail(t, pool, session, SinkJetsPartition, recordedStageLocation(process, session, "merged.step"), nil)
	// A filter that kept nothing: recorded, zero rows.
	insertChannelDetail(t, pool, session, SinkJetsPartition, recordedStageLocation(process, session, "filtered.step"), 0)
	// Rows to a table, not a stage.
	insertChannelDetail(t, pool, session, SinkDbTable, "sql://public.claims_sharded", 50)

	err := checkEmptyStageNotLost(ctx, pool, process, session, stageInput("claims.sharded"), 2, "Map")
	if err == nil {
		t.Fatal("expecting the step refused: its stage was written 236 rows and has no partitions")
	}
	for _, want := range []string{"step 2 - Map", "step_id=claims.sharded", "236 rows", session} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("expecting %q in the error, got: %v", want, err)
		}
	}

	for _, readStepId := range []string{"claims_sharded", "a.b", "empty.step", "merged.step", "filtered.step", "never.written"} {
		if err := checkEmptyStageNotLost(ctx, pool, process, session, stageInput(readStepId), 3, "Next"); err != nil {
			t.Errorf("step reading %s: expecting it skipped as before, got: %v", readStepId, err)
		}
	}

	// Another process's stage of the same session and step id is not this one.
	if err := checkEmptyStageNotLost(ctx, pool, "other_proc", session, stageInput("claims.sharded"), 2, "Map"); err != nil {
		t.Errorf("another process: expecting no refusal, got: %v", err)
	}
}

// Without the table (a database update_db has not reached) the step is skipped
// as before: the guard never stops a run for want of its own record.
func TestCheckEmptyStageNotLost_NoTable(t *testing.T) {
	pool := manifestTestPool(t)
	var exists bool
	if err := pool.QueryRow(context.Background(),
		`SELECT to_regclass('jetsapi.pipeline_execution_channel_details') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Skip("the table exists in this database")
	}
	if err := checkEmptyStageNotLost(context.Background(), pool, "proc", "1", stageInput("claims.sharded"), 2, "Map"); err != nil {
		t.Errorf("expecting the step skipped when the record cannot be read, got: %v", err)
	}
}

// The steps the guard does not apply to, decided from the input channel alone.
func TestCheckEmptyStageNotLost_NotAStageOfThisSession(t *testing.T) {
	for name, ic := range map[string]*InputChannelConfig{
		"input":      {Type: "input"},
		"file_key":   {Type: "stage", FileConfig: FileConfig{FileKey: "client/claims"}, ReadStepId: "x"},
		"no step id": {Type: "stage"},
		"nil":        nil,
	} {
		if err := checkEmptyStageNotLost(context.Background(), nil, "proc", "1", ic, 1, "S"); err != nil {
			t.Errorf("%s: expecting nil, got %v", name, err)
		}
	}
}
