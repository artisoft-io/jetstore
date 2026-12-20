// Package crossclient finds the pipeline configurations that read a process
// input of another client: a pipeline_config row whose main, merged or
// injected process input (main_process_input_key, merged_process_input_keys,
// injected_process_input_keys) is a process_input row whose client is not the
// pipeline's.
//
// No client's pipeline may read another client's input. Until December 2026
// nothing refused one, and two ways to write one were found: a client script
// written before the export named process inputs by their alternate key,
// whose process_input key collided with another client's on the stack it was
// loaded on (ON CONFLICT DO NOTHING kept the other client's row, and the
// script's pipelines named it); and a hand edit of a pipeline or of a process
// input. On a test stack such a row blocked the purge of the client whose
// input it read.
//
// The query is written once, here (query), and used in three places:
//
//   - the pipeline configuration save, and the process input edit, which
//     refuse the row (CheckPipeline, CheckInput);
//   - the load of a client script by update_db, which fails, in the script's
//     own transaction, when the script leaves a pipeline reading another
//     client's input (LoadCheck);
//   - the apiserver's start, which records a warning in jetsapi.reported_event
//     for each such row the database already holds, and starts (Report).
//
// JetStore's own clients, Any and JetsA, which jets_init_db.sql writes, are
// clients like any other here. Their inputs are read by their own pipelines
// only, and a client's pipeline naming one is the collision above: on a new
// installation jets_init_db.sql takes process_input keys 1 and 2, and a client
// script written with keys names them. Of the pipelines of the five workspaces
// this was measured against (2026-12-19), the three reading another client's
// input read one of those two, and each was such a collision.
package crossclient

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/jackc/pgx/v5"
)

// Querier is what the queries need of a connection: a *pgxpool.Pool, a
// *pgx.Conn or a pgx.Tx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Row is one input of a pipeline configuration that belongs to another client.
type Row struct {
	// PipelineKey is 0 for a pipeline configuration not yet inserted.
	PipelineKey int64
	Client      string
	ProcessName string
	// Role is main, merged or injected: the column naming the input.
	Role        string
	InputKey    int64
	InputClient string
	InputOrg    string
	ObjectType  string
	TableName   string
	SourceType  string
}

// String names the pipeline and the input, in the form the load check's
// message uses too (loadCheckFormat).
func (r Row) String() string {
	pipeline := "a new pipeline_config"
	if r.PipelineKey != 0 {
		pipeline = fmt.Sprintf("pipeline_config %d", r.PipelineKey)
	}
	return fmt.Sprintf("%s (process %s, client %s) reads, as its %s input, process_input %d of client %s "+
		"(org %s, object_type %s, table_name %s, source_type %s)",
		pipeline, r.ProcessName, r.Client, r.Role, r.InputKey, r.InputClient, "'"+strings.ReplaceAll(r.InputOrg, "'", "''")+"'",
		r.ObjectType, r.TableName, r.SourceType)
}

// The relations the query reads by default.
const (
	allPipelines = "jetsapi.pipeline_config"
	allInputs    = "jetsapi.process_input"
)

// query is the one query: the inputs of the pipeline configurations in
// pipelines that belong to another client, among inputs. pipelines has the
// columns key, client, process_name, main_process_input_key,
// merged_process_input_keys and injected_process_input_keys; inputs has key,
// client, org, object_type, table_name and source_type. Each is a table or a
// parenthesised SELECT. The rows are in pipeline key order, then main, merged
// and injected, each array in its order.
func query(pipelines, inputs string) string {
	return `SELECT COALESCE(pc.key, 0)::bigint, pc.client, pc.process_name, r.role, pi.key::bigint, pi.client,
       COALESCE(pi.org, ''), pi.object_type, pi.table_name, pi.source_type
  FROM ` + pipelines + ` pc
  CROSS JOIN LATERAL (
        SELECT 'main' AS role, 1 AS role_order, pc.main_process_input_key AS input_key, 0::bigint AS position
        UNION ALL
        SELECT 'merged', 2, m.input_key, m.position
          FROM unnest(pc.merged_process_input_keys) WITH ORDINALITY AS m(input_key, position)
        UNION ALL
        SELECT 'injected', 3, i.input_key, i.position
          FROM unnest(pc.injected_process_input_keys) WITH ORDINALITY AS i(input_key, position)) r
  JOIN ` + inputs + ` pi ON pi.key = r.input_key
 WHERE pi.client IS DISTINCT FROM pc.client
 ORDER BY pc.key NULLS FIRST, r.role_order, r.position`
}

