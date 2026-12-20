package control

// The spoke's poll reads the allowed list with the check its save makes
// (allowed.ReadInWorkspace), and logs what it finds once for each distinct
// list and findings, not at every request.
//
// Skipped unless JETS_TEST_DSN names a PostgreSQL, as control_test.go is.

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
)

// syncBuffer is a buffer the log writes to while a test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// lines are the logged lines that hold the allowed list's check.
func (s *syncBuffer) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, l := range strings.Split(s.b.String(), "\n") {
		if strings.Contains(l, "hub/allowed_requests.json, checked against the workspace") {
			out = append(out, l)
		}
	}
	return out
}

func TestThePollLogsTheAllowedListsFindingsOnce(t *testing.T) {
	f := newFixture(t)
	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	f.writeRunbook("loader", `{"format": 1, "runbook": "loader", "steps": [{"id": "pending", "type": "start_pending"}]}`, nil)
	f.allow(`{"runbooks": ["health", "loader", "missing"]}`)
	f.propose("health", nil)
	f.cycle()
	got := buf.lines()
	if len(got) != 2 || !strings.Contains(got[0], "warning /runbooks/1: runbook loader, step pending (start_pending)") ||
		!strings.Contains(got[1], "error /runbooks/2:") || !strings.Contains(got[1], "runbooks/missing.rb.json does not exist") {
		t.Fatalf("the first request logged %q", got)
	}

	// Two more requests, in this cycle and the next, with the list unchanged:
	// nothing more is logged.
	f.propose("fill", nil)
	f.propose("unlisted", nil)
	f.cycle()
	f.propose("unlisted", nil)
	f.cycle()
	if got := buf.lines(); len(got) != 2 {
		t.Fatalf("an unchanged list was logged again: %q", got)
	}

	// The list changes: its findings are logged again.
	f.allow(`{"runbooks": ["loader", "health"]}`)
	f.propose("health", nil)
	f.cycle()
	got = buf.lines()
	if len(got) != 3 || !strings.Contains(got[2], "warning /runbooks/0: runbook loader") {
		t.Fatalf("a changed list: %q", got)
	}
}
