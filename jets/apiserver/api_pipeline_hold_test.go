package main

// /pipelineHold: any signed-in user reads the hold; only pipeline_hold
// (designated_admin) changes it; and the watcher starts the pending tasks when
// the hold is released elsewhere. The hold is stubbed (holdGet and the rest),
// so no Systems Manager is needed. The database tests reuse
// session_delete_test.go's fixture, so they need JETS_TEST_DSN:
//
//	docker run -d --rm --name hold-pg -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:55432/postgres \
//	  go test -count=1 ./jets/apiserver/ -run 'PipelineHold|HoldWatcher'

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/artisoft-io/jetstore/jets/pipelinehold"
)

// stubHold replaces the hold with one in memory.
func stubHold(t *testing.T, available bool) *pipelinehold.Hold {
	t.Helper()
	h := &pipelinehold.Hold{}
	saved := []any{holdAvailable, holdGet, holdSet, holdClear}
	holdAvailable = func() bool { return available }
	holdGet = func(context.Context) (pipelinehold.Hold, error) { return *h, nil }
	holdSet = func(_ context.Context, by, reason string) (pipelinehold.Hold, error) {
		*h = pipelinehold.Hold{Held: true, HeldBy: by, Since: "2026-12-11T00:00:00Z", Reason: reason}
		return *h, nil
	}
	holdClear = func(context.Context) error { *h = pipelinehold.Hold{}; return nil }
	holdWatch = holdWatcher{}
	t.Cleanup(func() {
		holdAvailable = saved[0].(func() bool)
		holdGet = saved[1].(func(context.Context) (pipelinehold.Hold, error))
		holdSet = saved[2].(func(context.Context, string, string) (pipelinehold.Hold, error))
		holdClear = saved[3].(func(context.Context) error)
		holdWatch = holdWatcher{}
	})
	return h
}

func (f *deleteFixture) postHold(t *testing.T, email string, body map[string]any) (int, map[string]any) {
	t.Helper()
	buf, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/pipelineHold", bytes.NewReader(buf))
	req.Header.Set("Authorization", "Bearer "+f.tokens[email])
	rec := httptest.NewRecorder()
	f.server.DoPipelineHoldAction(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestPipelineHoldNeedsTheCapabilityToChange(t *testing.T) {
	f := newDeleteFixture(t)
	h := stubHold(t, true)

	// Anyone reads it; only designated_admin may change it.
	code, out := f.postHold(t, sdEngineer, map[string]any{"action": "status"})
	if code != http.StatusOK || out["available"] != true || out["held"] != false || out["can_change"] != false {
		t.Fatalf("a knowledge_engineer's status: %d, %v", code, out)
	}
	if code, _ := f.postHold(t, sdEngineer, map[string]any{"action": "set", "held": true}); code != http.StatusForbidden {
		t.Errorf("a knowledge_engineer's set answered %d, want 403", code)
	}
	if h.Held {
		t.Fatal("a refused set changed the hold")
	}

	code, out = f.postHold(t, sdDesig, map[string]any{"action": "set", "held": true, "reason": "upgrade"})
	if code != http.StatusOK || out["held"] != true || out["held_by"] != sdDesig || out["reason"] != "upgrade" || out["can_change"] != true {
		t.Fatalf("a designated_admin's set: %d, %v", code, out)
	}
	code, out = f.postHold(t, sdDesig, map[string]any{"action": "set", "held": false})
	if code != http.StatusOK || out["held"] != false {
		t.Fatalf("a designated_admin's release: %d, %v", code, out)
	}
	if code, _ := f.postHold(t, sdDesig, map[string]any{"action": "nonsense"}); code != http.StatusBadRequest {
		t.Errorf("an unknown action answered %d, want 400", code)
	}
}

// Unconfigured, the status says so and set is refused.
func TestPipelineHoldUnavailable(t *testing.T) {
	f := newDeleteFixture(t)
	stubHold(t, false)
	code, out := f.postHold(t, sdDesig, map[string]any{"action": "status"})
	if code != http.StatusOK || out["available"] != false {
		t.Fatalf("status: %d, %v", code, out)
	}
	if code, _ := f.postHold(t, sdDesig, map[string]any{"action": "set", "held": true}); code != http.StatusConflict {
		t.Errorf("set with no hold configured answered %d, want 409", code)
	}
}

// The status counts the pending tasks as StartPendingTasks selects them.
func TestPipelineHoldStatusCountsPending(t *testing.T) {
	f := newDeleteFixture(t)
	stubHold(t, true)
	// m1's run (purgetest.Seed) made pending, with a staged file key and a
	// process_config row, as a held start has.
	holdExec(t, f, `UPDATE jetsapi.pipeline_execution_status SET status = 'pending', main_input_file_key = 'hk'
		WHERE session_id = 'm1'`)
	holdExec(t, f, `INSERT INTO jetsapi.file_key_staging (client, object_type, file_key, file_size, source_period_key)
		VALUES ('c1', 'ObjectA', 'hk', 10, 1)`)
	holdExec(t, f, `INSERT INTO jetsapi.process_config (process_name, main_rules, is_rule_set, output_tables, user_email)
		VALUES ('proc', 'main.jr', 0, '{}', 'system') ON CONFLICT DO NOTHING`)
	code, out := f.postHold(t, sdEngineer, map[string]any{"action": "status"})
	if code != http.StatusOK || out["pending_count"] != float64(1) {
		t.Fatalf("status: %d, %v", code, out)
	}
}

func holdExec(t *testing.T, f *deleteFixture, stmt string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), stmt, args...); err != nil {
		t.Fatal(err)
	}
}

// The watcher reports a release once, and only a release.
func TestHoldWatcherSeesTheRelease(t *testing.T) {
	var w holdWatcher
	for i, c := range []struct {
		held, released bool
	}{{false, false}, {true, false}, {true, false}, {false, true}, {false, false}, {true, false}, {false, true}} {
		if got := w.saw(c.held); got != c.released {
			t.Errorf("step %d (held %v): released %v, want %v", i, c.held, got, c.released)
		}
	}
}
