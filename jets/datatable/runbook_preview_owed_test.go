package datatable

// A ddl's preview in a run a hub requested: the run's actor is
// RunbookHubControlUser, which holds runbook_execute and jetstore_read and no
// workspace_ide, so the executor does not preview the ddl as it. The step
// awaits confirmation with its preview owed, and the preview runs, under its
// check, as the person who asks for it (Preview). Skipped unless
// JETS_TEST_DSN names a PostgreSQL, as the other executor tests are.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/runbook"
)

// seedHubControlUser creates the hub control user and its role, holding what
// jets/hub/control's EnsureServiceIdentity gives it.
func (f *rbkFixture) seedHubControlUser() {
	f.t.Helper()
	for _, s := range []string{
		`INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
			VALUES ('` + RunbookHubControlUser + `', 'hub control', 'invalid', 1, '{hub_control}')`,
		`INSERT INTO jetsapi.role_capability (role, capability) VALUES
			('hub_control', 'runbook_execute'), ('hub_control', 'jetstore_read')`,
	} {
		if _, err := f.pool.Exec(f.ctx, s); err != nil {
			f.t.Fatalf("seeding: %v\n%s", err, s)
		}
	}
}

// A hub-requested run reaching a ddl with a preview pauses for confirmation
// without failing, with its preview owed; the preview is produced for, and
// checked against, the person who asks; Accept waits for it.
func TestRunbookHubRunOwesTheDDLPreviewToAPerson(t *testing.T) {
	f := newRbkFixture(t)
	f.seedHubControlUser()
	f.write("fill", rbkDDLRunbook, rbkDDLSQL)
	key := f.start(RunbookHubControlUser, "fill", nil)
	f.drive(key)
	s := f.expect(key, runbook.RunPaused, "fill", runbook.StepAwaitingConfirmation)
	if !s.PreviewOwed || len(s.Preview) != 0 || s.Error != nil {
		t.Fatalf("fill: preview_owed %v, preview %s, error %v; want owed, none, none", s.PreviewOwed, s.Preview, s.Error)
	}
	if s.SQL == nil || !strings.Contains(*s.SQL, "generate_series(1, $2)") {
		t.Fatalf("the statement is not shown: %v", s.SQL)
	}
	if f.count(`SELECT count(*) FROM pg_tables WHERE tablename = 'rbk_made'`) != 0 {
		t.Fatal("something ran before a person previewed it")
	}
	// The step's view says so.
	res, err := f.exec.GetRun(f.ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	views := (*res)["run"].(map[string]any)["steps"].([]map[string]any)
	if views[1]["preview_owed"] != true {
		t.Fatalf("the step view's preview_owed = %v", views[1]["preview_owed"])
	}

	// Nobody accepts a ddl whose preview has not run.
	_, err = f.exec.Accept(f.ctx, rbkKE, key, s.Key, "")
	wantStatus(t, err, http.StatusConflict, "preview")
	// A person without workspace_ide cannot preview it, nor can the hub control user.
	_, err = f.exec.Preview(f.ctx, rbkReader, key, s.Key)
	wantStatus(t, err, http.StatusForbidden, "workspace_ide")
	_, err = f.exec.Preview(f.ctx, RunbookHubControlUser, key, s.Key)
	wantStatus(t, err, http.StatusForbidden, "workspace_ide")
	f.expect(key, runbook.RunPaused, "fill", runbook.StepAwaitingConfirmation)

	// The person who holds it previews it: run as them and rolled back.
	if _, err = f.exec.Preview(f.ctx, rbkKE, key, s.Key); err != nil {
		t.Fatal(err)
	}
	p := f.expect(key, runbook.RunPaused, "fill", runbook.StepAwaitingConfirmation)
	var preview []previewEntry
	_ = json.Unmarshal(p.Preview, &preview)
	if p.PreviewOwed || len(preview) != 2 || preview[0].CommandTag != "CREATE TABLE" || preview[1].RowsAffected != 3 {
		t.Fatalf("after the preview: owed %v, preview %+v", p.PreviewOwed, preview)
	}
	if f.count(`SELECT count(*) FROM pg_tables WHERE tablename = 'rbk_made'`) != 0 || f.count(`SELECT count(*) FROM public.rbk_target`) != 0 {
		t.Fatal("the preview was not rolled back")
	}
	if !strings.Contains(string(p.History), `"event": "previewed"`) || !strings.Contains(string(p.History), rbkKE) {
		t.Fatalf("history = %s", p.History)
	}
	// It is owed once.
	_, err = f.exec.Preview(f.ctx, rbkKE, key, s.Key)
	wantStatus(t, err, http.StatusConflict, "no preview owed")

	if _, err = f.exec.Accept(f.ctx, rbkKE, key, s.Key, ""); err != nil {
		t.Fatal(err)
	}
	f.drive(key)
	r, steps := f.run(key)
	if r.Status != runbook.RunCompleted || f.count(`SELECT count(*) FROM public.rbk_target`) != 3 {
		t.Fatalf("run %s, %d rows", r.Status, f.count(`SELECT count(*) FROM public.rbk_target`))
	}
	if a := steps[1].Actor; a == nil || *a != rbkKE {
		t.Fatalf("the ddl ran as %v", a)
	}
}

// A preview that fails when the person runs it fails the step, as the
// executor's own does.
func TestRunbookOwedPreviewThatFailsFailsTheStep(t *testing.T) {
	f := newRbkFixture(t)
	f.seedHubControlUser()
	f.write("bad", `{"format": 1, "runbook": "bad", "steps": [{"id": "d", "type": "ddl", "preview": true, "on_fail": "pause"}]}`,
		map[string]string{"d": `INSERT INTO public.rbk_absent VALUES (1)`})
	key := f.start(RunbookHubControlUser, "bad", nil)
	f.drive(key)
	s := f.expect(key, runbook.RunPaused, "d", runbook.StepAwaitingConfirmation)
	if _, err := f.exec.Preview(f.ctx, rbkKE, key, s.Key); err != nil {
		t.Fatal(err)
	}
	d := f.expect(key, runbook.RunPaused, "d", runbook.StepFailed)
	if d.Error == nil || !strings.HasPrefix(*d.Error, "preview: ") || !strings.Contains(*d.Error, "rbk_absent") {
		t.Fatalf("error = %v", d.Error)
	}
}

// A run a person started previews as before, and owes nothing.
func TestRunbookPersonRunOwesNoPreview(t *testing.T) {
	f := newRbkFixture(t)
	f.seedHubControlUser()
	f.write("fill", rbkDDLRunbook, rbkDDLSQL)
	key := f.start(rbkKE, "fill", nil)
	f.drive(key)
	s := f.expect(key, runbook.RunPaused, "fill", runbook.StepAwaitingConfirmation)
	if s.PreviewOwed || len(s.Preview) == 0 {
		t.Fatalf("a person's run: preview_owed %v, preview %s", s.PreviewOwed, s.Preview)
	}
	_, err := f.exec.Preview(f.ctx, rbkKE, key, s.Key)
	wantStatus(t, err, http.StatusConflict, "no preview owed")
	// A person without workspace_ide still fails at the preview, as before
	// (TestRunbookCapabilityIsCheckedWhenTheStepRuns): only the hub control user
	// defers it.
	if _, err = f.exec.Abort(f.ctx, rbkKE, key); err != nil {
		t.Fatal(err)
	}
	key2 := f.start(rbkReader, "fill", nil)
	f.drive(key2)
	f.expect(key2, runbook.RunPaused, "fill", runbook.StepFailed)
}
