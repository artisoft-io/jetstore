// What a run records about its steps (step_record.go): the step id and step
// index of a worker row, and the steps a start skipped. The database tests need
// JETS_TEST_DSN (any throwaway database; they install the tables they name and
// drop them after) and are skipped otherwise. The corpus test needs
// JETS_PC_CORPUS_DIR, see error_channel_default_corpus_test.go.
package compute_pipes

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRecordedStepId(t *testing.T) {
	pipes := []PipeSpec{{Type: "fan_out", InputChannel: InputChannelConfig{Name: "claims.sharded", Type: "stage"}}}
	for name, tc := range map[string]struct {
		common *ComputePipesCommonArgs
		pipes  []PipeSpec
		want   string
	}{
		"read_step_id":         {&ComputePipesCommonArgs{MainInputStepId: "reducing02"}, pipes, "reducing02"},
		"sharding":             {&ComputePipesCommonArgs{MainInputStepId: "reducing00"}, pipes, "reducing00"},
		"file_key, no step id": {&ComputePipesCommonArgs{}, pipes, "claims.sharded"},
		"blank step id":        {&ComputePipesCommonArgs{MainInputStepId: "  "}, pipes, "claims.sharded"},
		"no pipes":             {&ComputePipesCommonArgs{}, nil, ""},
		"no common args":       {nil, pipes, "claims.sharded"},
	} {
		if got := RecordedStepId(tc.common, tc.pipes); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

// falseWhen is a when that is not realised with nbr_partitions at 1.
func falseWhen() *ExpressionNode {
	return &ExpressionNode{
		Lhs: &ExpressionNode{Type: "select", Expr: "$NBR_PARTITIONS"},
		Op:  ">",
		Rhs: &ExpressionNode{Type: "value", Expr: "100"},
	}
}

func step(name, readStepId, channel string, when *ExpressionNode) ConditionalPipeSpec {
	return ConditionalPipeSpec{
		StepName: name,
		When:     when,
		PipesConfig: []PipeSpec{{
			Type:         "fan_out",
			InputChannel: InputChannelConfig{Name: channel, Type: "stage", ReadStepId: readStepId},
		}},
	}
}

// skipConfig: sharding, two steps whose when is false, one that runs, and a
// last step whose when is false.
func skipConfig() *ComputePipesConfig {
	return &ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{
		step("Shard Input", "", "input_row", nil),
		step("Sort Claims", "reducing00", "claims_row", falseWhen()),
		step("Merge Claims", "", "claims.sorted", falseWhen()),
		step("Map Claims", "reducing00", "claims_row", nil),
		step("Merge Output", "reducing03", "output_row", falseWhen()),
	}}
}

// The steps GetComputePipes passes over for a false when, and the entries the
// start records for them; past the last step, every step from the one asked.
func TestWhenFalseEntries(t *testing.T) {
	cp := skipConfig()
	env := map[string]any{"$NBR_PARTITIONS": 1, "nbr_partitions": 1}
	pipes, selected, err := cp.GetComputePipes(1, env)
	if err != nil || pipes == nil || selected != 3 {
		t.Fatalf("GetComputePipes(1): got step %d, pipes %v, err %v; want step 3", selected, pipes != nil, err)
	}
	got := cp.whenFalseEntries(1, selected)
	want := []string{
		"1 Sort Claims (reducing00): when false",
		"2 Merge Claims (claims.sorted): when false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	pipes, selected, err = cp.GetComputePipes(4, env)
	if err != nil || pipes != nil || selected != 5 {
		t.Fatalf("GetComputePipes(4): got step %d, pipes %v, err %v; want none, step 5", selected, pipes != nil, err)
	}
	if got := cp.whenFalseEntries(4, selected); len(got) != 1 || got[0] != "4 Merge Output (reducing03): when false" {
		t.Errorf("past the last step: got %q", got)
	}
	if got := cp.whenFalseEntries(3, 3); len(got) != 0 {
		t.Errorf("a selected step is not skipped: got %q", got)
	}
	if got := cp.skippedStepEntry(3, SkipEmptyStage); got != "3 Map Claims (reducing00): empty stage" {
		t.Errorf("empty stage entry: got %q", got)
	}
	// The deprecated reducing_pipes_config has no step names.
	rp := &ComputePipesConfig{ReducingPipesConfig: [][]PipeSpec{
		cp.ConditionalPipesConfig[0].PipesConfig, cp.ConditionalPipesConfig[1].PipesConfig}}
	if got := rp.skippedStepEntry(1, SkipEmptyStage); got != "1 (reducing00): empty stage" {
		t.Errorf("reducing_pipes_config entry: got %q", got)
	}
}

func insertRun(t *testing.T, pool *pgxpool.Pool, sessionId string) int {
	t.Helper()
	var key int
	err := pool.QueryRow(context.Background(), `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, main_input_registry_key, client, process_name, main_object_type,
		 input_session_id, session_id, source_period_key, status, user_email)
		VALUES (1, 1, 'c', 'proc', 'obj', 'in', $1, 1, 'submitted', 'u@x') RETURNING key`, sessionId).Scan(&key)
	if err != nil {
		t.Fatalf("inserting a run: %v", err)
	}
	return key
}

func skippedSteps(t *testing.T, pool *pgxpool.Pool, key int) *string {
	t.Helper()
	var s *string
	if err := pool.QueryRow(context.Background(),
		`SELECT skipped_steps FROM jetsapi.pipeline_execution_status WHERE key = $1`, key).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// Two starts each skip a step for an empty stage, then one passes over two steps
// whose when is false: the entries are appended in order, one statement each
// start, and another run is untouched.
func TestRecordSkippedSteps(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_status")
	ctx := context.Background()
	cp := skipConfig()
	key := insertRun(t, pool, "1793492891636")
	other := insertRun(t, pool, "1793492891637")

	if s := skippedSteps(t, pool, key); s != nil {
		t.Fatalf("a new run has skipped_steps %q, want NULL", *s)
	}
	if recordSkippedSteps(ctx, pool, key, "s", nil) {
		t.Error("no entry: expecting nothing written")
	}
	for _, id := range []int{3, 1} {
		if !recordSkippedSteps(ctx, pool, key, "s", []string{cp.skippedStepEntry(id, SkipEmptyStage)}) {
			t.Fatalf("step %d: expecting the entry written", id)
		}
	}
	if !recordSkippedSteps(ctx, pool, key, "s", cp.whenFalseEntries(1, 3)) {
		t.Fatal("when false: expecting the entries written")
	}
	want := "3 Map Claims (reducing00): empty stage | 1 Sort Claims (reducing00): empty stage | " +
		"1 Sort Claims (reducing00): when false | 2 Merge Claims (claims.sorted): when false"
	if s := skippedSteps(t, pool, key); s == nil || *s != want {
		t.Errorf("skipped_steps is %v, want %q", s, want)
	}
	if s := skippedSteps(t, pool, other); s != nil {
		t.Errorf("another run has skipped_steps %q", *s)
	}
	// An empty string left by hand is not followed by a separator.
	if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status SET skipped_steps = '' WHERE key = $1`, other); err != nil {
		t.Fatal(err)
	}
	recordSkippedSteps(ctx, pool, other, "s", []string{"4 x (y): when false"})
	if s := skippedSteps(t, pool, other); s == nil || *s != "4 x (y): when false" {
		t.Errorf("after an empty value: got %v", s)
	}
}

// A database update_db has not reached has no skipped_steps: the start logs a
// warning and goes on, and the run row is unchanged.
func TestRecordSkippedSteps_NoColumn(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_status")
	ctx := context.Background()
	key := insertRun(t, pool, "1793492891638")
	if _, err := pool.Exec(ctx, `ALTER TABLE jetsapi.pipeline_execution_status DROP COLUMN skipped_steps`); err != nil {
		t.Fatal(err)
	}
	if recordSkippedSteps(ctx, pool, key, "s", []string{"1 x (y): empty stage"}) {
		t.Error("expecting nothing recorded without the column")
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jetsapi.pipeline_execution_status WHERE key = $1`, key).Scan(&status); err != nil || status != "submitted" {
		t.Errorf("the run row: status %q, err %v", status, err)
	}
}

func workerContext(stepIndex *int, readStepId, channel string) *ComputePipesContext {
	return &ComputePipesContext{
		ComputePipesArgs: ComputePipesArgs{
			ComputePipesNodeArgs: ComputePipesNodeArgs{NodeId: 2, JetsPartitionLabel: "0002P", PipelineExecKey: 7},
			ComputePipesCommonArgs: ComputePipesCommonArgs{
				Client: "c", ProcessName: "proc", SessionId: "1793492891639", MainInputStepId: readStepId,
				StepIndex: stepIndex, PipelineConfigKey: 1, UserEmail: "u@x",
			},
		},
		CpConfig: &ComputePipesConfig{PipesConfig: []PipeSpec{{Type: "merge_files",
			InputChannel: InputChannelConfig{Name: channel, Type: "stage"}}}},
	}
}

// A worker row gets its step id and step index at its insert, so a worker that
// never reaches its status update still names its step (since release 4.1.26);
// a node handed a config without a step index records none; and on a database
// without cpipes_step_index the insert and the status update still succeed,
// only the index is not written.
func TestWorkerRowStepIdAndIndex(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_details")
	ctx := context.Background()
	read := func(key int) (string, *int) {
		var id string
		var idx *int
		if err := pool.QueryRow(ctx, `SELECT cpipes_step_id, cpipes_step_index FROM jetsapi.pipeline_execution_details
			WHERE key = $1`, key).Scan(&id, &idx); err != nil {
			t.Fatal(err)
		}
		return id, idx
	}
	// insert is the worker's insert alone, as a worker that never terminates
	// leaves it.
	insert := func(cpCtx *ComputePipesContext) int {
		key, err := cpCtx.InsertPipelineExecutionStatus(pool)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	write := func(cpCtx *ComputePipesContext) int {
		key := insert(cpCtx)
		if err := cpCtx.UpdatePipelineExecutionStatus(pool, key, 10, 0, 1, 1, 0, 10,
			cpCtx.recordedStepId(), "completed", ""); err != nil {
			t.Fatalf("the status update: %v", err)
		}
		return key
	}
	five, zero, two := 5, 0, 2
	// A merge_files step reading by file_key: no read_step_id.
	if id, idx := read(write(workerContext(&five, "", "claims.sorted"))); id != "claims.sorted" || idx == nil || *idx != 5 {
		t.Errorf("file_key merge step: got %q, %v; want claims.sorted, 5", id, idx)
	}
	if id, idx := read(write(workerContext(&zero, "reducing00", "input_row"))); id != "reducing00" || idx == nil || *idx != 0 {
		t.Errorf("sharding step: got %q, %v; want reducing00, 0", id, idx)
	}
	if id, idx := read(write(workerContext(nil, "reducing01", "x"))); id != "reducing01" || idx != nil {
		t.Errorf("no step index in the config: got %q, %v; want reducing01, NULL", id, idx)
	}
	// In progress, never updated: the step is named all the same.
	key := insert(workerContext(&two, "reducing02", "x"))
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jetsapi.pipeline_execution_details WHERE key = $1`,
		key).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if id, idx := read(key); status != "in progress" || id != "reducing02" || idx == nil || *idx != 2 {
		t.Errorf("a worker that never reached its update: got %s, %q, %v; want in progress, reducing02, 2",
			status, id, idx)
	}

	if _, err := pool.Exec(ctx, `ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN cpipes_step_index`); err != nil {
		t.Fatal(err)
	}
	cpCtx := workerContext(&five, "", "claims.sorted")
	key, err := cpCtx.InsertPipelineExecutionStatus(pool)
	if err != nil {
		t.Fatalf("the insert without the column: %v", err)
	}
	if err := cpCtx.UpdatePipelineExecutionStatus(pool, key, 10, 0, 1, 1, 0, 10,
		cpCtx.recordedStepId(), "completed", ""); err != nil {
		t.Fatalf("the status update without the column: %v", err)
	}
	if cpCtx.recordStepIndex(pool, key) {
		t.Error("expecting the index not written without the column")
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT cpipes_step_id FROM jetsapi.pipeline_execution_details WHERE key = $1`,
		key).Scan(&id); err != nil || id != "claims.sorted" {
		t.Errorf("without the column: step id %q, %v; want claims.sorted", id, err)
	}
}

// The step index on the corpus's own configs: the starters select step i of
// conditional_pipes_config (or reducing_pipes_config) with GetComputePipes(i),
// the sharding step being entry 0, and every step's recorded step id is set,
// including the steps whose input has no read_step_id.
func TestCorpusStepIndexAndStepId(t *testing.T) {
	dir := corpusDir(t)
	var configs, steps, noReadStepId int
	for _, path := range corpusFiles(t, dir) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var cp ComputePipesConfig
		if err := json.Unmarshal(b, &cp); err != nil {
			continue // not a document the starters read; other tests own that
		}
		n := cp.NbrComputePipes()
		if n == 0 {
			continue
		}
		configs++
		for i := range n {
			pipes := cp.stepPipesAt(i)
			if len(cp.ReducingPipesConfig) == 0 {
				if cp.ConditionalPipesConfig[i].When == nil && len(pipes) > 0 {
					got, selected, err := cp.GetComputePipes(i, map[string]any{})
					if err != nil || selected != i || len(got) == 0 || &got[0] != &pipes[0] {
						t.Errorf("%s: GetComputePipes(%d) selected step %d (err %v), want entry %d", path, i, selected, err, i)
					}
				}
			}
			if len(pipes) == 0 {
				continue
			}
			steps++
			ic := pipes[0].InputChannel
			common := &ComputePipesCommonArgs{MainInputStepId: ic.ReadStepId}
			if i == 0 {
				common.MainInputStepId = "reducing00" // the sharding starter's
			} else if strings.TrimSpace(ic.ReadStepId) == "" {
				noReadStepId++
			}
			if RecordedStepId(common, pipes) == "" {
				t.Errorf("%s: step %d (%s) records no step id", path, i, cp.GetStepName(i))
			}
		}
	}
	t.Logf("%d configs, %d steps, %d reducing steps without a read_step_id (recorded by input channel name)",
		configs, steps, noReadStepId)
}
