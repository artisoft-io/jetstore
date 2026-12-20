package contract

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/artisoft-io/jetstore/jets/runbook"
)

// checkList reads the values of a CHECK constraint `name` in the agentic
// audit DDL, which is generated from the domain model and is what the source
// tables admit.
func checkList(t *testing.T, ddl, name string) []string {
	t.Helper()
	re := regexp.MustCompile(`CONSTRAINT ` + name + `\s+CHECK \(([^)]*)\)`)
	m := re.FindStringSubmatch(ddl)
	if m == nil {
		t.Fatalf("agent_audit.sql has no CHECK constraint %s", name)
	}
	var out []string
	for _, v := range regexp.MustCompile(`'([a-z0-9_]+)'`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, v[1])
	}
	return out
}

// The contract's copies of the source vocabularies are the sources'. A
// value added to a source is refused at encoding until it is added here,
// which is the safe direction; this test says which list to change.
func TestVocabulariesMatchTheirSource(t *testing.T) {
	buf, err := os.ReadFile("../../agentic/audit/agent_audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	ddl := string(buf)
	for name, vocab := range map[string][]string{
		"anomaly_signal_type_ck":       vocabSignalTypes,
		"anomaly_subject_type_ck":      vocabSubjectTypes,
		"hypothesis_cause_category_ck": vocabCauseCategories,
		"hypothesis_locus_ck":          vocabLoci,
	} {
		if got := checkList(t, ddl, name); !slices.Equal(got, vocab) {
			t.Errorf("%s admits %v; the contract has %v", name, got, vocab)
		}
	}
	for _, c := range []struct {
		name        string
		got, source []string
	}{
		{"run statuses", vocabRunStatuses, []string{runbook.RunRunning, runbook.RunPaused, runbook.RunCompleted, runbook.RunFailed, runbook.RunAborted}},
		{"step statuses", vocabStepStatuses, []string{runbook.StepPending, runbook.StepRunning, runbook.StepWaiting,
			runbook.StepAwaitingConfirmation, runbook.StepAwaitingInput, runbook.StepCompleted, runbook.StepFailed,
			runbook.StepSkipped, runbook.StepDenied, runbook.StepInterrupted}},
		{"step types", vocabStepTypes, stepTypes()},
	} {
		if !slices.Equal(c.got, c.source) {
			t.Errorf("%s: the contract has %v, jets/runbook %v", c.name, c.got, c.source)
		}
	}
}

func stepTypes() []string {
	var out []string
	for _, s := range []runbook.StepType{runbook.StepQuery, runbook.StepDDL, runbook.StepAssert, runbook.StepWait,
		runbook.StepRepeat, runbook.StepPause, runbook.StepManual, runbook.StepStartPending, runbook.StepStartPipeline,
		runbook.StepPutSchemaEvent, runbook.StepCompile} {
		out = append(out, string(s))
	}
	return out
}
