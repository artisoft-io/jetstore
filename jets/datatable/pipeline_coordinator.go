package datatable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file contains func to interface the pipeline_coordinator tables:
// - pipeline_coordinator_map
// - pipeline_coordinator_map_items
// - pipeline_coordinator_lock
//
// The pipeline_coordinator_map table contains the list of the request_id that are being coordinated,
// the status of the coordination (registering while its steps register, then in_progress, then
// completed when its post map pipeline starts, or failed),
// the number of runs its registration started (nbr_tasks) and the schema provider json for the post
// map pipeline.
//
// The pipeline_coordinator_map_items table contains the list of the tasks that are being coordinated for
// each request_id, their status and their pe_key to link them to the executions of a client's SQS listener.
//
// The pipeline_coordinator_lock table is used to lock the coordination for a request_id to avoid race conditions
// in submitting the post map pipeline execution. Since release 4.1.26 the map's status decides, and the lock
// is still taken beside it, for an image before then.
//
// The coordination is used to coordinate the execution of the post map pipeline after all the tasks
// linked to the same request_id are completed. The status of the coordination is updated based on the status of the tasks
// (failed, completed, etc) and the post map pipeline execution is kicked off if all the tasks are completed
// (startPostMapWhenDone).

func (ca *StatusUpdate) updatePipelineCoordinator(sessionId string, schemaProvider *SchemaProviderShort) error {
	// Query the pipeline_coordinator_map tbl
	stmt := `SELECT status, nbr_tasks, schema_provider_json FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`
	var nbrTasks int
	var mapStatus string
	var schemaEventJson string
	err := ca.Dbpool.QueryRow(context.Background(), stmt, schemaProvider.RequestID).Scan(&mapStatus, &nbrTasks, &schemaEventJson)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Printf("%s No rows in pipeline_coordinator_map found for request_id %s\n", sessionId, schemaProvider.RequestID)
			return nil
		}
		err = fmt.Errorf("%s while querying pipeline_coordinator_map for request_id %s: %v\n", sessionId, schemaProvider.RequestID, err)
		log.Println(err)
		return err
	} else {
		log.Printf("%s Found pipeline_coordinator_map with status %s, nbr_tasks %d for request_id %s\n", sessionId, mapStatus, nbrTasks, schemaProvider.RequestID)
	}
	// A task whose outputs are not usable fails the map, so the post map pipeline
	// never starts on a partial output. That is "failed" and, since 2026-10-27,
	// "interrupted", which counted as a completed task before.
	switch {
	case !outputsAreUsable(ca.Status):
		log.Printf("%s Task %s for request_id %s, updating pipeline_coordinator_map to failed\n", sessionId, ca.Status, schemaProvider.RequestID)
		// The map failed whichever status failed it, so the notification is
		// a failure's: notifyApiGateway chooses its template on "failed".
		notice := *ca
		notice.Status = "failed"
		if len(notice.FailureDetails) == 0 && ca.Status != "failed" {
			notice.FailureDetails = fmt.Sprintf("task %s of the map ended %s", sessionId, ca.Status)
		}
		// A run that ended failed has sent its own failure notice already
		// (UpdateStatus, before this), with the same schema provider.
		return failPipelineCoordinatorMap(ca.Dbpool, schemaProvider.RequestID, sessionId, schemaEventJson,
			schemaProvider, &notice, ca.Status == "failed")
	default:
		// Record the task, then start the post map pipeline if this was the
		// map's last run to finish. Whether it was is read from the runs'
		// recorded completions, this run's included: the row inserted here
		// (startPostMapWhenDone). CoordinateWork calls here after registering
		// the run's outputs, so a chained run they start is already a run of
		// the map.
		stmt := `INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id) VALUES ($1, $2)`
		_, err = ca.Dbpool.Exec(context.Background(), stmt, schemaProvider.RequestID, sessionId)
		if err != nil {
			err = fmt.Errorf("%s while inserting in pipeline_coordinator_map_items for request_id %s: %v\n", sessionId, schemaProvider.RequestID, err)
			log.Println(err)
			return err
		}
		log.Printf("%s Inserted item for request_id %s in pipeline_coordinator_map_items\n", sessionId, schemaProvider.RequestID)
		return startPostMapWhenDone(ca.Dbpool, schemaProvider.RequestID, sessionId)
	}
}

