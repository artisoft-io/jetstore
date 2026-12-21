package control

import (
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
)

// TestAckStatusCoversEveryOutcome holds the intake to the contract's
// vocabulary of ack.outcome: every outcome moves its request to a status of
// its own, and an outcome the intake has no case for is not read as accepted.
func TestAckStatusCoversEveryOutcome(t *testing.T) {
	var outcomes []string
	for _, f := range contract.FieldsOf(string(contract.KindAck)) {
		if f.Name == "outcome" {
			outcomes = f.Vocabulary
		}
	}
	if len(outcomes) == 0 {
		t.Fatal("the contract names no ack outcome")
	}
	seen := map[string]string{}
	for _, o := range outcomes {
		status, known := ackStatus(o)
		if !known {
			t.Errorf("the intake has no case for the outcome %q", o)
			continue
		}
		if prev, dup := seen[status]; dup {
			t.Errorf("the outcomes %q and %q both move a request to %q", prev, o, status)
		}
		seen[status] = o
	}
	if status, known := ackStatus("deferred"); known {
		t.Errorf("an outcome the intake does not know moves a request to %q", status)
	}
	if got, _ := ackStatus(contract.AckAccepted); got != StatusAccepted {
		t.Errorf("accepted moves a request to %q", got)
	}
	if got, _ := ackStatus(contract.AckRefused); got != StatusRefused {
		t.Errorf("refused moves a request to %q", got)
	}
}