func collect(ctx context.Context, q Querier, sql string, args ...any) ([]Row, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.PipelineKey, &r.Client, &r.ProcessName, &r.Role, &r.InputKey, &r.InputClient,
			&r.InputOrg, &r.ObjectType, &r.TableName, &r.SourceType); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Find returns every input of every pipeline configuration that belongs to
// another client.
func Find(ctx context.Context, q Querier) ([]Row, error) {
	rows, err := collect(ctx, q, query(allPipelines, allInputs))
	if err != nil {
		return nil, fmt.Errorf("while looking for pipeline configurations reading another client's process input: %w", err)
	}
	return rows, nil
}

// Pipeline is a pipeline configuration about to be written, its values as the
// save sends them: Key is nil for an insert.
type Pipeline struct {
	Key, Client, ProcessName, Main, Merged, Injected any
}

// CheckPipeline returns the inputs of p that belong to another client. The
// values are cast as pipeline_config's columns are, so a value the statement
// writing p accepts is accepted here.
func CheckPipeline(ctx context.Context, q Querier, p Pipeline) ([]Row, error) {
	pipelines := `(SELECT CAST($1 AS integer) AS key, CAST($2 AS text) AS client, CAST($3 AS text) AS process_name,
        CAST($4 AS integer) AS main_process_input_key, CAST($5 AS integer[]) AS merged_process_input_keys,
        CAST($6 AS integer[]) AS injected_process_input_keys)`
	rows, err := collect(ctx, q, query(pipelines, allInputs), p.Key, p.Client, p.ProcessName, p.Main, p.Merged, p.Injected)
	if err != nil {
		return nil, fmt.Errorf("while checking the pipeline configuration's process inputs: %w", err)
	}
	return rows, nil
}

// Input is a process input about to be updated, its values as the edit sends
// them.
type Input struct {
	Key, Client, Org, ObjectType, TableName, SourceType any
}

// CheckInput returns the inputs of the pipeline configurations that would
// belong to another client once in is written: those that read in.Key, when
// in.Client is not theirs.
func CheckInput(ctx context.Context, q Querier, in Input) ([]Row, error) {
	inputs := `(SELECT key, client, org, object_type, table_name, source_type
          FROM jetsapi.process_input WHERE key IS DISTINCT FROM CAST($1 AS integer)
        UNION ALL
        SELECT CAST($1 AS integer), CAST($2 AS text), CAST($3 AS text), CAST($4 AS text), CAST($5 AS text), CAST($6 AS text))`
	rows, err := collect(ctx, q, query(allPipelines, inputs), in.Key, in.Client, in.Org, in.ObjectType, in.TableName, in.SourceType)
	if err != nil {
		return nil, fmt.Errorf("while checking the pipeline configurations reading the process input: %w", err)
	}
	return rows, nil
}

// ErrReadsOtherClient is the error a refusal wraps.
var ErrReadsOtherClient = errors.New("a pipeline configuration may not read a process input of another client")

// Refusal is the error refusing rows, nil when there is none.
func Refusal(rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	s := make([]string, len(rows))
	for i, r := range rows {
		s[i] = r.String()
	}
	return fmt.Errorf("%w: %s", ErrReadsOtherClient, strings.Join(s, "; "))
}

// loadCheckFormat is Row.String as the load check's format() writes it, for a
// pipeline that has a key.
const loadCheckFormat = `pipeline_config %s (process %s, client %s) reads, as its %s input, process_input %s of client %s (org %s, object_type %s, table_name %s, source_type %s)`

// loadAdvice ends the load check's message.
const loadAdvice = "A script written before 2026-11-29 names process inputs by key, and a key another client " +
	"holds in this database names that client's input: export the client's configuration again from its " +
	"source installation, or correct the rows the script writes"

