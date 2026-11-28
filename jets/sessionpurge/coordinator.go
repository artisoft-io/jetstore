package sessionpurge

// The coordinator tables' rows that are no session's.
//
// A pipeline coordinator map (jets/datatable, pipeline_coordinator.go) is one
// row of pipeline_coordinator_map, an item row per run whose completion it
// recorded, and one lock row, taken once, when the map starts its post map
// pipeline or announces its failure. Item rows carry the run's session and go
// with it. The lock row carries the session that took it and goes with it too;
// two takers are no session: the map's registration, register_map, when its
// steps started no run, and a step that failed to register, register_step_N.
//
// The map row is the request's, not a session's, and a run of the map that
// finishes needs it: updatePipelineCoordinator returns when it finds no map
// row, so the post map pipeline never starts. Until release 4.1.26 the map row
// went with the last of its items, so deleting the session of the only run that
// had finished took it while another run of the map was still running
// (until 2026-11-28). So the map row, and a lock row no session holds, go only when the
// request is finished and nothing of it is left (finishedRequestsStmt): not a
// map still registering, no item row, no live input_registry row whose schema
// provider names it, and no pending or submitted run of the map. That is the
// retention rule of its neighbours: the request's registrations, the inputs of
// its runs, are deleted with their sessions, and the request goes with the last
// of them. A run of the map is started only from a registration that names the
// request, and a run reading a session refuses its deletion while it is pending
// or submitted, so no run of the request can finish after it goes; the last
// condition says so in the statement rather than leaving it to that refusal.
//
// The purge reaches a request through a session it deletes that touched it (by
// an item, by its lock or by a registration naming it). A map that no session
// ever touched is never reached so: a map whose first step failed to register,
// having registered nothing, keeps its map row and its register_step_1 lock,
// and a map whose registration stopped before its first step was written stays
// registering. PurgeUnreferencedRequests deletes those once the map is
// older than the purge's retention.
import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/jackc/pgx/v5"
)

