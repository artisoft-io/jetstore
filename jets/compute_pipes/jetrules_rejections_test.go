package compute_pipes_test

// The entities a rule rejects by typing them jets:Rejected, on the C++ engine over a
// compiled copy of test_ws, in a child process as TestExecuteRulesCharacterisation
// is. Run it with -count=1.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/artisoft-io/jetstore/jets/workspace"
)

const (
	rejectionsHomeEnv   = "JETS_JETRULES_REJECTIONS_TEST_HOME"
	noRejectionsHomeEnv = "JETS_JETRULES_NO_REJECTIONS_TEST_HOME"
	rejectedRuleFile    = "jet_rules/test_rejected_main.jr"
)

func compileScratchTestWs(t *testing.T) {
	t.Helper()
	if out, err := workspace.CompileWorkspace(nil, "test_ws", "rj1",
		workspace.SkipAssetValidation("jetrules rejections test: test_ws has no user flows")); err != nil {
		t.Fatalf("compiling the scratch test_ws: %v\n%s", err, out)
	}
}

// rejectionsRun is what one worker wrote for its bundles.
type rejectionsRun struct {
	// claims, encoded, billed and lines are the rows of the step's output channels
	claims, encoded, billed, lines [][]any
	errors                         []compute_pipes.ProcessError
	counts                         *compute_pipes.RowErrorCounts
}

// claimRow is a claim of the current period: an input row laid out as claimColumns.
func claimRow(key string, amount int, reasons ...any) []any {
	row := []any{key, []any{"xj:Claim"}, nil, amount, nil}
	if len(reasons) > 0 {
		row[4] = reasons
	}
	return row
}

var claimColumns = []string{"jets:key", "rdf:type", "jets:source_period_sequence", "xj:amount", "xj:reason"}

// runRejections runs the bundles through one worker whose step has four output
// channels: the claims twice, once as an encoded column, the billed claims and the
// lines.
func runRejections(t *testing.T, config *compute_pipes.JetrulesSpec, bundles ...[]any) *rejectionsRun {
	t.Helper()
	engine := buildEngine(t, rejectedRuleFile)
	config.ProcessName, config.CurrentSourcePeriod = rejectedRuleFile, 1
	if config.MaxErrorCount == 0 {
		config.MaxErrorCount = 20
	}
	if config.OnError == "" {
		config.OnError = compute_pipes.OnErrorPassThrough
	}
	errCols := make(map[string]int)
	for i, c := range errorColumns {
		errCols[c] = i
	}
	errCh := make(chan []any, 100)
	errorOut := &compute_pipes.OutputChannel{Name: "process_errors", Channel: errCh, Columns: &errCols,
		Config: &compute_pipes.ChannelSpec{Name: "process_errors", Columns: errorColumns}}
	var outputs []*compute_pipes.JetrulesOutputChan
	var chs []chan []any
	output := func(class string, columns ...string) *compute_pipes.JetrulesOutputChan {
		ch := make(chan []any, 100)
		out := &compute_pipes.JetrulesOutputChan{ClassName: class, OutputCh: &compute_pipes.OutputChannel{
			Name: class, Channel: ch, Config: &compute_pipes.ChannelSpec{Name: class, ClassName: class, Columns: columns}}}
		outputs, chs = append(outputs, out), append(chs, ch)
		return out
	}
	output("xj:Claim", "jets:key", "rdf:type", "xj:amount")
	output("xj:Claim", "jets:key", "claim_json").JrColumnEncodings = map[string]*compute_pipes.JrSpecialColumnEncoding{
		"claim_json": {Config: &compute_pipes.ColumnEncodingSpec{EntityEncoding: "json"}}}
	output("xj:Billed", "jets:key", "rdf:type")
	output("xj:Line", "jets:key", "xj:line_amount")

	builder := compute_pipes.NewBuilderContextForTest(errorKeysPEKey, errorKeysSessionId, nil)
	r := &rejectionsRun{counts: builder.CountRowErrorsForTest()}
	done, errsCh := make(chan struct{}), make(chan error, 10)
	worker := builder.NewJrPoolWorker(config, &compute_pipes.InputChannel{Name: "input", HasGroupedRows: true},
		map[string][]string{"xj:Claim": claimColumns}, engine, errorOut, outputs, done, errsCh)
	resCh := make(chan compute_pipes.JetrulesWorkerResult, 10)
	for _, bundle := range bundles {
		if err := worker.ExecuteRulesForTest(&bundle, resCh); err != nil {
			t.Fatal(err)
		}
	}
	for i, rows := range []*[][]any{&r.claims, &r.encoded, &r.billed, &r.lines} {
		for len(chs[i]) > 0 {
			*rows = append(*rows, <-chs[i])
		}
	}
	for len(errCh) > 0 {
		row := <-errCh
		pe := compute_pipes.ProcessError{}
		pe.ErrorMessage, _ = row[errCols["error_message"]].(string)
		pe.PEKey, _ = row[errCols["pipeline_execution_status_key"]].(int64)
		pe.RowJetsKey, _ = row[errCols["row_jets_key"]].(sql.NullString)
		r.errors = append(r.errors, pe)
	}
	return r
}

