package eval

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
)

// --- what the report may and may not say -----------------------------------

func TestReport_RefusesToPublishWithoutAnEra(t *testing.T) {
	r := &Report{
		Model:        "granite4.1:3b",
		CaseSource:   "mutation cases from workspaces/*/pipes_config/**",
		Operators:    []OperatorResult{{Operator: "map_record", Attempted: 10, Passed: 7, LiveInstances: 241}},
		HeldOutFiles: []string{"a.pc.json"},
	}
	if err := r.Validate(); err == nil {
		t.Fatal("a report with no era must be refused: it will be compared with one from the other side")
	}
	if !strings.Contains(r.String(), "INVALID REPORT") {
		t.Error("an invalid report must render loudly rather than silently")
	}
}

func TestReport_RefusesAReportNobodyCanPlace(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *Report
	}{
		{"no held-out files", &Report{
			Era: EraPreTemplates, Model: "m", CaseSource: "s",
			Operators: []OperatorResult{{Operator: "x", LiveInstances: 1}},
		}},
		{"no operators", &Report{
			Era: EraPreTemplates, Model: "m", CaseSource: "s", HeldOutFiles: []string{"a"},
		}},
		{"passed exceeds attempted", &Report{
			Era: EraPreTemplates, Model: "m", CaseSource: "s", HeldOutFiles: []string{"a"},
			Operators: []OperatorResult{{Operator: "x", Attempted: 2, Passed: 3, LiveInstances: 9}},
		}},
		{"untested but attempted", &Report{
			Era: EraPreTemplates, Model: "m", CaseSource: "s", HeldOutFiles: []string{"a"},
			Operators: []OperatorResult{{Operator: "clustering", Attempted: 1, LiveInstances: 0}},
		}},
		// The two provenance fields. A figure that cannot say what produced it or
		// what it measured is the one that travels furthest.
		{"no model", &Report{
			Era: EraPreTemplates, CaseSource: "s", HeldOutFiles: []string{"a"},
			Operators: []OperatorResult{{Operator: "x", LiveInstances: 1}},
		}},
		{"no case source", &Report{
			Era: EraPreTemplates, Model: "m", HeldOutFiles: []string{"a"},
			Operators: []OperatorResult{{Operator: "x", LiveInstances: 1}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.r.Validate(); err == nil {
				t.Error("expected the report to be refused")
			}
		})
	}
}

// The three reporting shapes the rules require, each with the reason it is
// not the obvious one.
func TestReport_RendersEachOperatorHonestly(t *testing.T) {
	r := &Report{
		Era:          EraPreTemplates,
		Model:        "granite4.1:3b",
		CaseSource:   "mutation cases from workspaces/*/pipes_config/**",
		HeldOutFiles: []string{"qc_hra.pc.json"},
		Operators: []OperatorResult{
			// Enough cases for a percentage to carry information.
			{Operator: "map_record", Attempted: 20, Passed: 13, LiveInstances: 241},
			// Too few: "3 of 4" is honest, "75%" invites a comparison the
			// sample cannot support.
			{Operator: "analyze", Attempted: 4, Passed: 3, LiveInstances: 4},
			// No live instances at all — untested, not zero. Zero is a
			// measurement; this is the absence of one.
			{Operator: "clustering", LiveInstances: 0},
			// Instances exist but the split held none out: not run, which is a
			// fact about the split rather than about the model.
			{Operator: "merge", Attempted: 0, LiveInstances: 8},
		},
	}
	out := r.String()

	if !strings.Contains(out, "13 of 20 cases compiled (65%)") {
		t.Errorf("map_record should report a rate with its denominator:\n%s", out)
	}
	if !strings.Contains(out, "3 of 4 cases compiled (too few for a rate)") {
		t.Errorf("analyze should report cases, not a rate:\n%s", out)
	}
	if strings.Contains(out, "75%") {
		t.Errorf("analyze reported a percentage on four cases:\n%s", out)
	}
	if !strings.Contains(out, "clustering") || !strings.Contains(out, "untested") {
		t.Errorf("clustering should report untested:\n%s", out)
	}
	if !strings.Contains(out, "merge") || !strings.Contains(out, "not run") {
		t.Errorf("merge should report not-run rather than a zero rate:\n%s", out)
	}
	// The era, and the held-out files, so a figure can be placed.
	if !strings.Contains(out, string(EraPreTemplates)) || !strings.Contains(out, "qc_hra.pc.json") {
		t.Errorf("the report cannot be placed:\n%s", out)
	}
}

