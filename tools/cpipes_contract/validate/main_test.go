package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCorpusFilesWalksOnlyTheNamedWorkspaces(t *testing.T) {
	root := t.TempDir()
	for _, ws := range []string{"a_ws", "b_ws"} {
		dir := filepath.Join(root, "workspaces", ws, "pipes_config", "test")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{filepath.Join(dir, "..", "x.pc.json"), filepath.Join(dir, "y.pc.json")} {
			if err := os.WriteFile(f, []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	rel := func(files []string) []string {
		var out []string
		for _, f := range files {
			r, _ := filepath.Rel(root, f)
			out = append(out, filepath.ToSlash(r))
		}
		return out
	}

	all := []string{
		"workspaces/a_ws/pipes_config/test/y.pc.json", "workspaces/a_ws/pipes_config/x.pc.json",
		"workspaces/b_ws/pipes_config/test/y.pc.json", "workspaces/b_ws/pipes_config/x.pc.json",
	}
	if got := rel(corpusFiles(root, nil)); !reflect.DeepEqual(got, all) {
		t.Errorf("unset -workspaces: got %v, want %v", got, all)
	}
	if got := rel(corpusFiles(root, map[string]bool{"b_ws": true})); !reflect.DeepEqual(got, all[2:]) {
		t.Errorf("-workspaces b_ws: got %v, want %v", got, all[2:])
	}
	if got := corpusFiles(root, map[string]bool{}); len(got) != 0 {
		t.Errorf("-workspaces set to nothing: got %v, want none", got)
	}
}
