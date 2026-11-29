package bridge

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// A failed load names the workspace db, the lookup db when there is one, and the
// engine's return code: it said "error loading workspace, see logs", and only the
// engine log named the file.
func TestLoadJetRulesErrorNamesTheDbs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no_such_workspace.db")
	_, err := LoadJetRules("", missing, "")
	if err == nil {
		t.Fatalf("loading a missing workspace db did not fail")
	}
	for _, want := range []string{"error loading workspace", `workspace db "` + missing + `"`, "engine return code -1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "lookup db") {
		t.Errorf("error %q names a lookup db when there is none", err)
	}

	_, err = LoadJetRules("", missing, "/some/lookup.db")
	if err == nil || !strings.Contains(err.Error(), `lookup db "/some/lookup.db"`) {
		t.Errorf("error %v does not name the lookup db", err)
	}
}

// A lookup table's return code, -100 to -199, is still ErrLookupTable, now with the dbs.
func TestLoadJetRulesErrorOfALookupTable(t *testing.T) {
	cases := []struct {
		ret    int
		lookup bool
	}{{-100, true}, {-199, true}, {-99, false}, {-200, false}, {-1, false}, {1, false}}
	for _, c := range cases {
		err := loadJetRulesError("ws.db", "lk.db", c.ret)
		if errors.Is(err, ErrLookupTable) != c.lookup {
			t.Errorf("code %d: errors.Is(ErrLookupTable) = %v, want %v (%v)", c.ret, !c.lookup, c.lookup, err)
		}
		if !strings.Contains(err.Error(), `workspace db "ws.db", lookup db "lk.db"`) {
			t.Errorf("code %d: error %q does not name the dbs", c.ret, err)
		}
	}
}