// registeredRequests is the coordinator requests that the live registrations of
// session sessionID name in their schema provider, as the coordinator reads it
// (its request_id).
func registeredRequests(ctx context.Context, q Querier, sessionID string) ([]string, error) {
	live, err := inputregistry.LiveRelation(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT schema_provider_json FROM `+live+`
		WHERE session_id = $1 AND strpos(schema_provider_json, 'request_id') > 0`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("while reading the coordinator requests of the session's registrations: %w", err)
	}
	spJsons, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while reading the coordinator requests of the session's registrations: %w", err)
	}
	var out []string
	for _, s := range spJsons {
		var sp struct {
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal([]byte(s), &sp) == nil && sp.RequestID != "" {
			out = append(out, sp.RequestID)
		}
	}
	return out, nil
}

// touchedRequests is the coordinator requests session sessionID touches: by an
// item row, by its lock row, or by a registration (registered), in order.
func touchedRequests(ctx context.Context, q Querier, sessionID string, registered []string) ([]string, error) {
	if registered == nil {
		registered = []string{} // pgx sends a nil slice as NULL
	}
	rows, err := q.Query(ctx, `SELECT request_id FROM jetsapi.pipeline_coordinator_map_items WHERE session_id = $1
		UNION SELECT request_id FROM jetsapi.pipeline_coordinator_lock WHERE session_id = $1
		UNION SELECT unnest($2::text[])
		ORDER BY 1`, sessionID, registered)
	if err != nil {
		return nil, fmt.Errorf("while reading the session's coordinator requests: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while reading the session's coordinator requests: %w", err)
	}
	return out, nil
}

// unreferencedWhere is a condition on the request id expression req: nothing of
// the request is left. No item row; no live registration naming it, through the
// relation live (inputregistry.LiveRelation); and no pending or submitted run of
// it, a run of the map being, as the coordinator's mapRuns reads it, a run whose
// main input's registration, marked deleted or not, names the request. strpos
// narrows as mapRuns does; a registration that names the request only as a
// substring keeps it, which errs on keeping.
func unreferencedWhere(req, live string) string {
	return fmt.Sprintf(`NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_coordinator_map_items i WHERE i.request_id = %[1]s)
				AND NOT EXISTS (SELECT 1 FROM %[2]s ir WHERE strpos(ir.schema_provider_json, %[1]s) > 0)
				AND NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_execution_status pe
					JOIN jetsapi.input_registry r ON r.key = pe.main_input_registry_key
					WHERE pe.status IN ('pending', 'submitted') AND strpos(r.schema_provider_json, %[1]s) > 0)`,
		req, live)
}

// finishedRequestsStmt deletes the map and lock rows of the requests in $1 that
// are finished and of which nothing is left: not a map still registering, and
// unreferencedWhere. It returns the lock rows and the map rows deleted.
func finishedRequestsStmt(ctx context.Context, q Querier) (string, error) {
	live, err := inputregistry.LiveRelation(ctx, q)
	if err != nil {
		return "", err
	}
	return `WITH done AS (
			SELECT u.request_id FROM unnest($1::text[]) AS u(request_id)
			WHERE u.request_id <> ''
				AND NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_coordinator_map m
					WHERE m.request_id = u.request_id AND m.status = 'registering')
				AND ` + unreferencedWhere("u.request_id", live) + `
		), lk AS (
			DELETE FROM jetsapi.pipeline_coordinator_lock l USING done WHERE l.request_id = done.request_id RETURNING 1
		), mp AS (
			DELETE FROM jetsapi.pipeline_coordinator_map m USING done WHERE m.request_id = done.request_id RETURNING 1
		)
		SELECT (SELECT count(*) FROM lk), (SELECT count(*) FROM mp)`, nil
}

// unreferencedRequestsStmt deletes the map and lock rows of the requests of
// which nothing is left (unreferencedWhere) that are either a map registered on
// or before $1, whatever its status, or a lock row with no map row. It returns
// the lock rows and the map rows deleted.
//
// The map's age is its created_at, read through to_jsonb of the row so that the
// statement runs unchanged on a database not yet migrated, where the column is
// missing, the age is NULL and no map is old enough. A map registering for longer
// than the retention is not registering: a registration is one call, as long as
// the request or lambda that makes it. A lock row whose map row is gone has no
// age to read and needs none: the coordinator reads a lock only beside its map
// row, and a map row is written before any lock of it, so such a lock is what an
// earlier purge left (one before release 4.1.25 deleted a map row with its last
// item and never its lock), never one being taken.
func unreferencedRequestsStmt(ctx context.Context, q Querier) (string, error) {
	live, err := inputregistry.LiveRelation(ctx, q)
	if err != nil {
		return "", err
	}
	return `WITH candidates AS (
			SELECT m.request_id FROM jetsapi.pipeline_coordinator_map m
			WHERE (to_jsonb(m) ->> 'created_at')::timestamptz <= $1::timestamptz
			UNION
			SELECT l.request_id FROM jetsapi.pipeline_coordinator_lock l
			WHERE NOT EXISTS (SELECT 1 FROM jetsapi.pipeline_coordinator_map m WHERE m.request_id = l.request_id)
		), done AS (
			SELECT c.request_id FROM candidates c WHERE ` + unreferencedWhere("c.request_id", live) + `
		), lk AS (
			DELETE FROM jetsapi.pipeline_coordinator_lock l USING done WHERE l.request_id = done.request_id RETURNING 1
		), mp AS (
			DELETE FROM jetsapi.pipeline_coordinator_map m USING done WHERE m.request_id = done.request_id RETURNING 1
		)
		SELECT (SELECT count(*) FROM lk), (SELECT count(*) FROM mp)`, nil
}

// PurgeUnreferencedRequests deletes, in db, the coordinator requests no session
// refers to (unreferencedRequestsStmt): a map registered on or before before of
// which nothing is left, whatever its status, with its lock row, and a lock row
// whose map row is gone and of which nothing is left. It returns the lock rows
// and the map rows deleted. The purge passes its retention, RETENTION_DAYS before
// the run's start: such a request is kept as long as a session of it would be,
// so a failed map can be inspected for as long as its runs could, and that is
// days, where a registration takes minutes. db is a pool or the caller's
// transaction: a dry run passes one it rolls back.
func PurgeUnreferencedRequests(ctx context.Context, db Querier, before time.Time) (locks, maps int64, err error) {
	stmt, err := unreferencedRequestsStmt(ctx, db)
	if err != nil {
		return 0, 0, err
	}
	if err = db.QueryRow(ctx, stmt, before).Scan(&locks, &maps); err != nil {
		return 0, 0, fmt.Errorf("while deleting the coordinator requests no session refers to: %w", err)
	}
	return locks, maps, nil
}