// The ban is the point of the type, so it is asserted rather than assumed: no
// total, and a note saying so, because a reader who wants one should meet the
// reason rather than the absence.
func TestReport_PublishesNoAggregate(t *testing.T) {
	r := &Report{
		Era:          EraPreTemplates,
		Model:        "granite4.1:3b",
		CaseSource:   "mutation cases from workspaces/*/pipes_config/**",
		HeldOutFiles: []string{"a.pc.json"},
		Operators: []OperatorResult{
			{Operator: "map_record", Attempted: 100, Passed: 90, LiveInstances: 241},
			{Operator: "analyze", Attempted: 4, Passed: 0, LiveInstances: 4},
		},
	}
	out := r.String()
	// The breakdown and the sentence saying why there is no total are checked
	// apart: that sentence has the word "total" in it, and it is always there.
	body, why, ok := strings.Cut(out, "\nNo aggregate figure is published")
	if !ok {
		t.Fatalf("the report does not say why there is no total:\n%s", out)
	}
	// 90/104 would be 87% — the flattering number the ban exists to prevent.
	for _, forbidden := range []string{"87%", "90 of 104", "total", "overall", "aggregate"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Errorf("the report contains %q:\n%s", forbidden, out)
		}
	}
	if strings.Contains(why, "87%") {
		t.Errorf("the sentence refusing a total quotes one:\n%s", out)
	}
}

// concealedOperators is what the rules rest on, so it is pinned on the two
// distributions the corpus has had and on ones where the rules would have
// nothing to conceal.
func TestConcealedOperators(t *testing.T) {
	for _, tc := range []struct {
		name      string
		live      map[string]int
		tail, of  int
		concealed bool
	}{
		// Two operators at the head, the corpus of 2026-08.
		{"two at the head", map[string]int{"map_record": 241, "partition_writer": 139, "sort": 30,
			"merge": 8, "analyze": 4, "distinct": 1}, 3, 6, true},
		// A third above both, the corpus since 2026-12-16. Neither of the
		// two is what makes a total misleading.
		{"another at the head", map[string]int{"aggregate": 707, "map_record": 361, "partition_writer": 340,
			"sort": 75, "analyze": 5, "distinct": 2, "infer": 1}, 3, 7, true},
		// The same shape at a hundred times the size: growth alone is not news.
		{"grown", map[string]int{"aggregate": 70700, "map_record": 36100, "partition_writer": 34000,
			"sort": 7500, "analyze": 500, "distinct": 200, "infer": 100}, 3, 7, true},
		// Evenly spread: failing half the operators halves a total.
		{"evenly spread", map[string]int{"a": 50, "b": 50, "c": 50, "d": 50}, 2, 4, false},
		{"mildly uneven", map[string]int{"a": 60, "b": 50, "c": 20, "d": 15}, 2, 4, false},
		// An operator with no instances is untested, not concealed.
		{"no tail", map[string]int{"a": 50, "clustering": 0}, 0, 1, false},
		{"empty", nil, 0, 0, false},
	} {
		tail, of, share, concealed := concealedOperators(tc.live)
		if tail != tc.tail || of != tc.of || concealed != tc.concealed {
			t.Errorf("%s: %d of %d operators hold %.1f%%, concealed %v; want %d of %d, %v",
				tc.name, tail, of, 100*share, concealed, tc.tail, tc.of, tc.concealed)
		}
	}
}

