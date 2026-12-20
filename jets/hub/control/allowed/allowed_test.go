package allowed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

func TestDecodeAndAllows(t *testing.T) {
	l, err := Decode([]byte(`{"runbooks": ["health_check", "weekly_counts"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"health_check": true, "weekly_counts": true, "other": false, "": false} {
		if got := l.Allows(name); got != want {
			t.Errorf("Allows(%q) = %v, want %v", name, got, want)
		}
	}
	var none *List
	if none.Allows("health_check") {
		t.Error("a nil list allows a runbook")
	}
	for _, bad := range []string{
		`[]`, `{}`, `{"runbooks": null}`, `{"runbooks": ["Upper"]}`, `{"runbooks": ["a/b"]}`,
		`{"runbooks": ["a", "a"]}`, `{"runbooks": [], "x": 1}`, `{"runbooks": []} {}`, `{"runbooks": [1]}`,
	} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%s) accepted it", bad)
		}
		if len(Validate(bad)) != 1 {
			t.Errorf("Validate(%s) gave no finding", bad)
		}
	}
	if fs := Validate(`{"runbooks": []}`); len(fs) != 0 {
		t.Errorf("an empty list is valid: %v", fs)
	}
}

// No file allows nothing; a file that does not decode is an error.
func TestRead(t *testing.T) {
	root := t.TempDir()
	l, err := Read(root)
	if err != nil || l.Allows("health_check") || len(l.Runbooks) != 0 {
		t.Fatalf("no file: %v %v", l, err)
	}
	if err = os.MkdirAll(filepath.Join(root, "hub"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "hub", "allowed_requests.json")
	if err = os.WriteFile(p, []byte(`{"runbooks": ["health_check"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if l, err = Read(root); err != nil || !l.Allows("health_check") {
		t.Fatalf("a list: %v %v", l, err)
	}
	if err = os.WriteFile(p, []byte(`{"runbooks": "health_check"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(root); err == nil {
		t.Fatal("a list that does not decode was read")
	}
}

// The save reads the runbooks the list names: a missing one is refused, and
// each step that would run unattended if the hub control role were widened is
// a warning naming the runbook and the step.
func TestInWorkspace(t *testing.T) {
	ws := fstest.MapFS{
		"runbooks/health.rb.json": {Data: []byte(`{"format": 1, "runbook": "health", "steps": [
			{"id": "count", "type": "query"}, {"id": "fix", "type": "ddl", "preview": true},
			{"id": "ok", "type": "assert"}]}`)},
		"runbooks/loader.rb.json": {Data: []byte(`{"format": 1, "runbook": "loader", "steps": [
			{"id": "pending", "type": "start_pending"},
			{"id": "asked", "type": "start_pipeline"},
			{"id": "go", "type": "start_pipeline", "confirm": false},
			{"id": "event", "type": "put_schema_event", "confirm": false},
			{"id": "build", "type": "compile", "confirm": false},
			{"id": "built", "type": "compile", "confirm": true},
			{"id": "change", "type": "ddl"},
			{"id": "loop", "type": "repeat", "steps": [{"id": "again", "type": "start_pending"}]}]}`)},
		"runbooks/broken.rb.json": {Data: []byte(`not json`)},
	}
	// A list of runbooks that wait for a person, or need nothing more, says nothing.
	if fs := InWorkspace(FileName, `{"runbooks": ["health"]}`, ws); len(fs) != 0 {
		t.Fatalf("health: %v", fs)
	}
	fs := InWorkspace(FileName, `{"runbooks": ["health", "loader", "broken", "missing"]}`, ws)
	var warned []string
	var refused []wsvalidate.Finding
	for _, f := range fs {
		switch f.Severity {
		case wsvalidate.Warning:
			if f.Path != "/runbooks/1" || !strings.HasPrefix(f.Message, "runbook loader, step ") ||
				!strings.Contains(f.Message, "would run unattended if the hub_control role were given") {
				t.Errorf("warning %+v", f)
			}
			warned = append(warned, strings.TrimSuffix(strings.Fields(f.Message)[3], ","))
		default:
			refused = append(refused, f)
		}
	}
	if got, want := strings.Join(warned, " "), "pending go event build again"; got != want {
		t.Errorf("warned of steps %q, want %q", got, want)
	}
	if len(refused) != 1 || refused[0].Severity != wsvalidate.Error || refused[0].Path != "/runbooks/3" ||
		!strings.Contains(refused[0].Message, "runbooks/missing.rb.json does not exist") {
		t.Errorf("refused %+v", refused)
	}
	for _, f := range fs {
		if strings.Contains(f.Message, "step build") && !strings.Contains(f.Message, "workspace_ide") ||
			strings.Contains(f.Message, "step go") && !strings.Contains(f.Message, "(start_pipeline, confirm: false)") {
			t.Errorf("message %q", f.Message)
		}
	}
	// A list that does not decode is Validate's to refuse.
	if fs := InWorkspace(FileName, `{"runbooks": "x"}`, ws); fs != nil {
		t.Errorf("undecodable list: %v", fs)
	}
}
