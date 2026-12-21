package datatable

// Session Registry's Resubmit as Pending (2026-11-12): copies the runs
// of the selected sessions into new sessions with status pending, and starts
// nothing. The use case is re-processing: put the runs in pending, delete the
// sessions they replace, then start them with Check Pending on Pipeline Status.
// Starting them here would let a run read the sessions about to be deleted.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ResubmitPipelineStmt copies the runs of session $3 into session $1 with status
// pending, for user $2 and workspace $4. resubmit_pipeline (jets/apiserver) used
// it until 2026-12-20; both resubmissions now copy with resubmitRemappedStmt,
// which is this statement with the replaced configurations mapped. The workspace binding is taken as it
// stands now rather than copied from the run being resubmitted: a resubmission
// runs under today's compiled workspace, and copying the old row's version would
// assert the opposite. merged_input_registry_keys is not copied: the merged
// inputs are resolved when the run starts.
const ResubmitPipelineStmt = resubmitStmtHead + `pipeline_config_key` + resubmitStmtTail

// resubmitRemappedStmt is ResubmitPipelineStmt with the pipeline
// configuration of each run mapped: a run whose pipeline_config_key is in $5
// is copied with the key at the same position in $6
// (resolveReplacedPipelines), any other with its own.
const resubmitRemappedStmt = resubmitStmtHead +
	`COALESCE((SELECT m.n FROM unnest($5::int[], $6::int[]) AS m(o, n) WHERE m.o = pipeline_config_key), pipeline_config_key)` +
	resubmitStmtTail

const resubmitStmtHead = `INSERT INTO jetsapi.pipeline_execution_status (
		pipeline_config_key, main_input_registry_key, main_input_file_key,
		client, process_name, main_object_type, input_session_id, request_id, session_id, source_period_key, status, user_email,
		workspace_name, workspace_version)
	(SELECT
		`

const resubmitStmtTail = `, main_input_registry_key, main_input_file_key,
		client, process_name, main_object_type, input_session_id, request_id, $1, source_period_key, 'pending', $2,
		NULLIF($4, ''), (SELECT MAX(version) FROM jetsapi.workspace_version)
	FROM jetsapi.pipeline_execution_status WHERE session_id = $3 )`

// RemappedRun is a run that Resubmit as Pending, or since 2026-12-20
// resubmit_pipeline (ResubmitPipeline), copied with the pipeline configuration
// that replaced its own (resolveReplacedPipelines).
type RemappedRun struct {
	SessionId    string `json:"session_id"`     // the session resubmitted
	NewSessionId string `json:"new_session_id"` // the session of the copy
	Run          int    `json:"run"`            // the run's pipeline_execution_status key
	From         int    `json:"pipeline_config_key"`
	To           int    `json:"replaced_by"`
}

