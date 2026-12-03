package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/user"
)

// workspaceOnBranch makes the test workspace a repository with one commit on
// the workspace branch "main", checks out branch, and leaves a change no
// commit carries. The remote is a closed local port, so a push that gets past
// the guard fails at once and reaches no network.
func workspaceOnBranch(t *testing.T, branch string) (*WorkspaceGit, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	wg := newTestWorkspace(t)
	wg.WorkspaceUri = "https://127.0.0.1:1/testws"
	dir := filepath.Join(wg.WorkspacesHome, wg.WorkspaceName)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "client_config.sql"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("v1")
	git("add", "-A")
	git("commit", "-q", "-m", "initial")
	switch branch {
	case "main":
	case "detached":
		git("checkout", "-q", "--detach")
	default:
		git("switch", "-q", "-c", branch)
	}
	write("v2, exported")
	return wg, git
}

var testProfile = &user.GitProfile{Name: "t", Email: "t@example.com", GitHandle: "t", GitToken: "x"}

// Commit & Push on the workspace branch is refused before anything is staged:
// no commit lands on it and the change stays in the tree.
func TestCommitRefusedOnTheWorkspaceBranch(t *testing.T) {
	for _, tc := range []struct{ name, workspaceBranch, activeBranch string }{
		{"the registry's workspace branch", "main", ""},
		{"the deployment's WORKSPACE_BRANCH", "", "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wg, git := workspaceOnBranch(t, "main")
			wg.WorkspaceBranch, wg.ActiveWorkspaceBranch = tc.workspaceBranch, tc.activeBranch
			log, err := wg.CommitLocalWorkspace(testProfile, "export")
			if err == nil || !strings.Contains(err.Error(), "workspace branch 'main'") {
				t.Fatalf("want the refusal, got %v\n%s", err, log)
			}
			if !strings.Contains(log, "Set a feature branch") {
				t.Errorf("the log does not say what to do:\n%s", log)
			}
			if n := git("rev-list", "--count", "HEAD"); n != "1" {
				t.Errorf("a commit landed on the workspace branch: %s commits", n)
			}
			if st := git("status", "--porcelain"); !strings.Contains(st, "client_config.sql") {
				t.Errorf("the change is no longer in the tree: %q", st)
			}
		})
	}
}

// On no branch at all the commit is refused too.
func TestCommitRefusedOnADetachedHead(t *testing.T) {
	wg, git := workspaceOnBranch(t, "detached")
	if _, err := wg.CommitLocalWorkspace(testProfile, "export"); err == nil || !strings.Contains(err.Error(), "detached HEAD") {
		t.Fatalf("want the refusal, got %v", err)
	}
	if n := git("rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("a commit was made: %s commits", n)
	}
}

// On a feature branch the guard lets the commit through: it is made, and the
// push then fails on the closed port, not on the guard.
func TestCommitAllowedOnAFeatureBranch(t *testing.T) {
	wg, git := workspaceOnBranch(t, "feature")
	log, err := wg.CommitLocalWorkspace(testProfile, "export")
	if err != nil && strings.Contains(err.Error(), "refused") {
		t.Fatalf("refused on a feature branch: %v\n%s", err, log)
	}
	if n := git("rev-list", "--count", "feature"); n != "2" {
		t.Errorf("want the commit on the feature branch, got %s commits\n%s", n, log)
	}
	if n := git("rev-list", "--count", "main"); n != "1" {
		t.Errorf("the workspace branch moved: %s commits", n)
	}
}

// Push Only from the workspace branch is refused as well.
func TestPushOnlyRefusedOnTheWorkspaceBranch(t *testing.T) {
	wg, _ := workspaceOnBranch(t, "main")
	if _, err := wg.PushOnlyWorkspace("t", "x"); err == nil || !strings.Contains(err.Error(), "Push Only refused") {
		t.Fatalf("want the refusal, got %v", err)
	}
}

// A feature branch named as the workspace branch is refused where it is set,
// before any git command runs.
func TestUpdateRefusesTheWorkspaceBranchAsFeatureBranch(t *testing.T) {
	wg := newTestWorkspace(t)
	wg.FeatureBranch = wg.WorkspaceBranch
	if _, err := wg.UpdateLocalWorkspace("t", "t@example.com", "t", "x", ""); err == nil ||
		!strings.Contains(err.Error(), "it is the workspace branch") {
		t.Fatalf("want the refusal, got %v", err)
	}
}
