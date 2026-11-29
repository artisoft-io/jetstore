package compute_pipes

import (
	"testing"

	"github.com/google/uuid"
)

// Tests for the hash operator's expr with compute_domain_key: the domain key of
// one column, hashed by the algorithm the composite_expr and domain_key paths use
// (the domain keys' hashing override, then JETS_DOMAIN_KEY_HASH_ALGO, then none),
// upper-cased as a one-part domain key is (unless the hashing override is none),
// and a null read as an empty value.

// exprDomainKeySource is a source with columns seq, a and b, whose domain keys
// spec has the hashing override given ("" for none).
func exprDomainKeySource(override string) *InputChannel {
	columns := map[string]int{"seq": 0, "a": 1, "b": 2}
	return &InputChannel{
		Name:    "in",
		Columns: &columns,
		DomainKeySpec: &DomainKeysSpec{
			HashingOverride: override,
			DomainKeys: map[string]*DomainKeyInfo{
				"B": {KeyExpr: []string{"b"}, ObjectType: "B"},
			},
		},
	}
}

// withHashingEnv sets the hashing algorithm and seed read from the environment
// for the duration of the test.
func withHashingEnv(t *testing.T, algo string) {
	t.Helper()
	savedAlgo, savedSeed := HashingAlgo, HashingSeed
	t.Cleanup(func() { HashingAlgo, HashingSeed = savedAlgo, savedSeed })
	HashingAlgo = algo
	HashingSeed = uuid.MustParse("38dfae30-f8c9-1111-9dfe-62e96ab8a622")
}

func domainKeyOf(t *testing.T, source *InputChannel, expr *HashExpression, record []any) any {
	t.Helper()
	ctx := &BuilderContext{done: make(chan struct{})}
	h, err := ctx.NewHashEvaluator(source, expr)
	if err != nil {
		t.Fatalf("%v: %v", expr, err)
	}
	got, err := h.ComputeHash(record)
	if err != nil {
		t.Fatalf("%v on %v: %v", expr, record, err)
	}
	return got
}

// The expr is hashed as the other domain-key paths hash: by the override, then
// the environment, then none; upper-cased unless the hashing override is none,
// where it is the value as it is; and it is the key a one-column composite_expr
// and a one-part domain_key give for the same column.
func TestHashExprComputeDomainKeyHashes(t *testing.T) {
	record := []any{"r1", "x", "Smith"}
	sha1Of := func(s string) string { return uuid.NewSHA1(HashingSeed, []byte(s)).String() }
	md5Of := func(s string) string { return uuid.NewMD5(HashingSeed, []byte(s)).String() }
	for _, tc := range []struct {
		name, override, env string
		want                func() string
	}{
		{"override sha1", "sha1", "md5", func() string { return sha1Of("SMITH") }},
		{"override md5", "md5", "sha1", func() string { return md5Of("SMITH") }},
		{"environment sha1", "", "sha1", func() string { return sha1Of("SMITH") }},
		{"environment md5", "", "md5", func() string { return md5Of("SMITH") }},
		{"override none", "none", "sha1", func() string { return "Smith" }},
		{"environment none", "", "none", func() string { return "SMITH" }},
		{"no algorithm: none", "", "", func() string { return "SMITH" }},
	} {
		withHashingEnv(t, tc.env)
		source := exprDomainKeySource(tc.override)
		got := domainKeyOf(t, source, &HashExpression{Expr: "b", ComputeDomainKey: true}, record)
		if got != tc.want() {
			t.Errorf("%s: expr domain key %v, want %v", tc.name, got, tc.want())
		}
		// The same key as a one-column composite_expr and a one-part domain_key.
		for _, other := range []*HashExpression{
			{CompositeExpr: []string{"b"}, ComputeDomainKey: true},
			{DomainKey: "B", ComputeDomainKey: true},
		} {
			if o := domainKeyOf(t, source, other, record); o != got {
				t.Errorf("%s: expr domain key %v, %v gives %v", tc.name, got, other, o)
			}
		}
	}
}

// A null in the expr's column is an empty value, as a null part of a composite
// key is: with none an empty domain key, otherwise the hash of an empty value. It
// is not a row issue (a column the record has), and a value that is not a string
// is its text, as in the other paths.
func TestHashExprComputeDomainKeyNull(t *testing.T) {
	for _, override := range []string{"none", "sha1", "md5"} {
		withHashingEnv(t, "sha1")
		source := exprDomainKeySource(override)
		ctx := &BuilderContext{done: make(chan struct{})}
		h, err := ctx.NewHashEvaluator(source, &HashExpression{Expr: "b", ComputeDomainKey: true})
		if err != nil {
			t.Fatal(err)
		}
		var issues []issue
		reportRowIssuesTo(&hashColumnEval{hashEvaluator: h}, collectIssues(&issues))
		got, err := h.ComputeHash([]any{"r1", "x", nil})
		if err != nil {
			t.Fatalf("%s: a null in the expr column: %v", override, err)
		}
		want := domainKeyOf(t, source, &HashExpression{CompositeExpr: []string{"b"}, ComputeDomainKey: true}, []any{"r1", "x", nil})
		if got != want {
			t.Errorf("%s: domain key of a null %v, composite_expr gives %v", override, got, want)
		}
		if override == "none" && got != "" {
			t.Errorf("%s: domain key of a null %q, want an empty value", override, got)
		}
		if len(issues) != 0 {
			t.Errorf("%s: a null in a column the record has reported %v", override, issues)
		}
		got, err = h.ComputeHash([]any{"r1", "x", 42})
		if err != nil {
			t.Fatalf("%s: an integer in the expr column: %v", override, err)
		}
		if override == "none" && got != "42" {
			t.Errorf("%s: domain key of 42 is %v", override, got)
		}
	}
}

// Without compute_domain_key the expr is hashed for partitioning as before,
// whatever the hashing algorithm: FNV-1a of the value as it is.
func TestHashExprWithoutDomainKeyUnchanged(t *testing.T) {
	withHashingEnv(t, "sha1")
	source := exprDomainKeySource("sha1")
	got := domainKeyOf(t, source, &HashExpression{Expr: "b", NoPartitions: true}, []any{"r1", "x", "Smith"})
	if want := Hash([]byte("Smith"), 0); got != want {
		t.Errorf("expr hash %v, want %v", got, want)
	}
}

// With neither a hashing override nor JETS_DOMAIN_KEY_HASH_ALGO, a domain key is
// computed with none, as the installation reference says, on every path: the
// key value, upper-cased by the domain keys' rule, not hashed. Until 2026-11-29
// the composite_expr and domain_key paths refused the step (unknown hashing algo).
func TestComputeDomainKeyNoAlgorithmIsNone(t *testing.T) {
	withHashingEnv(t, "")
	source := exprDomainKeySource("")
	record := []any{"r1", "x", "Smith"}
	for _, expr := range []*HashExpression{
		{CompositeExpr: []string{"b"}, ComputeDomainKey: true},
		{DomainKey: "B", ComputeDomainKey: true},
	} {
		if got := domainKeyOf(t, source, expr, record); got != "SMITH" {
			t.Errorf("%v: domain key %v, want SMITH", expr, got)
		}
	}
}