// resolveReplacedPipelines finds, for each run of sessionId that names a
// pipeline configuration that no longer exists, the configuration that
// replaced it. A client configuration loaded again could give the client's
// pipelines new keys (a load before 2026-11-29 always did), so the run of a
// pipeline that still exists may name a key that does not.
//
// The replacement is the pipeline configuration of the run's client and
// process_name (pipeline_execution_status.client, process_name) whose main
// process input has the org, object_type and source_type of the run's main
// input (the input_registry row pipeline_execution_status.main_input_registry_key
// names), which are what the run carries of its pipeline's main input: the
// configuration it named is gone, and with it its main_process_input_key. The
// process input's table_name is not compared. A run resolved this way is in
// remaps; refusal names the first run that none or several configurations
// match, and is empty when every run resolved.
func resolveReplacedPipelines(ctx context.Context, tx pgx.Tx, sessionId string) (remaps []RemappedRun, refusal string, err error) {
	rows, err := tx.Query(ctx, `
		SELECT pe.key, pe.pipeline_config_key, coalesce(pe.client, ''), coalesce(pe.process_name, ''),
			coalesce(ir.org, ''), coalesce(ir.object_type, ''), coalesce(ir.source_type, ''),
			ARRAY(SELECT pc.key FROM jetsapi.pipeline_config pc
					JOIN jetsapi.process_input pi ON pi.key = pc.main_process_input_key
				WHERE pc.client = pe.client AND pc.process_name = pe.process_name
					AND pi.org = ir.org AND pi.object_type = ir.object_type AND pi.source_type = ir.source_type
				ORDER BY pc.key)
		FROM jetsapi.pipeline_execution_status pe
			LEFT JOIN jetsapi.input_registry ir ON ir.key = pe.main_input_registry_key
		WHERE pe.session_id = $1 AND pe.pipeline_config_key <> 0
			AND NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_config pc WHERE pc.key = pe.pipeline_config_key)
		ORDER BY pe.key`, sessionId)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var run, configKey int
		var client, process, org, objectType, sourceType string
		var candidates []int32
		if err = rows.Scan(&run, &configKey, &client, &process, &org, &objectType, &sourceType, &candidates); err != nil {
			return nil, "", err
		}
		if len(candidates) == 1 {
			remaps = append(remaps, RemappedRun{SessionId: sessionId, Run: run, From: configKey, To: int(candidates[0])})
			continue
		}
		if refusal != "" {
			continue
		}
		gone := fmt.Sprintf("error: run %d of session_id %s names pipeline configuration %d, which no longer exists", run, sessionId, configKey)
		of := fmt.Sprintf("client %s, process %s, on a main input of org %q, object_type %q and source_type %q",
			client, process, org, objectType, sourceType)
		if len(candidates) == 0 {
			refusal = fmt.Sprintf("%s (the pipeline was deleted, or its client's configuration was loaded again "+
				"with new keys), and no pipeline configuration of %s replaces it: start the pipeline again rather "+
				"than resubmit this run", gone, of)
		} else {
			refusal = fmt.Sprintf("%s, and %d pipeline configurations of %s could replace it (%v): start the "+
				"pipeline again rather than resubmit this run", gone, len(candidates), of, candidates)
		}
	}
	return remaps, refusal, rows.Err()
}

// remapKeys are the arguments $5 and $6 of resubmitRemappedStmt: the
// configuration each of remaps names, and the one that replaced it, at the same
// position. resubmit_pipeline (ResubmitPipeline) and ResubmitSessionsAsPending
// both copy with them.
func remapKeys(remaps []RemappedRun) (from, to []int) {
	from = make([]int, len(remaps))
	to = make([]int, len(remaps))
	for i, r := range remaps {
		from[i], to[i] = r.From, r.To
	}
	return from, to
}

