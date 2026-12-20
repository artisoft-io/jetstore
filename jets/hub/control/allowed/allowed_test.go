package allowed

import (
	"os"
	"path/filepath"
	"testing"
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