// A coordinator map's runs are the pipeline executions whose main input's
// schema_provider_json carries the map's request_id: the runs its steps'
// registrations start, and any run started later on an input registered with a
// step's schema provider. They are what updatePipelineCoordinator is called for.
//
// The post map pipeline starts when every run of the map has finished, which is
// not a count of steps: a step starts one run per automated pipeline
// configuration on each of its source's domain keys, so two, or none. Before
// release 4.1.25 it started when the count of finished runs reached nbr_tasks, the
// number of steps, so a step with two runs started it early and a step with none
// left it waiting for ever. nbr_tasks is now the number of runs the map's
// registration started, written when the registration ends; it is a record, and
// nothing waits on it.
//
// A run of the map has finished when its completion is recorded, as its
// pipeline_coordinator_map_items row, or when it failed or ended interrupted,
// which fails the map. Its status alone is not enough: CoordinateWork writes a
// run's status first and registers its outputs after, and an output registered
// with the run's schema provider (${REGISTER_DB_TABLE}) starts a chained run of
// the same map. Until release 4.1.25 the run was finished once its status was,
// so a sibling run completing in that interval, or the run itself when it was the
// map's last, started the post map pipeline before the chained run existed.
// CoordinateWork now records the completion after the outputs are registered, so
// the chained run's row is there before its parent counts as finished.

// mapRun is a run of a coordinator map: its session, its status, and whether
// its completion is recorded in pipeline_coordinator_map_items.
type mapRun struct {
	sessionId, status string
	recorded          bool
}