// ResubmitSessionsAsPending is resubmit_sessions_as_pending. It reads the
// selected session ids as delete_sessions does (session_id on each data row, a
// string or a list) and, in one transaction, copies each session's own runs
// (pipeline_execution_status rows whose session_id is the session) into a new
// session with status pending. It answers
//
//	{"resubmitted": n, "sessions": [new ids], "no_run": [ids], "already_pending": [ids],
//	 "remapped": [RemappedRun]}
//
// A run whose pipeline configuration no longer exists is copied with the one
// that replaced it (resolveReplacedPipelines), listed in remapped with both
// keys; when none or several could replace it, the resubmission is refused
// (400) naming the run. Before 2026-12-19 every such run was refused
// (CheckRunsPipelines), so after a client's configuration was loaded with
// new keys none of the client's earlier runs could be resubmitted.
//
// A session with no run of its own (a file's session) is listed in no_run and
// skipped. A session whose run already has a pending copy (same pipeline
// configuration and main input) is listed in already_pending and skipped, so a
// second press does not queue the work twice. Anything else that stops one
// session stops all of them: a run whose main input was purged (400, as
// resubmit_pipeline), or an input session queued for deletion or deleted (409,
// GuardResubmission). The caller has checked run_pipelines.
func (ctx *DataTableContext) ResubmitSessionsAsPending(action *DataTableAction, user, workspace string) (*map[string]any, int, error) {
	if user == "" {
		return nil, http.StatusUnauthorized, errors.New("error: no user in the request's token")
	}
	ids, err := sessionIDsOf(action.Data)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)

	bg := context.Background()
	tx, err := ctx.Dbpool.Begin(bg)
	if err != nil {
		log.Printf("while starting resubmit_sessions_as_pending's transaction: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while resubmitting the sessions")
	}
	defer tx.Rollback(context.Background())

	noRun := []string{}
	alreadyPending := []string{}
	created := []string{}
	remapped := []RemappedRun{}
	baseSessionId := time.Now().UnixMilli()
	for _, id := range ids {
		remaps, refusal, err := resolveReplacedPipelines(bg, tx, id)
		if err != nil {
			log.Printf("resubmit_sessions_as_pending: reading the pipelines of the runs of %s: %v", id, err)
			return nil, http.StatusInternalServerError, fmt.Errorf("error while reading the runs of session %s", id)
		}
		from, to := remapKeys(remaps)
		// A pending copy of a run is one of its pipeline, or of the pipeline
		// that replaced it, on the same main input.
		var runs int
		var pending bool
		err = tx.QueryRow(bg, `
			SELECT count(*),
				EXISTS (SELECT 1 FROM jetsapi.pipeline_execution_status c
					JOIN jetsapi.pipeline_execution_status p
						ON c.pipeline_config_key = COALESCE((SELECT m.n FROM unnest($2::int[], $3::int[]) AS m(o, n)
							WHERE m.o = p.pipeline_config_key), p.pipeline_config_key)
						AND p.main_input_registry_key IS NOT DISTINCT FROM c.main_input_registry_key
					WHERE p.session_id = $1 AND c.session_id <> $1 AND c.status = 'pending')
			FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, id, from, to).Scan(&runs, &pending)
		if err != nil {
			log.Printf("resubmit_sessions_as_pending: reading the runs of %s: %v", id, err)
			return nil, http.StatusInternalServerError, fmt.Errorf("error while reading the runs of session %s", id)
		}
		switch {
		case runs == 0:
			noRun = append(noRun, id)
			continue
		case pending:
			alreadyPending = append(alreadyPending, id)
			continue
		}
		if err = checkResubmittableInput(bg, ctx.Dbpool, id); err != nil {
			return nil, http.StatusBadRequest, err
		}
		if refusal != "" {
			return nil, http.StatusBadRequest, errors.New(refusal)
		}
		if code, err := GuardResubmission(bg, tx, id); err != nil {
			return nil, code, fmt.Errorf("session %s: %w", id, err)
		}
		newId, err := reserveSessionId(ctx.Dbpool, &baseSessionId)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		if _, err = tx.Exec(bg, resubmitRemappedStmt, newId, user, id, workspace, from, to); err != nil {
			log.Printf("resubmit_sessions_as_pending: copying the runs of %s: %v", id, err)
			return nil, http.StatusInternalServerError, fmt.Errorf("error while resubmitting session %s", id)
		}
		for _, r := range remaps {
			r.NewSessionId = newId
			remapped = append(remapped, r)
			log.Printf("resubmit_sessions_as_pending: run %d of session %s names pipeline configuration %d, which "+
				"no longer exists; resubmitted in session %s with pipeline configuration %d, which replaced it",
				r.Run, id, r.From, newId, r.To)
		}
		created = append(created, newId)
	}
	if err = tx.Commit(bg); err != nil {
		log.Printf("while committing resubmit_sessions_as_pending: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while resubmitting the sessions")
	}
	log.Printf("resubmit_sessions_as_pending: %s resubmitted %d of %d sessions as pending (%s); no run: %v; already pending: %v",
		user, len(created), len(ids), strings.Join(created, ", "), noRun, alreadyPending)
	return &map[string]any{
		"resubmitted":     len(created),
		"sessions":        created,
		"no_run":          noRun,
		"already_pending": alreadyPending,
		"remapped":        remapped,
	}, http.StatusOK, nil
}
