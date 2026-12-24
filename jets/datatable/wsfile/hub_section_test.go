package wsfile

// The `hub` section: the runbooks a hub may request of this stack,
// hub/allowed_requests.json, listed on a spoke only (Section.Shown, IsSpoke).

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// unsetHubSettings unsets every hub setting for the test, whatever the
// environment running it sets.
func unsetHubSettings(t *testing.T) {
	t.Helper()
	for _, name := range append(transport.SpokeSettingNames(), transport.HubSettingNames()...) {
		t.Setenv(name, "")
	}
}

// hubWorkspace is a workspace holding an allowed list and a runbook.
func hubWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"hub/allowed_requests.json":     `{"runbooks": ["health"]}`,
		"hub/notes.txt":                 "x",
		"runbooks/health.rb.json":       `{}`,
		"runbooks/health/count.sql":     "SELECT 1",
		"pipes_config/a.pc.json":        `{}`,
		"workspace_control.json":        `{}`,
		"compile_workspace.sh":          "",
		"reports/allowed_requests.json": `{}`,
	} {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// sectionDirs is the directories of the tree's section nodes, in order.
func sectionDirs(t *testing.T, root string) []string {
	t.Helper()
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, n := range nodes {
		if n.Type == "section" {
			dirs = append(dirs, n.Key)
		}
	}
	return dirs
}

// **Off by default**: with no hub setting, the tree is the one the eleven
// sections made before the `hub` section, even over a workspace that holds an
// allowed list, and the list is not listed, so it cannot be added, saved from
// the tree or deleted from the IDE.
func TestTheHubSectionIsNotShownOffASpoke(t *testing.T) {
	unsetHubSettings(t)
	root := hubWorkspace(t)
	want := []string{"data_model", "jet_rules", "lookups", "pipes_config", "provenance", "user_flows",
		"table_configs", "process_config", "reports", "runbooks", "docs"}
	if got := sectionDirs(t, root); !equalStrings(got, want) {
		t.Errorf("sections off a spoke: %v, want %v", got, want)
	}
	if ListedInIde("hub/allowed_requests.json") {
		t.Error("the allowed list is listed off a spoke")
	}
	// A hub that is not a spoke receives no requests: no section either.
	t.Setenv(transport.EnvHubEnabled, "true")
	t.Setenv(transport.EnvHubSpokesJSON, `[{"stack_id": "s1", "account": "123456789012"}]`)
	if got := sectionDirs(t, root); !equalStrings(got, want) {
		t.Errorf("sections on a hub that is not a spoke: %v, want %v", got, want)
	}
	// Spoke settings that do not read are not a spoke.
	unsetHubSettings(t)
	t.Setenv(transport.EnvHubStackID, "spoke-1")
	if IsSpoke() || ListedInIde("hub/allowed_requests.json") {
		t.Error("a stack id without a bucket is a spoke")
	}
}

// On a spoke the section is last, it lists the allowed list and nothing else
// of hub/, and ListedInIde agrees with the tree.
func TestTheHubSectionListsTheAllowedListOnASpoke(t *testing.T) {
	unsetHubSettings(t)
	t.Setenv(transport.EnvHubStackID, "spoke-1")
	t.Setenv(transport.EnvHubBucket, "jets-hub-bucket")
	if !IsSpoke() {
		t.Fatal("a spoke's settings are not a spoke")
	}
	root := hubWorkspace(t)
	dirs := sectionDirs(t, root)
	if len(dirs) != len(WorkspaceSections) || dirs[len(dirs)-1] != "hub" {
		t.Fatalf("sections on a spoke: %v", dirs)
	}
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}
	var hub *WorkspaceNode
	for _, n := range nodes {
		if n.Key == "hub" {
			hub = n
		}
	}
	if hub == nil || hub.Label != "Hub Requests" || hub.Children == nil || len(*hub.Children) != 1 ||
		(*hub.Children)[0].Label != "allowed_requests.json" || (*hub.Children)[0].ReadOnly {
		t.Fatalf("the hub section: %+v", hub)
	}
	for name, want := range map[string]bool{
		"hub/allowed_requests.json":        true,
		"hub/notes.txt":                    false,
		"hub/../reports/a.sql":             true,
		"reports/allowed_requests.json":    true,
		"hub/nested/allowed_requests.json": true,
	} {
		if got := ListedInIde(name); got != want {
			t.Errorf("ListedInIde(%q) = %v, want %v", name, got, want)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