// The reason a report gives for having no total is taken from its own
// operators, so it cannot quote a corpus the run was not measured on.
func TestReport_SaysWhyThereIsNoTotalFromItsOwnFigures(t *testing.T) {
	report := func(ops ...OperatorResult) string {
		return (&Report{
			Era: EraPreTemplates, Model: "m", CaseSource: "s",
			HeldOutFiles: []string{"a.pc.json"}, Operators: ops,
		}).String()
	}
	skewed := report(
		OperatorResult{Operator: "aggregate", LiveInstances: 700},
		OperatorResult{Operator: "map_record", LiveInstances: 296},
		OperatorResult{Operator: "analyze", LiveInstances: 3},
		OperatorResult{Operator: "infer", LiveInstances: 1},
		OperatorResult{Operator: "clustering", LiveInstances: 0})
	if want := "the 2 least common of these 4 operators hold 0.4% of the live instances"; !strings.Contains(skewed, want) {
		t.Errorf("the report does not say %q:\n%s", want, skewed)
	}
	even := report(
		OperatorResult{Operator: "map_record", LiveInstances: 10},
		OperatorResult{Operator: "analyze", LiveInstances: 10})
	if !strings.Contains(even, "No aggregate figure is published") || strings.Contains(even, "least common") {
		t.Errorf("a report on evenly spread operators claims a skew it does not have:\n%s", even)
	}
}

// --- the corpus and its split ---------------------------------------------

const twoPipes = `{
  "conditional_pipes_config": [
    {"apply": [{"type":"map_record"},{"type":"analyze"}]},
    {"apply": [{"type":"partition_writer"}]}
  ]
}`

func TestMakeCase_RemovesOneInstanceAndKeepsTheRest(t *testing.T) {
	c, err := MakeCase([]byte(twoPipes), Instance{
		File: "t.pc.json", Operator: "analyze",
		Path:  []Step{key("conditional_pipes_config"), at(0), key("apply")},
		Index: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c.Expected), "analyze") {
		t.Errorf("the removed instance is not the expected answer: %s", c.Expected)
	}
	if strings.Contains(string(c.Context), "analyze") {
		t.Errorf("the context still contains the answer: %s", c.Context)
	}
	// The rest of the document is untouched — the context is what an author
	// would see with one step missing, not a reduced document.
	for _, keep := range []string{"map_record", "partition_writer"} {
		if !strings.Contains(string(c.Context), keep) {
			t.Errorf("the context lost %s: %s", keep, c.Context)
		}
	}
}

func TestMakeCase_RefusesAnInstanceThatIsNotThere(t *testing.T) {
	if _, err := MakeCase([]byte(twoPipes), Instance{
		Path: []Step{key("conditional_pipes_config"), at(9), key("apply")},
	}); err == nil {
		t.Error("expected a missing pipe to be refused")
	}
	if _, err := MakeCase([]byte(twoPipes), Instance{
		Path: []Step{key("nope")},
	}); err == nil {
		t.Error("expected a path that does not resolve to be refused")
	}
}

func TestSplit_HoldsOutFilesAndRefusesADegenerateSplit(t *testing.T) {
	c := &Corpus{Files: []string{"a", "b", "c", "d", "e", "f"}}
	s, err := c.SplitFiles(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.HeldOut) != 2 || len(s.Train) != 4 {
		t.Errorf("split is %d held out and %d train, want 2 and 4", len(s.HeldOut), len(s.Train))
	}
	for _, h := range s.HeldOut {
		for _, tr := range s.Train {
			if h == tr {
				t.Errorf("%s is on both sides of the split", h)
			}
		}
	}
	if _, err := c.SplitFiles(1); err == nil {
		t.Error("holding out every file leaves nothing to learn from and must be refused")
	}
}

// Coverage is what tells a reader an operator could not be measured by this
// split, which the report then renders as not-run rather than as a failure.
func TestCoverage_NamesWhatTheSplitCannotMeasure(t *testing.T) {
	c := &Corpus{
		Files: []string{"a", "b"},
		Instances: []Instance{
			{File: "a", Operator: "map_record"},
			{File: "b", Operator: "analyze"},
		},
	}
	cov := c.Coverage(&Split{HeldOut: []string{"a"}, Train: []string{"b"}})
	if cov["map_record"] != 1 {
		t.Errorf("map_record coverage = %d, want 1", cov["map_record"])
	}
	if _, ok := cov["analyze"]; ok {
		t.Error("analyze is only in the training half and must not be reported as covered")
	}
}