// mapRuns is every run of the map requestId, in the order they were started.
func mapRuns(dbpool *pgxpool.Pool, requestId string) ([]mapRun, error) {
	// strpos narrows to the registrations whose schema provider names the
	// request at all; the JSON decides, as SchemaProviderShort reads it for
	// updatePipelineCoordinator.
	rows, err := dbpool.Query(context.Background(), `
		SELECT pe.session_id, pe.status, ir.schema_provider_json,
			EXISTS (SELECT 1 FROM jetsapi.pipeline_coordinator_map_items mi
				WHERE mi.request_id = $1 AND mi.session_id = pe.session_id)
		FROM jetsapi.pipeline_execution_status pe
		JOIN jetsapi.input_registry ir ON ir.key = pe.main_input_registry_key
		WHERE strpos(ir.schema_provider_json, $1) > 0
		ORDER BY pe.key`, requestId)
	if err != nil {
		return nil, fmt.Errorf("while reading the runs of coordinator map %s: %v", requestId, err)
	}
	defer rows.Close()
	var runs []mapRun
	for rows.Next() {
		var r mapRun
		var spJson string
		if err := rows.Scan(&r.sessionId, &r.status, &spJson, &r.recorded); err != nil {
			return nil, fmt.Errorf("while reading the runs of coordinator map %s: %v", requestId, err)
		}
		var sp SchemaProviderShort
		if json.Unmarshal([]byte(spJson), &sp) != nil || sp.RequestID != requestId {
			continue
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// finished reports whether the run has ended for its map: its completion is
// recorded (updatePipelineCoordinator), or it failed or ended interrupted.
func (r mapRun) finished() bool {
	return r.recorded || r.unusable()
}

// unusable reports whether the run failed or ended interrupted, which fails the
// map. Its status is written before the map hears of it (CoordinateWork), so
// for a moment the map is in_progress with such a run.
func (r mapRun) unusable() bool {
	return r.status == "failed" || r.status == "interrupted"
}

// startPostMapWhenDone starts the post map pipeline of the map requestId when
// its registration has ended (status in_progress) and every run of the map has
// finished, none of them failed or interrupted, once: the caller that changes
// the map to completed starts it (claimPostMapStart). It is
// called when a run of the map finishes and when the map's registration ends, so
// a run that finished while the steps were still registering is not missed, and
// a map whose steps started no run starts its post map pipeline when its
// registration ends. sessionId takes the lock; "" is the map's registration,
// for which the last run of the map takes it, so the lock row goes with that
// run's session when it is deleted, or register_map when the map has no run.
func startPostMapWhenDone(dbpool *pgxpool.Pool, requestId, sessionId string) error {
	var mapStatus, schemaEventJson string
	err := dbpool.QueryRow(context.Background(),
		`SELECT status, schema_provider_json FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`,
		requestId).Scan(&mapStatus, &schemaEventJson)
	if err != nil {
		return fmt.Errorf("while reading pipeline_coordinator_map for request_id %s: %v", requestId, err)
	}
	if mapStatus != "in_progress" {
		log.Printf("Coordinator map %s is %s; its post map pipeline is not started here\n", requestId, mapStatus)
		return nil
	}
	runs, err := mapRuns(dbpool, requestId)
	if err != nil {
		return fmt.Errorf("%s %v", sessionId, err)
	}
	running, unusable := 0, 0
	for _, r := range runs {
		if !r.finished() {
			running++
		}
		if r.unusable() {
			unusable++
		}
	}
	if sessionId == "" {
		sessionId = "register_map"
		if len(runs) > 0 {
			sessionId = runs[len(runs)-1].sessionId
		}
	}
	log.Printf("%s Coordinator map %s: %d of its %d runs still running\n", sessionId, requestId, running, len(runs))
	if running > 0 {
		return nil
	}
	// A run that failed or ended interrupted is failing the map: its own status
	// update fails it and announces it (failPipelineCoordinatorMap). Until
	// release 4.1.26 a run completing in between started the post map pipeline.
	if unusable > 0 {
		log.Printf("%s Coordinator map %s: %d of its runs failed or ended interrupted; its post map pipeline is not started\n",
			sessionId, requestId, unusable)
		return nil
	}
	// All tasks are completed: change the map to completed, with its lock, and
	// kick off the post map pipeline execution if this call made the change.
	started, err := claimPostMapStart(dbpool, requestId, sessionId)
	if err != nil || !started {
		return err
	}
	// Lock successful, start the post map pipeline execution using schemaEventJson as the schema provider for the post map pipeline
	if len(schemaEventJson) > 0 {
		log.Printf("%s All tasks completed for request_id %s, inserted lock and performing post map pipeline execution\n", sessionId, requestId)
		processDate := time.Now().Format("2006-01-02")
		triggerKey := fmt.Sprintf("%s/pipeline_coordination/%s/%s_post.json", awsi.JetStoreSchemaEventsPrefix(), processDate, requestId)
		err = uploadPostMapEvent(triggerKey, []byte(schemaEventJson))
		if err != nil {
			return fmt.Errorf("while uploading schema trigger to s3: %v", err)
		}
		log.Printf("Post pipeline map schema trigger uploaded to s3://%s/%s", awsi.JetStoreBucket(), triggerKey)
	} else {
		log.Printf("%s All tasks completed for request_id %s, inserted lock and NO post map pipeline execution is defined\n", sessionId, requestId)
	}
	return nil
}

// claimPostMapStart changes the map requestId from in_progress to completed and
// takes its lock, as one transaction, and reports whether this call did both:
// the call that did starts the post map pipeline, so a map starts it once.
//
// **The start goes with the map's change to completed, since release 4.1.26.**
// It went with the lock until then, and the lock row goes with the session that
// holds it while the map row stays as long as anything of the map is left
// (jets/sessionpurge, coordinator.go). So when the session that started the post
// map pipeline was deleted while another session's item kept the map row, a
// later run of the map, a rerun on one of its inputs, found every run finished,
// took the lock again and started the post map pipeline a second time. Of calls
// at once, one changes the row and the others wait on it and find it completed.
// The lock is still taken, for an image before release 4.1.26, which starts the
// post map pipeline when it takes the lock and leaves the map in_progress: when
// the lock is held already, by such an image, the change is rolled back and
// nothing starts here.
func claimPostMapStart(dbpool *pgxpool.Pool, requestId, sessionId string) (bool, error) {
	bg := context.Background()
	tx, err := dbpool.Begin(bg)
	if err != nil {
		return false, fmt.Errorf("%s while starting the post map pipeline of coordinator map %s: %v", sessionId, requestId, err)
	}
	defer tx.Rollback(bg)
	tag, err := tx.Exec(bg,
		`UPDATE jetsapi.pipeline_coordinator_map SET status = 'completed' WHERE request_id = $1 AND status = 'in_progress'`,
		requestId)
	if err != nil {
		return false, fmt.Errorf("%s while updating pipeline_coordinator_map to completed for request_id %s: %v", sessionId, requestId, err)
	}
	if tag.RowsAffected() == 0 {
		log.Printf("%s Coordinator map %s is no longer in_progress; its post map pipeline is not started here\n", sessionId, requestId)
		return false, nil
	}
	if _, err := tx.Exec(bg, `INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ($1, $2)`,
		requestId, sessionId); err != nil {
		// Held already, by an image before release 4.1.26 that started it.
		log.Printf("%s Coordinator map %s: its lock is held already (%v); its post map pipeline is not started here\n",
			sessionId, requestId, err)
		return false, nil
	}
	if err := tx.Commit(bg); err != nil {
		return false, fmt.Errorf("%s while updating pipeline_coordinator_map to completed for request_id %s: %v", sessionId, requestId, err)
	}
	log.Printf("%s Updated pipeline_coordinator_map to completed and inserted lock for request_id %s\n", sessionId, requestId)
	return true, nil
}

// failPipelineCoordinatorMap sets the map of requestId failed and, when this
// call is the one that failed it, takes the map's lock and sends the failure
// notice, so a map announces its failure once however many of its tasks fail.
// postMapEventJson is the map's schema_provider_json, read for the notification
// overrides; failed is the schema provider of what failed the map (the failed
// run's main input, or the step that failed to register), read for them instead
// when the map has no post map event; notice is the failure to announce, with
// Status "failed"; runNoticeSent says the failure is a run that ended failed,
// whose own status update has sent its failure notice already. sessionId names
// who takes the lock.
//
// **The notice goes with the map's change to failed, since release 4.1.26.**
// It went with the lock until then: a failing task sent it when it took the
// lock. The lock row goes with the session that holds it, and the map row stays
// while a run of the map is still running, so when the session of the task that
// failed the map was deleted, the next task of the map to fail took the lock
// again and sent a second notice. The change is one row's update, conditional
// on the map not being failed already, so of tasks failing at once only one
// makes it: the others wait on the row and find it failed. The lock is still
// taken, and a map whose lock is held already, by the start of its post map
// pipeline, announces no failure, as before.
//
// **A completed map is not failed, since release 4.1.26**: its post map pipeline
// has started (claimPostMapStart), so a later run of it that fails, a rerun on
// one of its inputs, leaves it completed and announces nothing. Until then the
// map was set failed, and when the session that started the post map pipeline
// had been deleted, the failure took the lock again and was announced.
//
// **A map with no post map event announces its failure too, since release
// 4.1.26.** Its schema_provider_json is empty, which did not decode, so the call
// returned an error and sent nothing. The notice now goes with the notification
// overrides of failed, and the deployment's templates and routing where it names
// none, as a run's own notice does. **Unless that notice was sent already**:
// with no post map event, the map's notice goes where the failed run's own does,
// with the same overrides, so when the failure is a run that ended failed
// (runNoticeSent) the requester has had it and the map sends nothing more. An
// interrupted run sends no failure notice of its own, nor does a step that fails
// to register, so those are announced by the map. The map is failed and its lock
// taken either way, so its later failures are not announced.
func failPipelineCoordinatorMap(dbpool *pgxpool.Pool, requestId, sessionId, postMapEventJson string,
	failed *SchemaProviderShort, notice *StatusUpdate, runNoticeSent bool) error {
	tag, err := dbpool.Exec(context.Background(),
		`UPDATE jetsapi.pipeline_coordinator_map SET status = 'failed'
		 WHERE request_id = $1 AND status NOT IN ('failed', 'completed')`,
		requestId)
	if err != nil {
		err = fmt.Errorf("%s while updating pipeline_coordinator_map to failed for request_id %s: %v\n", sessionId, requestId, err)
		log.Println(err)
		return err
	}
	if tag.RowsAffected() == 0 {
		log.Printf("%s Coordinator map %s is failed already, or completed, or has no map row; its failure is not announced\n",
			sessionId, requestId)
		return nil
	}
	log.Printf("%s Updated pipeline_coordinator_map to failed for request_id %s\n", sessionId, requestId)
	// Insert in pipeline_coordinator_lock, if successful notify the API Gateway of the failure using postMapEventJson for notification
	if insertPipelineCoordinatorLock(dbpool, requestId, sessionId) != nil {
		return nil
	}
	// Lock successful, perform notification using postMapEventJson as the schema provider for the notification
	log.Printf("%s Inserted lock for request_id %s, performing failure notification\n", sessionId, requestId)
	sp := failed
	if len(postMapEventJson) > 0 {
		postMap := &SchemaProviderShort{}
		if err := json.Unmarshal([]byte(postMapEventJson), postMap); err != nil {
			log.Printf("%s while unmarshalling schema_provider_json for request_id %s: %v; notifying with the overrides of what failed the map\n",
				sessionId, requestId, err)
		} else {
			sp = postMap
		}
	} else {
		log.Printf("%s Coordinator map %s has no post map event; notifying with the overrides of what failed the map\n",
			sessionId, requestId)
	}
	if sp == failed && runNoticeSent {
		log.Printf("%s Coordinator map %s: the failed run's own notice announced the failure; the map sends none\n",
			sessionId, requestId)
		return nil
	}
	notice.notifyApiGateway(sp)
	return nil
}

// uploadPostMapEvent writes the post map event to the schema events trigger key,
// which starts the post map pipeline; a test replaces it to count the starts.
var uploadPostMapEvent = func(key string, buf []byte) error {
	return awsi.UploadBufToS3("", key, buf)
}

func insertPipelineCoordinatorLock(dbpool *pgxpool.Pool, requestId, sessionId string) error {
	stmt := `INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ($1, $2)`
	_, err := dbpool.Exec(context.Background(), stmt, requestId, sessionId)
	if err == nil {
		log.Printf("%s Inserted lock for request_id %s in pipeline_coordinator_lock\n", sessionId, requestId)
	}
	return err
}
