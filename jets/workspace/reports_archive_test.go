package workspace

// An absent reports/ means no reports (2026-12-03): the compile writes an empty
// reports.tgz instead of failing with `lstat …/reports`.

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/run_reports/tarextract"
)

func TestReportsArchivePaths(t *testing.T) {
	home := t.TempDir()
	if got := reportsArchivePaths(home, "ws"); len(got) != 0 {
		t.Errorf("a workspace with no reports/ lists %v; CreateTarGz would fail on it", got)
	}
	if err := os.MkdirAll(filepath.Join(home, "ws"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ws", "reports"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := reportsArchivePaths(home, "ws"); len(got) != 0 {
		t.Errorf("a plain file named reports is listed as a directory: %v", got)
	}
	if err := os.Remove(filepath.Join(home, "ws", "reports")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "ws", "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := reportsArchivePaths(home, "ws"); len(got) != 1 || !strings.HasSuffix(got[0], "/ws/reports/") {
		t.Errorf("a workspace with reports/ lists %v", got)
	}
}

// tgzEntries lists the names in a .tgz, failing the test when it is not one.
func tgzEntries(t *testing.T, p string) []string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("%s is not gzip: %v", p, err)
	}
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("%s is not a tar archive: %v", p, err)
		}
		names = append(names, h.Name)
	}
}

func TestAnEmptyReportsArchiveIsAValidArchive(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(t.TempDir(), "reports.tgz")
	if err := tarextract.CreateTarGz(root, reportsArchivePaths(root, "absent"), out); err != nil {
		t.Fatalf("CreateTarGz with no reports/: %v", err)
	}
	if names := tgzEntries(t, out); len(names) != 0 {
		t.Errorf("the archive of no reports holds %v", names)
	}
	archive, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if err := tarextract.ExtractTarGz(archive, t.TempDir()); err != nil {
		t.Errorf("the report runner's extraction fails on it: %v", err)
	}
}

// The whole compile, on a copy of jets/jetrules/test_ws with its reports/
// removed. Run in a child process because the compile reads WORKSPACES_HOME
// and WORKSPACE at package initialisation (TestCompileRecordsUnitTestsAndIsNotFailedByAnInvalidOne).
func TestCompileWithNoReportsDirectory(t *testing.T) {
	if os.Getenv("NO_REPORTS_CHILD") == "1" {
		ctl, err := rete.LoadWorkspaceControl(filepath.Join(workspaceHome, "test_ws", "workspace_control.json"))
		if err != nil {
			t.Fatal(err)
		}
		ctl.WorkspaceName = "test_ws"
		log, err := compileWorkspaceV2(nil, ctl, "no_reports")
		if err != nil {
			t.Fatalf("compile failed: %v\n%s", err, log)
		}
		if !strings.Contains(log, "no reports/ directory") {
			t.Fatalf("the compile log does not say the reports archive is empty:\n%s", log)
		}
		return
	}
	home := t.TempDir()
	ws := filepath.Join(home, "test_ws")
	if out, err := exec.Command("cp", "-r", "../jetrules/test_ws", ws).CombinedOutput(); err != nil {
		t.Fatalf("copying test_ws: %v\n%s", err, out)
	}
	_ = os.Remove(filepath.Join(ws, "workspace.db"))
	if err := os.RemoveAll(filepath.Join(ws, "reports")); err != nil {
		t.Fatal(err)
	}
	schema, err := filepath.Abs("../workspace_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCompileWithNoReportsDirectory$", "-test.count=1")
	cmd.Env = append(os.Environ(), "NO_REPORTS_CHILD=1", "WORKSPACES_HOME="+home, "WORKSPACE=test_ws",
		"JETS_WORKSPACE_DB_SCHEMA_SCRIPT="+schema)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child compile: %v\n%s", err, out)
	}
	if names := tgzEntries(t, filepath.Join(ws, "reports.tgz")); len(names) != 0 {
		t.Errorf("reports.tgz of a workspace with no reports/ holds %v", names)
	}
	if _, err := os.Stat(filepath.Join(ws, "build", "tables.json")); err != nil {
		t.Errorf("the compile did not run to its end: %v", err)
	}
}