// Against the real corpus when it is present.
//
// **Where this runs, and where it does not.** The rule workspaces are
// repositories of their own, checked out beside this one in a parent checkout.
// The test reads <parent>/workspaces/*/pipes_config, or $JETS_EVAL_CORPUS_ROOT
// in the parent's place, and is **skipped where neither has a workspace**: a
// clone of this repository alone, and a git worktree of it, whose parent folder
// is not that checkout. A skip checked nothing, and in the summary line of a
// package it reads as `ok`. Nothing runs it on a schedule: the skew check this
// had was false from 2026-12-16, and no run with the workspaces in place said so
// until 2026-12-27. From a worktree, name them:
//
//	JETS_EVAL_CORPUS_ROOT=<checkout holding workspaces/> go test -count=1 -v \
//	  -run TestAgainstTheRealCorpus ./jets/agentic/eval/
//
// **Always with -count=1.** The corpus lives outside the Go module, so the test
// cache does not reliably notice when `workspaces/` moves: an `ok` over the old
// corpus is replayed against the new one, indistinguishable from a real pass.
// That cost three merges in 2026-09.
//
// **Nothing here asserts a count, and that is the whole point.** The corpus is
// other repositories, living workspaces that track real installations, so a
// count of it changes on every legitimate change to one of them. Until
// 2026-09-11 this test asserted two such counts; they gave three false failures
// in a month and found no walker defect. Each assertion below is the property
// one of them was standing in for:
//
//   - **The loader's exclusion** must not empty the corpus. That is a *floor*,
//     and growth cannot break a floor.
//   - **The walk** finds strictly more than a flat one does. That is a
//     *relation*, both sides recomputed from the same documents on every run.
//   - **The walk reaches each canary operator the documents hold**, asked of
//     the text of the documents, so a workspace may stop using an operator.
//   - **No document is loaded twice**, or the split leaks.
//   - **The skew the reporting rules rest on**, as the share of the less common
//     operators (concealedOperators), whichever those are.
//
// What a floor and a relation cannot catch is a walker that miscounts by a
// constant. TestTheWalkerCountsNestedShapes recovers most of that, with exact
// numbers over a committed fixture; a defect that shows only over a shape the
// corpus has and the fixture has not is an accepted risk.
//
// The figures of 2026-12-27, which nothing asserts: 113 files on disk, 77 loaded
// (34 are an asset package's installed copies and 2 JetStore's own), 1661
// instances of 17 operators, 276 of them found by the flat walk.
func TestAgainstTheRealCorpus(t *testing.T) {
	root := repoRootWithWorkspaces(t)
	onDisk := pcFilesOnDisk(t, root)
	if len(onDisk) == 0 {
		// Distinguished from an empty *load* deliberately: the second is what the
		// floor below exists to catch, and reading both as "skip" is how a loader
		// bug would pass.
		if os.Getenv(corpusRootEnv) != "" {
			t.Fatalf("%s=%s holds no workspaces/*/pipes_config/**/*.pc.json", corpusRootEnv, root)
		}
		t.Skipf("NOT CHECKED: no rule workspace beside this checkout (looked for "+
			"%s/workspaces/*/pipes_config), so neither the corpus walk nor the skew the reporting "+
			"rules rest on was checked. Set %s to a checkout holding workspaces/ to check them",
			root, corpusRootEnv)
	}
	c, err := LoadCorpus(root)
	if err != nil {
		t.Fatalf("the corpus is on disk (%d documents) and does not load: %v", len(onDisk), err)
	}
	byOp := c.ByOperator()
	flat := flatInstances(t, root, c.Files)
	t.Logf("corpus: %d live files of %d on disk, %d instances, %d operators "+
		"(a flat walk of the same documents finds %d)",
		len(c.Files), len(onDisk), len(c.Instances), len(byOp), flat)
	for _, op := range sortedOperators(byOp) {
		t.Logf("    %-20s %4d", op, byOp[op])
	}

	// **The floor.** LoadCorpus leaves out what the install manifests name, and a
	// bug there -- a manifest that names everything, a comparison that matches on
	// the wrong field -- empties the corpus silently. 35 is below every
	// measurement this walk has produced (41 on 2026-09-11, 77 on 2026-12-27) and
	// far above what an exclusion bug would leave. **It is deliberately not
	// tight**: a floor that tracks the corpus is an equality wearing a different
	// operator. The second number in the message is what the walk was offered, so
	// "loaded 3 of 113" names the exclusion and "loaded 3 of 3" names the checkout.
	if len(c.Files) < 35 {
		t.Errorf("the corpus loaded %d of the %d .pc.json on disk; either the exclusion is dropping "+
			"authored configs (the definition is workspaces/*/pipes_config/**, less what the "+
			"install manifests name) or most of the workspaces are not checked out", len(c.Files), len(onDisk))
	}
	// **The relation.** Both numbers are measured from the same documents in the
	// same run, so the corpus can grow, shrink or be re-partitioned and this holds
	// as long as the walk still reaches what a flat one cannot. It fails the moment
	// somebody reduces instancesIn to one authored shape, which is what the first
	// version of it was.
	if flat >= len(c.Instances) {
		t.Errorf("the nested walk finds %d instances and a flat walk of the same documents finds "+
			"%d; the walk is no longer reaching the apply arrays under conditional overrides "+
			"(Instance, corpus.go)", len(c.Instances), flat)
	}
	// **The canaries: operators the walk must reach where the documents hold
	// them.** Two that are everywhere, two that are behind a conditional step's
	// pipes_config (infer, jetrules) and two that are under the reducing root
	// (high_freq, distinct), so a walk that misses either shape fails here by name.
	// "Hold them" is asked of the documents' text, independently of the walk,
	// because three of the six are in one or two files (2026-12-27): a workspace
	// that stops using an operator is not a walker defect, and the list would
	// otherwise have to follow it.
	texts, loadedAs := map[string]string{}, map[string]string{}
	for _, rel := range c.Files {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		texts[rel] = string(raw)
		// **No document twice.** SplitFiles divides files, so a document in the
		// corpus under two names can be held out under one and trained on under
		// the other. Installed copies were, until 2026-12-27 (LoadCorpus).
		if other, ok := loadedAs[string(raw)]; ok {
			t.Errorf("%s and %s are one document loaded twice; a split can hold out one and train "+
				"on the other", other, rel)
		}
		loadedAs[string(raw)] = rel
	}
	for _, op := range []string{"map_record", "partition_writer", "infer", "jetrules", "high_freq", "distinct"} {
		if byOp[op] > 0 {
			continue
		}
		held := regexp.MustCompile(`"type"\s*:\s*"` + op + `"`)
		for rel, text := range texts {
			if held.MatchString(text) {
				t.Errorf("%s has no instances and %s holds one; the walk is not reaching its apply array", op, rel)
				break
			}
		}
	}
	// **The skew the reporting rules exist because of**, asserted so that when it
	// stops being true the rules are revisited deliberately. It says the less
	// common half of the operators hold so little that a total would conceal them,
	// and nothing about which operators those are.
	tail, of, share, concealed := concealedOperators(byOp)
	t.Logf("the %d least common of %d operators hold %.1f%% of the instances", tail, of, 100*share)
	if !concealed {
		t.Errorf("the %d least common of %d operators hold %.1f%% of %d instances, more than the %.0f%% "+
			"below which a total conceals them; the reporting rules publish no total because it would, "+
			"so read them again (the package comment, report.go)",
			tail, of, 100*share, len(c.Instances), 100*concealedShare)
	}
}