// keys are the jets:key of rows, sorted.
func keys(rows [][]any) string {
	var k []string
	for _, row := range rows {
		k = append(k, fmt.Sprint(row[0]))
	}
	slices.Sort(k)
	return strings.Join(k, ",")
}

// check checks the claims kept, on each of the channels that take claims, the error
// rows, as key: message, and the two counts.
func (r *rejectionsRun) check(t *testing.T, claims string, errors []string, errorsCount, rejectedCount int64) {
	t.Helper()
	for name, rows := range map[string][][]any{"claims": r.claims, "encoded": r.encoded, "billed": r.billed} {
		if got := keys(rows); got != claims {
			t.Errorf("channel %s has %q, want %q", name, got, claims)
		}
	}
	var got []string
	for _, pe := range r.errors {
		got = append(got, pe.RowJetsKey.String+": "+pe.ErrorMessage)
		if pe.PEKey != errorKeysPEKey {
			t.Errorf("error row %q has run key %d", pe.ErrorMessage, pe.PEKey)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, errors) {
		t.Errorf("error rows\n%q, want\n%q", got, errors)
	}
	// That a count of 0 is written, not null, is the pool's (jetrules_pool_error_test.go).
	if n, _ := r.counts.Errors(); n != errorsCount {
		t.Errorf("errors_count is %d, want %d", n, errorsCount)
	}
	if n, _ := r.counts.Rejected(); n != rejectedCount {
		t.Errorf("rejected_records_count is %d, want %d", n, rejectedCount)
	}
	all, err := json.Marshal([][][]any{r.claims, r.encoded, r.billed, r.lines})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(all), "ejected") || strings.Contains(string(all), "rejection_reason") {
		t.Errorf("the marker is in the output: %s", all)
	}
}

func TestJetrulesRejectsAnEntity(t *testing.T) {
	if os.Getenv(rejectionsHomeEnv) == "" {
		rerunOverScratchTestWs(t, rejectionsHomeEnv)
		return
	}
	compileScratchTestWs(t)

	// Out of every channel, reported and counted once, whatever the number of
	// channels; the session's other entities are written.
	t.Run("one_of_two", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{},
			[]any{claimRow("c1", 5), claimRow("c2", -5, "negative amount")})
		r.check(t, "c1", []string{"c2: entity rejected by a rule: negative amount"}, 1, 1)
	})

	t.Run("without_a_reason", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", -5)})
		r.check(t, "", []string{"c1: entity rejected by a rule"}, 1, 1)
	})

	t.Run("several_reasons", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", -5, "e", "b", "d", "a", "c", "f")})
		r.check(t, "", []string{"c1: entity rejected by a rule: a; b; c; d; e; f"}, 1, 1)
	})

	t.Run("none", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", 5), claimRow("c2", 6)})
		r.check(t, "c1,c2", nil, 0, 0)
	})

	// One worker, two sessions: a rejection does not carry over to the next, even
	// for an entity that is the same resource in both, and the same key rejected in
	// both counts twice.
	t.Run("two_sessions", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", -5)}, []any{claimRow("c1", 5)})
		r.check(t, "c1", []string{"c1: entity rejected by a rule"}, 1, 1)
		r = runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", -5)}, []any{claimRow("c1", -5)})
		r.check(t, "", []string{"c1: entity rejected by a rule", "c1: entity rejected by a rule"}, 2, 2)
		r = runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", 100)}, []any{claimRow("c2", 200)})
		r.check(t, "c1,c2", []string{"xj:line2: entity rejected by a rule: negative line"}, 1, 1)
		if len(r.lines) != 2 || r.lines[0][1] != 10 || r.lines[1][1] != 20 {
			t.Errorf("lines are %v, want the one of 10 and, from the second session, the one of 20", r.lines)
		}
	})

	// max_error_count caps the rows, not the counts nor the refusal.
	t.Run("past_max_error_count", func(t *testing.T) {
		var bundle []any
		for i := range 5 {
			bundle = append(bundle, claimRow(fmt.Sprintf("c%d", i), -5))
		}
		r := runRejections(t, &compute_pipes.JetrulesSpec{MaxErrorCount: 2}, bundle)
		if len(r.errors) != 2 {
			t.Errorf("%d error rows, want 2", len(r.errors))
		}
		r.errors = nil
		r.check(t, "", nil, 5, 5)
		compute_pipes.CheckCodeTotalsForTest(t, r.counts, map[string]int64{errorcode.CodeEntityRejected: 5})
	})

	// The session has not failed: on_error fail does not stop the run.
	t.Run("on_error_fail", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{OnError: compute_pipes.OnErrorFail},
			[]any{claimRow("c1", 5), claimRow("c2", -5)})
		r.check(t, "c1", []string{"c2: entity rejected by a rule"}, 1, 1)
	})

	// Entities extraction leaves out today: one of a look-back period, and one of the
	// current period that is not an input record, i.e. injected.
	t.Run("not_extracted_anyway", func(t *testing.T) {
		lookBack, injected := claimRow("old", -5), claimRow("injected", -5)
		lookBack[2], injected[2] = 0, 1
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{lookBack, injected, claimRow("c1", 5)})
		r.check(t, "c1", nil, 0, 0)
	})

	// A rejected line of a claim that is kept: out of the lines, and out of the
	// claim's json, reported once.
	t.Run("nested", func(t *testing.T) {
		r := runRejections(t, &compute_pipes.JetrulesSpec{}, []any{claimRow("c1", 100)})
		r.check(t, "c1", []string{"xj:line2: entity rejected by a rule: negative line"}, 1, 1)
		if len(r.lines) != 1 || r.lines[0][1] != 10 {
			t.Errorf("lines are %v, want the one of 10", r.lines)
		}
		if len(r.encoded) == 1 {
			if doc := fmt.Sprint(r.encoded[0][1]); !strings.Contains(doc, `"xj:line_amount":10`) || strings.Contains(doc, "-10") {
				t.Errorf("the claim's json is %s, want the line of 10 only", doc)
			}
		}
	})

	// The rules bench's extraction leaves the entity out as well.
	t.Run("session_extractor", func(t *testing.T) {
		engine := buildEngine(t, rejectedRuleFile)
		s, err := engine.NewRdfSession()
		if err != nil {
			t.Fatal(err)
		}
		defer s.Release()
		jr, rm := s.JetResources(), s.GetResourceManager()
		for _, key := range []string{"c1", "c2"} {
			c := rm.NewResource(key)
			if err := s.Insert(c, jr.Rdf__type, rm.NewResource("xj:Claim")); err != nil {
				t.Fatal(err)
			}
			if key == "c2" {
				if err := s.Insert(c, jr.Rdf__type, jr.Jets__rejected); err != nil {
					t.Fatal(err)
				}
			}
		}
		x := compute_pipes.NewSessionExtractor(&compute_pipes.JetrulesSpec{CurrentSourcePeriod: 1, MaxErrorCount: 20},
			[]compute_pipes.ExtractClass{{ClassName: "xj:Claim", Columns: []string{"jets:key"}}}, nil)
		defer x.Close()
		counts, err := x.Extract(s)
		if err != nil || counts["xj:Claim"] != 1 {
			t.Errorf("extracted %v (%v), want 1 claim", counts, err)
		}
	})
}

