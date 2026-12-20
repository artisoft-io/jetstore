package transport

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// intConsts returns the constants of f declared with an integer literal, by
// name, with their values.
func intConsts(f *ast.File) map[string]int64 {
	out := map[string]int64{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.INT {
					continue
				}
				if v, err := strconv.ParseInt(lit.Value, 0, 64); err == nil {
					out[name.Name] = v
				}
			}
		}
	}
	return out
}

// The loops' second keys are distinct: two loops sharing one would skip each
// other's cycles on a hub that is also a spoke.
func TestLockKeysAreDistinct(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "locks.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]string{}
	n := 0
	for name, v := range intConsts(f) {
		if name == "LockClass" || !strings.HasPrefix(name, "Lock") {
			continue
		}
		n++
		if other, ok := seen[v]; ok {
			t.Errorf("%s and %s are both %d", name, other, v)
		}
		seen[v] = name
	}
	if n != 4 {
		t.Errorf("%d loop keys in locks.go, want 4 (ingest, publish, spoke poll, hub intake)", n)
	}
}

// twoKeyLock is a call of a two-key advisory-lock function: its first argument
// is an int4, where a one-key lock's only argument is a bigint.
var twoKeyLock = regexp.MustCompile(`pg_[a-z_]*advisory[a-z_]*\(\s*\$1::int\s*,`)

// lockClassName is the name of a constant that is a two-key lock's class.
var lockClassName = regexp.MustCompile(`(?i)lockclass$`)

// LockClass is no other two-key lock's class, and every two-key lock in jets/
// names its class: a file that takes one either uses LockClass or is in a
// package declaring a lock class of its own, which is then distinct from every
// other. A one-key lock is a key space of its own and is not checked.
func TestLockClassIsTheHubsAlone(t *testing.T) {
	jets, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	type class struct {
		name, file string
	}
	classes := map[int64][]class{}
	declares := map[string]bool{} // package directories declaring a class
	var callers []string          // files taking a two-key lock
	usesHub := map[string]bool{}
	fset := token.NewFileSet()
	err = filepath.WalkDir(jets, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(jets, path)
		if twoKeyLock.Match(src) {
			callers = append(callers, rel)
			usesHub[rel] = strings.Contains(string(src), "transport.LockClass")
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		for name, v := range intConsts(f) {
			if lockClassName.MatchString(name) {
				classes[v] = append(classes[v], class{name, rel})
				declares[filepath.Dir(rel)] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	declared := 0
	for _, cs := range classes {
		declared += len(cs)
	}
	if declared < 3 {
		t.Fatalf("found %d lock classes in jets/, want the hub's, the runbooks' and the sessions' at least: %v", declared, classes)
	}
	for v, cs := range classes {
		if len(cs) > 1 {
			t.Errorf("lock class %#x is declared %d times: %v", v, len(cs), cs)
		}
	}
	if cs := classes[int64(LockClass)]; len(cs) != 1 || cs[0].file != filepath.Join("hub", "transport", "locks.go") {
		t.Errorf("LockClass %#x is declared at %v, want hub/transport/locks.go alone", LockClass, cs)
	}
	if len(callers) < 5 {
		t.Fatalf("found %d files taking a two-key lock, want the hub's four loops' and the runbooks' at least: %v", len(callers), callers)
	}
	for _, c := range callers {
		if !usesHub[c] && !declares[filepath.Dir(c)] {
			t.Errorf("%s takes a two-key advisory lock whose class is neither transport.LockClass nor a lock class of its package", c)
		}
	}
}
