package datatable

// The purges of a client, an org and a source configuration: Purge Client, which removes a client
// from the database, its data and its configuration, and Purge Organization,
// which does the same for one org of a client. Purge Client was added
// 2026-12-04, replacing Delete Client, which deleted the client_registry row
// alone and left everything else, the client's orgs included. The same day it
// gained the staging tables, and the org's purge replaced Delete Organization,
// which likewise deleted the client_org_registry row alone. A third scope, one
// source configuration, replaced the source configuration screen's Delete the
// same day, which deleted the source_config row and left its staging table,
// mappings, process inputs, pipelines and sessions.
//
// The data goes the way every session's does, through jets/sessionpurge: the
// purge queues each session, and the apiserver's executor deletes it after
// answering, as it does for Session Registry's Delete. The configuration is
// deleted in the transaction that queues them, and the staging tables are
// dropped in it: the executor needs none of them, only the sessions'
// input_registry rows, which it marks deleted as it does for any session. It
// looks every table up before deleting from it (to_regclass), so a dropped
// staging table is skipped rather than failed on.
//
// A client's configuration is what its workspace init script deletes before it
// reloads the client (client and org registry, source configurations and their
// mappings, process inputs, pipelines, rule configurations), and the file keys
// staged for it. An org's is its registration, its source configurations and
// their mappings, the process inputs reading their staging tables, every
// pipeline reading one of those inputs, and its staged file keys. A source
// configuration's is the same, narrowed to its object type, without the org's
// registration. The rule
// configurations are the client's, by process, and stay with it.
//
// What a purge does not touch: the files on S3, the domain tables (their rows
// are the sessions' and go with them), and the client's init script in the
// workspace, which a reset of every client would run again. The preview names
// that script so the user can edit it in the workspace's repository.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/jackc/pgx/v5"
)

// ErrClientPurgeChanged is a purge's answer, with 409, when the sessions it
// recomputes are not the ones the caller confirmed.
var ErrClientPurgeChanged = errors.New("the sessions to delete changed; review the purge again")

// purgeScope is what a purge removes: a client, one org of it, or one source
// configuration of an org (its client, org and object type, which
// source_config_unique_cstraint makes one row). Its args are the statements'
// parameters: the client as $1, the org as $2 and the object type as $3, as the
// scope has them. A narrow scope is an org's or a source configuration's.
type purgeScope struct {
	client, org, objectType string
	narrow, isSource        bool
	// sourceKey is a source configuration's source_config.key, as its purge's
	// request names it; resolveSource reads the rest of the scope from it.
	sourceKey int64
}

func (s purgeScope) args() []any {
	switch {
	case s.isSource:
		return []any{s.client, s.org, s.objectType}
	case s.narrow:
		return []any{s.client, s.org}
	}
	return []any{s.client}
}

func (s purgeScope) String() string {
	switch {
	case s.isSource:
		return fmt.Sprintf("source configuration %s of org %q of client %s", s.objectType, s.org, s.client)
	case s.narrow:
		return fmt.Sprintf("org %q of client %s", s.org, s.client)
	}
	return "client " + s.client
}

func (s purgeScope) kind() string {
	switch {
	case s.isSource:
		return "source configuration"
	case s.narrow:
		return "org"
	}
	return "client"
}

// A narrow scope's statements' building blocks, on its args. match selects the
// scope's rows of a table with client, org and object_type columns (the
// object type only for a source configuration); tablesSQL its staging tables;
// inputsSQL the file process inputs reading them (or matching the scope,
// should the source configuration be gone already); pipelinesSQL the
// pipelines reading one of those inputs, of any client; fileWhere, on
// input_registry, the registrations of its files.
func (s purgeScope) match() string {
	if s.isSource {
		return `client = $1 AND org = $2 AND object_type = $3`
	}
	return `client = $1 AND org = $2`
}

