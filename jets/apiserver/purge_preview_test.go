package main

// preview_purge, Session Registry's Preview Purge. The database tests need
// JETS_TEST_DSN and are skipped otherwise; they rebuild the database
// session_delete_test (newDeleteFixture).

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

var previewPurgeBody = map[string]any{"action": "preview_purge"}

// A knowledge_engineer is refused; a designated_admin, with the purge's
// settings set to delete, gets the dry run's report and every row stays.
func TestPreviewPurgeNeedsDeleteSessionAndDeletesNothing(t *testing.T) {
	f := newDeleteFixture(t)
	t.Setenv("RETENTION_DAYS", "30")
	t.Setenv("DOMAIN_TABLES_RETENTION_DAYS", "20")
	t.Setenv("AGENT_AUDIT_RETENTION_DAYS", "")
	t.Setenv("PURGE_DRY_RUN", "false")
	purgetest.Seed(t, f.pool, purgetest.Session{ID: "old1", Client: "c1", Registered: true,
		LastUpdate: time.Now().AddDate(0, 0, -40), DomainTables: []string{"DomainA"}})

	if code, out := f.post(t, sdEngineer, previewPurgeBody); code != http.StatusForbidden {
		t.Errorf("a knowledge_engineer's preview_purge answered %d, %v; want 403", code, out)
	}

	before := purgetest.RowCounts(t, f.pool)
	code, out := f.post(t, sdDesig, previewPurgeBody)
	if code != http.StatusOK {
		t.Fatalf("a designated_admin's preview_purge answered %d, %v", code, out)
	}
	if after := purgetest.RowCounts(t, f.pool); !reflect.DeepEqual(after, before) {
		for k := range after {
			if after[k] != before[k] {
				t.Errorf("the preview changed %s: %d rows, was %d", k, after[k], before[k])
			}
		}
	}
	if out["retention_days"] != float64(30) || out["table_data_days"] != float64(20) ||
		out["audit_retention_days"] != float64(0) || out["table_data_capped"] != false {
		t.Errorf("the settings answered are %v", out)
	}
	for _, key := range []string{"started_at", "purge_from", "table_data_from"} {
		if _, err := time.Parse(time.RFC3339, out[key].(string)); err != nil {
			t.Errorf("%s is %v: %v", key, out[key], err)
		}
	}
	raw, _ := out["lines"].([]any)
	var lines []string
	for _, l := range raw {
		lines = append(lines, l.(string))
	}
	report := strings.Join(lines, "\n")
	if len(lines) == 0 || !strings.HasSuffix(lines[0], "(dry run, a preview from the UI: nothing is deleted)") {
		t.Fatalf("the report does not open as a preview:\n%s", report)
	}
	if !strings.Contains(report, "Session purge: DRY RUN, nothing written: 1 sessions deleted (retention 1)") {
		t.Errorf("the report does not say old1 would be deleted:\n%s", report)
	}
}

// Without RETENTION_DAYS, or with one that does not read, the answer is 422
// naming the variable, and nothing runs.
func TestPreviewPurgeRefusesMissingSettings(t *testing.T) {
	f := newDeleteFixture(t)
	for value, want := range map[string]string{
		"":       "RETENTION_DAYS is not set",
		"a year": "RETENTION_DAYS must be a whole number of days",
	} {
		t.Setenv("RETENTION_DAYS", value)
		code, out := f.post(t, sdDesig, previewPurgeBody)
		if code != http.StatusUnprocessableEntity || !strings.Contains(out["error"].(string), want) {
			t.Errorf("RETENTION_DAYS %q: %d, %v; want 422 saying %q", value, code, out, want)
		}
	}
}

// A second preview while one runs is answered 409, and runs nothing.
func TestPreviewPurgeIsOneAtATime(t *testing.T) {
	t.Setenv("RETENTION_DAYS", "30")
	s := &Server{}
	s.purgePreview.Lock()
	_, code, err := s.previewPurge(t.Context(), "u@x")
	s.purgePreview.Unlock()
	if code != http.StatusConflict || err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a preview beside a running one answered %d, %v; want 409", code, err)
	}
}
