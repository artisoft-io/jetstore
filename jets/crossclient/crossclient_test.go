package crossclient

// These tests need JETS_TEST_DSN (see jets/sessionpurge/purgetest). Run them
// with -count=1: they read jets_schema.json.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Two clients' inputs, with keys of their own, and a pipeline of each reading
// its own.
const fixture = `
INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type, lookback_periods, entity_rdf_type, user_email) VALUES
  (11, 'client_a', 'org1', 'Claim', 'client_a_org1_Claim', 'file', 0, 'a:Claim', 'u'),
  (12, 'client_a', 'org1', 'Member', 'client_a_org1_Member', 'file', 0, 'a:Member', 'u'),
  (21, 'client_b', '', 'Claim', 'client_b_Claim', 'file', 0, 'a:Claim', 'u'),
  (22, 'client_b', '', 'Member', 'client_b_Member', 'file', 0, 'a:Member', 'u');
INSERT INTO jetsapi.pipeline_config (key, process_name, process_config_key, client, main_process_input_key, merged_process_input_keys,
    injected_process_input_keys, main_object_type, main_source_type, user_email) VALUES
  (101, 'Map_A', 1, 'client_a', 11, '{12}', '{}', 'Claim', 'file', 'u'),
  (102, 'Map_A', 1, 'client_b', 21, '{22}', '{22}', 'Claim', 'file', 'u');
`

func db(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool := purgetest.DB(t, name)
	purgetest.Exec(t, pool, fixture)
	return pool
}

func strs(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.String()
	}
	return out
}

// A pipeline's main, merged and injected inputs of another client are each
// found, in that order, and its own are not.
func TestFindNamesEachInputOfAnotherClient(t *testing.T) {
	pool := db(t, "crossclient_find")
	ctx := context.Background()
	if rows, err := Find(ctx, pool); err != nil || len(rows) != 0 {
		t.Fatalf("each pipeline reads its own inputs, and found %v (%v)", strs(rows), err)
	}
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_config SET main_process_input_key = 11,
		merged_process_input_keys = '{22,12}', injected_process_input_keys = '{12}' WHERE key = 102`)
	rows, err := Find(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"pipeline_config 102 (process Map_A, client client_b) reads, as its main input, process_input 11 of client client_a " +
			"(org 'org1', object_type Claim, table_name client_a_org1_Claim, source_type file)",
		"pipeline_config 102 (process Map_A, client client_b) reads, as its merged input, process_input 12 of client client_a " +
			"(org 'org1', object_type Member, table_name client_a_org1_Member, source_type file)",
		"pipeline_config 102 (process Map_A, client client_b) reads, as its injected input, process_input 12 of client client_a " +
			"(org 'org1', object_type Member, table_name client_a_org1_Member, source_type file)",
	}
	if got := strs(rows); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("found\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := Refusal(rows); !errors.Is(err, ErrReadsOtherClient) || !strings.Contains(err.Error(), want[0]) {
		t.Errorf("the refusal: %v", err)
	}
	if Refusal(nil) != nil {
		t.Error("no row is refused")
	}
}

// The inputs of JetStore's own clients are not exempt: a client's pipeline
// naming one is a key collision with jets_init_db.sql's keys.
func TestFindNamesAPlatformClientsInput(t *testing.T) {
	pool := db(t, "crossclient_platform")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type,
		lookback_periods, entity_rdf_type, user_email) VALUES (2, 'JetsA', '', 'jetsa:EmbeddedData', 'JetsA_jetsa:EmbeddedData',
		'file', 0, 'jetsa:EmbeddedData', 'system');
		UPDATE jetsapi.pipeline_config SET main_process_input_key = 2 WHERE key = 101`)
	rows, err := Find(context.Background(), pool)
	if err != nil || len(rows) != 1 || rows[0].InputClient != "JetsA" || rows[0].Client != "client_a" {
		t.Errorf("found %v (%v), want client_a's pipeline reading JetsA's input", strs(rows), err)
	}
}

