package compute_pipes

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// stubInputMapping stands in for process_mapping: rows holds each table's rows as
// they stand now, and reads counts the reads of each table.
func stubInputMapping(t *testing.T, rows map[string][]string) map[string]int {
	t.Helper()
	reads := map[string]int{}
	saved := loadInputMapping
	t.Cleanup(func() {
		loadInputMapping = saved
		ClearJetrulesCaches()
	})
	ClearJetrulesCaches()
	loadInputMapping = func(_ *pgxpool.Pool, tableName string) ([]InputMappingExpr, error) {
		reads[tableName]++
		items := []InputMappingExpr{}
		for _, p := range rows[tableName] {
			items = append(items, InputMappingExpr{DataProperty: p})
		}
		return items, nil
	}
	return reads
}

func targetsOf(items []InputMappingExpr) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.DataProperty)
	}
	return out
}

func sameTargets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A mapping edited between two runs reaches the second run in the same warm
// process, where until 2026-12 the first run's rows were served until a workspace
// sync.
func TestGetInputMappingRereadsForANewExecution(t *testing.T) {
	rows := map[string][]string{"ex_mapping": {"ex:a"}}
	reads := stubInputMapping(t, rows)

	got, err := GetInputMapping(nil, 101, "ex_mapping")
	if err != nil || !sameTargets(targetsOf(got), []string{"ex:a"}) {
		t.Fatalf("first run: got %v, %v", targetsOf(got), err)
	}

	// The user adds a row in the UI; no workspace sync follows.
	rows["ex_mapping"] = []string{"ex:a", "tmp:Some_Id"}

	got, err = GetInputMapping(nil, 102, "ex_mapping")
	if err != nil || !sameTargets(targetsOf(got), []string{"ex:a", "tmp:Some_Id"}) {
		t.Errorf("next run: got %v, %v; want the edited mapping", targetsOf(got), err)
	}
	if reads["ex_mapping"] != 2 {
		t.Errorf("reads = %d, want 2 (one per run)", reads["ex_mapping"])
	}
}

// Within one execution the table is read once, however many map_record pipes
// the nodes build (one per partition), and an edit made during the run does not
// change the mapping half way through it.
func TestGetInputMappingReadsOncePerExecution(t *testing.T) {
	rows := map[string][]string{"ex_mapping": {"ex:a"}, "ex_other": {"ex:b"}}
	reads := stubInputMapping(t, rows)

	for range 5 {
		if _, err := GetInputMapping(nil, 7, "ex_mapping"); err != nil {
			t.Fatal(err)
		}
		if _, err := GetInputMapping(nil, 7, "ex_other"); err != nil {
			t.Fatal(err)
		}
	}
	rows["ex_mapping"] = []string{"ex:changed"}
	got, _ := GetInputMapping(nil, 7, "ex_mapping")
	if !sameTargets(targetsOf(got), []string{"ex:a"}) {
		t.Errorf("same run after an edit: got %v, want the rows the run first read", targetsOf(got))
	}
	if reads["ex_mapping"] != 1 || reads["ex_other"] != 1 {
		t.Errorf("reads = %v, want each table read once", reads)
	}
}

// A failed read is not cached: the next call reads again.
func TestGetInputMappingDoesNotCacheAnError(t *testing.T) {
	reads := stubInputMapping(t, nil)
	fail := true
	loadInputMapping = func(_ *pgxpool.Pool, tableName string) ([]InputMappingExpr, error) {
		reads[tableName]++
		if fail {
			return nil, errors.New("connection refused")
		}
		return []InputMappingExpr{{DataProperty: "ex:a"}}, nil
	}
	if _, err := GetInputMapping(nil, 1, "ex_mapping"); err == nil {
		t.Fatal("want the read error")
	}
	fail = false
	got, err := GetInputMapping(nil, 1, "ex_mapping")
	if err != nil || !sameTargets(targetsOf(got), []string{"ex:a"}) {
		t.Errorf("after a failed read: got %v, %v", targetsOf(got), err)
	}
	if reads["ex_mapping"] != 2 {
		t.Errorf("reads = %d, want 2", reads["ex_mapping"])
	}
}
