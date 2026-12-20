package contract_test

import (
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// A batch id is its object's name and a request id names its objects, so the
// contract's ids and stack_ids are the transport's. An external test package,
// so that the transport may import the contract without a cycle.
func TestIDsAreTransportNames(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 30, 12, 123000000, time.UTC)
	for i := 0; i < 50; i++ {
		if id := contract.NewID(now); transport.ValidateName(id) != nil {
			t.Fatalf("the transport refuses the contract's id %q", id)
		}
		if name := transport.NewName(now); !contract.ValidID(name) {
			t.Fatalf("the contract refuses the transport's name %q", name)
		}
	}
	for _, s := range []string{"spoke-a", "a", "0", "Spoke", "-a", "a_b", "a.b", "a/b",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if contract.ValidStackID(s) != (transport.ValidateStackID(s) == nil) {
			t.Errorf("stack_id %q: the contract and the transport disagree", s)
		}
	}
}
