package schema

import (
	"slices"
	"testing"
)

func TestSourceConfigDomainKeys(t *testing.T) {
	for _, c := range []struct {
		json string
		want []string
	}{
		{`"Claim_ID"`, []string{"Claim"}},
		{`["a", "b"]`, []string{"Claim"}},
		{`{"Claim":"Claim_ID","Eligibility":["a","b"]}`, []string{"Claim", "Eligibility"}},
		{`{"Claim":"Claim_ID","jets:hashing_override":"none"}`, []string{"Claim"}},
	} {
		got, err := SourceConfigDomainKeys("Claim", c.json)
		if err != nil {
			t.Fatalf("%s: %v", c.json, err)
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.json, got, c.want)
		}
	}
	for _, bad := range []string{"", "{", "12"} {
		if got, err := SourceConfigDomainKeys("Claim", bad); err == nil {
			t.Errorf("%q: got %v, want an error", bad, got)
		}
	}
}
