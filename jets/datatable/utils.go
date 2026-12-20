package datatable

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func GetLastComponent(path string) (result string) {
	idx := strings.LastIndex(path, "/")
	if idx >= 0 && idx < len(path)-1 {
		return (path)[idx+1:]
	} else {
		return path
	}
}

// Utility function to get the SchemaProvider json using the pipeline execution session id
func GetSchemaProviderJsonFromPipelineSession(dbpool *pgxpool.Pool, sessionId string) (string, error) {
	var schemaProviderJson string
	log.Println("Getting the schema provider of the main input source by sessionId")
	stmt := `
	SELECT	ir.schema_provider_json
	FROM 
		jetsapi.pipeline_execution_status pe,
		jetsapi.input_registry ir
	WHERE pe.main_input_registry_key = ir.key
		AND pe.session_id = $1`
	err := dbpool.QueryRow(context.TODO(), stmt, sessionId).Scan(&schemaProviderJson)
	if err != nil {
		// pgx's ErrNoRows wraps sql.ErrNoRows and is not equal to it, so == never matched
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		err = fmt.Errorf("query pipeline_execution_status failed: %v", err)
	}
	return schemaProviderJson, err
}

// Utility function to get the SchemaProvider json and session_id using the pipeline execution key.
// The input_registry row is joined LEFT: the purge deletes it after RETENTION_DAYS while the
// pipeline_execution_status row stays six months, so a resubmitted run can point at an input
// that is gone. The status update must still record such a run as failed, with its session id.
func GetSchemaProviderJsonFromPipelineKey(dbpool *pgxpool.Pool, peKey int) (string, string, error) {
	var schemaProviderJson, sessionId string
	log.Println("Getting the schema provider of the main input source by peKey")
	stmt := `
	SELECT	coalesce(ir.schema_provider_json, ''), pe.session_id
	FROM jetsapi.pipeline_execution_status pe
		LEFT JOIN jetsapi.input_registry ir ON ir.key = pe.main_input_registry_key
	WHERE pe.key = $1`
	err := dbpool.QueryRow(context.TODO(), stmt, peKey).Scan(&schemaProviderJson, &sessionId)
	if err != nil {
		// With the LEFT JOIN, no rows means there is no pipeline execution at all
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("no pipeline_execution_status row with key %d", peKey)
		}
		err = fmt.Errorf("query pipeline_execution_status failed: %v", err)
	}
	return schemaProviderJson, sessionId, err
}

// CheckResubmittable returns an error when the pipeline execution with sessionId cannot
// be resubmitted: there is no such execution, or its main input is no longer a live
// registration (jetsapi.input_registry_live). The purge (jets/purge_database) marks
// input_registry rows deleted after RETENTION_DAYS, deleting the input's data, and
// keeps pipeline_execution_status rows for six months, so an old execution is still
// listed, and a resubmission of it fails at its first step.
//
// A row with pipeline_config_key 0 is a job's failure (RecordJobFailure), not a
// run: there is no pipeline to run again, and it is refused as such, before the
// input checks, whose messages would be false for it.
func CheckResubmittable(ctx context.Context, dbpool *pgxpool.Pool, sessionId string) error {
	if err := checkResubmittableInput(ctx, dbpool, sessionId); err != nil {
		return err
	}
	return CheckRunsPipelines(ctx, dbpool, sessionId)
}

// checkResubmittableInput is CheckResubmittable without its check of the
// run's pipeline configuration (CheckRunsPipelines), which Resubmit as
// Pending makes its own way: it resubmits a run whose configuration was
// replaced with the one that replaced it (resolveReplacedPipelines).
func checkResubmittableInput(ctx context.Context, dbpool *pgxpool.Pool, sessionId string) error {
	var hasKey, registered bool
	var configKey int
	live, err := inputregistry.LiveRelation(ctx, dbpool)
	if err != nil {
		return fmt.Errorf("while checking the input of session_id %s: %v", sessionId, err)
	}
	err = dbpool.QueryRow(ctx, `
		SELECT pe.pipeline_config_key, pe.main_input_registry_key IS NOT NULL,
			EXISTS (SELECT 1 FROM `+live+` ir WHERE ir.key = pe.main_input_registry_key)
		FROM jetsapi.pipeline_execution_status pe
		WHERE pe.session_id = $1`, sessionId).Scan(&configKey, &hasKey, &registered)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("error: no pipeline execution with session_id %s", sessionId)
	case err != nil:
		return fmt.Errorf("while checking the input of session_id %s: %v", sessionId, err)
	case configKey == 0:
		return fmt.Errorf("error: session_id %s is the failure of a job, not a pipeline run: "+
			"it has nothing to resubmit, the job runs again on its own schedule or event", sessionId)
	case !hasKey:
		return fmt.Errorf("error: the pipeline execution with session_id %s has no main input", sessionId)
	case !registered:
		return fmt.Errorf("error: the input of session_id %s is no longer registered, "+
			"it was purged after the retention period: load the file again to run it", sessionId)
	}
	return nil
}

// CheckRunsPipelines refuses the runs of sessionId when one names a pipeline
// configuration that no longer exists: the run would be copied with a key
// that names nothing, and the copy would run without its pipeline's
// configuration or fail at its end. A client configuration script loaded
// before 2026-11-29 gave the client's pipelines new keys at every load, so a
// run recorded before such a load can name a key no pipeline has; so can a run
// of a pipeline deleted since. A job's failure (pipeline_config_key 0) names
// no pipeline and is not refused here.
func CheckRunsPipelines(ctx context.Context, dbpool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sessionId string) error {
	var runKey, configKey int
	err := dbpool.QueryRow(ctx, `
		SELECT pe.key, pe.pipeline_config_key
		FROM jetsapi.pipeline_execution_status pe
		WHERE pe.session_id = $1 AND pe.pipeline_config_key <> 0
			AND NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_config pc WHERE pc.key = pe.pipeline_config_key)
		ORDER BY pe.key LIMIT 1`, sessionId).Scan(&runKey, &configKey)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("while checking the pipeline of session_id %s: %v", sessionId, err)
	}
	return fmt.Errorf("error: run %d of session_id %s names pipeline configuration %d, which no longer exists "+
		"(the pipeline was deleted, or its client's configuration was loaded again with new keys): "+
		"start the pipeline again rather than resubmit this run", runKey, sessionId, configKey)
}