// The save checks the row it is about to write, with its values as the screen
// sends them: an array as a literal or as a list of JSON numbers, a key as a
// number or a string, and no key for an insert.
func TestCheckPipelineChecksTheRowToWrite(t *testing.T) {
	pool := db(t, "crossclient_pipeline")
	ctx := context.Background()
	for _, c := range []struct {
		name string
		p    Pipeline
		want []string // role and input key of each input found
	}{
		{"own inputs, an insert", Pipeline{nil, "client_a", "Map_A", float64(11), []any{float64(12)}, "{}"}, nil},
		{"own inputs, an update", Pipeline{float64(101), "client_a", "Map_A", "11", "{12}", []any{}}, nil},
		{"another client's main input", Pipeline{nil, "client_a", "Map_A", float64(21), "{}", "{}"}, []string{"main 21"}},
		{"another client's merged and injected inputs", Pipeline{float64(101), "client_a", "Map_A", float64(11),
			[]any{float64(12), float64(22)}, []any{float64(21)}}, []string{"merged 22", "injected 21"}},
		{"a pipeline moved to another client", Pipeline{float64(101), "client_b", "Map_A", float64(11), "{12}", "{}"},
			[]string{"main 11", "merged 12"}},
		{"an input that does not exist", Pipeline{nil, "client_a", "Map_A", float64(99), "{98}", nil}, nil},
	} {
		rows, err := CheckPipeline(ctx, pool, c.p)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got []string
		for _, r := range rows {
			got = append(got, fmt.Sprintf("%s %d", r.Role, r.InputKey))
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: found %v, want %v", c.name, got, c.want)
		}
		if c.p.Key == nil {
			for _, r := range rows {
				if !strings.HasPrefix(r.String(), "a new pipeline_config (process Map_A, client") {
					t.Errorf("%s: an insert is named %q", c.name, r.String())
				}
			}
		}
	}
}

// The process input edit checks the pipelines reading the input it changes.
func TestCheckInputChecksThePipelinesReadingIt(t *testing.T) {
	pool := db(t, "crossclient_input")
	ctx := context.Background()
	rows, err := CheckInput(ctx, pool, Input{float64(12), "client_a", "org1", "Member", "client_a_org1_Member", "file"})
	if err != nil || len(rows) != 0 {
		t.Errorf("an edit keeping the client: %v (%v)", strs(rows), err)
	}
	rows, err = CheckInput(ctx, pool, Input{"12", "client_b", "", "Member", "client_b_Member2", "file"})
	if err != nil || len(rows) != 1 || rows[0].PipelineKey != 101 || rows[0].Role != "merged" || rows[0].InputClient != "client_b" {
		t.Errorf("an edit moving client_a's merged input to client_b: %v (%v)", strs(rows), err)
	}
}

