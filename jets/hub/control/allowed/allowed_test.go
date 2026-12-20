package allowed

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/artisoft-io/jetstore/jets/runbook"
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

// The poll's read: the list and what its save would find in the workspace now,
// read from the workspace's directory; no list gives no findings.
func TestReadInWorkspace(t *testing.T) {
	root := t.TempDir()
	l, content, fs, err := ReadInWorkspace(root)
	if err != nil || l.Allows("loader") || content != nil || fs != nil {
		t.Fatalf("no list: %v %q %v %v", l, content, fs, err)
	}
	for name, body := range map[string]string{
		FileName:                  `{"runbooks": ["loader", "missing"]}`,
		"runbooks/loader.rb.json": `{"format": 1, "runbook": "loader", "steps": [{"id": "pending", "type": "start_pending"}]}`,
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l, content, fs, err = ReadInWorkspace(root)
	if err != nil || !l.Allows("loader") || !strings.Contains(string(content), "missing") || len(fs) != 2 ||
		fs[0].Severity != wsvalidate.Warning || fs[0].Path != "/runbooks/0" ||
		fs[1].Severity != wsvalidate.Error || fs[1].Path != "/runbooks/1" {
		t.Fatalf("a list: %v %q %+v %v", l, content, fs, err)
	}
	if err = os.WriteFile(filepath.Join(root, filepath.FromSlash(FileName)), []byte(`{"runbooks": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, fs, err = ReadInWorkspace(root); err == nil || fs != nil {
		t.Fatalf("a list that does not decode: %v %v", fs, err)
	}
}

// The reporter logs a list's findings once, and again only when the list or
// what it finds changes; findings that are empty log nothing.
func TestReporterLogsEachDistinctListOnce(t *testing.T) {
	var lines []string
	logf := func(format string, v ...any) { lines = append(lines, fmt.Sprintf(format, v...)) }
	warn := []wsvalidate.Finding{{Severity: wsvalidate.Warning, Path: "/runbooks/0", Message: "runbook loader, step pending"}}
	var r Reporter
	a, b := []byte(`{"runbooks": ["loader"]}`), []byte(`{"runbooks": ["loader", "health"]}`)
	steps := []struct {
		content  []byte
		findings []wsvalidate.Finding
		logged   bool
	}{
		{a, warn, true}, {a, warn, false}, {a, warn, false},
		{b, warn, true}, // the list changed
		{b, append(warn, wsvalidate.Finding{Severity: wsvalidate.Warning, Path: "/runbooks/1", Message: "m"}), true}, // a runbook changed
		{b, nil, false}, // nothing to say
		{b, warn, true}, // and again
	}
	for i, s := range steps {
		if got := r.Report(s.content, s.findings, logf); got != s.logged {
			t.Errorf("report %d: logged %v, want %v", i, got, s.logged)
		}
	}
	if len(lines) != 5 || lines[0] != "hub control: hub/allowed_requests.json, checked against the workspace: "+
		"warning /runbooks/0: runbook loader, step pending" {
		t.Errorf("lines %q", lines)
	}
}

// The runbook's pointers are the steps' places, a repeat's nested steps
// included, in document order.
func TestUnattendedStepsPointAtTheSteps(t *testing.T) {
	rb, fs := runbook.Decode([]byte(`{"format": 1, "runbook": "loader", "steps": [
		{"id": "count", "type": "query"},
		{"id": "loop", "type": "repeat", "steps": [{"id": "q", "type": "query"}, {"id": "again", "type": "start_pending"}]},
		{"id": "build", "type": "compile", "confirm": false},
		{"id": "built", "type": "compile"}]}`))
	if rb == nil {
		t.Fatal(fs)
	}
	var got []string
	for _, u := range UnattendedSteps("loader", rb) {
		got = append(got, u.Pointer)
		if !strings.HasPrefix(u.Message, "runbook loader, step ") {
			t.Errorf("message %q", u.Message)
		}
	}
	if strings.Join(got, " ") != "/steps/1/steps/1 /steps/2" {
		t.Errorf("pointers %v", got)
	}
}
