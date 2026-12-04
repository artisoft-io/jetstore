package main

// The base init runs the installed asset packages' registry scripts
// (2026-12-03): InitializeBaseJetsapiDb, packageInitScripts.
//
// The database tests skip unless JETS_TEST_DSN names a PostgreSQL to write to
// (see migrate_db_integration_test.go); they create and drop a schema of their
// own. Run with -count=1.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
	"github.com/jackc/pgx/v5/pgxpool"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeManifest records assets for the package name as an install would, with
// placeholder hashes: packageInitScripts reads which paths are recorded, not
// their hashes.
func writeManifest(t *testing.T, ws, name string, assets ...string) {
	t.Helper()
	m := map[string]any{"package": name, "version": "1.0.0", "assets": map[string]string{}}
	for _, a := range assets {
		m["assets"].(map[string]string)[a] = "0123abcd"
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, ws, map[string]string{workspace_assets.PackageManifestPath(name): string(b)})
}

func TestPackageInitScriptsOrderAndScope(t *testing.T) {
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{
		"process_config/base__workspace_init_db.sql":     "-- the workspace's",
		"process_config/client_a_workspace_init_db.sql":  "-- a client's, in no manifest",
		"process_config/zeta_pkg_workspace_init_db.sql":  "-- jets-package-asset",
		"process_config/alpha_pkg_workspace_init_db.sql": "-- jets-package-asset",
		"process_config/alpha_pkg/more.sql":              "-- jets-package-asset",
		"process_config/alpha_pkg/notes.csv":             "not a script",
	})
	writeManifest(t, ws, "zeta_pkg", "process_config/zeta_pkg_workspace_init_db.sql", "jet_rules/zeta.jr")
	writeManifest(t, ws, "alpha_pkg",
		"process_config/alpha_pkg_workspace_init_db.sql",
		"process_config/alpha_pkg/more.sql",
		"process_config/alpha_pkg/notes.csv",
		// Recorded and not on disk: skipped, not an error.
		"process_config/alpha_pkg/gone.sql",
		// A package may not displace the workspace's base script from the base init.
		"process_config/base__workspace_init_db.sql",
	)
	got, err := packageInitScripts(ws)
	if err != nil {
		t.Fatal(err)
	}
	want := []packageScript{
		{pkg: "alpha_pkg", path: "alpha_pkg/more.sql"},
		{pkg: "alpha_pkg", path: "alpha_pkg_workspace_init_db.sql"},
		{pkg: "zeta_pkg", path: "zeta_pkg_workspace_init_db.sql"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("packageInitScripts = %+v, want %+v", got, want)
	}
}

func TestPackageInitScriptsWithNoPackage(t *testing.T) {
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{
		"process_config/base__workspace_init_db.sql":    "-- the workspace's",
		"process_config/client_a_workspace_init_db.sql": "-- a client's",
	})
	got, err := packageInitScripts(ws)
	if err != nil || len(got) != 0 {
		t.Errorf("a workspace with no package: %+v, %v; want none", got, err)
	}
}

// --- against PostgreSQL ---

const pkgInitSchema = "pkginit_test"

func pkgInitPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("JETS_TEST_DSN")
	if dsn == "" {
		t.Skip("JETS_TEST_DSN is not set; see migrate_db_integration_test.go")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+pkgInitSchema+` CASCADE;
		CREATE SCHEMA `+pkgInitSchema+`;
		CREATE TABLE `+pkgInitSchema+`.registry (object_type text PRIMARY KEY, detail text);
		CREATE TABLE `+pkgInitSchema+`.runs (n serial, script text)`); err != nil {
		t.Fatalf("preparing schema: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+pkgInitSchema+" CASCADE")
	})
	return pool
}

// registryScript is a registry script as a package or a client writes one:
// delete its rows, insert them again, and record that it ran.
func registryScript(token, name string, rows ...string) string {
	var b strings.Builder
	if token != "" {
		b.WriteString("-- " + token + "\n")
	}
	b.WriteString("INSERT INTO " + pkgInitSchema + ".runs (script) VALUES ('" + name + "');\n")
	for _, r := range rows {
		b.WriteString("DELETE FROM " + pkgInitSchema + ".registry WHERE object_type = '" + r + "';\n")
		b.WriteString("INSERT INTO " + pkgInitSchema + ".registry VALUES ('" + r + "', '" + name + "');\n")
	}
	return b.String()
}

// pkgWorkspace is a workspace taking example_pkg, installed by
// workspace_assets.Install from a package directory, with a base script and a
// client script of its own. It returns its process_config/ directory.
func pkgWorkspace(t *testing.T) string {
	t.Helper()
	pkgs := t.TempDir()
	writeFiles(t, filepath.Join(pkgs, "example_pkg"), map[string]string{
		workspace_assets.PackageDescriptorName: `{"name": "example_pkg", "version": "1.0.0"}`,
		"process_config/example_pkg_workspace_init_db.sql": registryScript(workspace_assets.PackageOwnershipToken,
			"example_pkg", "pkg_type_a", "pkg_type_b"),
	})
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{
		"workspace_control.json": `{"workspace_name": "a_ws", "rule_sets": [], "rule_sequences": [],
			"asset_packages": [{"name": "example_pkg", "version": "1.0.0"}]}`,
		"process_config/base__workspace_init_db.sql":    registryScript("", "base", "base_type"),
		"process_config/client_a_workspace_init_db.sql": registryScript("", "client_a", "client_type"),
	})
	if _, err := workspace_assets.Install(ws, workspace_assets.Options{PackagesDir: pkgs}); err != nil {
		t.Fatalf("installing example_pkg: %v", err)
	}
	return filepath.Join(ws, "process_config")
}

