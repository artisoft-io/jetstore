package datatable

// Deleting files from the IDE (DeleteWorkspaceFile) refuses what a save or an
// add refuses of the name: a file the IDE shows read-only, a file it does not
// list, and a file where the workspace guide's generated pages go. Until
// release 4.1.26 a direct request could delete any file in the workspace.
// These tests delete through a recorder in place of wsfile.SaveContent, so
// they need no database.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// deleteRow is one data row of a delete request, its name escaped as the IDE
// escapes it.
func deleteRow(name string) map[string]any {
	return map[string]any{"source_file_name": url.QueryEscape(name)}
}

func TestDeleteWorkspaceFilesRefusesWhatASaveRefuses(t *testing.T) {
	for _, c := range []struct {
		name, file, want string
	}{
		{"a README outside docs", "pipes_config/README.md", "is read-only"},
		{"a README of another case", "pipes_config/README.MD", "is read-only"},
		{"a page outside docs", "jet_rules/notes.mdx", "is read-only"},
		{"a file the IDE does not list", "jet_rules/notes.txt", "the IDE lists no file there"},
		{"a file in no section", "scratch/a.jr", "the IDE lists no file there"},
		{"a generated page", "docs/reference/rules/x.md", "docs/reference/ is generated"},
		{"a page taking the generated pages' address", "docs/Reference.md", "docs/reference/ is generated"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := addWorkspace(t, map[string]string{c.file: "content", "jet_rules/main.jr": "rules"})
			var rec recorder
			// The refused file second: a refused row deletes nothing, the rows
			// before it included.
			status, err := deleteWorkspaceFiles(addTestWorkspace,
				[]map[string]any{deleteRow("jet_rules/main.jr"), deleteRow(c.file)},
				func(name string) error { return rec.write(name, "") })
			if status != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("answered %d, %v; want 400 and %q", status, err, c.want)
			}
			if len(rec.written) != 0 {
				t.Errorf("recorded %v, want nothing", rec.written)
			}
			for _, name := range []string{c.file, "jet_rules/main.jr"} {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err != nil {
					t.Errorf("%s: %v, want it still there", name, err)
				}
			}
		})
	}
}

// What the IDE lists and saves is deleted: recorded empty and removed from
// disk, the root README and a page under docs/ included.
func TestDeleteWorkspaceFilesDeletesWhatTheIdeSaves(t *testing.T) {
	files := []string{"jet_rules/main.jr", "README.md", "docs/guide/intro.md", "pipes_config/a.pc.json"}
	content := map[string]string{}
	rows := []map[string]any{}
	for _, f := range files {
		content[f] = "content"
		rows = append(rows, deleteRow(f))
	}
	root := addWorkspace(t, content)
	var rec recorder
	status, err := deleteWorkspaceFiles(addTestWorkspace, rows,
		func(name string) error { return rec.write(name, "") })
	if status != http.StatusOK || err != nil {
		t.Fatalf("answered %d, %v; want 200", status, err)
	}
	if !reflect.DeepEqual(rec.written, files) {
		t.Errorf("recorded %v, want %v", rec.written, files)
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want it removed", f, err)
		}
	}
}

// A malformed request is refused before anything is deleted.
func TestDeleteWorkspaceFilesRefusesAMalformedRequest(t *testing.T) {
	addWorkspace(t, map[string]string{"jet_rules/main.jr": "rules"})
	for _, c := range []struct {
		name      string
		workspace string
		rows      []map[string]any
	}{
		{"no workspace", "", []map[string]any{deleteRow("jet_rules/main.jr")}},
		{"no file name", addTestWorkspace, []map[string]any{{}}},
		{"a file name that is not text", addTestWorkspace, []map[string]any{{"source_file_name": 3.0}}},
		{"a name outside the workspace", addTestWorkspace, []map[string]any{deleteRow("../other/jet_rules/a.jr")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var rec recorder
			status, err := deleteWorkspaceFiles(c.workspace, c.rows,
				func(name string) error { return rec.write(name, "") })
			if status != http.StatusBadRequest || err == nil || len(rec.written) != 0 {
				t.Errorf("answered %d, %v, recorded %v; want 400 and nothing recorded", status, err, rec.written)
			}
		})
	}
}

// deleteRefusal makes the checks a save makes of the name: a file a save
// refuses for its name is refused by a delete, and the reverse. The names are
// of files whose empty content no validator refuses.
func TestDeleteRefusalAgreesWithTheSave(t *testing.T) {
	for _, name := range []string{
		"pipes_config/README.md", "README.md", "docs/reference/x.md", "jet_rules/notes.mdx", "jet_rules/main.jr",
	} {
		_, saveErr := checkWorkspaceFile(name, "")
		deleteErr := deleteRefusal(name)
		if (saveErr == nil) != (deleteErr == nil) {
			t.Errorf("%s: the save answers %v and the delete %v; want both to refuse or neither", name, saveErr, deleteErr)
		}
	}
}
