package compute_pipes

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// What a run records about its steps: which step a worker row is, and which
// steps the run passed over.
//
// A step is identified two ways in the record. Its *step index* is its position
// in the pipeline's list of steps (conditional_pipes_config, or the deprecated
// reducing_pipes_config): the sharding step is 0, the first reducing step 1, and
// so on, the stepId the starters select with GetComputePipes. Its *step id*
// (pipeline_execution_details.cpipes_step_id, process_errors.cpipes_step_id) is
// what it reads: the read_step_id of its main input channel, the stage folder it
// lists. A step reading the stage by file_key has no read_step_id, so its step id
// is its input channel's name instead (the start refuses an unnamed input
// channel). The sharding step's step id stays reducing00, which is read by name
// for the run's main input count.

// RecordedStepId is the step id a worker records for its step: the
// read_step_id the node reads by (MainInputStepId), or, when it has none, the
// name of the step's main input channel. MainInputStepId itself is left as it
// is, because the node reads its input by it.
func RecordedStepId(common *ComputePipesCommonArgs, pipes []PipeSpec) string {
	if common != nil && len(strings.TrimSpace(common.MainInputStepId)) > 0 {
		return common.MainInputStepId
	}
	if len(pipes) > 0 {
		return pipes[0].InputChannel.Name
	}
	return ""
}

// stepInputChannel is the step id of a step as authored, before any start has
// run it: the read_step_id of its main input channel, else the channel's name.
func stepInputChannel(ic *InputChannelConfig) string {
	if ic == nil {
		return ""
	}
	if len(strings.TrimSpace(ic.ReadStepId)) > 0 {
		return ic.ReadStepId
	}
	return ic.Name
}

// stepPipesAt is the authored pipes of step stepId, nil when there is none.
func (cp *ComputePipesConfig) stepPipesAt(stepId int) []PipeSpec {
	switch {
	case stepId < 0:
		return nil
	case len(cp.ReducingPipesConfig) > 0:
		if stepId < len(cp.ReducingPipesConfig) {
			return cp.ReducingPipesConfig[stepId]
		}
	case stepId < len(cp.ConditionalPipesConfig):
		return cp.ConditionalPipesConfig[stepId].PipesConfig
	}
	return nil
}

// The reasons a start skips a step, as pipeline_execution_status.skipped_steps
// records them.
const (
	// SkipEmptyStage: the step's input stage has no partitions (and the
	// lost-stage guard found nothing written to it).
	SkipEmptyStage = "empty stage"
	// SkipWhenFalse: the step's when is not realised.
	SkipWhenFalse = "when false"
)

// SkippedStepsSeparator separates the entries of skipped_steps.
const SkippedStepsSeparator = " | "

// skippedStepEntry is one entry of skipped_steps:
// "<step index> <step name> (<step id>): <reason>". The name is left out when the
// step has none (reducing_pipes_config steps have none).
func (cp *ComputePipesConfig) skippedStepEntry(stepId int, reason string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d", stepId)
	if name := strings.TrimSpace(cp.GetStepName(stepId)); len(name) > 0 {
		sb.WriteString(" ")
		sb.WriteString(name)
	}
	var channel string
	if pipes := cp.stepPipesAt(stepId); len(pipes) > 0 {
		channel = stepInputChannel(&pipes[0].InputChannel)
	}
	fmt.Fprintf(&sb, " (%s): %s", channel, reason)
	return sb.String()
}

// whenFalseEntries are the entries of the steps GetComputePipes passed over,
// asked for step requested and returning step selected: every step from
// requested up to selected, excluded, had a when that is not realised (the only
// reason GetComputePipes moves on). When it returns no step, selected is the
// number of steps, so every step from requested on was passed over.
func (cp *ComputePipesConfig) whenFalseEntries(requested, selected int) []string {
	var out []string
	for i := requested; i < selected && i < cp.NbrComputePipes(); i++ {
		out = append(out, cp.skippedStepEntry(i, SkipWhenFalse))
	}
	return out
}

// appendSkippedStepsStmt appends entries to the run's skipped_steps, after a
// separator when it has some already.
const appendSkippedStepsStmt = `
	UPDATE jetsapi.pipeline_execution_status
	   SET skipped_steps = CASE WHEN coalesce(skipped_steps, '') = '' THEN $2
	                            ELSE skipped_steps || ' | ' || $2 END
	 WHERE key = $1`

// recordSkippedSteps appends entries, in order, to the skipped_steps of the run
// peKey, with one statement. The record is informational: when it cannot be
// written (a database whose update_db has not added the column, or any other
// error) it logs a warning and the run carries on, as checkEmptyStageNotLost
// does with its own record. It reports whether the entries were written.
func recordSkippedSteps(ctx context.Context, dbpool *pgxpool.Pool, peKey int, sessionId string, entries []string) bool {
	if len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		log.Printf("%s skipping step %s", sessionId, e)
	}
	if dbpool == nil {
		return false
	}
	_, err := dbpool.Exec(ctx, appendSkippedStepsStmt, peKey, strings.Join(entries, SkippedStepsSeparator))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42703" {
			log.Printf("%s WARNING: pipeline_execution_status has no column skipped_steps (update_db has not run), "+
				"the skipped steps are not recorded: %v", sessionId, err)
			return false
		}
		log.Printf("%s WARNING: could not record the skipped steps of run %d: %v", sessionId, peKey, err)
		return false
	}
	return true
}

// setStepIndexStmt writes a worker row's step index, right after the row's
// insert (InsertPipelineExecutionStatus) since release 4.1.26, after its status
// update before. A statement of its own rather than a column of the insert: a
// database whose update_db has not added the column refuses it, and the
// worker's own record must not fail for it.
const setStepIndexStmt = `UPDATE jetsapi.pipeline_execution_details SET cpipes_step_index = $1 WHERE key = $2`

// recordStepIndex writes the step index of the worker row key, when the node's
// config carries one (a reducing config written by an earlier starter does not).
// A failure is logged and the caller goes on; it reports whether it wrote one.
func (cpCtx *ComputePipesContext) recordStepIndex(dbpool *pgxpool.Pool, key int) bool {
	if dbpool == nil || cpCtx.StepIndex == nil {
		return false
	}
	_, err := dbpool.Exec(context.Background(), setStepIndexStmt, *cpCtx.StepIndex, key)
	if err != nil {
		log.Printf("%s node %d WARNING: could not record the step index %d of pipeline_execution_details row %d "+
			"(update_db may not have added cpipes_step_index): %v", cpCtx.SessionId, cpCtx.NodeId, *cpCtx.StepIndex, key, err)
		return false
	}
	return true
}

// recordedStepId is RecordedStepId for this node.
func (cpCtx *ComputePipesContext) recordedStepId() string {
	var pipes []PipeSpec
	if cpCtx.CpConfig != nil {
		pipes = cpCtx.CpConfig.PipesConfig
	}
	return RecordedStepId(&cpCtx.ComputePipesCommonArgs, pipes)
}
