package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/datatable/wsfile"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
)

// An override of a page of the workspace guide, or of its settings file, or of
// the workspace's root README (since 2026-11-14), or of a runbook or its SQL
// (since 2026-11-27), does not make the apiserver's start-up compile the
// workspace; every other override still does, including one whose path only
// names docs/ or runbooks/ on the way elsewhere, and another README.
func TestOnlyUncompiledFilesAreExemptFromTheCompile(t *testing.T) {
	for fileName, want := range map[string]bool{
		"runbooks/counts.rb.json":              false,
		"runbooks/counts/01_counts.sql":        false,
		"runbooks/README.md":                   false,
		"runbooks/../jet_rules/main_rules.jr":  true,
		"myrunbooks/counts.rb.json":            true,
		"user_flows/flow.uf.json":              true,
		"table_configs/table.tc.json":          true,
		"provenance/claim.pv.json":             true,
		"pipes_config/loader.pc.json":          true,
		"README.md":                            false,
		"readme.md":                            false,
		"./README.md":                          false,
		"CHANGES.md":                           true,
		"jet_rules/README.md":                  true,
		"docs/index.md":                        false,
		"docs/customisation/observe.md":        false,
		"docs/index.mdx":                       false,
		"docs/workspace_docs.json":             false,
		"docs/images/diagram.png":              false,
		"jet_rules/main_rules.jr":              true,
		"data_model/classes.jr":                true,
		"lookups/codes.csv":                    true,
		"pipes_config/README.md":               true,
		"pipes_config/docs/notes.md":           true,
		"docs/../jet_rules/main_rules.jr":      true,
		"mydocs/index.md":                      true,
		"workspace_control.json":               true,
		"reports/report.json":                  true,
		"process_config/workspace_init_db.sql": true,
		"docs\\..\\lookups\\codes.csv":         true,
		"docs\\customisation\\observe.md":      false,
		"./docs/customisation/observe.md":      false,
	} {
		if got := overrideRequiresCompile(fileName); got != want {
			t.Errorf("overrideRequiresCompile(%q) = %v, want %v", fileName, got, want)
		}
	}
}