// The load check, appended to a script, stops it, and with it everything the
// script did, when the script leaves a pipeline reading another client's input,
// and names it; a pipeline that already did and that the script leaves as it is
// does not stop it.
func TestLoadCheckStopsTheScriptThatWritesOne(t *testing.T) {
	pool := db(t, "crossclient_load")
	ctx := context.Background()
	load := func(script string) error {
		t.Helper()
		check, err := LoadCheck(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		if check == "" {
			t.Fatal("no check for a database with pipeline configurations")
		}
		// No bind arguments: one simple-protocol script, as update_db sends it.
		_, err = pool.Exec(ctx, script+check)
		return err
	}
	clientB := func(main int) string {
		return `DELETE FROM jetsapi.pipeline_config WHERE client = 'client_b';
INSERT INTO jetsapi.pipeline_config (process_name, process_config_key, client, main_process_input_key, merged_process_input_keys,
    injected_process_input_keys, main_object_type, main_source_type, description, user_email) VALUES
  ('Map_A', 1, 'client_b', ` + strconv.Itoa(main) + `, '{22}', '{}', 'Claim', 'file', 'reloaded', 'u')
-- a script may end without a newline or a semicolon`
	}
	if err := load(clientB(21)); err != nil {
		t.Fatalf("a script whose pipeline reads its own input: %v", err)
	}
	err := load(clientB(11))
	if err == nil || !strings.Contains(err.Error(), ErrReadsOtherClient.Error()) ||
		!strings.Contains(err.Error(), "(process Map_A, client client_b) reads, as its main input, process_input 11 of client client_a") {
		t.Fatalf("a script whose pipeline reads another client's input: %v", err)
	}
	var n int
	var desc string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(description) FROM jetsapi.pipeline_config
		WHERE client = 'client_b' AND main_process_input_key = 21`).Scan(&n, &desc); err != nil || n != 1 || desc != "reloaded" {
		t.Errorf("the refused script's DELETE was not undone: %d rows %q (%v)", n, desc, err)
	}

	// A row that already reads another client's input, which the script does
	// not write, is left to the start-up warning.
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_config SET merged_process_input_keys = '{22}' WHERE key = 101`)
	if err := load(clientB(21)); err != nil {
		t.Errorf("a script that leaves another client's row as it is: %v", err)
	}
	// One that writes it again is stopped: it has a new key.
	err = load(`DELETE FROM jetsapi.pipeline_config WHERE client = 'client_a';
INSERT INTO jetsapi.pipeline_config (process_name, process_config_key, client, main_process_input_key, merged_process_input_keys,
    injected_process_input_keys, main_object_type, main_source_type, user_email) VALUES
  ('Map_A', 1, 'client_a', 11, '{22}', '{}', 'Claim', 'file', 'u');`)
	if err == nil || !strings.Contains(err.Error(), "as its merged input, process_input 22 of client client_b") {
		t.Errorf("a script that writes the row again: %v", err)
	}
}

// A database with no pipeline configurations has nothing to check.
func TestLoadCheckWithNoTables(t *testing.T) {
	pool := purgetest.DB(t, "crossclient_none")
	purgetest.Exec(t, pool, `DROP TABLE jetsapi.pipeline_config`)
	if check, err := LoadCheck(context.Background(), pool); err != nil || check != "" {
		t.Errorf("check %q, %v", check, err)
	}
}

// The start-up check writes a warning for each input, with the pipeline's
// client, and refuses nothing.
func TestReportWritesAWarningForEach(t *testing.T) {
	pool := db(t, "crossclient_report")
	ctx := context.Background()
	if n, err := Report(ctx, pool, reportedevent.SourceApiServer); err != nil || n != 0 {
		t.Fatalf("a clean database: %d %v", n, err)
	}
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_config SET main_process_input_key = 11, injected_process_input_keys = '{12}'
		WHERE key = 102`)
	n, err := Report(ctx, pool, reportedevent.SourceApiServer)
	if err != nil || n != 2 {
		t.Fatalf("found %d (%v), want 2", n, err)
	}
	rows, err := pool.Query(ctx, `SELECT severity, source, event_code, client, message,
		details->>'pipeline_config_key', details->>'input_role', details->>'process_input_key', details->>'input_client'
		FROM jetsapi.reported_event ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var sev, src, code, client, msg, pk, role, ik, ic string
		if err := rows.Scan(&sev, &src, &code, &client, &msg, &pk, &role, &ik, &ic); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(msg, "reads the other client's files") {
			t.Errorf("message %q", msg)
		}
		got = append(got, strings.Join([]string{sev, src, code, client, pk, role, ik, ic}, " "))
	}
	want := []string{
		"warning apiserver pipeline_reads_other_client_input client_b 102 main 11 client_a",
		"warning apiserver pipeline_reads_other_client_input client_b 102 injected 12 client_a",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("events\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
