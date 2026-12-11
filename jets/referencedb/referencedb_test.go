package referencedb

import "testing"

func TestPath(t *testing.T) {
	t.Setenv(EnvVar, "")
	if got := Path(); got != DefaultPath {
		t.Errorf("Path() = %q, want %q", got, DefaultPath)
	}
	t.Setenv(EnvVar, "/tmp/x/reference.db")
	if got := Path(); got != "/tmp/x/reference.db" {
		t.Errorf("Path() = %q", got)
	}
}

func TestURI(t *testing.T) {
	for in, want := range map[string]string{
		"/jets_reference/reference.db": "file:/jets_reference/reference.db?mode=ro&immutable=1",
		"/a b/50%?#.db":                "file:/a b/50%25%3f%23.db?mode=ro&immutable=1",
	} {
		if got := URI(in); got != want {
			t.Errorf("URI(%q) = %q, want %q", in, got, want)
		}
	}
}
