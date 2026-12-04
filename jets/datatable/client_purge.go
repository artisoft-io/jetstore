package datatable

// The Clients screen's Purge Client: the two server actions that remove a client
// from the database, its data and its configuration. Added 2026-12-04; it
// replaces Delete Client, which deleted the client_registry row alone and left
// everything else, the client's orgs included.
//
// The client's data goes the way every session's does, through jets/sessionpurge:
// purge_client queues each of the client's sessions, and the apiserver's executor
// deletes them after answering, as it does for Session Registry's Delete. Its
// configuration is deleted in the transaction that queues them: what a client's
// workspace init script deletes before it reloads the client (client and org
// registry, source configurations and their mappings, process inputs, pipelines,
// rule configurations), and the file keys staged for it. The executor needs none
// of these, only the sessions' input_registry rows, which it marks deleted as it
// does for any session.
//
// What it does not touch: the staging tables (their rows are the sessions' and go
// with them), the files on S3, and the client's init script in the workspace,
// which a reset of every client would run again. The preview names that script so
// the user can delete it from the workspace's repository.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/jackc/pgx/v5"
)

// ErrClientPurgeChanged is purge_client's answer, with 409, when the sessions it
// recomputes are not the ones the caller confirmed.
var ErrClientPurgeChanged = errors.New("the client's sessions changed; review the purge again")

// clientConfigTable is one table of a client's configuration, the statement that
// counts its rows for the preview and the one that deletes them, both with the
// client as $1.
type clientConfigTable struct {
	name, where string
}

// clientConfigTables are deleted in this order, the client registry last. A
// source configuration's mapping is keyed by its table name, which is unique
// across source_config (source_config_unique_cstraint1), so the mappings of the
// client's tables are the client's alone.
var clientConfigTables = []clientConfigTable{
	{"process_mapping", `table_name IN (SELECT table_name FROM jetsapi.source_config WHERE client = $1)`},
	{"pipeline_config", `client = $1`},
	{"process_input", `client = $1`},
	{"rule_config", `client = $1`},
	{"rule_configv2", `client = $1`},
	{"source_config", `client = $1`},
	{"file_key_staging", `client = $1`},
	{"client_org_registry", `client = $1`},
	{"client_registry", `client = $1`},
}

// ClientPurgeTable is one table of the preview: the rows the purge deletes from it.
type ClientPurgeTable struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
}

// ClientPurgePlan is what purging a client does, as preview_client_purge answers
// it (its one row) and purge_client recomputes it.
type ClientPurgePlan struct {
	Client string `json:"client"`
	// Sessions are the sessions queued for deletion: the client's registered
	// sessions with every session reading them (sessionpurge.Closure), then the
	// sessions its runs or registrations carry that were never registered.
	Sessions []sessionpurge.Dependent `json:"sessions"`
	// Tables are the configuration rows deleted at once, by table, in the order
	// they are deleted.
	Tables []ClientPurgeTable `json:"tables"`
	// StagingTables are the client's source tables, kept: their rows are the
	// sessions' and are deleted with them.
	StagingTables []string `json:"staging_tables"`
	// Blockers say why the purge would be refused now; empty when it may run.
	Blockers []string `json:"blockers"`
	// Script is the client's init script in the workspace, which the purge does
	// not delete.
	Script string `json:"script"`
}

// clientOf reads the one client of a purge request's data rows.
func clientOf(rows []map[string]any) (string, error) {
	client := ""
	for i, row := range rows {
		v, ok := row["client"]
		if !ok || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("data row %d: client: %T, want a string", i, v)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if client != "" && client != s {
			return "", errors.New("a purge takes one client")
		}
		client = s
	}
	if client == "" {
		return "", errors.New("no client in the request's data")
	}
	return client, nil
}

// clientSessions reads the client's sessions: the ids of its registered ones,
// and those never registered but carried by a run or a live registration of the
// client's, each described from its run or its registration.
func clientSessions(ctx context.Context, q sessionpurge.Querier, client string) (
	registered []string, unregistered []sessionpurge.Dependent, err error) {
	rows, err := q.Query(ctx, `SELECT session_id FROM jetsapi.session_registry WHERE client = $1 ORDER BY session_id`, client)
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the client's sessions: %w", err)
	}
	if registered, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, nil, fmt.Errorf("while reading the client's sessions: %w", err)
	}
	live, err := inputregistry.LiveRelation(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	rows, err = q.Query(ctx, `SELECT s, min(process_name), min(object_type) FROM (
			SELECT session_id AS s, process_name, main_object_type AS object_type
			  FROM jetsapi.pipeline_execution_status WHERE client = $1
			UNION ALL SELECT session_id, NULL, object_type FROM `+live+` l WHERE client = $1) u
		WHERE s IS NOT NULL AND s <> ''
		  AND NOT EXISTS (SELECT 1 FROM jetsapi.session_registry r WHERE r.session_id = u.s)
		GROUP BY s ORDER BY s`, client)
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the client's unregistered sessions: %w", err)
	}
	unregistered, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (sessionpurge.Dependent, error) {
		var d sessionpurge.Dependent
		var process, object *string
		err := row.Scan(&d.SessionID, &process, &object)
		if process != nil {
			d.ProcessName = *process
		}
		if object != nil {
			d.ObjectType = *object
		}
		d.Client = client
		return d, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the client's unregistered sessions: %w", err)
	}
	return registered, unregistered, nil
}

