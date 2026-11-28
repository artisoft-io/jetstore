package jetrules_native_adaptor

// Capture the evaluation population's prompts, so the infer benchmark can measure a backend
// without running a rule session per record.
//
// # Why the prompts are captured rather than generated in the benchmark
//
// The benchmark drives the **infer operator**, which lives in `compute_pipes`;
// the rule session lives here, in a package that imports `compute_pipes`. So the
// benchmark cannot build its own prompts without an import cycle, and the
// alternative - a third copy of the projection - is the seam already
// recorded for the response schema and the medication separator.
//
// **Capturing is faithful only because the encoder's order was fixed.** Until 2026-09-10 the
// encoder's list order varied between processes, so a captured prompt was one
// sample of many and a benchmark reading it would have measured a prompt no
// later run produced. The TOON is now byte-identical between runs, which is what
// makes a file on disk as good as the session that wrote it.
//
// **What it captures is the model arm's prompt exactly**: `evalPromptExclusions`
// is the same constant the side-by-side test runs with, so a latency figure and an accuracy
// figure are taken over the same bytes.

import (
	"encoding/json"
	"os"
	"testing"
)

// evalPrompt is one member's serialised claim summary.
type evalPrompt struct {
	MemberID string `json:"member_id"`
	Toon     string `json:"toon"`
}

// TestCaptureTheEvaluationPrompts writes the 22 prompts to the path in
// JETS_EVAL_PROMPTS and skips when it is unset, so an ordinary run does nothing.
func TestCaptureTheEvaluationPrompts(t *testing.T) {
	out := os.Getenv("JETS_EVAL_PROMPTS")
	if out == "" {
		t.Skip("JETS_EVAL_PROMPTS is not set; see the header of this file")
	}
	requireCompiledWorkspace(t)
	p := evalLoadPopulation(t)

	prompts := make([]evalPrompt, 0, len(p.memberIDs))
	for _, id := range p.memberIDs {
		s, rm := ruleSessionOver(t, evalFixture(p, id))
		pr := readProjection(t, s, rm)
		prompts = append(prompts, evalPrompt{
			MemberID: id,
			Toon:     evalEncodeString(t, s, pr.briefing, "toon", evalPromptExclusions),
		})
	}
	b, err := json.MarshalIndent(prompts, "", "  ")
	if err != nil {
		t.Fatalf("marshalling the prompts: %v", err)
	}
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatalf("writing %s: %v", out, err)
	}
	t.Logf("wrote %d prompts to %s", len(prompts), out)
}