// LoadCheck returns the statement update_db appends to a client script, so
// that it runs in the script's transaction: a DO block that stops the script,
// and with it everything the script did, when a pipeline configuration reads a
// process input of another client and did not before the script, naming each
// one. The inputs it finds before the script runs (Find) are left to the
// start-up warning: a script that leaves them as they are is not refused for
// them, and one that writes them again is, since a row written again has a new
// key. It returns "" when the database has no jetsapi.pipeline_config or
// jetsapi.process_input to check.
//
// A script that commits its own transaction (none of the client scripts does)
// is committed before the check runs, which then fails the load without undoing
// it.
func LoadCheck(ctx context.Context, q Querier) (string, error) {
	var present bool
	rows, err := q.Query(ctx, `SELECT to_regclass('jetsapi.pipeline_config') IS NOT NULL
		AND to_regclass('jetsapi.process_input') IS NOT NULL`)
	if err != nil {
		return "", fmt.Errorf("while looking for the pipeline configuration tables: %w", err)
	}
	for rows.Next() {
		if err := rows.Scan(&present); err != nil {
			rows.Close()
			return "", err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if !present {
		return "", nil
	}
	before, err := Find(ctx, q)
	if err != nil {
		return "", err
	}
	known := ""
	if len(before) > 0 {
		vals := make([]string, len(before))
		for i, r := range before {
			vals[i] = fmt.Sprintf("(%d, '%s', %d)", r.PipelineKey, r.Role, r.InputKey)
		}
		known = "\n     WHERE (v.pipeline_key, v.role, v.input_key) NOT IN (VALUES " + strings.Join(vals, ", ") + ")"
	}
	var b strings.Builder
	b.WriteString("\n;\n-- Appended by update_db: no pipeline configuration may read a process input of another client.\n")
	b.WriteString("DO $crossclient$\nDECLARE found text;\nBEGIN\n")
	b.WriteString("  SELECT string_agg(format('" + loadCheckFormat + "',\n")
	b.WriteString("         v.pipeline_key, v.process_name, v.client, v.role, v.input_key, v.input_client,\n")
	b.WriteString("         quote_literal(v.input_org), v.object_type, v.table_name, v.source_type), '; ')\n")
	b.WriteString("    INTO found\n    FROM (\n")
	b.WriteString(query(allPipelines, allInputs))
	b.WriteString("\n    ) AS v(pipeline_key, client, process_name, role, input_key, input_client, input_org,\n")
	b.WriteString("           object_type, table_name, source_type)")
	b.WriteString(known)
	b.WriteString(";\n  IF found IS NOT NULL THEN\n")
	b.WriteString("    RAISE EXCEPTION '" + strings.ReplaceAll(ErrReadsOtherClient.Error(), "'", "''") +
		", and nothing in this script was loaded: %. " + strings.ReplaceAll(loadAdvice, "'", "''") + "', found;\n")
	b.WriteString("  END IF;\nEND\n$crossclient$;\n")
	return b.String(), nil
}

// DB is what Report needs of a connection: a *pgxpool.Pool, a *pgx.Conn or a
// pgx.Tx.
type DB interface {
	Querier
	reportedevent.DB
}

// Report records in jetsapi.reported_event a warning for each input of a
// pipeline configuration that belongs to another client, from source, and logs
// each, and returns how many it found. It is the apiserver's start-up check:
// an installation may hold such rows from before the save and the load refused
// them, so it reports them and refuses nothing. A warning that is not written
// is logged (reportedevent.ReportOrLog).
func Report(ctx context.Context, db DB, source string) (int, error) {
	rows, err := Find(ctx, db)
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		msg := r.String() + ": the pipeline reads the other client's files. " +
			"Correct the pipeline configuration (or the process input), or delete it."
		log.Printf("Warning: %s", msg)
		reportedevent.ReportOrLog(ctx, db, reportedevent.Event{
			Severity: reportedevent.SeverityWarning,
			Source:   source,
			Code:     reportedevent.PipelineReadsOtherClientInput,
			Client:   r.Client,
			Message:  msg,
			Details: map[string]any{
				"pipeline_config_key": r.PipelineKey,
				"process_name":        r.ProcessName,
				"input_role":          r.Role,
				"process_input_key":   r.InputKey,
				"input_client":        r.InputClient,
				"input_org":           r.InputOrg,
				"input_object_type":   r.ObjectType,
				"input_table_name":    r.TableName,
				"input_source_type":   r.SourceType,
			},
		})
	}
	return len(rows), nil
}