// A workspace compiled before jets:Rejected existed: its compiled model does not name
// it, and the step runs as it did.
func TestJetrulesOverAWorkspaceWithoutRejected(t *testing.T) {
	home := os.Getenv(noRejectionsHomeEnv)
	if home == "" {
		rerunOverScratchTestWs(t, noRejectionsHomeEnv)
		return
	}
	ws := filepath.Join(home, "test_ws")
	edit := func(name string, change func(string) string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(ws, name))
		if err != nil {
			t.Fatal(err)
		}
		changed := change(string(raw))
		if changed == string(raw) {
			t.Fatalf("%s: nothing to change", name)
		}
		if err := os.WriteFile(filepath.Join(ws, name), []byte(changed), 0644); err != nil {
			t.Fatal(err)
		}
	}
	edit("data_model/jets_model.jr", func(s string) string {
		head, rest, _ := strings.Cut(s, "# Marker class to refuse one entity")
		_, tail, _ := strings.Cut(rest, "};\n")
		return head + tail
	})
	edit("workspace_control.json", func(s string) string {
		var ctl map[string]any
		if err := json.Unmarshal([]byte(s), &ctl); err != nil {
			t.Fatal(err)
		}
		ctl["rule_sets"] = slices.DeleteFunc(ctl["rule_sets"].([]any), func(r any) bool { return r == rejectedRuleFile })
		raw, err := json.Marshal(ctl)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	})
	for _, name := range []string{rejectedRuleFile, "data_model/test_rejected_model.jr"} {
		if err := os.Remove(filepath.Join(ws, name)); err != nil {
			t.Fatal(err)
		}
	}
	compileScratchTestWs(t)
	// No compiled artefact names the class.
	err := filepath.WalkDir(ws, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(raw), "jets:Rejected") {
			t.Errorf("%s names jets:Rejected, so this is not a workspace without it", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for mode, want := range map[string][]string{"ok": nil, "exception": {msgException}} {
		r := runOnce(t, executeRulesRuleFile, mode, &compute_pipes.JetrulesSpec{})
		assertBundleKept(t, r)
		assertMessages(t, r, want...)
		caseResult(t, r)
	}
	s := runPoolStep(t, 4, 40, func(int) string { return "xr:Case" })
	if s.result.Err != nil || s.cases != 40 || s.errorRows != 0 {
		t.Errorf("the step wrote %d cases and %d errors (%v), want 40 and none", s.cases, s.errorRows, s.result.Err)
	}
	if n, ok := s.rowErrors.Rejected(); !ok || n != 0 {
		t.Errorf("rejected_records_count is %d, %v; want 0", n, ok)
	}
}
