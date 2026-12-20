package wsfile

// A client's configuration script names the process inputs and processes it
// refers to by their alternate keys, never by their serial keys.
//
// A serial key is a number one database assigned. The scripts used to carry
// process_input's key and the pipeline configurations' references to it as
// numbers, so a script loaded into another database collided with the keys that
// database had already assigned: on a new installation jets_init_db.sql takes
// keys 1 and 2 for JetStore's own inputs, and a client input carrying key 1 was
// dropped by ON CONFLICT DO NOTHING, with no error, while the client's
// pipelines went on naming key 1.
//
// These tests need JETS_TEST_DSN (see jets/sessionpurge/purgetest). Run them
// with -count=1: they read jets_schema.json and jets_init_db.sql.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/crossclient"
	"github.com/artisoft-io/jetstore/jets/dblogin"
	"github.com/artisoft-io/jetstore/jets/dblogin/dblogintest"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The workspace's processes, with keys the workspace authors.
const keysBaseScript = `
DELETE FROM jetsapi.process_config WHERE process_name IN ('Map_A', 'Merge_A');
INSERT INTO jetsapi.process_config (key, process_name, main_rules, is_rule_set, input_rdf_types, output_tables, user_email) VALUES
  (501, 'Map_A', 'pipes_config/map_a.pc.json', 1, '{a:Entity}', '{a:Entity}', 'admin'),
  (502, 'Merge_A', 'pipes_config/merge_a.pc.json', 1, '{a:Entity}', '{a:Entity}', 'admin')
ON CONFLICT DO NOTHING;
`

// A second client's script, in the format the export wrote until 2026-11-29.
const keysOtherClientScript = `
DELETE FROM jetsapi."client_registry" WHERE "client" = 'Kd';
INSERT INTO jetsapi."client_registry" (client,details) VALUES
  ('Kd', 'the other client')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."process_input" WHERE "client" = 'Kd';
INSERT INTO jetsapi."process_input" (key,client,org,object_type,table_name,source_type,lookback_periods,entity_rdf_type,key_column,status,user_email) VALUES
  (3, 'Kd', '', 'Lookup', 'Kd_Lookup', 'file', 0, 'a:Lookup', NULL, 'created', 'u@example.com')
ON CONFLICT DO NOTHING;
SELECT setval(pg_get_serial_sequence('jetsapi.process_input', 'key'), max(key)) FROM jetsapi.process_input;
`

// The client's script in the same format: its inputs carry keys 1, 2 and 7,
// which a new installation's jets_init_db.sql has already given to its own
// inputs (1 and 2), and its merge pipeline names its inputs out of key order,
// and an input of the other client.
const keysClientScript = `
DELETE FROM jetsapi."client_registry" WHERE "client" = 'Kc';
INSERT INTO jetsapi."client_registry" (client,details) VALUES
  ('Kc', 'the client''s details')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."client_org_registry" WHERE "client" = 'Kc';
INSERT INTO jetsapi."client_org_registry" (client,org,details) VALUES
  ('Kc', 'Vend', 'a vendor')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."source_config" WHERE "client" = 'Kc';
INSERT INTO jetsapi."source_config" (object_type,client,org,automated,table_name,domain_keys,input_format,user_email) VALUES
  ('Claim', 'Kc', 'Vend', 1, 'Kc_Vend_Claim', '{Claim}', 'csv', 'u@example.com'),
  ('Member', 'Kc', 'Vend', 1, 'Kc_Vend_Member', '{Member}', 'csv', 'u@example.com')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."rule_config" WHERE "client" = 'Kc';
INSERT INTO jetsapi."rule_config" (process_config_key,process_name,client,subject,predicate,object,rdf_type) VALUES
  (501, 'Map_A', 'Kc', 'jets:iState', 'a:flag', '1', 'int')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."rule_configv2" WHERE "client" = 'Kc';
INSERT INTO jetsapi."rule_configv2" (process_config_key,process_name,client,rule_config_json,user_email) VALUES
  (502, 'Merge_A', 'Kc', '[{"subject": "jets:iState", "predicate": "a:mode", "object": "x", "type": "text"}]', 'u@example.com')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."process_input" WHERE "client" = 'Kc';
INSERT INTO jetsapi."process_input" (key,client,org,object_type,table_name,source_type,lookback_periods,entity_rdf_type,key_column,status,user_email) VALUES
  (1, 'Kc', 'Vend', 'Claim', 'Kc_Vend_Claim', 'file', 0, 'a:Claim', NULL, 'created', 'u@example.com'),
  (2, 'Kc', 'Vend', 'Member', 'Kc_Vend_Member', 'file', 0, 'a:Member', 'member_id', 'created', 'u@example.com'),
  (7, 'Kc', '', 'Claim', 'a:Claim', 'domain_table', 2, 'a:Claim', NULL, 'created', 'u@example.com')
ON CONFLICT DO NOTHING;
SELECT setval(pg_get_serial_sequence('jetsapi.process_input', 'key'), max(key)) FROM jetsapi.process_input;

DELETE FROM jetsapi."pipeline_config" WHERE "client" = 'Kc';
INSERT INTO jetsapi."pipeline_config" (process_name,client,process_config_key,main_process_input_key,merged_process_input_keys,injected_process_input_keys,main_object_type,main_source_type,source_period_type,automated,max_rete_sessions_saved,rule_config_json,description,user_email) VALUES
  ('Map_A', 'Kc', 501, 1, '{}', '{}', 'Claim', 'file', 'month_period', 1, 5, '[]', 'map the claims', 'u@example.com'),
  ('Merge_A', 'Kc', 502, 2, '{7,3,1}', '{3}', 'Member', 'file', 'month_period', 0, 0, '[]', 'merge', 'u@example.com')
ON CONFLICT DO NOTHING;

DELETE FROM jetsapi."process_mapping" WHERE "table_name" = 'Kc_Vend_Claim';
INSERT INTO jetsapi."process_mapping" (table_name,data_property,input_column,function_name,argument,default_value,error_message,user_email) VALUES
  ('Kc_Vend_Claim', 'a:amount', 'AMT', 'to_double', NULL, NULL, NULL, 'u@example.com')
ON CONFLICT DO NOTHING;
`