// What an install wrote into a workspace is not corpus, whichever of the two
// kinds of manifest records it, and the workspace's own files beside it are.
func TestLoadCorpus_LeavesOutWhatWasInstalled(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, "workspaces", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const doc = `{"conditional_pipes_config": [{"apply": [{"type":"map_record"}]}]}`
	// The workspace that publishes a package, and one that takes it: one file as
	// published, and one of an earlier release, which no comparison of contents
	// would recognise.
	write("reference_ws/pipes_config/pkg_a.pc.json", doc)
	write("reference_ws/pipes_config/pkg_b.pc.json", doc+"\n")
	write("client_ws/pipes_config/pkg_a.pc.json", doc)
	write("client_ws/pipes_config/pkg_b.pc.json", doc+"\n\n")
	write("client_ws/asset_packages/example_pkg.manifest.json", `{"package": "example_pkg", "version": "1.0.0",
		"assets": {"pipes_config/pkg_a.pc.json": "h1", "pipes_config/pkg_b.pc.json": "h2"}}`)
	// JetStore's own asset, and what the client wrote: beside it, and in a folder
	// under a name JetStore installs elsewhere.
	write("client_ws/pipes_config/jets_loader.pc.json", doc)
	write("client_ws/pipes_config/"+workspace_assets.ManifestName, `{"assets": {"jets_loader.pc.json": "h3"}}`)
	write("client_ws/pipes_config/own.pc.json", doc)
	write("client_ws/pipes_config/sub/jets_loader.pc.json", doc)

	c, err := LoadCorpus(root)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(c.Files, "\n")
	want := strings.Join([]string{
		"workspaces/client_ws/pipes_config/own.pc.json",
		"workspaces/client_ws/pipes_config/sub/jets_loader.pc.json",
		"workspaces/reference_ws/pipes_config/pkg_a.pc.json",
		"workspaces/reference_ws/pipes_config/pkg_b.pc.json",
	}, "\n")
	if got != want {
		t.Errorf("the corpus is\n%s\nwant\n%s", got, want)
	}
	if len(c.Instances) != 4 {
		t.Errorf("%d instances, want one per file", len(c.Instances))
	}
}