// An override of a document JetStore has retired is not written back at a
// start: the install deleted the document, and the override would restore it.
// Every other override is applied, and the retired one's row is kept. Needs
// JETS_TEST_DSN (workspaceChangesPool, upload_workspace_assets_test.go).
func TestSyncDoesNotRestoreARetiredDocument(t *testing.T) {
	pool := workspaceChangesPool(t)
	home := t.TempDir()
	t.Setenv("WORKSPACES_HOME", home)
	savedHome, savedDev := workspaceHome, devMode
	workspaceHome, devMode = home, false
	t.Cleanup(func() { workspaceHome, devMode = savedHome, savedDev })

	const ws = "sync_ws"
	retired := workspace_assets.RetiredAssets[0]
	retiredFile := retired.Dir + "/" + retired.Name
	for _, name := range []string{retiredFile, "table_configs/kept.tc.json"} {
		fo := dbutils.FileDbObject{WorkspaceName: ws, FileName: name,
			ContentType: strings.SplitN(name, "/", 2)[0], UserEmail: "ke@example.com"}
		if _, err := fo.WriteObject(pool, []byte(`{"edited": true}`)); err != nil {
			t.Fatal(err)
		}
	}
	compile, err := SyncWorkspaceFiles(pool, ws, "", true, true)
	if err != nil {
		t.Fatalf("SyncWorkspaceFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ws, retiredFile)); !os.IsNotExist(err) {
		t.Errorf("the retired document %s was written back (stat: %v)", retiredFile, err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ws, "table_configs", "kept.tc.json")); err != nil || string(b) != `{"edited": true}` {
		t.Errorf("the other override was not applied: %q %v", b, err)
	}
	if !compile {
		t.Error("the applied override requires a compile, and the sync reported none")
	}
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jetsapi.workspace_changes WHERE file_name = $1`, retiredFile).Scan(&n); err != nil || n != 1 {
		t.Errorf("the retired document's row: %d rows, %v; want it kept", n, err)
	}
}

// An override of a file an asset package has retired is not written back
// either (2026-12-03): the package's manifest records the retirement, and the
// sync reads it. An override of a file the package still ships is applied,
// and JetStore's retired paths are skipped as before. Needs JETS_TEST_DSN.
func TestSyncDoesNotRestoreAPackageRetiredFile(t *testing.T) {
	pool := workspaceChangesPool(t)
	home := t.TempDir()
	t.Setenv("WORKSPACES_HOME", home)
	savedHome, savedDev := workspaceHome, devMode
	workspaceHome, devMode = home, false
	t.Cleanup(func() { workspaceHome, devMode = savedHome, savedDev })

	const ws = "sync_pkg_ws"
	const (
		pkgRetired = "user_flows/example/dropped.uf.json"
		pkgShipped = "user_flows/example/kept.uf.json"
	)
	manifest := `{"package": "example_pkg", "version": "2.0.0",
		"assets": {"` + pkgShipped + `": "0123abcd"},
		"retired": ["` + pkgRetired + `"]}`
	mp := filepath.Join(home, ws, filepath.FromSlash(workspace_assets.PackageManifestPath("example_pkg")))
	if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mp, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	jsRetired := workspace_assets.RetiredAssets[0]
	jsRetiredFile := jsRetired.Dir + "/" + jsRetired.Name
	for _, name := range []string{pkgRetired, pkgShipped, jsRetiredFile} {
		fo := dbutils.FileDbObject{WorkspaceName: ws, FileName: name,
			ContentType: strings.SplitN(name, "/", 2)[0], UserEmail: "ke@example.com"}
		if _, err := fo.WriteObject(pool, []byte(`{"edited": true}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SyncWorkspaceFiles(pool, ws, "", true, true); err != nil {
		t.Fatalf("SyncWorkspaceFiles: %v", err)
	}
	for _, name := range []string{pkgRetired, jsRetiredFile} {
		if _, err := os.Stat(filepath.Join(home, ws, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Errorf("the retired file %s was written back (stat: %v)", name, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(home, ws, filepath.FromSlash(pkgShipped))); err != nil || string(b) != `{"edited": true}` {
		t.Errorf("the override of the package's current file was not applied: %q %v", b, err)
	}
}

func TestIsRetiredNamesOnlyRetiredPaths(t *testing.T) {
	r := workspace_assets.RetiredAssets[0]
	for name, want := range map[string]bool{
		r.Dir + "/" + r.Name:         true,
		"./" + r.Dir + "/" + r.Name:  true,
		r.Name:                       false,
		"other/" + r.Name:            false,
		r.Dir + "/kept_" + r.Name:    false,
		"table_configs/kept.tc.json": false,
	} {
		if got := workspace_assets.IsRetired(name); got != want {
			t.Errorf("IsRetired(%q) = %v, want %v", name, got, want)
		}
	}
}

// A row recording a file deleted in the IDE (wsfile.DeletedStatus, since
// release 4.1.26) removes the file at a start instead of writing it back, and a
// deletion that changes what a compile reads requires one; a deletion of a file
// that is not there (the image does not carry it) is nothing to do. Until then
// a delete was an empty override, and the start wrote the file back empty.
// Needs JETS_TEST_DSN.
func TestSyncRemovesAFileDeletedInTheIde(t *testing.T) {
	for _, c := range []struct {
		name, file   string
		onDisk       bool
		wantsCompile bool
	}{
		{"a rule file", "jet_rules/main.jr", true, true},
		{"a page of the workspace guide", "docs/guide/intro.md", true, false},
		{"a file the image does not carry", "jet_rules/gone.jr", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			pool := workspaceChangesPool(t)
			home := t.TempDir()
			t.Setenv("WORKSPACES_HOME", home)
			savedHome, savedDev := workspaceHome, devMode
			workspaceHome, devMode = home, false
			t.Cleanup(func() { workspaceHome, devMode = savedHome, savedDev })

			const ws = "sync_ws"
			local := filepath.Join(home, ws, filepath.FromSlash(c.file))
			if err := os.MkdirAll(filepath.Dir(local), 0755); err != nil {
				t.Fatal(err)
			}
			if c.onDisk {
				// The image's copy, put back by the start before the sync.
				if err := os.WriteFile(local, []byte("from the image"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			fo := dbutils.FileDbObject{WorkspaceName: ws, FileName: c.file,
				ContentType: strings.SplitN(c.file, "/", 2)[0], Status: wsfile.DeletedStatus, UserEmail: "ke@example.com"}
			if _, err := fo.WriteObject(pool, []byte("last content")); err != nil {
				t.Fatal(err)
			}
			compile, err := SyncWorkspaceFiles(pool, ws, "", true, true)
			if err != nil {
				t.Fatalf("SyncWorkspaceFiles: %v", err)
			}
			if _, err := os.Stat(local); !os.IsNotExist(err) {
				t.Errorf("stat after the sync: %v, want the file removed", err)
			}
			if compile != c.wantsCompile {
				t.Errorf("compile required %v, want %v", compile, c.wantsCompile)
			}
		})
	}
}
