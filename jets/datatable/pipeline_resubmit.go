package datatable

// Pipeline Status's Resubmit (resubmit_pipeline in jets/apiserver): copies the
// runs of one session into a new session with status pending, which the
// apiserver then starts (StartPendingTasks). Session Registry's Resubmit as
// Pending (session_resubmit.go) makes the same copy and starts nothing; both
// resolve a run whose pipeline configuration was replaced the same way
// (resolveReplacedPipelines), since 2026-12-20 for this one.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
)

// ResubmitPipeline is resubmit_pipeline's copy of the runs of sessionId, for
// user and workspace, into a new session with status pending. It answers
//
//	{"session_id": new id, "pipeline_config_keys": [keys of the copies], "remapped": [RemappedRun]}
//
// A run whose pipeline configuration no longer exists is copied with the one
// that replaced it (resolveReplacedPipelines) and listed in remapped with both
// keys, as Resubmit as Pending does; when none or several could replace it,
// the resubmission is refused (400) naming the run. Before 2026-12-20 every
// such run was refused (CheckResubmittable, which still refuses it, for a
// caller that resubmits a run as recorded).
//
// The other refusals are CheckResubmittable's: no such run, a job's failure,
// or a main input purged (400); and an input session queued for deletion or
// deleted (409, GuardResubmission). The copy is made in one transaction with
// the input sessions locked. Starting it is the caller's. The caller has
// checked run_pipelines.
func (ctx *DataTableContext) ResubmitPipeline(sessionId, user, workspace string) (*map[string]any, int, error) {
	bg := context.Background()
	// Refuse a run whose input was purged, rather than start one that fails at
	// its first step
	if err := checkResubmittableInput(bg, ctx.Dbpool, sessionId); err != nil {
		return nil, http.StatusBadRequest, err
	}
	// The copy reads the same input sessions as the runs it copies, so it is
	// guarded as InsertPipelineExecutionStatus guards a start: in one
	// transaction, each input session locked and refused with 409 when it is
	// queued for deletion or deleted.
	tx, err := ctx.Dbpool.Begin(bg)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	defer tx.Rollback(context.Background())
	remaps, refusal, err := resolveReplacedPipelines(bg, tx, sessionId)
	if err != nil {
		log.Printf("resubmit_pipeline: reading the pipelines of the runs of %s: %v", sessionId, err)
		return nil, http.StatusInternalServerError, fmt.Errorf("error while reading the runs of session %s", sessionId)
	}
	if refusal != "" {
		return nil, http.StatusBadRequest, errors.New(refusal)
	}
	if code, err := GuardResubmission(bg, tx, sessionId); err != nil {
		return nil, code, err
	}
	newSessionId, err := ReserveSessionId(ctx.Dbpool)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	from, to := remapKeys(remaps)
	rows, err := tx.Query(bg, resubmitRemappedStmt+` RETURNING pipeline_config_key`,
		newSessionId, user, sessionId, workspace, from, to)
	keys := []int{}
	if err == nil {
		for rows.Next() {
			var key int
			if err = rows.Scan(&key); err != nil {
				break
			}
			keys = append(keys, key)
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	if err == nil {
		err = tx.Commit(bg)
	}
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("error: failed resubmit to database: %v", err)
	}
	slices.Sort(keys)
	remapped := []RemappedRun{}
	for _, r := range remaps {
		r.NewSessionId = newSessionId
		remapped = append(remapped, r)
		log.Printf("resubmit_pipeline: run %d of session %s names pipeline configuration %d, which "+
			"no longer exists; resubmitted in session %s with pipeline configuration %d, which replaced it",
			r.Run, sessionId, r.From, newSessionId, r.To)
	}
	return &map[string]any{
		"session_id":           newSessionId,
		"pipeline_config_keys": slices.Compact(keys),
		"remapped":             remapped,
	}, http.StatusOK, nil
}