// flatInstances counts the transformation instances a *flat* walk of the same
// documents finds, and it is the right-hand side of the relation above.
//
// **It is a reconstruction of the walk that was wrong, not an invented weaker
// one.** `Instance`'s doc block (corpus.go) records that the first version read
// only the top-level pipes of the authored shapes, found 257 instances across 8
// operators, and undercounted by 44%. This reproduced that exactly, 257 across 8
// on 2026-09-11, by descending through *array* structure from the two
// authored roots and stopping at the first object key that is not `apply`. That
// is the mistake in one sentence: `reducing_pipes_config` is an array of arrays
// of pipes, so following arrays alone reaches all its instances, while
// `conditional_pipes_config[i].pipes_config[j].apply` is behind a named key and
// is missed entirely. On 2026-12-27 that is 1385 of the 1661 instances.
//
// **Reproducing the historical number is what makes the relation worth
// asserting.** A flat walk defined as "find nothing" would satisfy `flat <
// nested` forever and prove nothing; this one is the specific undercount the
// count existed to catch, and it is recomputed on every run rather than
// remembered.
func flatInstances(t *testing.T, root string, files []string) int {
	t.Helper()
	total := 0
	for _, rel := range files {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("re-reading %s for the flat walk: %v", rel, err)
		}
		total += flatInstancesIn(t, raw)
	}
	return total
}

// flatInstancesIn is the flat walk of one document. It is split out so that the
// fixture test can pin it to an exact number, which is the only place an exact
// number belongs.
func flatInstancesIn(t *testing.T, raw []byte) int {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the flat walk cannot parse the document: %v", err)
	}
	total := 0
	var descend func(node any)
	descend = func(node any) {
		switch n := node.(type) {
		case []any:
			for _, e := range n {
				descend(e)
			}
		case map[string]any:
			// The pipe's own apply array, and no further: an object key is
			// exactly the hop this walk does not make, and neither is a
			// recursion into an apply element.
			if apply, ok := n["apply"].([]any); ok {
				for _, e := range apply {
					if m, ok := e.(map[string]any); ok {
						if op, ok := m["type"].(string); ok && op != "" {
							total++
						}
					}
				}
			}
		}
	}
	for _, authoredRoot := range []string{"conditional_pipes_config", "reducing_pipes_config"} {
		descend(doc[authoredRoot])
	}
	return total
}

// pcFilesOnDisk is every .pc.json under the workspaces, before any exclusion.
//
// It exists so that "there is no corpus in this checkout" and "the loader
// returned nothing" are different outcomes: the first has no workspaces
// and skips, the second is the bug the floor is for and fails. Reading both off
// `len(c.Files)`, which is what this test did until 2026-09-11, makes an
// exclusion bug indistinguishable from a partial checkout -- and the partial
// checkout is the common case, so the tie would be broken the wrong way.
func pcFilesOnDisk(t *testing.T, root string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(root, "workspaces", "*", "pipes_config"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".pc.json") {
				return err
			}
			out = append(out, path)
			return nil
		})
		if err != nil {
			t.Fatalf("walking %s: %v", dir, err)
		}
	}
	return out
}