func runsOf(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT script FROM `+pkgInitSchema+`.runs ORDER BY n`)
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

func registryOf(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT object_type, detail FROM `+pkgInitSchema+`.registry`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	return out
}

func noJetsInitScript(t *testing.T) {
	t.Helper()
	saved := jetsDbInitScriptPath
	jetsDbInitScriptPath = ""
	t.Cleanup(func() { jetsDbInitScriptPath = saved })
}

func TestBaseInitLoadsAnInstalledPackagesRegistry(t *testing.T) {
	pool := pkgInitPool(t)
	noJetsInitScript(t)
	initPath := pkgWorkspace(t)

	loaded, err := InitializeBaseJetsapiDb(pool, pool, &initPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, map[string]bool{"example_pkg_workspace_init_db.sql": true}) {
		t.Errorf("loaded = %v", loaded)
	}
	if got := runsOf(t, pool); !reflect.DeepEqual(got, []string{"base", "example_pkg"}) {
		t.Errorf("scripts run: %v, want the base script and then the package's", got)
	}
	want := map[string]string{"base_type": "base", "pkg_type_a": "example_pkg", "pkg_type_b": "example_pkg"}
	if got := registryOf(t, pool); !reflect.DeepEqual(got, want) {
		t.Errorf("registry after the first base init: %v, want %v", got, want)
	}

	// A registry edited and deleted since, as a hand-loaded older registry
	// leaves it: the next base init (a compile) restores the package's rows.
	if _, err := pool.Exec(context.Background(), `UPDATE `+pkgInitSchema+`.registry SET detail = 'edited' WHERE object_type = 'pkg_type_a';
		DELETE FROM `+pkgInitSchema+`.registry WHERE object_type = 'pkg_type_b'`); err != nil {
		t.Fatal(err)
	}
	if _, err := InitializeBaseJetsapiDb(pool, pool, &initPath); err != nil {
		t.Fatal(err)
	}
	if got := registryOf(t, pool); !reflect.DeepEqual(got, want) {
		t.Errorf("registry after the second base init: %v, want %v", got, want)
	}
}

func TestBaseInitWithNoPackageLoadsTheBaseScriptOnly(t *testing.T) {
	pool := pkgInitPool(t)
	noJetsInitScript(t)
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{
		"process_config/base__workspace_init_db.sql":    registryScript("", "base", "base_type"),
		"process_config/client_a_workspace_init_db.sql": registryScript("", "client_a", "client_type"),
	})
	initPath := filepath.Join(ws, "process_config")
	loaded, err := InitializeBaseJetsapiDb(pool, pool, &initPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 0 {
		t.Errorf("loaded = %v, want none", loaded)
	}
	if got := runsOf(t, pool); !reflect.DeepEqual(got, []string{"base"}) {
		t.Errorf("scripts run: %v, want the base script alone", got)
	}
}

// -initBaseWorkspaceDb -initWorkspaceDb (a reset) and -initBaseWorkspaceDb
// -clients example_pkg run the package's script once.
func TestClientScriptsSkipWhatTheBaseInitLoaded(t *testing.T) {
	for name, clientRun := range map[string]func(string, map[string]bool, *pgxpool.Pool) error{
		"initWorkspaceDb": func(p string, skip map[string]bool, pool *pgxpool.Pool) error {
			return InitializeJetsapiDb(pool, &p, skip)
		},
		"clients": func(p string, skip map[string]bool, pool *pgxpool.Pool) error {
			c := "example_pkg,client_a"
			return InitializeJetsapiDb4Clients(pool, &p, &c, skip)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pool := pkgInitPool(t)
			noJetsInitScript(t)
			initPath := pkgWorkspace(t)
			loaded, err := InitializeBaseJetsapiDb(pool, pool, &initPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := clientRun(initPath, loaded, pool); err != nil {
				t.Fatal(err)
			}
			if got := runsOf(t, pool); !reflect.DeepEqual(got, []string{"base", "example_pkg", "client_a"}) {
				t.Errorf("scripts run: %v, want each once", got)
			}
		})
	}
}

// -initWorkspaceDb alone still runs a package's script, as it did before.
func TestInitWorkspaceDbAloneStillRunsAPackagesScript(t *testing.T) {
	pool := pkgInitPool(t)
	initPath := pkgWorkspace(t)
	if err := InitializeJetsapiDb(pool, &initPath, nil); err != nil {
		t.Fatal(err)
	}
	if got := runsOf(t, pool); !reflect.DeepEqual(got, []string{"client_a", "example_pkg"}) {
		t.Errorf("scripts run: %v", got)
	}
}
