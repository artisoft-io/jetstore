package workspace

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// A compute-pipes node only reads its workspace, so on a Lambda the image's copy
// is read in place through a link rather than copied into /tmp (JM-692).
func TestLinkedSeedReadsTheImageInPlace(t *testing.T) {
	dir := t.TempDir()
	repo, home := filepath.Join(dir, "workspaces"), filepath.Join(dir, "tmp", "workspaces")
	seedRepo(t, repo, "jets_ws")
	withEnv(t, home, "jets_ws", repo)

	if err := ensureLocalRepoLinked(computePipesSeedSkips...); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(home, "jets_ws")
	info, err := os.Lstat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is not a link: %v", dest, info.Mode())
	}
	got, err := os.ReadFile(filepath.Join(dest, "build", "classes.json"))
	if err != nil || string(got) != `{"classes":[]}` {
		t.Fatalf("reading through the link: %q, %v", got, err)
	}
	// A second call, as on a warm invocation, finds it there and does nothing.
	if err := ensureLocalRepoLinked(computePipesSeedSkips...); err != nil {
		t.Fatal(err)
	}
}

// The property the link depends on: the compiled databases are opened
// read-only, and a read-only open of a rollback-journal database works through
// a link into a tree nobody can write, which is what a Lambda image is.
func TestLinkedSeedOpensSQLiteReadOnlyInATreeNobodyCanWrite(t *testing.T) {
	dir := t.TempDir()
	repo, home := filepath.Join(dir, "workspaces"), filepath.Join(dir, "tmp", "workspaces")
	seedRepo(t, repo, "jets_ws")
	ws := filepath.Join(repo, "jets_ws")
	dbPath := filepath.Join(ws, "lookup.db")
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"CREATE TABLE t (v TEXT)", "INSERT INTO t VALUES ('x')"} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	// Read-only, as the image is. Restored so that TempDir can clean up.
	for _, p := range []struct {
		path string
		mode os.FileMode
	}{{dbPath, 0o444}, {ws, 0o555}, {repo, 0o555}} {
		if err := os.Chmod(p.path, p.mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		os.Chmod(repo, 0o755)
		os.Chmod(ws, 0o755)
	})
	withEnv(t, home, "jets_ws", repo)
	if err := ensureLocalRepoLinked(computePipesSeedSkips...); err != nil {
		t.Fatal(err)
	}

	ro, err := sql.Open("sqlite", "file:"+filepath.Join(home, "jets_ws", "lookup.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var v string
	if err := ro.QueryRow("SELECT v FROM t").Scan(&v); err != nil || v != "x" {
		t.Fatalf("read-only query through the link: %q, %v", v, err)
	}
	entries, err := os.ReadDir(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "build" && e.Name() != "lookup.db" {
			t.Errorf("the read left %s beside the database", e.Name())
		}
	}
}

// A newer workspace is fetched into WORKSPACES_HOME, so before anything writes
// the link becomes the copy it stood in for, with the same entries left out, and
// the image's tree is left alone.
func TestMaterialiseReplacesTheLinkWithACopy(t *testing.T) {
	dir := t.TempDir()
	repo, home := filepath.Join(dir, "workspaces"), filepath.Join(dir, "tmp", "workspaces")
	seedRepo(t, repo, "jets_ws")
	for _, rel := range []string{"lookups/codes.csv", "test_data/claims.csv", ".git/HEAD", "pipes_config/p.pc.json"} {
		p := filepath.Join(repo, "jets_ws", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	withEnv(t, home, "jets_ws", repo)
	if err := ensureLocalRepoLinked(computePipesSeedSkips...); err != nil {
		t.Fatal(err)
	}

	// Another workspace's write does not touch this link.
	if err := materialiseLinkedSeed("other_ws"); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(home, "jets_ws")
	if info, _ := os.Lstat(dest); info.Mode()&fs.ModeSymlink == 0 {
		t.Fatal("a write to another workspace replaced the link")
	}

	if err := materialiseLinkedSeed("jets_ws"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is still not a directory: %v", dest, info.Mode())
	}
	for _, kept := range []string{"build/classes.json", "lookup.db", "pipes_config/p.pc.json"} {
		if _, err := os.Stat(filepath.Join(dest, kept)); err != nil {
			t.Errorf("%s should have been copied: %v", kept, err)
		}
	}
	for _, gone := range computePipesSeedSkips {
		if _, err := os.Stat(filepath.Join(dest, gone)); !os.IsNotExist(err) {
			t.Errorf("%s should have been left out, got err=%v", gone, err)
		}
	}
	// What is written now lands in the copy, not in the image.
	if err := os.WriteFile(filepath.Join(dest, "build", "classes.json"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(repo, "jets_ws", "build", "classes.json"))
	if string(got) != `{"classes":[]}` {
		t.Errorf("a write after materialising reached the image's tree: %q", got)
	}
	// And once only.
	if linkedSeed != nil {
		t.Error("the link is still recorded after being replaced")
	}
	if err := materialiseLinkedSeed("jets_ws"); err != nil {
		t.Fatal(err)
	}
}

// Nothing to replace where nothing was linked: every container, and a Lambda
// that fetched instead.
func TestMaterialiseIsANoOpWithoutALink(t *testing.T) {
	dir := t.TempDir()
	repo, home := filepath.Join(dir, "workspaces"), filepath.Join(dir, "tmp", "workspaces")
	seedRepo(t, repo, "jets_ws")
	withEnv(t, home, "jets_ws", repo)
	if err := ensureLocalRepoSeeded(); err != nil {
		t.Fatal(err)
	}
	if err := materialiseLinkedSeed("jets_ws"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(filepath.Join(home, "jets_ws")); !info.IsDir() {
		t.Error("a copied seed was disturbed")
	}
}