func (s purgeScope) tablesSQL() string {
	return `SELECT table_name FROM jetsapi.source_config WHERE ` + s.match()
}

func (s purgeScope) inputsSQL() string {
	return `SELECT key FROM jetsapi.process_input WHERE client = $1 AND source_type = 'file'
		AND ((` + s.match() + `) OR table_name IN (` + s.tablesSQL() + `))`
}

func (s purgeScope) pipelinesSQL() string {
	in := s.inputsSQL()
	return `SELECT pc.key FROM jetsapi.pipeline_config pc WHERE pc.main_process_input_key IN (` + in + `)
		OR pc.merged_process_input_keys && ARRAY(` + in + `)
		OR pc.injected_process_input_keys && ARRAY(` + in + `)`
}

func (s purgeScope) fileWhere() string {
	return `client = $1 AND source_type = 'file' AND ((` + s.match() + `) OR table_name IN (` + s.tablesSQL() + `))`
}

// clientConfigTable is one table of a purge's configuration, with the
// condition selecting its rows, on the scope's args, which counts them for the
// preview and deletes them.
type clientConfigTable struct {
	name, where string
}

// clientConfigTables are a client's, deleted in this order, the client registry
// last. A source configuration's mapping is keyed by its table name, which is
// unique across source_config (source_config_unique_cstraint1), so the mappings
// of the client's tables are the client's alone.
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

// configTables are the scope's configuration tables, in the order they are
// deleted: for a narrow scope, each condition reads only tables deleted after
// it. A source configuration's are its org's without the org's registration.
func (s purgeScope) configTables() []clientConfigTable {
	if !s.narrow {
		return clientConfigTables
	}
	tables := []clientConfigTable{
		{"process_mapping", `table_name IN (` + s.tablesSQL() + `)`},
		{"pipeline_config", `key IN (` + s.pipelinesSQL() + `)`},
		{"process_input", `key IN (` + s.inputsSQL() + `)`},
		{"source_config", s.match()},
		{"file_key_staging", s.match()},
	}
	if !s.isSource {
		tables = append(tables, clientConfigTable{"client_org_registry", s.match()})
	}
	return tables
}

// ClientPurgeTable is one table of the preview: the rows the purge deletes from it.
type ClientPurgeTable struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
}

// ClientPurgePlan is what a purge does, as its preview answers it (its one row)
// and the purge recomputes it.
type ClientPurgePlan struct {
	Client string `json:"client"`
	// Org is the org purged; absent for a client's purge. It may be "", an org
	// of that name.
	Org *string `json:"org,omitempty"`
	// ObjectType is the object type of the source configuration purged;
	// absent for a client's or an org's purge.
	ObjectType *string `json:"object_type,omitempty"`
	// Sessions are the sessions queued for deletion: the scope's registered
	// sessions with every session reading them (sessionpurge.Closure), then the
	// sessions its runs or registrations carry that were never registered.
	Sessions []sessionpurge.Dependent `json:"sessions"`
	// Tables are the configuration rows deleted at once, by table, in the order
	// they are deleted.
	Tables []ClientPurgeTable `json:"tables"`
	// StagingTables are the scope's source tables that exist, dropped by the
	// purge.
	StagingTables []string `json:"staging_tables"`
	// Blockers say why the purge would be refused now; empty when it may run.
	Blockers []string `json:"blockers"`
	// Script is the client's init script in the workspace, which the purge does
	// not change.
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

// orgScopeOf reads an org purge's client and org. The org may be "", which is
// an org's name, so it must be present as a string.
func orgScopeOf(rows []map[string]any) (purgeScope, error) {
	client, err := clientOf(rows)
	if err != nil {
		return purgeScope{}, err
	}
	org, found := "", false
	for i, row := range rows {
		v, ok := row["org"]
		if !ok || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return purgeScope{}, fmt.Errorf("data row %d: org: %T, want a string", i, v)
		}
		if found && s != org {
			return purgeScope{}, errors.New("a purge takes one org")
		}
		org, found = s, true
	}
	if !found {
		return purgeScope{}, errors.New("no org in the request's data")
	}
	return purgeScope{client: client, org: org, narrow: true}, nil
}

