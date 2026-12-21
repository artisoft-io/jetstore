package datatable

// Pipeline Status's Resubmit (ResubmitPipeline), against a real PostgreSQL.
// Needs JETS_TEST_DSN; skipped otherwise. Locally:
//
//	docker run -d --rm --name session-delete-pg -e POSTGRES_PASSWORD=pw -p 55432:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:55432/postgres \
//	  go test -count=1 ./jets/datatable/ -run ResubmitPipeline

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// runOf is the pipeline_execution_status key of session's run.
func runOf(t *testing.T, f *startFixture, session string) int {
	t.Helper()
	var key int
	if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.pipeline_execution_status
		WHERE session_id = $1`, session).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// A run whose pipeline configuration still exists is copied with it, as
// pending, and the answer names the new session and that key, with nothing
// remapped.
func TestResubmitPipelineCopiesARunWithItsOwnPipeline(t *testing.T) {
	f := newResubmitFixture(t)
	res, code, err := f.ctx.ResubmitPipeline("m1", "u@example.com", "ws")
	if err != nil || code != http.StatusOK {
		t.Fatalf("resubmit answered %d, %v", code, err)
	}
	copies := pendingCopies(t, f)
	if len(copies) != 1 {
		t.Fatalf("pending copies: %v, want one", copies)
	}
	if got := pipelineOf(t, f, copies[0]); got != 1 {
		t.Errorf("the copy names pipeline configuration %d, want 1", got)
	}
	want := map[string]any{"session_id": copies[0], "pipeline_config_keys": []int{1}, "remapped": []RemappedRun{}}
	if !reflect.DeepEqual(*res, want) {
		t.Errorf("answer %v, want %v", *res, want)
	}
}

// A run whose pipeline configuration was replaced, as a client configuration
// loaded with new keys replaces it, is copied with the configuration that
// replaced it, chosen as Resubmit as Pending chooses it, and the answer names
// both keys.
func TestResubmitPipelineRemapsAReplacedPipeline(t *testing.T) {
	f := newResubmitFixture(t)
	runKey := runOf(t, f, "m1")
	purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.pipeline_config WHERE key = 1`)
	addPipeline(t, f, 7, "other_proc", "", "Claim", "file", "claim_table_other")
	addPipeline(t, f, 8, "proc", "org2", "Claim", "file", "claim_table_org2")
	replacement := addPipeline(t, f, 11, "proc", "", "Claim", "file", "claim_table_v2")

	res, code, err := f.ctx.ResubmitPipeline("m1", "u@example.com", "ws")
	if err != nil || code != http.StatusOK {
		t.Fatalf("resubmit answered %d, %v", code, err)
	}
	copies := pendingCopies(t, f)
	if len(copies) != 1 {
		t.Fatalf("pending copies: %v, want one", copies)
	}
	if got := pipelineOf(t, f, copies[0]); got != replacement {
		t.Errorf("the copy names pipeline configuration %d, want %d", got, replacement)
	}
	want := map[string]any{
		"session_id":           copies[0],
		"pipeline_config_keys": []int{replacement},
		"remapped":             []RemappedRun{{SessionId: "m1", NewSessionId: copies[0], Run: runKey, From: 1, To: replacement}},
	}
	if !reflect.DeepEqual(*res, want) {
		t.Errorf("answer %v, want %v", *res, want)
	}
}

// When none, or more than one, of the client's configurations could replace a
// run's pipeline configuration, the resubmission is refused naming the run,
// with Resubmit as Pending's message, and writes nothing.
func TestResubmitPipelineRefusesAnUnresolvedPipeline(t *testing.T) {
	for name, c := range map[string]struct {
		replacements []int
		want         string
	}{
		"none": {nil, "and no pipeline configuration of client c1, process proc, on a main input of " +
			`org "", object_type "Claim" and source_type "file" replaces it`},
		"two": {[]int{11, 12}, "and 2 pipeline configurations of client c1, process proc, on a main input of " +
			`org "", object_type "Claim" and source_type "file" could replace it ([11 12])`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResubmitFixture(t)
			runKey := runOf(t, f, "m1")
			purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.pipeline_config WHERE key = 1`)
			for i, key := range c.replacements {
				addPipeline(t, f, key, "proc", "", "Claim", "file", fmt.Sprintf("claim_table_%d", i))
			}
			_, code, err := f.ctx.ResubmitPipeline("m1", "u@example.com", "ws")
			prefix := fmt.Sprintf("run %d of session_id m1 names pipeline configuration 1, which no longer exists", runKey)
			if code != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), prefix) ||
				!strings.Contains(err.Error(), c.want) {
				t.Errorf("answered %d, %v; want 400, %q and %q", code, err, prefix, c.want)
			}
			if got := pendingCopies(t, f); len(got) != 0 {
				t.Errorf("a refused resubmission left pending runs %v", got)
			}
		})
	}
}

// The refusals resubmit_pipeline made before it remapped are unchanged: a
// purged main input (400), an input session queued for deletion (409), and a
// session with no run (400); none writes anything.
func TestResubmitPipelineKeepsItsRefusals(t *testing.T) {
	t.Run("purged input", func(t *testing.T) {
		f := newResubmitFixture(t)
		purgetest.Exec(t, f.pool, `DELETE FROM jetsapi.input_registry WHERE session_id = 'f1'`)
		_, code, err := f.ctx.ResubmitPipeline("m1", "u@example.com", "ws")
		if code != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), "is no longer registered") {
			t.Errorf("answered %d, %v; want 400 naming the purged input", code, err)
		}
		if got := pendingCopies(t, f); len(got) != 0 {
			t.Errorf("a refused resubmission left pending runs %v", got)
		}
	})
	t.Run("queued input", func(t *testing.T) {
		f := newResubmitFixture(t)
		queueDeletion(t, f.pool, "f1", sessionpurge.ReasonUser)
		if _, code, err := f.ctx.ResubmitPipeline("m1", "u@example.com", "ws"); code != http.StatusConflict || err == nil {
			t.Errorf("answered %d, %v; want 409", code, err)
		}
		if got := pendingCopies(t, f); len(got) != 0 {
			t.Errorf("a refused resubmission left pending runs %v", got)
		}
	})
	t.Run("no run", func(t *testing.T) {
		f := newResubmitFixture(t)
		_, code, err := f.ctx.ResubmitPipeline("f1", "u@example.com", "ws")
		if code != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), "no pipeline execution with session_id f1") {
			t.Errorf("answered %d, %v; want 400 and no pipeline execution", code, err)
		}
	})
}