func sortedOperators(byOp map[string]int) []string {
	out := make([]string, 0, len(byOp))
	for op := range byOp {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool {
		if byOp[out[i]] != byOp[out[j]] {
			return byOp[out[i]] > byOp[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}

// corpusRootEnv names a checkout holding workspaces/, for a checkout of this
// repository that has none beside it.
const corpusRootEnv = "JETS_EVAL_CORPUS_ROOT"

func repoRootWithWorkspaces(t *testing.T) string {
	t.Helper()
	// The corpus lives in the *parent* checkout: workspaces/ are submodules of
	// the parent repository, not of this repo. The override exists because the
	// parent is not always one level up.
	if root := os.Getenv(corpusRootEnv); root != "" {
		return root
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// jets/agentic/eval -> jetstore_ai -> the parent checkout.
	return filepath.Clean(filepath.Join(wd, "..", "..", "..", ".."))
}

// --- Filling a hole, and saying why one was not filled ---------------------

// The corpus API could cut a hole and could not fill one, which is what the
// first caller needed: a compile-pass gate judges a whole config, and a
// proposed transformation is not one.
func TestCase_FillPutsAnAnswerBackWhereTheInstanceWas(t *testing.T) {
	inst := Instance{
		File: "t.pc.json", Operator: "analyze",
		Path:  []Step{key("conditional_pipes_config"), at(0), key("apply")},
		Index: 1,
	}
	c, err := MakeCase([]byte(twoPipes), inst)
	if err != nil {
		t.Fatal(err)
	}
	if c.Hole.Index != 1 || len(c.Hole.Path) != 3 {
		t.Fatalf("the case does not carry the hole it cut: %+v", c.Hole)
	}
	filled, err := c.Fill(json.RawMessage(`{"type":"analyze","note":"proposed"}`))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(filled, &doc); err != nil {
		t.Fatal(err)
	}
	apply := doc["conditional_pipes_config"].([]any)[0].(map[string]any)["apply"].([]any)
	if len(apply) != 2 {
		t.Fatalf("filled apply array has %d entries, want 2", len(apply))
	}
	// Position matters: an answer appended to the end is a different config
	// from one restored where the instance was, and cpipes steps are ordered.
	if apply[0].(map[string]any)["type"] != "map_record" {
		t.Errorf("the answer displaced its sibling: %s", filled)
	}
	if apply[1].(map[string]any)["note"] != "proposed" {
		t.Errorf("the answer is not at the hole: %s", filled)
	}
}

// Filling the last position is legal and the naive bound refuses it: the index
// is a position in the original array and the context is that array one
// shorter, so index == len is exactly the case where the cut instance was last.
func TestCase_FillAcceptsTheLastPositionAndRefusesPastIt(t *testing.T) {
	c, err := MakeCase([]byte(twoPipes), Instance{
		File: "t.pc.json", Operator: "partition_writer",
		Path:  []Step{key("conditional_pipes_config"), at(1), key("apply")},
		Index: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Fill(json.RawMessage(`{"type":"partition_writer"}`)); err != nil {
		t.Errorf("filling the only position of an emptied apply array must work: %v", err)
	}
	c.Hole.Index = 4
	if _, err := c.Fill(json.RawMessage(`{"type":"x"}`)); err == nil {
		t.Error("expected a position past the end to be refused")
	}
	c.Hole.Index = 0
	if _, err := c.Fill(json.RawMessage(`not json`)); err == nil {
		t.Error("expected a non-JSON answer to be refused rather than spliced in")
	}
}

// Two operators that were never attempted, for two different reasons, must not
// render as the same sentence.
func TestReport_DistinguishesNotRunByTheSplitFromNotRunByTheHarness(t *testing.T) {
	r := &Report{
		Era:          EraPreTemplates,
		Model:        "granite4.1:3b",
		CaseSource:   "mutation cases from workspaces/*/pipes_config/**",
		HeldOutFiles: []string{"a.pc.json"},
		Operators: []OperatorResult{
			{Operator: "merge", Attempted: 0, LiveInstances: 8},
			{Operator: "map_record", Attempted: 0, LiveInstances: 241,
				NotRun: "schema is ~28,754 tokens and does not fit the 32,768 context"},
		},
	}
	out := r.String()
	if !strings.Contains(out, "merge") || !strings.Contains(out, "8 live instances available") {
		t.Errorf("a split that held nothing out should say so:\n%s", out)
	}
	if !strings.Contains(out, "does not fit the 32,768 context") {
		t.Errorf("an operator the harness refused should say why:\n%s", out)
	}
}

// --- The exact counts, on a fixture rather than on the corpus --------------

// nestedShapes is the walker's fixture: both authored roots, both depths, and
// an `apply` inside an `apply`.
//
// **An exact count over a committed fixture is legitimate and an exact count
// over `workspaces/` is not**, which is the whole of the trade made here. This
// document is this repository's; it changes when somebody means it to, and the
// numbers below move in the same commit. The corpus is other repositories
// tracking real installations, and its numbers move on somebody else's Tuesday.
//
// It is not a realistic pipeline and is not trying to be. It carries one of each
// shape the walk has to reach:
//
//	conditional_pipes_config[0].apply           2  a pipe written at the root
//	conditional_pipes_config[1].pipes_config[]  3  behind a named key -- the miss
//	conditional_pipes_config[2].apply           3  an apply element with its own apply
//	reducing_pipes_config[0][].apply            3  an array of arrays of pipes
//
// The second row is the defect the retired instance count existed to catch, and
// the third is the one **nothing in the corpus exercises**: measured 2026-09-11,
// a walk that counts every `apply` array but never recurses *into* an apply
// element finds all 453 corpus instances (and all 1661 on 2026-12-27), so `instancesIn`'s recursion there is
// covered by this fixture alone.
const nestedShapes = `{
  "conditional_pipes_config": [
    {"apply": [{"type":"map_record"},{"type":"partition_writer"}]},
    {"when": "$NBR_PARTITIONS > 1",
     "pipes_config": [
       {"apply": [{"type":"jetrules"},{"type":"partition_writer"}]},
       {"apply": [{"type":"infer"}]}
     ]},
    {"apply": [{"type":"fan_out","apply":[{"type":"map_record"},{"type":"sort"}]}]}
  ],
  "reducing_pipes_config": [
    [
      {"apply": [{"type":"merge"}]},
      {"apply": [{"type":"analyze"},{"type":"distinct"}]}
    ]
  ]
}`

// TestTheWalkerCountsNestedShapes is where the exact numbers live now.
//
// It is what recovers most of what TestAgainstTheRealCorpus gave up: a walker
// that miscounts by a constant, or that stops descending at one of the four
// shapes above, fails here by name and by operator rather than by a total nobody
// can place. What it cannot see is a shape the corpus has and this document does
// not -- an accepted risk.
func TestTheWalkerCountsNestedShapes(t *testing.T) {
	got, err := instancesIn([]byte(nestedShapes), "nested.pc.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 11 {
		t.Errorf("the walk finds %d instances, want 11", len(got))
	}
	byOp := map[string]int{}
	for _, i := range got {
		byOp[i.Operator]++
	}
	for op, want := range map[string]int{
		"map_record": 2, "partition_writer": 2, "jetrules": 1, "infer": 1,
		"fan_out": 1, "sort": 1, "merge": 1, "analyze": 1, "distinct": 1,
	} {
		if byOp[op] != want {
			t.Errorf("%s: %d instances, want %d", op, byOp[op], want)
		}
	}
	if len(byOp) != 9 {
		t.Errorf("the walk finds %d operators, want 9: %v", len(byOp), byOp)
	}
	// The six instances a flat walk reaches, and the five it does not. This is
	// the relation TestAgainstTheRealCorpus asserts against the live corpus,
	// pinned to an exact difference here -- so a change that makes the flat walk
	// and the real one agree fails in a file somebody can read, rather than
	// turning a corpus assertion green.
	if flat := flatInstancesIn(t, []byte(nestedShapes)); flat != 6 {
		t.Errorf("a flat walk of the fixture finds %d instances, want 6", flat)
	}

	// Every path resolves to the instance it claims. A count is only worth what
	// its paths are worth: MakeCase navigates each one and hands back the
	// element it cut, so a path that is right by accident of ordering fails
	// here. This is the assertion that covers the nested shapes' *locations*
	// rather than their number.
	for _, inst := range got {
		c, err := MakeCase([]byte(nestedShapes), inst)
		if err != nil {
			t.Errorf("%s at %s: %v", inst.Operator, pathString(inst), err)
			continue
		}
		if !strings.Contains(string(c.Expected), `"`+inst.Operator+`"`) {
			t.Errorf("%s at %s: cut %s", inst.Operator, pathString(inst), c.Expected)
		}
	}
}
