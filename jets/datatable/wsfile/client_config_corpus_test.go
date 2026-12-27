package wsfile

// The export run against workspaces' own scripts: each workspace's base and
// client scripts are loaded as update_db loads them (jets_init_db.sql, the base
// script, then the client scripts in lexical order), jets_init_db.sql and the
// base script run again, as the next release's deployment runs them, every
// client is exported, and the exports are loaded into a new installation, after
// jets_init_db.sql, and compared with the first load row by row, modulo serial
// keys. The test logs counts: of the pipelines reading another client's
// process input as loaded, and of the scripts the load check would refuse on a
// new installation (jets/crossclient); of the rows naming a process by a key no process
// has, before and after the second run of the base script (a base script may
// delete the rows of the processes it removed); of the exports refused for a
// reference to a row that does not exist; and of the rows compared.
//
// Skipped unless JETS_CLIENT_CONFIG_CORPUS names a directory of workspaces,
// each with a process_config/ directory. Point it at copies, never at checked
// out workspaces. JETS_CLIENT_CONFIG_EXPORT_DIR, when set, receives the exports
// and the rows that differ, one directory per workspace. Needs JETS_TEST_DSN;
// run with -count=1. It is reported as skipped, NOT CHECKED, whenever no
// workspace was compared: a test whose every subtest is skipped passes.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/crossclient"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestClientConfigCorpusRoundTrip(t *testing.T) {
	corpus := os.Getenv("JETS_CLIENT_CONFIG_CORPUS")
	if corpus == "" {
		t.Skip("NOT CHECKED: no workspace's scripts were exported and compared, because " +
			"JETS_CLIENT_CONFIG_CORPUS is not set; see the header of this file")
	}
	outDir := os.Getenv("JETS_CLIENT_CONFIG_EXPORT_DIR")
	t.Setenv("JETS_SCHEMA_FILE", filepath.Join(purgetest.JetsDir(), "jets_schema.json"))
	entries, err := os.ReadDir(corpus)
	if err != nil {
		t.Fatal(err)
	}
	found, compared := 0, 0
	for i, e := range entries {
		dir := filepath.Join(corpus, e.Name(), "process_config")
		if _, err := os.Stat(filepath.Join(dir, "base__workspace_init_db.sql")); err != nil {
			continue
		}
		found++
		t.Run(e.Name(), func(t *testing.T) {
			defer func() {
				if !t.Skipped() {
					compared++
				}
			}()
			var wsOut string
			if outDir != "" {
				wsOut = filepath.Join(outDir, e.Name())
				if err := os.MkdirAll(wsOut, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			corpusRoundTrip(t, i, dir, wsOut)
		})
	}
	switch {
	case found == 0:
		t.Skipf("NOT CHECKED: no directory of %s holds process_config/base__workspace_init_db.sql", corpus)
	case compared == 0:
		t.Skipf("NOT CHECKED: %d workspaces found and none compared; each was skipped, for the reason it logs "+
			"(without JETS_TEST_DSN there is no database to load them into)", found)
	}
}

// loadScripts runs jets_init_db.sql, the base script, then the scripts, each
// as one statement batch, and returns the names of those that failed.
func loadScripts(t *testing.T, pool *pgxpool.Pool, base string, scripts []string, read func(string) string) map[string]string {
	t.Helper()
	keysExec(t, pool, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, pool, "the base script", base)
	failed := map[string]string{}
	for _, name := range scripts {
		if _, err := pool.Exec(context.Background(), read(name)); err != nil {
			failed[name] = err.Error()
		}
	}
	return failed
}

func corpusRoundTrip(t *testing.T, i int, dir, outDir string) {
	ctx := context.Background()
	readFile := func(name string) string {
		buf, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(buf)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var scripts []string
	for _, f := range files {
		if !f.IsDir() && f.Name() != "base__workspace_init_db.sql" {
			scripts = append(scripts, f.Name())
		}
	}
	sort.Strings(scripts) // update_db walks the directory in lexical order
	base := readFile("base__workspace_init_db.sql")

	src := purgetest.DB(t, fmt.Sprintf("corpus_src_%d", i))
	failed := loadScripts(t, src, base, scripts, readFile)
	t.Logf("%d client scripts, %d failed to load as they are", len(scripts), len(failed))
	for name, msg := range failed {
		t.Logf("  %s failed to load: %s", name, firstLine(msg))
	}

	processStats(t, src, "as loaded")
	crossClientStats(t, src, "as loaded")

	// The same scripts loaded as update_db loads them since December 2026, the
	// load check after each (crossclient.LoadCheck): the ones it refuses.
	checked := purgetest.DB(t, fmt.Sprintf("corpus_checked_%d", i))
	keysExec(t, checked, "jets_init_db.sql", keysInitDbScript(t))
	keysExec(t, checked, "the base script", base)
	refusedByCheck := 0
	for _, name := range scripts {
		if _, ok := failed[name]; ok {
			continue
		}
		if err := loadChecked(t, checked, name, readFile(name)); err != nil {
			refusedByCheck++
			t.Logf("  %s is refused by the load check: %s", name, firstLine(err.Error()))
		}
	}
	t.Logf("%d client scripts that load as they are are refused by the load check on a new installation", refusedByCheck)
	keysExec(t, src, "jets_init_db.sql, again", keysInitDbScript(t))
	keysExec(t, src, "the base script, again", base)
	processStats(t, src, "after the next deployment")

	var clients []string
	rows, err := src.Query(ctx, `SELECT client FROM jetsapi.client_registry UNION SELECT client FROM jetsapi.process_input
		UNION SELECT client FROM jetsapi.pipeline_config UNION SELECT client FROM jetsapi.source_config ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		clients = append(clients, c)
	}
	rows.Close()

	exports := map[string]string{}
	var exported []string
	refused := 0
	for _, c := range clients {
		script, err := ExportClientConfig(src, c)
		if err != nil {
			refused++
			t.Logf("  the export of a client is refused: %s", firstLine(err.Error()))
			continue
		}
		name := strings.ToLower(c) + "_workspace_init_db.sql"
		exports[name] = script
		exported = append(exported, name)
		if outDir != "" {
			if err := os.WriteFile(filepath.Join(outDir, name), []byte(script), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	sort.Strings(exported)
	t.Logf("%d clients, %d exported, %d refused", len(clients), len(exported), refused)

	dst := purgetest.DB(t, fmt.Sprintf("corpus_dst_%d", i))
	failed = loadScripts(t, dst, base, exported, func(name string) string { return exports[name] })
	if len(failed) > 0 {
		// A script naming another client's input loads after that client's.
		var again []string
		for name := range failed {
			again = append(again, name)
		}
		sort.Strings(again)
		for _, name := range again {
			if _, err := dst.Exec(ctx, exports[name]); err == nil {
				t.Logf("  %s loaded only after the scripts after it: %s", name, firstLine(failed[name]))
				delete(failed, name)
			}
		}
	}
	for name, msg := range failed {
		t.Errorf("  the export %s does not load: %s", name, firstLine(msg))
	}

	// Loading every export again keeps every pipeline's and every input's key.
	keysBefore := corpusKeys(t, dst)
	for _, name := range exported {
		if _, err := dst.Exec(ctx, exports[name]); err != nil {
			t.Errorf("  the export %s does not load a second time: %s", name, firstLine(err.Error()))
		}
	}
	keysAfter := corpusKeys(t, dst)
	changed := 0
	for table, keys := range keysBefore {
		if strings.Join(keys, ",") != strings.Join(keysAfter[table], ",") {
			changed++
			t.Errorf("  a second load of every export changed the keys of %s: %d rows before, %d after",
				table, len(keys), len(keysAfter[table]))
		}
	}
	t.Logf("a second load of every export: %d pipeline and %d input keys, %d tables whose keys changed",
		len(keysBefore["pipeline_config"]), len(keysBefore["process_input"]), changed)

	var diffs []string
	counts := map[string]int{}
	for _, c := range clients {
		want := clientConfigSnapshot(t, src, c)
		for table, r := range want {
			counts[table] += len(r)
		}
		if _, ok := exports[strings.ToLower(c)+"_workspace_init_db.sql"]; !ok {
			continue
		}
		for _, d := range diffSnapshots(want, clientConfigSnapshot(t, dst, c)) {
			diffs = append(diffs, c+": "+d)
		}
	}
	tables := make([]string, 0, len(counts))
	for table := range counts {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	var summary []string
	for _, table := range tables {
		summary = append(summary, fmt.Sprintf("%s %d", table, counts[table]))
	}
	t.Logf("rows compared: %s", strings.Join(summary, ", "))
	var refs, dangling int
	if err := src.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE true),
		count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM jetsapi.process_input pi WHERE pi.key = r.k))
		FROM (SELECT main_process_input_key k FROM jetsapi.pipeline_config
		      UNION ALL SELECT unnest(merged_process_input_keys) FROM jetsapi.pipeline_config
		      UNION ALL SELECT unnest(injected_process_input_keys) FROM jetsapi.pipeline_config) r`).Scan(&refs, &dangling); err != nil {
		t.Fatal(err)
	}
	t.Logf("pipeline references to process inputs in the first load: %d, %d naming no input", refs, dangling)
	if outDir != "" {
		if err := os.WriteFile(filepath.Join(outDir, "differences.txt"), []byte(strings.Join(diffs, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if len(diffs) > 0 {
		t.Errorf("%d rows differ after the round trip", len(diffs))
	}
}

// crossClientStats logs the pipelines that read a process input of another
// client (jets/crossclient), each one.
func crossClientStats(t *testing.T, pool *pgxpool.Pool, state string) {
	t.Helper()
	rows, err := crossclient.Find(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d inputs of pipelines are another client's", state, len(rows))
	for _, r := range rows {
		t.Logf("  %s", r)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// processStats counts the rows naming a process by key and by name, and how the
// two agree.
func processStats(t *testing.T, pool *pgxpool.Pool, state string) {
	t.Helper()
	for _, table := range []string{"pipeline_config", "rule_configv2", "rule_config"} {
		var n, keyMissing, nameMissing, disagree int
		if err := pool.QueryRow(context.Background(), fmt.Sprintf(`SELECT count(*),
			count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM jetsapi.process_config p WHERE p.key = t.process_config_key)),
			count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM jetsapi.process_config p WHERE p.process_name = t.process_name)),
			count(*) FILTER (WHERE EXISTS (SELECT 1 FROM jetsapi.process_config p WHERE p.key = t.process_config_key AND p.process_name <> t.process_name))
			FROM jetsapi.%s t`, table)).Scan(&n, &keyMissing, &nameMissing, &disagree); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s, %s: %d rows, %d whose process key names no process, %d whose process name names none, %d whose key names another process",
			state, table, n, keyMissing, nameMissing, disagree)
	}
}

// corpusKeys is the keys of every pipeline_config and process_input row, each
// with its client, sorted.
func corpusKeys(t *testing.T, pool *pgxpool.Pool) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range []string{"pipeline_config", "process_input"} {
		rows, err := pool.Query(context.Background(),
			fmt.Sprintf(`SELECT client || '=' || key FROM jetsapi.%s ORDER BY client, key`, table))
		if err != nil {
			t.Fatal(err)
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
	}
	return out
}
