package contract

import (
	"os"
	"strings"
	"testing"
)

// The Developer's Guide page is rendered from the registry, and this test
// fails when the committed page differs, so it cannot go stale. Regenerate
// with UPDATE_GOLDEN=1 and read the diff. Run with -count=1: the page is
// outside this package.
func TestReferencePageMatchesTheRegistry(t *testing.T) {
	path := "../../../" + ReferencePagePath
	want := RenderReferencePage()
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v — run with UPDATE_GOLDEN=1 to create it", path, err)
	}
	if string(got) != want {
		t.Errorf("%s differs from the registry; run UPDATE_GOLDEN=1 go test ./jets/hub/contract/ and read the diff", ReferencePagePath)
	}
	for _, ft := range FieldTypes() {
		if fieldTypeDocs[ft] == "" {
			t.Errorf("field type %s has no line on the page", ft)
		}
	}
	for _, f := range Fields() {
		if !contains(FieldTypes(), f.Type) {
			t.Errorf("%s.%s has type %q, which FieldTypes does not list", f.Scope, f.Name, f.Type)
		}
		if !strings.Contains(want, "| `"+f.Name+"` |") {
			t.Errorf("the page does not list %s.%s", f.Scope, f.Name)
		}
	}
}
