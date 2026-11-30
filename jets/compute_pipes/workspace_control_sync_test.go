package compute_pipes

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A warm process reads the workspace control of the workspace it last synced:
// a sync that brings new workspace files clears what was cached from the old
// ones, on the start's path as on the coordinator's. Until 2026-11-29 only the
// coordinator cleared the cache, so a start in a warm process read the control
// it had cached before the sync.
func TestASyncClearsTheCachedWorkspaceControl(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "ws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeControl := func(ruleSet string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "workspace_control.json"),
			[]byte(`{"rule_sets": ["`+ruleSet+`"]}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	savedHome, savedPrefix, savedSync := workspaceHome, wsPrefix, syncWorkspaceFiles
	workspaceHome, wsPrefix = home, "ws"
	t.Cleanup(func() {
		workspaceHome, wsPrefix, syncWorkspaceFiles = savedHome, savedPrefix, savedSync
		ClearJetrulesCaches()
	})
	ClearJetrulesCaches()

	writeControl("jet_rules/old_main.jr")
	if wc, err := GetWorkspaceControl(); err != nil || wc.RuleSets[0] != "jet_rules/old_main.jr" {
		t.Fatalf("first read: %v, %v", wc, err)
	}

	// The sync finds the workspace unchanged: the cache stands.
	syncWorkspaceFiles = func(*pgxpool.Pool) (bool, error) { return false, nil }
	if _, err := syncComputePipesWorkspace(nil); err != nil {
		t.Fatal(err)
	}
	if wc, _ := GetWorkspaceControl(); wc.RuleSets[0] != "jet_rules/old_main.jr" {
		t.Errorf("after a sync that changed nothing: %v", wc.RuleSets)
	}

	// The sync brings a new version of the workspace.
	syncWorkspaceFiles = func(*pgxpool.Pool) (bool, error) {
		writeControl("jet_rules/new_main.jr")
		return true, nil
	}
	if _, err := syncComputePipesWorkspace(nil); err != nil {
		t.Fatal(err)
	}
	wc, err := GetWorkspaceControl()
	if err != nil || wc.RuleSets[0] != "jet_rules/new_main.jr" {
		t.Errorf("after a sync: read %v, %v, want the synced control", wc, err)
	}
}