// planClientPurge computes the plan on q: a read-only snapshot for the preview,
// the purge's own transaction, after its session locks, for the purge.
func planClientPurge(ctx context.Context, q sessionpurge.Querier, client string) (*ClientPurgePlan, error) {
	plan := &ClientPurgePlan{Client: client, Sessions: []sessionpurge.Dependent{}, Blockers: []string{},
		StagingTables: []string{}, Script: fmt.Sprintf("process_config/%s_workspace_init_db.sql", strings.ToLower(client))}
	registered, unregistered, err := clientSessions(ctx, q, client)
	if err != nil {
		return nil, err
	}
	if len(registered) > 0 {
		closure, err := sessionpurge.ClosureTx(ctx, q, registered)
		if err != nil {
			return nil, err
		}
		plan.Sessions = append(plan.Sessions, closure...)
	}
	// An unregistered session the closure reached (a run reading one of the
	// registered sessions) is listed once, where the closure placed it.
	inClosure := map[string]bool{}
	for _, d := range plan.Sessions {
		inClosure[d.SessionID] = true
	}
	for _, d := range unregistered {
		if !inClosure[d.SessionID] {
			plan.Sessions = append(plan.Sessions, d)
		}
	}
	for _, d := range plan.Sessions {
		if d.Active {
			plan.Blockers = append(plan.Blockers, fmt.Sprintf("session %s has a pending or submitted run", d.SessionID))
		}
		if d.Client != client {
			plan.Blockers = append(plan.Blockers, fmt.Sprintf("session %s of client %s reads session %s of this client",
				d.SessionID, d.Client, d.ReadsSession))
		}
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT session_id FROM jetsapi.pipeline_execution_status
		WHERE client = $1 AND status IN ('pending', 'submitted') ORDER BY session_id`, client)
	if err != nil {
		return nil, fmt.Errorf("while reading the client's active runs: %w", err)
	}
	active, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while reading the client's active runs: %w", err)
	}
	for _, s := range active {
		msg := fmt.Sprintf("session %s has a pending or submitted run", s)
		if !slices.Contains(plan.Blockers, msg) {
			plan.Blockers = append(plan.Blockers, msg)
		}
	}
	rows, err = q.Query(ctx, `SELECT DISTINCT pc.client || ' pipeline ' || pc.key || ' (' || pc.process_name || ')'
		FROM jetsapi.pipeline_config pc JOIN jetsapi.process_input pi
		  ON pi.key = pc.main_process_input_key OR pi.key = ANY(pc.merged_process_input_keys)
		  OR pi.key = ANY(pc.injected_process_input_keys)
		WHERE pi.client = $1 AND pc.client <> $1 ORDER BY 1`, client)
	if err != nil {
		return nil, fmt.Errorf("while reading other clients' pipelines: %w", err)
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while reading other clients' pipelines: %w", err)
	}
	for _, o := range others {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf("%s reads a process input of this client", o))
	}
	for _, t := range clientConfigTables {
		var n int64
		if err := q.QueryRow(ctx, `SELECT count(*) FROM jetsapi.`+t.name+` WHERE `+t.where, client).Scan(&n); err != nil {
			return nil, fmt.Errorf("while counting %s: %w", t.name, err)
		}
		plan.Tables = append(plan.Tables, ClientPurgeTable{Table: t.name, Rows: n})
	}
	rows, err = q.Query(ctx, `SELECT DISTINCT table_name FROM jetsapi.source_config WHERE client = $1 ORDER BY 1`, client)
	if err != nil {
		return nil, fmt.Errorf("while reading the client's source tables: %w", err)
	}
	if plan.StagingTables, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, fmt.Errorf("while reading the client's source tables: %w", err)
	}
	if plan.StagingTables == nil {
		plan.StagingTables = []string{}
	}
	return plan, nil
}

// empty: nothing to delete, no session and no configuration row.
func (p *ClientPurgePlan) empty() bool {
	if len(p.Sessions) > 0 {
		return false
	}
	for _, t := range p.Tables {
		if t.Rows > 0 {
			return false
		}
	}
	return true
}

func (p *ClientPurgePlan) sessionIDs() []string {
	ids := make([]string, len(p.Sessions))
	for i, d := range p.Sessions {
		ids[i] = d.SessionID
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// PreviewClientPurge is preview_client_purge: the plan of purging the client of
// the request's data, answered as {"rows": [plan]}, one row, because a UI
// escape's read keeps the rows of an answer and nothing else. It writes
// nothing, and answers 404 when the client has nothing to purge. The caller has checked
// CapabilityClientConfig and CapabilityDeleteSession.
func (ctx *DataTableContext) PreviewClientPurge(action *DataTableAction) (*map[string]any, int, error) {
	client, err := clientOf(action.Data)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	bg := context.Background()
	tx, err := ctx.Dbpool.BeginTx(bg, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		log.Printf("while starting preview_client_purge's transaction: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge would delete")
	}
	defer tx.Rollback(context.Background())
	plan, err := planClientPurge(bg, tx, client)
	if err != nil {
		log.Printf("preview_client_purge %s: %v", client, err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge would delete")
	}
	if plan.empty() {
		return nil, http.StatusNotFound, fmt.Errorf("client %s has nothing to purge", client)
	}
	return &map[string]any{"rows": []any{plan}}, http.StatusOK, nil
}

// PurgeClient is purge_client: in one read-committed transaction it takes the
// session lock on every session of expected, in sorted order, recomputes the
// plan, and, when its sessions are the ones the caller confirmed and nothing
// blocks it, queues them (reason user, requested_by requestedBy) and deletes the
// client's configuration. It answers {"queued": n, "sessions": m, "deleted":
// [{table, rows}], "script": path}, 409 with ErrClientPurgeChanged when the
// sessions differ from expected, and 409 naming the blockers when one appeared
// since the preview. The caller has checked CapabilityClientConfig and
// CapabilityDeleteSession, and starts the executor after answering.
//
// Request: a data row carrying client, and expected, the session ids the preview
// listed, as a list or a comma-separated string, possibly empty.
func (ctx *DataTableContext) PurgeClient(action *DataTableAction, requestedBy string) (*map[string]any, int, error) {
	if requestedBy == "" {
		return nil, http.StatusUnauthorized, errors.New("error: no user in the request's token")
	}
	client, err := clientOf(action.Data)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	expected, err := clientPurgeExpected(action.Data)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	bg := context.Background()
	tx, err := ctx.Dbpool.Begin(bg)
	if err != nil {
		log.Printf("while starting purge_client's transaction: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while purging the client")
	}
	defer tx.Rollback(context.Background())
	for _, id := range expected {
		if err = sessionpurge.LockSession(bg, tx, id); err != nil {
			log.Printf("purge_client: %v", err)
			return nil, http.StatusInternalServerError, errors.New("error while locking the client's sessions")
		}
	}
	plan, err := planClientPurge(bg, tx, client)
	if err != nil {
		log.Printf("purge_client %s: %v", client, err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge deletes")
	}
	if !slices.Equal(plan.sessionIDs(), expected) {
		return nil, http.StatusConflict, ErrClientPurgeChanged
	}
	if len(plan.Blockers) > 0 {
		return nil, http.StatusConflict, fmt.Errorf("client %s cannot be purged now: %s", client,
			strings.Join(plan.Blockers, "; "))
	}
	reqs := sessionpurge.Requests(plan.Sessions, sessionpurge.ReasonUser, requestedBy)
	queued := 0
	if len(reqs) > 0 {
		if queued, err = sessionpurge.Queue(bg, tx, reqs); err != nil {
			log.Printf("purge_client %s: while queueing its sessions: %v", client, err)
			return nil, http.StatusInternalServerError, errors.New("error while queueing the client's sessions")
		}
	}
	deleted := make([]ClientPurgeTable, 0, len(clientConfigTables))
	for _, t := range clientConfigTables {
		tag, err := tx.Exec(bg, `DELETE FROM jetsapi.`+t.name+` WHERE `+t.where, client)
		if err != nil {
			log.Printf("purge_client %s: while deleting from %s: %v", client, t.name, err)
			return nil, http.StatusInternalServerError, errors.New("error while deleting the client's configuration")
		}
		deleted = append(deleted, ClientPurgeTable{Table: t.name, Rows: tag.RowsAffected()})
	}
	if err = tx.Commit(bg); err != nil {
		log.Printf("purge_client %s: while committing: %v", client, err)
		return nil, http.StatusInternalServerError, errors.New("error while purging the client")
	}
	log.Printf("purge_client: %s purged client %s: %d of %d sessions queued for deletion, configuration deleted %v",
		requestedBy, client, queued, len(reqs), deleted)
	return &map[string]any{"queued": queued, "sessions": len(reqs), "deleted": deleted, "script": plan.Script},
		http.StatusOK, nil
}

// clientPurgeExpected reads purge_client's expected, sorted and without
// duplicates. Unlike delete_sessions' it may be empty, for a client with no
// session, but it must be present, so a purge is always a confirmed preview.
func clientPurgeExpected(rows []map[string]any) ([]string, error) {
	found := false
	var out []string
	for i, row := range rows {
		v, ok := row["expected"]
		if !ok {
			continue
		}
		found = true
		switch x := v.(type) {
		case nil:
		case string:
			if strings.TrimSpace(x) == "" {
				continue
			}
			got, err := stringsOf(x)
			if err != nil {
				return nil, fmt.Errorf("data row %d: expected: %w", i, err)
			}
			out = append(out, got...)
		default:
			got, err := stringsOf(x)
			if err != nil {
				return nil, fmt.Errorf("data row %d: expected: %w", i, err)
			}
			out = append(out, got...)
		}
	}
	if !found {
		return nil, errors.New("no expected in the request's data: post the session ids preview_client_purge listed")
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