// sourceScopeOf reads a source configuration purge's one key, the
// source_config.key of the selected row, as a number or a string of one.
func sourceScopeOf(rows []map[string]any) (purgeScope, error) {
	var key int64
	found := false
	for i, row := range rows {
		v, ok := row["key"]
		if !ok || v == nil {
			continue
		}
		k, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
		if err != nil {
			return purgeScope{}, fmt.Errorf("data row %d: key: %v is not a source configuration's key", i, v)
		}
		if found && k != key {
			return purgeScope{}, errors.New("a purge takes one source configuration")
		}
		key, found = k, true
	}
	if !found {
		return purgeScope{}, errors.New("no key in the request's data")
	}
	return purgeScope{sourceKey: key, narrow: true, isSource: true}, nil
}

// resolveSource reads a source configuration's client, org and object type
// from its key, on q; errNoSource when there is no such row. Other scopes are
// returned as they are.
func resolveSource(ctx context.Context, q sessionpurge.Querier, scope purgeScope) (purgeScope, error) {
	if !scope.isSource {
		return scope, nil
	}
	err := q.QueryRow(ctx, `SELECT client, org, object_type FROM jetsapi.source_config WHERE key = $1`,
		scope.sourceKey).Scan(&scope.client, &scope.org, &scope.objectType)
	if errors.Is(err, pgx.ErrNoRows) {
		return scope, errNoSource
	}
	return scope, err
}

var errNoSource = errors.New("no such source configuration")

// errNeedsDeleteSession is a purge's refusal, and its preview's blocker, when
// it would delete sessions and the caller lacks delete_session. The purges ask
// for client_config alone otherwise, which is what the deletes they replaced
// asked for, so a configuration with no session is purged as it was deleted.
func errNeedsDeleteSession(n int) error {
	return fmt.Errorf("the purge deletes %d session(s), which needs the delete_session capability", n)
}

func clientScopeOf(rows []map[string]any) (purgeScope, error) {
	client, err := clientOf(rows)
	return purgeScope{client: client}, err
}

// clientSessions reads the scope's sessions: the ids of its registered ones,
// and those never registered but carried by a run or a live registration, each
// described from its run or its registration. A client's are the sessions it
// registered and its runs'; an org's are its files' and the runs of the
// pipelines reading them.
func clientSessions(ctx context.Context, q sessionpurge.Querier, scope purgeScope) (
	registered []string, unregistered []sessionpurge.Dependent, err error) {
	live, err := inputregistry.LiveRelation(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	registeredSQL := `SELECT session_id FROM jetsapi.session_registry WHERE client = $1 ORDER BY session_id`
	unregisteredSQL := `SELECT session_id AS s, client, process_name, main_object_type AS object_type
			  FROM jetsapi.pipeline_execution_status WHERE client = $1
			UNION ALL SELECT session_id, client, NULL, object_type FROM ` + live + ` l WHERE client = $1`
	if scope.narrow {
		registeredSQL = `SELECT r.session_id FROM jetsapi.session_registry r
			WHERE r.session_id IN (SELECT session_id FROM ` + live + ` WHERE ` + scope.fileWhere() + `)
			   OR r.session_id IN (SELECT session_id FROM jetsapi.pipeline_execution_status
				WHERE pipeline_config_key IN (` + scope.pipelinesSQL() + `))
			ORDER BY r.session_id`
		unregisteredSQL = `SELECT session_id AS s, client, process_name, main_object_type AS object_type
			  FROM jetsapi.pipeline_execution_status WHERE pipeline_config_key IN (` + scope.pipelinesSQL() + `)
			UNION ALL SELECT session_id, client, NULL, object_type FROM ` + live + ` l WHERE ` + scope.fileWhere()
	}
	rows, err := q.Query(ctx, registeredSQL, scope.args()...)
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the sessions of %s: %w", scope, err)
	}
	if registered, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, nil, fmt.Errorf("while reading the sessions of %s: %w", scope, err)
	}
	rows, err = q.Query(ctx, `SELECT s, min(client), min(process_name), min(object_type) FROM (`+unregisteredSQL+`) u
		WHERE s IS NOT NULL AND s <> ''
		  AND NOT EXISTS (SELECT 1 FROM jetsapi.session_registry r WHERE r.session_id = u.s)
		GROUP BY s ORDER BY s`, scope.args()...)
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the unregistered sessions of %s: %w", scope, err)
	}
	unregistered, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (sessionpurge.Dependent, error) {
		var d sessionpurge.Dependent
		var client, process, object *string
		err := row.Scan(&d.SessionID, &client, &process, &object)
		d.Client = scope.client
		if client != nil {
			d.Client = *client
		}
		if process != nil {
			d.ProcessName = *process
		}
		if object != nil {
			d.ObjectType = *object
		}
		return d, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("while reading the unregistered sessions of %s: %w", scope, err)
	}
	return registered, unregistered, nil
}