func keysExec(t *testing.T, pool *pgxpool.Pool, what, script string) {
	t.Helper()
	// No bind arguments: one simple-protocol script, as update_db sends it.
	if _, err := pool.Exec(context.Background(), script); err != nil {
		t.Fatalf("loading %s: %v", what, err)
	}
}

func keysInitDbScript(t *testing.T) string {
	t.Helper()
	buf, err := os.ReadFile(filepath.Join(purgetest.JetsDir(), "jets_init_db.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(buf)
}

func keysExport(t *testing.T, pool *pgxpool.Pool, client string) string {
	t.Helper()
	script, err := ExportClientConfig(pool, client)
	if err != nil {
		t.Fatalf("exporting %s: %v", client, err)
	}
	return script
}

// clientConfigSnapshot is a client's configuration with every serial key
// replaced by what it names: a process input by its alternate key, a process by
// its name. Each table's rows are sorted, so two snapshots are equal when the
// two databases hold the same configuration, whatever keys they assigned.
func clientConfigSnapshot(t testing.TB, pool *pgxpool.Pool, client string) map[string][]string {
	t.Helper()
	const inputAK = `jsonb_build_array(pi.client, pi.object_type, pi.source_type, pi.table_name, pi.entity_rdf_type, pi.lookback_periods)`
	refs := func(col string) string {
		return fmt.Sprintf(`(SELECT jsonb_agg(%s ORDER BY u.ord) FROM unnest(t.%s) WITH ORDINALITY u(k, ord)
			LEFT JOIN jetsapi.process_input pi ON pi.key = u.k)`, inputAK, col)
	}
	process := `(SELECT p.process_name FROM jetsapi.process_config p WHERE p.key = t.process_config_key)`
	queries := map[string]string{
		"client_registry":     `SELECT (to_jsonb(t) - 'last_update')::text FROM jetsapi.client_registry t WHERE client = $1`,
		"client_org_registry": `SELECT (to_jsonb(t) - 'last_update')::text FROM jetsapi.client_org_registry t WHERE client = $1`,
		// automated is deprecated and not exported (notExported), so a round trip
		// gives it the column's default: it is not part of what must survive.
		"source_config": `SELECT (to_jsonb(t) - 'key' - 'last_update' - 'automated')::text FROM jetsapi.source_config t WHERE client = $1`,
		"rule_config": `SELECT ((to_jsonb(t) - 'process_config_key') || jsonb_build_object('process', ` + process + `))::text
			FROM jetsapi.rule_config t WHERE client = $1`,
		"rule_configv2": `SELECT ((to_jsonb(t) - 'key' - 'last_update' - 'process_config_key') || jsonb_build_object('process', ` + process + `))::text
			FROM jetsapi.rule_configv2 t WHERE client = $1`,
		"process_input": `SELECT (to_jsonb(t) - 'key' - 'last_update')::text FROM jetsapi.process_input t WHERE client = $1`,
		// max_rete_sessions_saved is deprecated and not exported either.
		"pipeline_config": `SELECT ((to_jsonb(t) - 'key' - 'last_update' - 'max_rete_sessions_saved' - 'process_config_key' - 'main_process_input_key'
				- 'merged_process_input_keys' - 'injected_process_input_keys') || jsonb_build_object(
				'process', ` + process + `,
				'main', (SELECT ` + inputAK + ` FROM jetsapi.process_input pi WHERE pi.key = t.main_process_input_key),
				'merged', ` + refs("merged_process_input_keys") + `,
				'injected', ` + refs("injected_process_input_keys") + `))::text
			FROM jetsapi.pipeline_config t WHERE client = $1`,
		"process_mapping": `SELECT (to_jsonb(t) - 'key' - 'last_update')::text FROM jetsapi.process_mapping t
			WHERE table_name IN (SELECT table_name FROM jetsapi.source_config WHERE client = $1)`,
	}
	out := make(map[string][]string, len(queries))
	for table, q := range queries {
		rows, err := pool.Query(context.Background(), q, client)
		if err != nil {
			t.Fatalf("snapshot of %s: %v", table, err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			out[table] = append(out[table], s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("snapshot of %s: %v", table, err)
		}
		sort.Strings(out[table])
	}
	return out
}

// diffSnapshots lists the rows of each table that one snapshot has and the other
// does not.
func diffSnapshots(a, b map[string][]string) []string {
	var diffs []string
	tables := map[string]bool{}
	for k := range a {
		tables[k] = true
	}
	for k := range b {
		tables[k] = true
	}
	names := make([]string, 0, len(tables))
	for k := range tables {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, table := range names {
		count := map[string]int{}
		for _, r := range a[table] {
			count[r]++
		}
		for _, r := range b[table] {
			count[r]--
		}
		for r, n := range count {
			if n > 0 {
				diffs = append(diffs, fmt.Sprintf("%s: only in the first: %s", table, r))
			} else if n < 0 {
				diffs = append(diffs, fmt.Sprintf("%s: only in the second: %s", table, r))
			}
		}
	}
	sort.Strings(diffs)
	return diffs
}

func inputKeys(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT COALESCE(string_agg(
		client || '/' || table_name || '/' || source_type || '=' || key, ','
		ORDER BY client COLLATE "C", table_name COLLATE "C", source_type COLLATE "C"), '')
		FROM jetsapi.process_input`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func processKeys(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT string_agg(process_name || '=' || key, ',' ORDER BY process_name COLLATE "C")
		FROM jetsapi.process_config`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func withoutGeneratedOn(script string) string {
	lines := strings.Split(script, "\n")
	out := lines[:0]
	for _, l := range lines {
		if !strings.HasPrefix(l, "-- generated on ") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// keysSourceDb is the database the client's configuration is exported from:
// the workspace's processes, the two clients' scripts in the old format, then
// jets_init_db.sql, and a pipeline of the client on JetStore's own loader.
func keysSourceDb(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool := purgetest.DB(t, name)
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
	keysExec(t, pool, "the base script", keysBaseScript)
	keysExec(t, pool, "the other client's script", keysOtherClientScript)
	keysExec(t, pool, "the client's script", keysClientScript)
	keysExec(t, pool, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, pool, "a pipeline on the loader", `INSERT INTO jetsapi.pipeline_config
		(process_name, client, process_config_key, main_process_input_key, main_object_type, main_source_type, description, user_email)
		VALUES ('Jets_Loader', 'Kc', (SELECT key FROM jetsapi.process_config WHERE process_name = 'Jets_Loader'),
		        (SELECT key FROM jetsapi.process_input WHERE client = 'Any'), 'Any', 'file', 'load', 'u@example.com')`)
	return pool
}

// The round trip the defect broke: export from one database, load into a new
// installation, where jets_init_db.sql has taken the keys the client's inputs
// had, and every row and every reference survives.
func TestClientConfigRoundTripsByAlternateKey(t *testing.T) {
	src := keysSourceDb(t, "keys_src")
	want := map[string]map[string][]string{
		"Kc": clientConfigSnapshot(t, src, "Kc"),
		"Kd": clientConfigSnapshot(t, src, "Kd"),
	}
	if n := len(want["Kc"]["pipeline_config"]); n != 3 {
		t.Fatalf("the source database has %d pipelines for the client, want 3", n)
	}
	kd := keysExport(t, src, "Kd")
	kc := keysExport(t, src, "Kc")

	// The export names no serial key.
	if strings.Contains(kc, "setval") || strings.Contains(kc, "(key,") {
		t.Errorf("the export still writes process_input's serial key:\n%s", kc)
	}
	// Nor source_config's deprecated automated, which the source database's
	// rows set to 1: a script that does not name it loads whether or not the
	// column is still there.
	sourceConfigInserts := 0
	for _, line := range strings.Split(kc, "\n") {
		if strings.HasPrefix(line, `INSERT INTO jetsapi."source_config"`) {
			sourceConfigInserts++
			if strings.Contains(line, "automated") {
				t.Errorf("the export still writes source_config.automated: %s", line)
			}
		}
	}
	if sourceConfigInserts == 0 {
		t.Errorf("the export has no source_config insert to check:\n%s", kc)
	}
	// Nor pipeline_config's deprecated max_rete_sessions_saved, which a
	// pipeline of the source database sets to 5 and nothing reads.
	if strings.Contains(kc, "max_rete_sessions_saved") {
		t.Errorf("the export still writes pipeline_config.max_rete_sessions_saved:\n%s", kc)
	}

	dst := purgetest.DB(t, "keys_dst")
	keysExec(t, dst, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, dst, "the base script", keysBaseScript)
	keysExec(t, dst, "the other client's export", kd)
	keysExec(t, dst, "the client's export", kc)
	for _, client := range []string{"Kc", "Kd"} {
		if d := diffSnapshots(want[client], clientConfigSnapshot(t, dst, client)); len(d) > 0 {
			t.Errorf("client %s differs after the round trip:\n%s", client, strings.Join(d, "\n"))
		}
	}

	// Loading the export again changes nothing, the inputs' keys included.
	keys := inputKeys(t, dst)
	keysExec(t, dst, "the client's export, again", kc)
	if got := inputKeys(t, dst); got != keys {
		t.Errorf("a second load changed the process inputs' keys:\n%s\nwant\n%s", got, keys)
	}
	if d := diffSnapshots(want["Kc"], clientConfigSnapshot(t, dst, "Kc")); len(d) > 0 {
		t.Errorf("a second load changed the client:\n%s", strings.Join(d, "\n"))
	}

	// An export of the new database is the same file: the rows are written in
	// alternate-key order, so the keys each database assigned do not show.
	if again := keysExport(t, dst, "Kc"); withoutGeneratedOn(again) != withoutGeneratedOn(kc) {
		t.Errorf("the export of the new database differs:\n%s\n---- want\n%s", again, kc)
	}

	// A new release runs jets_init_db.sql again. JetStore's own processes and
	// inputs keep their keys, so the client's pipeline on the loader still
	// names them.
	procs := processKeys(t, dst)
	keysExec(t, dst, "jets_init_db.sql, again", keysInitDbScript(t))
	if got := inputKeys(t, dst); got != keys {
		t.Errorf("jets_init_db.sql changed the process inputs' keys:\n%s\nwant\n%s", got, keys)
	}
	if got := processKeys(t, dst); got != procs {
		t.Errorf("jets_init_db.sql changed the processes' keys:\n%s\nwant\n%s", got, procs)
	}
	if d := diffSnapshots(want["Kc"], clientConfigSnapshot(t, dst, "Kc")); len(d) > 0 {
		t.Errorf("the client's references broke when jets_init_db.sql ran again:\n%s", strings.Join(d, "\n"))
	}
}

// A script in the format written until 2026-11-29, with explicit keys, loads as
// it always has.
func TestClientConfigWithExplicitKeysStillLoads(t *testing.T) {
	pool := purgetest.DB(t, "keys_old")
	keysExec(t, pool, "the base script", keysBaseScript)
	keysExec(t, pool, "the other client's script", keysOtherClientScript)
	keysExec(t, pool, "the client's script", keysClientScript)
	keysExec(t, pool, "the client's script, again", keysClientScript)
	if got := inputKeys(t, pool); got != "Kc/Kc_Vend_Claim/file=1,Kc/Kc_Vend_Member/file=2,Kc/a:Claim/domain_table=7,Kd/Kd_Lookup/file=3" {
		t.Errorf("process inputs: %s", got)
	}
	var merged string
	if err := pool.QueryRow(context.Background(), `SELECT merged_process_input_keys::text FROM jetsapi.pipeline_config
		WHERE client = 'Kc' AND process_name = 'Merge_A'`).Scan(&merged); err != nil || merged != "{7,3,1}" {
		t.Errorf("the merge pipeline's inputs: %q %v", merged, err)
	}
}

// A script naming an input the database does not have stops, naming the input,
// and loads nothing: it is one transaction.
func TestClientConfigNamingAMissingInputFails(t *testing.T) {
	src := keysSourceDb(t, "keys_src_missing")
	kc := keysExport(t, src, "Kc")

	dst := purgetest.DB(t, "keys_missing")
	keysExec(t, dst, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, dst, "the base script", keysBaseScript)
	_, err := dst.Exec(context.Background(), kc)
	if err == nil {
		t.Fatal("the client's export loaded without the other client's input it names")
	}
	if !strings.Contains(err.Error(), "Kd_Lookup") || !strings.Contains(err.Error(), "process_input") {
		t.Errorf("the error does not name the missing input: %v", err)
	}
	var n int
	if err := dst.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM jetsapi.client_registry WHERE client = 'Kc') +
		(SELECT count(*) FROM jetsapi.process_input WHERE client = 'Kc') +
		(SELECT count(*) FROM jetsapi.pipeline_config WHERE client = 'Kc')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a failed load left %d rows of the client (%v)", n, err)
	}

	// A process the workspace does not define fails the same way: without the
	// base script neither process exists, and rule_config, the first table that
	// names one, stops the script.
	dst2 := purgetest.DB(t, "keys_missing_process")
	keysExec(t, dst2, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, dst2, "the other client's script", keysOtherClientScript)
	_, err = dst2.Exec(context.Background(), kc)
	if err == nil || !strings.Contains(err.Error(), "'Map_A'") || !strings.Contains(err.Error(), "process_config") {
		t.Errorf("a missing process: %v", err)
	}
}

// A pipeline naming an input the database does not have cannot be written by
// its alternate key, so the export refuses the client, naming the pipeline and
// the key, rather than write a script that would not load.
func TestClientConfigExportRefusesADanglingReference(t *testing.T) {
	src := keysSourceDb(t, "keys_dangling")
	for _, stmt := range []string{
		`UPDATE jetsapi.pipeline_config SET merged_process_input_keys = '{1,99999}' WHERE client = 'Kc' AND process_name = 'Map_A'`,
		`UPDATE jetsapi.pipeline_config SET merged_process_input_keys = '{}', main_process_input_key = 99998 WHERE client = 'Kc' AND process_name = 'Map_A'`,
		`UPDATE jetsapi.pipeline_config SET main_process_input_key = (SELECT key FROM jetsapi.process_input WHERE table_name = 'Kc_Vend_Claim'),
			process_config_key = 99997 WHERE client = 'Kc' AND process_name = 'Map_A'`,
	} {
		keysExec(t, src, "a dangling reference", stmt)
		_, err := ExportClientConfig(src, "Kc")
		var key string
		switch {
		case strings.Contains(stmt, "99999"):
			key = "99999"
		case strings.Contains(stmt, "99998"):
			key = "99998"
		default:
			key = "99997"
		}
		if err == nil {
			t.Errorf("the export wrote a pipeline naming %s, which does not exist", key)
			continue
		}
		if !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "Map_A") {
			t.Errorf("the error does not name the pipeline and the key %s: %v", key, err)
		}
	}
}

// update_db runs a client's script on the IDE login (package dblogin), which
// may not create a function, a trigger or anything else that holds code: the
// script's checks are DO blocks, which create nothing. With
// JETS_TEST_APISERVER_SUPERUSER set the code guard is on (see
// jets/dblogin/dblogintest); run the test both ways.
func TestClientConfigLoadsAsTheIDELogin(t *testing.T) {
	src := keysSourceDb(t, "keys_src_ide")
	want := clientConfigSnapshot(t, src, "Kc")
	kd := keysExport(t, src, "Kd")
	kc := keysExport(t, src, "Kc")

	ctx := context.Background()
	db := dblogintest.Apiserver(t, "keys_apiserver", "keys_ide")
	defs := purgetest.SchemaDefinitions(t)
	for i := range defs {
		if defs[i].Deleted {
			continue
		}
		if err := defs[i].UpdateTableSchema(db, true); err != nil {
			t.Fatalf("table %s: %v", defs[i].TableName, err)
		}
	}
	keysExec(t, db, "jets_init_db.sql", keysInitDbScript(t))
	if err := dblogin.Ensure(ctx, db); err != nil {
		t.Fatal(err)
	}
	ide, err := dblogin.Open(ctx, db, dblogin.IDE, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ide.Close)
	guard, err := dblogin.CodeGuard(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the IDE code guard is on: %v", guard)
	keysExec(t, ide, "the base script", keysBaseScript)
	keysExec(t, ide, "the other client's export", kd)
	keysExec(t, ide, "the client's export", kc)
	if d := diffSnapshots(want, clientConfigSnapshot(t, db, "Kc")); len(d) > 0 {
		t.Errorf("the client differs after loading as the IDE login:\n%s", strings.Join(d, "\n"))
	}
}

// pipelineKeys is the client's pipeline_config rows, each as its key and what it
// holds with its references resolved, sorted.
func pipelineKeys(t *testing.T, pool *pgxpool.Pool, client string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT key::text || ' ' || process_name || ' ' || coalesce(description, '<null>')
		|| ' ' || merged_process_input_keys::text FROM jetsapi.pipeline_config WHERE client = $1 ORDER BY key`, client)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// A pipeline keeps its key when its client's script is loaded again, as a past
// run names it by that key: pipeline_config has no unique columns, so the
// script matches the client's rows on every column. Two identical rows stay
// two, a NULL matches a NULL, and two pipelines whose inputs differ only in
// their order stay apart. A row the script no longer names is deleted, and a
// row whose values changed is a new row.
func TestClientConfigReloadKeepsPipelineKeys(t *testing.T) {
	src := keysSourceDb(t, "keys_src_reload")
	for _, stmt := range []string{
		// An exact duplicate of a pipeline.
		`INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key,
			merged_process_input_keys, injected_process_input_keys, main_object_type, main_source_type, source_period_type,
			automated, rule_config_json, description, user_email)
		 SELECT process_name, client, process_config_key, main_process_input_key, merged_process_input_keys,
			injected_process_input_keys, main_object_type, main_source_type, source_period_type, automated,
			rule_config_json, description, user_email
		 FROM jetsapi.pipeline_config WHERE client = 'Kc' AND process_name = 'Map_A'`,
		// The merge pipeline again, its merged inputs in another order and no description.
		`INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key, main_process_input_key,
			merged_process_input_keys, injected_process_input_keys, main_object_type, main_source_type, description, user_email)
		 SELECT process_name, client, process_config_key, main_process_input_key,
			ARRAY[merged_process_input_keys[3], merged_process_input_keys[2], merged_process_input_keys[1]],
			injected_process_input_keys, main_object_type, main_source_type, NULL, user_email
		 FROM jetsapi.pipeline_config WHERE client = 'Kc' AND process_name = 'Merge_A'`,
	} {
		keysExec(t, src, "a pipeline", stmt)
	}
	kd, kc := keysExport(t, src, "Kd"), keysExport(t, src, "Kc")

	dst := purgetest.DB(t, "keys_reload")
	keysExec(t, dst, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, dst, "the base script", keysBaseScript)
	keysExec(t, dst, "the other client's export", kd)
	keysExec(t, dst, "the client's export", kc)
	want := clientConfigSnapshot(t, src, "Kc")
	if d := diffSnapshots(want, clientConfigSnapshot(t, dst, "Kc")); len(d) > 0 {
		t.Fatalf("the client differs after the first load:\n%s", strings.Join(d, "\n"))
	}
	first := pipelineKeys(t, dst, "Kc")
	if len(first) != 5 {
		t.Fatalf("pipelines after the first load: %v, want 5", first)
	}

	keysExec(t, dst, "the client's export, again", kc)
	if got := pipelineKeys(t, dst, "Kc"); strings.Join(got, "\n") != strings.Join(first, "\n") {
		t.Errorf("a reload changed the pipelines' keys:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(first, "\n"))
	}

	// One of the two identical rows is deleted in the database: the reload
	// inserts it again, and the other keeps its key.
	keysExec(t, dst, "deleting a duplicate", `DELETE FROM jetsapi.pipeline_config
		WHERE key = (SELECT max(key) FROM jetsapi.pipeline_config WHERE client = 'Kc' AND process_name = 'Map_A')`)
	keysExec(t, dst, "the client's export, again", kc)
	got := pipelineKeys(t, dst, "Kc")
	if len(got) != 5 || got[0] != first[0] {
		t.Errorf("after deleting a duplicate and reloading:\n%s\nwant five rows, the first\n%s", strings.Join(got, "\n"), first[0])
	}
	if d := diffSnapshots(want, clientConfigSnapshot(t, dst, "Kc")); len(d) > 0 {
		t.Errorf("the client differs after the reload:\n%s", strings.Join(d, "\n"))
	}

	// The configuration changes where it was exported from: a pipeline is
	// deleted and another's description edited.
	keysExec(t, src, "deleting a pipeline", `DELETE FROM jetsapi.pipeline_config WHERE client = 'Kc' AND description IS NULL`)
	keysExec(t, src, "editing a pipeline", `UPDATE jetsapi.pipeline_config SET description = 'load the files' WHERE client = 'Kc' AND process_name = 'Jets_Loader'`)
	before := map[string]string{}
	for _, r := range pipelineKeys(t, dst, "Kc") {
		key, rest, _ := strings.Cut(r, " ")
		before[rest+"#"+key] = key
	}
	keysExec(t, dst, "the changed export", keysExport(t, src, "Kc"))
	if d := diffSnapshots(clientConfigSnapshot(t, src, "Kc"), clientConfigSnapshot(t, dst, "Kc")); len(d) > 0 {
		t.Errorf("the client differs after loading the changed export:\n%s", strings.Join(d, "\n"))
	}
	kept, added := 0, 0
	for _, r := range pipelineKeys(t, dst, "Kc") {
		key, rest, _ := strings.Cut(r, " ")
		if before[rest+"#"+key] == key {
			kept++
		} else {
			added++
		}
	}
	if kept != 3 || added != 1 {
		t.Errorf("after the changed export %d pipelines kept their keys and %d are new, want 3 and 1:\n%s",
			kept, added, strings.Join(pipelineKeys(t, dst, "Kc"), "\n"))
	}
}

// An export of all clients writes every registered client but JetStore's own,
// and a client whose export is refused does not stop the others: the error
// names it and its reason, and the rest are written.
func TestExportOfAllClientsNamesTheRefusedAndWritesTheRest(t *testing.T) {
	src := keysSourceDb(t, "keys_all_clients")
	clients, err := ExportableClients(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(clients, ","); got != "Kc,Kd" {
		t.Fatalf("the clients to export are %s, want Kc,Kd (not JetStore's own Any and JetsA)", got)
	}
	export := func(client string) error {
		_, err := ExportClientConfig(src, client)
		return err
	}
	saved, err := saveEachClient(src, export)
	if err != nil || strings.Join(saved, ",") != "Kc,Kd" {
		t.Fatalf("exported %v with %v, want Kc and Kd and no error", saved, err)
	}

	keysExec(t, src, "a dangling reference",
		`UPDATE jetsapi.pipeline_config SET merged_process_input_keys = '{99999}' WHERE client = 'Kc' AND process_name = 'Map_A'`)
	saved, err = saveEachClient(src, export)
	if strings.Join(saved, ",") != "Kd" {
		t.Errorf("exported %v, want Kd alone: the refused client must not stop the others", saved)
	}
	if err == nil {
		t.Fatal("no error for a client whose export is refused")
	}
	for _, want := range []string{"exported 1 of 2 clients", "Kc: ", "Map_A", "99999"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
}

// collidingClientScript is a client's script in the format written until
// 2026-11-29, as the installation it comes from holds it: its inputs carry keys
// 320670 and 320671, which another installation's client also holds, and its
// pipeline names them as its main, merged and injected inputs.
func collidingClientScript(client string) string {
	return `
DELETE FROM jetsapi."client_registry" WHERE "client" = '` + client + `';
INSERT INTO jetsapi."client_registry" (client,details) VALUES ('` + client + `', 'a client') ON CONFLICT DO NOTHING;
DELETE FROM jetsapi."process_input" WHERE "client" = '` + client + `';
INSERT INTO jetsapi."process_input" (key,client,org,object_type,table_name,source_type,lookback_periods,entity_rdf_type,key_column,status,user_email) VALUES
  (320670, '` + client + `', 'org1', 'Claim', '` + client + `_org1_Claim', 'file', 0, 'a:Claim', NULL, 'created', 'u@example.com'),
  (320671, '` + client + `', 'org1', 'Member', '` + client + `_org1_Member', 'file', 0, 'a:Member', NULL, 'created', 'u@example.com')
ON CONFLICT DO NOTHING;
SELECT setval(pg_get_serial_sequence('jetsapi.process_input', 'key'), max(key)) FROM jetsapi.process_input;
DELETE FROM jetsapi."pipeline_config" WHERE "client" = '` + client + `';
INSERT INTO jetsapi."pipeline_config" (process_name,client,process_config_key,main_process_input_key,merged_process_input_keys,injected_process_input_keys,main_object_type,main_source_type,description,user_email) VALUES
  ('Merge_A', '` + client + `', 502, 320670, '{320671}', '{320670}', 'Claim', 'file', 'merge', 'u@example.com')
ON CONFLICT DO NOTHING;
`
}

// loadChecked loads a script as update_db does: one statement batch, followed
// in its transaction by the check that no pipeline reads another client's input.
func loadChecked(t *testing.T, pool *pgxpool.Pool, what, script string) error {
	t.Helper()
	check, err := crossclient.LoadCheck(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(context.Background(), script+check)
	return err
}

// Two installations whose clients' process inputs carry the same keys: their
// scripts as they were written until 2026-11-29 cannot both load on one stack
// (the second client's inputs are skipped as conflicts and its pipeline would
// read the first client's, so its load is refused), and their exports, which
// name the inputs by alternate key, load side by side, each pipeline on its own
// client's inputs, and load again unchanged.
func TestExportsOfTwoInstallationsWithCollidingKeysLoadOnOneStack(t *testing.T) {
	sources := map[string]*pgxpool.Pool{}
	exports := map[string]string{}
	for i, client := range []string{"client_a", "client_b"} {
		src := purgetest.DB(t, fmt.Sprintf("collide_src_%d", i))
		t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
		keysExec(t, src, "jets_init_db.sql", keysInitDbScript(t))
		keysExec(t, src, "the base script", keysBaseScript)
		keysExec(t, src, client+"'s script", collidingClientScript(client))
		sources[client] = src
		exports[client] = keysExport(t, src, client)
		if strings.Contains(exports[client], "320670") || strings.Contains(exports[client], "320671") {
			t.Errorf("the export of %s names a process_input key:\n%s", client, exports[client])
		}
	}

	// As they were written: the second is refused, naming the collision.
	old := purgetest.DB(t, "collide_old")
	keysExec(t, old, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, old, "the base script", keysBaseScript)
	if err := loadChecked(t, old, "client_a's script", collidingClientScript("client_a")); err != nil {
		t.Fatalf("client_a's script: %v", err)
	}
	err := loadChecked(t, old, "client_b's script", collidingClientScript("client_b"))
	if err == nil || !strings.Contains(err.Error(), "(process Merge_A, client client_b) reads, as its main input, process_input 320670 of client client_a") {
		t.Errorf("client_b's script, whose keys client_a holds: %v", err)
	}

	// As exported: both load, each pipeline on its own inputs.
	dst := purgetest.DB(t, "collide_dst")
	keysExec(t, dst, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, dst, "the base script", keysBaseScript)
	for _, client := range []string{"client_a", "client_b"} {
		if err := loadChecked(t, dst, client+"'s export", exports[client]); err != nil {
			t.Fatalf("%s's export: %v", client, err)
		}
	}
	check := func(when string) {
		t.Helper()
		if rows, err := crossclient.Find(context.Background(), dst); err != nil || len(rows) != 0 {
			t.Errorf("%s: pipelines reading another client's input: %v (%v)", when, rows, err)
		}
		for client, src := range sources {
			if d := diffSnapshots(clientConfigSnapshot(t, src, client), clientConfigSnapshot(t, dst, client)); len(d) > 0 {
				t.Errorf("%s: %s differs from its installation:\n%s", when, client, strings.Join(d, "\n"))
			}
		}
		var n int
		if err := dst.QueryRow(context.Background(), `SELECT count(*) FROM jetsapi.pipeline_config pc
			JOIN jetsapi.process_input m ON m.key = pc.main_process_input_key AND m.client = pc.client
			JOIN jetsapi.process_input g ON g.key = pc.merged_process_input_keys[1] AND g.client = pc.client
			JOIN jetsapi.process_input j ON j.key = pc.injected_process_input_keys[1] AND j.client = pc.client
			WHERE pc.client IN ('client_a', 'client_b') AND cardinality(pc.merged_process_input_keys) = 1
			  AND cardinality(pc.injected_process_input_keys) = 1`).Scan(&n); err != nil || n != 2 {
			t.Errorf("%s: %d pipelines whose main, merged and injected inputs are their client's, want 2 (%v)", when, n, err)
		}
	}
	check("after the first load")

	// Loading both again changes nothing, keys included.
	inputs, pipelines := inputKeys(t, dst), strings.Join(append(pipelineKeys(t, dst, "client_a"), pipelineKeys(t, dst, "client_b")...), "\n")
	for _, client := range []string{"client_b", "client_a"} {
		if err := loadChecked(t, dst, client+"'s export, again", exports[client]); err != nil {
			t.Fatalf("%s's export, again: %v", client, err)
		}
	}
	if got := inputKeys(t, dst); got != inputs {
		t.Errorf("a second load changed the inputs' keys:\n%s\nwant\n%s", got, inputs)
	}
	if got := strings.Join(append(pipelineKeys(t, dst, "client_a"), pipelineKeys(t, dst, "client_b")...), "\n"); got != pipelines {
		t.Errorf("a second load changed the pipelines' keys:\n%s\nwant\n%s", got, pipelines)
	}
	check("after the second load")
}
