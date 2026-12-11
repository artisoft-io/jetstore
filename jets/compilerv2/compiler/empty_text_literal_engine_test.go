//go:build engine_rules

package compiler

// AN EMPTY TEXT LITERAL LOADS IN THE C++ ENGINE (see empty_text_literal_test.go).
//
// A rule with "" as a filter argument and as a consequent object compiles, and
// the engine loads the workspace.db and runs it: the filter matches the empty
// text and only it, and the consequent asserts the empty text. Until 2026-12 the
// compiler wrote the empty literal's value as NULL, and the engine refused every
// rule set of the workspace with "resource has no value and no symbol".
//
// It needs libjets, so it is behind a build tag; ctest runs it with the engine's
// tests, as go_empty_text_literal_engine (jets/CMakeLists.txt):
//
//	LD_LIBRARY_PATH=<jetstore>/build/jets go test -count=1 -tags engine_rules -run 'EmptyTextLiteral' ./jets/compilerv2/compiler/

import (
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/bridge"
)

func TestEmptyTextLiteralLoadsInTheEngine(t *testing.T) {
	saved := workspaceSchema
	workspaceSchema = filepath.Join("..", "..", "workspace_schema.sql")
	t.Cleanup(func() { workspaceSchema = saved })

	s := newRuleSession(t, emptyTextRule)
	text := func(v string) *bridge.Resource {
		t.Helper()
		r, err := s.rdfs.NewTextLiteral(v)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if _, err := s.rdfs.Insert(s.r("x"), s.r("ex:q"), text("")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rdfs.Insert(s.r("y"), s.r("ex:q"), text("a")); err != nil {
		t.Fatal(err)
	}
	s.run()

	for _, c := range []struct {
		step, sub, pred, obj string
		present              bool
	}{
		{"the filter matches the empty text", "x", "ex:s", "matched", true},
		{"the filter does not match other text", "y", "ex:s", "matched", false},
		{"the consequent asserts the empty text", "x", "ex:e", "", true},
		{"the consequent asserts the empty text", "y", "ex:e", "", true},
	} {
		n, err := s.rdfs.Contains(s.r(c.sub), s.r(c.pred), text(c.obj))
		if err != nil {
			t.Fatal(err)
		}
		if (n > 0) != c.present {
			t.Errorf("%s: (%s %s %q) present is %v, want %v", c.step, c.sub, c.pred, c.obj, n > 0, c.present)
		}
	}
}