// strings1 runs a query answering one text column.
func strings1(ctx context.Context, q sessionpurge.Querier, what, stmt string, args ...any) ([]string, error) {
	rows, err := q.Query(ctx, stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("while reading %s: %w", what, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("while reading %s: %w", what, err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// planClientPurge computes the plan on q: a read-only snapshot for the preview,
// the purge's own transaction, after its session locks, for the purge.
func planClientPurge(ctx context.Context, q sessionpurge.Querier, scope purgeScope) (*ClientPurgePlan, error) {
	client := scope.client
	plan := &ClientPurgePlan{Client: client, Sessions: []sessionpurge.Dependent{}, Blockers: []string{},
		StagingTables: []string{}, Script: fmt.Sprintf("process_config/%s_workspace_init_db.sql", strings.ToLower(client))}
	if scope.narrow {
		org := scope.org
		plan.Org = &org
	}
	if scope.isSource {
		objectType := scope.objectType
		plan.ObjectType = &objectType
	}
	registered, unregistered, err := clientSessions(ctx, q, scope)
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
			inClosure[d.SessionID] = true
			plan.Sessions = append(plan.Sessions, d)
		}
	}
	for _, d := range plan.Sessions {
		if d.Active {
			plan.Blockers = append(plan.Blockers, fmt.Sprintf("session %s has a pending or submitted run", d.SessionID))
		}
		if d.Client != client {
			if d.ReadsSession != "" {
				plan.Blockers = append(plan.Blockers, fmt.Sprintf("session %s of client %s reads session %s of this client",
					d.SessionID, d.Client, d.ReadsSession))
			} else {
				plan.Blockers = append(plan.Blockers, fmt.Sprintf("session %s is of client %s", d.SessionID, d.Client))
			}
		}
	}
	activeSQL := `SELECT DISTINCT session_id FROM jetsapi.pipeline_execution_status
		WHERE client = $1 AND status IN ('pending', 'submitted') ORDER BY session_id`
	activeArgs := scope.args()
	if scope.narrow {
		activeSQL = `SELECT DISTINCT session_id FROM jetsapi.pipeline_execution_status
			WHERE status IN ('pending', 'submitted') AND (pipeline_config_key IN (` + scope.pipelinesSQL() + `)
			   OR session_id = ANY($` + fmt.Sprint(len(activeArgs)+1) + `) OR input_session_id = ANY($` +
			fmt.Sprint(len(activeArgs)+1) + `)) ORDER BY session_id`
		activeArgs = append(activeArgs, plan.sessionIDs())
	}
	active, err := strings1(ctx, q, "the active runs of "+scope.String(), activeSQL, activeArgs...)
	if err != nil {
		return nil, err
	}
	for _, s := range active {
		msg := fmt.Sprintf("session %s has a pending or submitted run", s)
		if !slices.Contains(plan.Blockers, msg) {
			plan.Blockers = append(plan.Blockers, msg)
		}
	}
	othersSQL := `SELECT DISTINCT pc.client || ' pipeline ' || pc.key || ' (' || pc.process_name || ')'
		FROM jetsapi.pipeline_config pc JOIN jetsapi.process_input pi
		  ON pi.key = pc.main_process_input_key OR pi.key = ANY(pc.merged_process_input_keys)
		  OR pi.key = ANY(pc.injected_process_input_keys)
		WHERE pi.client = $1 AND pc.client <> $1 ORDER BY 1`
	if scope.narrow {
		othersSQL = `SELECT DISTINCT pc.client || ' pipeline ' || pc.key || ' (' || pc.process_name || ')'
			FROM jetsapi.pipeline_config pc WHERE pc.key IN (` + scope.pipelinesSQL() + `) AND pc.client <> $1 ORDER BY 1`
	}
	others, err := strings1(ctx, q, "other clients' pipelines", othersSQL, scope.args()...)
	if err != nil {
		return nil, err
	}
	for _, o := range others {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf("%s reads a process input of this %s", o, scope.kind()))
	}
	for _, t := range scope.configTables() {
		var n int64
		if err := q.QueryRow(ctx, `SELECT count(*) FROM jetsapi.`+t.name+` WHERE `+t.where, scope.args()...).Scan(&n); err != nil {
			return nil, fmt.Errorf("while counting %s: %w", t.name, err)
		}
		plan.Tables = append(plan.Tables, ClientPurgeTable{Table: t.name, Rows: n})
	}
	// The staging tables dropped: the scope's source tables that exist, as the
	// loader creates them, in public.
	sourceWhere := `sc.client = $1`
	inputsSQL := `SELECT key FROM jetsapi.process_input WHERE client = $1`
	if scope.narrow {
		sourceWhere = `sc.client = $1 AND sc.org = $2`
		if scope.isSource {
			sourceWhere += ` AND sc.object_type = $3`
		}
		inputsSQL = scope.inputsSQL()
	}
	if plan.StagingTables, err = strings1(ctx, q, "the staging tables of "+scope.String(),
		`SELECT DISTINCT sc.table_name FROM jetsapi.source_config sc
		   JOIN pg_class c ON c.oid = to_regclass(format('%I.%I', 'public', sc.table_name)) AND c.relkind IN ('r', 'p')
		 WHERE `+sourceWhere+` ORDER BY 1`, scope.args()...); err != nil {
		return nil, err
	}
	// A process input the purge keeps cannot read a table it drops.
	n := len(scope.args()) + 1
	readers, err := strings1(ctx, q, "the readers of the staging tables",
		fmt.Sprintf(`SELECT 'process input ' || key || ' of client ' || client || ' reads staging table ' || table_name
		  FROM jetsapi.process_input WHERE table_name = ANY($%d) AND key NOT IN (%s) ORDER BY 1`, n, inputsSQL),
		append(scope.args(), plan.StagingTables)...)
	if err != nil {
		return nil, err
	}
	plan.Blockers = append(plan.Blockers, readers...)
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
// nothing, and answers 404 when the client has nothing to purge. The caller has
// checked CapabilityClientConfig, and says by maySessions whether the user
// holds CapabilityDeleteSession; without it, sessions to delete are a blocker.
func (ctx *DataTableContext) PreviewClientPurge(action *DataTableAction, maySessions bool) (*map[string]any, int, error) {
	return ctx.previewPurge(action, clientScopeOf, maySessions)
}

// PreviewOrgPurge is preview_org_purge: PreviewClientPurge for one org of a
// client, the data row carrying client and org.
func (ctx *DataTableContext) PreviewOrgPurge(action *DataTableAction, maySessions bool) (*map[string]any, int, error) {
	return ctx.previewPurge(action, orgScopeOf, maySessions)
}

// PreviewSourceConfigPurge is preview_source_config_purge: PreviewClientPurge
// for one source configuration, the data row carrying its key; 404 when there
// is no such source configuration.
func (ctx *DataTableContext) PreviewSourceConfigPurge(action *DataTableAction, maySessions bool) (*map[string]any, int, error) {
	return ctx.previewPurge(action, sourceScopeOf, maySessions)
}

func (ctx *DataTableContext) previewPurge(action *DataTableAction,
	scopeOf func([]map[string]any) (purgeScope, error), maySessions bool) (*map[string]any, int, error) {
	scope, err := scopeOf(action.Data)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	bg := context.Background()
	tx, err := ctx.Dbpool.BeginTx(bg, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		log.Printf("while starting a purge preview's transaction: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge would delete")
	}
	defer tx.Rollback(context.Background())
	if scope, err = resolveSource(bg, tx, scope); err != nil {
		if errors.Is(err, errNoSource) {
			return nil, http.StatusNotFound, fmt.Errorf("source configuration %d: %w", scope.sourceKey, err)
		}
		log.Printf("preview of a purge: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge would delete")
	}
	plan, err := planClientPurge(bg, tx, scope)
	if err != nil {
		log.Printf("preview of the purge of %s: %v", scope, err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge would delete")
	}
	if plan.empty() {
		return nil, http.StatusNotFound, fmt.Errorf("%s has nothing to purge", scope)
	}
	if !maySessions && len(plan.Sessions) > 0 {
		plan.Blockers = append(plan.Blockers, errNeedsDeleteSession(len(plan.Sessions)).Error())
	}
	return &map[string]any{"rows": []any{plan}}, http.StatusOK, nil
}

// PurgeClient is purge_client: in one read-committed transaction it takes the
// session lock on every session of expected, in sorted order, recomputes the
// plan, and, when its sessions are the ones the caller confirmed and nothing
// blocks it, queues them (reason user, requested_by requestedBy), deletes the
// client's configuration and drops its staging tables. It answers {"queued": n,
// "sessions": m, "deleted": [{table, rows}], "dropped": [tables], "script":
// path}, 409 with ErrClientPurgeChanged when the sessions differ from
// expected, and 409 naming the blockers when one appeared since the preview.
// The caller has checked CapabilityClientConfig, and says by maySessions
// whether the user holds CapabilityDeleteSession; without it, a purge that
// deletes sessions is refused with 403. It starts the executor after answering.
//
// Request: a data row carrying client, and expected, the session ids the preview
// listed, as a list or a comma-separated string, possibly empty.
func (ctx *DataTableContext) PurgeClient(action *DataTableAction, requestedBy string, maySessions bool) (*map[string]any, int, error) {
	return ctx.purge(action, requestedBy, clientScopeOf, maySessions)
}

// PurgeOrg is purge_org: PurgeClient for one org of a client, the data row
// carrying client, org and expected.
func (ctx *DataTableContext) PurgeOrg(action *DataTableAction, requestedBy string, maySessions bool) (*map[string]any, int, error) {
	return ctx.purge(action, requestedBy, orgScopeOf, maySessions)
}

// PurgeSourceConfig is purge_source_config: PurgeClient for one source
// configuration, the data row carrying its key and expected.
func (ctx *DataTableContext) PurgeSourceConfig(action *DataTableAction, requestedBy string, maySessions bool) (*map[string]any, int, error) {
	return ctx.purge(action, requestedBy, sourceScopeOf, maySessions)
}

func (ctx *DataTableContext) purge(action *DataTableAction, requestedBy string,
	scopeOf func([]map[string]any) (purgeScope, error), maySessions bool) (*map[string]any, int, error) {
	if requestedBy == "" {
		return nil, http.StatusUnauthorized, errors.New("error: no user in the request's token")
	}
	scope, err := scopeOf(action.Data)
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
		log.Printf("while starting the purge's transaction: %v", err)
		return nil, http.StatusInternalServerError, fmt.Errorf("error while purging %s", scope)
	}
	defer tx.Rollback(context.Background())
	if scope, err = resolveSource(bg, tx, scope); err != nil {
		if errors.Is(err, errNoSource) {
			return nil, http.StatusNotFound, fmt.Errorf("source configuration %d: %w", scope.sourceKey, err)
		}
		log.Printf("purge: %v", err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge deletes")
	}
	for _, id := range expected {
		if err = sessionpurge.LockSession(bg, tx, id); err != nil {
			log.Printf("purge of %s: %v", scope, err)
			return nil, http.StatusInternalServerError, errors.New("error while locking the sessions")
		}
	}
	plan, err := planClientPurge(bg, tx, scope)
	if err != nil {
		log.Printf("purge of %s: %v", scope, err)
		return nil, http.StatusInternalServerError, errors.New("error while reading what the purge deletes")
	}
	if !slices.Equal(plan.sessionIDs(), expected) {
		return nil, http.StatusConflict, ErrClientPurgeChanged
	}
	if !maySessions && len(plan.Sessions) > 0 {
		return nil, http.StatusForbidden, errNeedsDeleteSession(len(plan.Sessions))
	}
	if len(plan.Blockers) > 0 {
		return nil, http.StatusConflict, fmt.Errorf("%s cannot be purged now: %s", scope,
			strings.Join(plan.Blockers, "; "))
	}
	reqs := sessionpurge.Requests(plan.Sessions, sessionpurge.ReasonUser, requestedBy)
	queued := 0
	if len(reqs) > 0 {
		if queued, err = sessionpurge.Queue(bg, tx, reqs); err != nil {
			log.Printf("purge of %s: while queueing its sessions: %v", scope, err)
			return nil, http.StatusInternalServerError, errors.New("error while queueing the sessions")
		}
	}
	tables := scope.configTables()
	deleted := make([]ClientPurgeTable, 0, len(tables))
	for _, t := range tables {
		tag, err := tx.Exec(bg, `DELETE FROM jetsapi.`+t.name+` WHERE `+t.where, scope.args()...)
		if err != nil {
			log.Printf("purge of %s: while deleting from %s: %v", scope, t.name, err)
			return nil, http.StatusInternalServerError, errors.New("error while deleting the configuration")
		}
		deleted = append(deleted, ClientPurgeTable{Table: t.name, Rows: tag.RowsAffected()})
	}
	// Dropped on this pool, the apiserver's, which owns the staging tables the
	// loader created (DropTable). Not CASCADE: a view on one fails the purge.
	for _, name := range plan.StagingTables {
		if _, err := tx.Exec(bg, "DROP TABLE IF EXISTS "+pgx.Identifier{"public", name}.Sanitize()); err != nil {
			log.Printf("purge of %s: while dropping staging table %s: %v", scope, name, err)
			return nil, http.StatusInternalServerError, fmt.Errorf("error while dropping staging table %s: %v", name, err)
		}
	}
	if err = tx.Commit(bg); err != nil {
		log.Printf("purge of %s: while committing: %v", scope, err)
		return nil, http.StatusInternalServerError, fmt.Errorf("error while purging %s", scope)
	}
	log.Printf("purge: %s purged %s: %d of %d sessions queued for deletion, configuration deleted %v, staging tables dropped %v",
		requestedBy, scope, queued, len(reqs), deleted, plan.StagingTables)
	return &map[string]any{"queued": queued, "sessions": len(reqs), "deleted": deleted,
		"dropped": plan.StagingTables, "script": plan.Script}, http.StatusOK, nil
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
		return nil, errors.New("no expected in the request's data: post the session ids the preview listed")
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
