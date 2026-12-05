package compute_pipes

import (
	"testing"
)

// A domain key is made from its columns as they are cast: a text cell is
// trimmed when cast (castToRdfTypeFromTxt), so a value padded with white space
// is the same value as the one without, and must make the same domain key. It
// was made from the raw value, so padded and unpadded records had two domain
// keys and grouped apart while the rules read them as one entity.

// The cast the rules see: the padded and unpadded values are one value.
func TestCastTrimsText(t *testing.T) {
	for _, v := range []string{"m123", " m123", "m123  ", "\tm123 "} {
		got, err := CastToRdfType(v, "text", new(false))
		if err != nil || got != "m123" {
			t.Fatalf("CastToRdfType(%q) = %v, %v; want m123", v, got, err)
		}
	}
}

// The domain key computed by the hash operator, and the one sort and group_by
// read, are the same for padded and unpadded values, under each hashing.
func TestDomainKeyIgnoresPadding(t *testing.T) {
	keyExprs := map[string][]string{
		"Member": {"first"},
		"Person": {"remove_mi(first)", "last", "format_date(dob)"},
	}
	plain := []any{"m123", "smith", "2001-03-15", "r1", "10"}
	padded := []any{"  m123 ", "smith  ", " 2001-03-15", "r2", "10"}
	for _, override := range []string{"sha1", "md5", ""} {
		source := dkTestSource(override, keyExprs)
		for name, keyExpr := range keyExprs {
			if a, b := hashDomainKey(t, source, name, plain), hashDomainKey(t, source, name, padded); a != b {
				t.Errorf("override %q, %s: padded record has domain key %q, unpadded %q", override, name, b, a)
			}
			dkv, err := newDomainKeyValue(source, keyExpr)
			if err != nil {
				t.Fatal(err)
			}
			a, _ := dkv.value(&plain)
			b, _ := dkv.value(&padded)
			if a != b {
				t.Errorf("override %q, %s: padded record has domain key value %q, unpadded %q", override, name, b, a)
			}
		}
	}
}

// remove_mi on a padded name removes the middle initial, as on the trimmed one.
func TestRemoveMiIgnoresPadding(t *testing.T) {
	source := dkTestSource("sha1", map[string][]string{"Person": {"remove_mi(first)", "last"}})
	a := hashDomainKey(t, source, "Person", []any{"martin f", "smith", "", "r1", ""})
	b := hashDomainKey(t, source, "Person", []any{"martin f ", " smith", "", "r2", ""})
	c := hashDomainKey(t, source, "Person", []any{"martin", "smith", "", "r3", ""})
	if a != b || a != c {
		t.Errorf("domain keys %q, %q, %q; want one", a, b, c)
	}
}

// A part that is only white space writes nothing, as a null does, and the cast
// reads it as a null. Override none, so the key is the value it is made of.
func TestBlankPartIsANull(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"Pair": {"first", "last"}})
	saved := DomainKeyDelimit
	defer func() { DomainKeyDelimit = saved }()
	DomainKeyDelimit = "|"
	if a, b := hashDomainKey(t, source, "Pair", []any{"m1", "   ", "", "", ""}),
		hashDomainKey(t, source, "Pair", []any{"m1", nil, "", "", ""}); a != b || a != "M1|" {
		t.Errorf("blank part: %q, null part: %q; want M1| for both", a, b)
	}
	if v, _ := CastToRdfType("   ", "text", new(false)); v != nil {
		t.Errorf("cast of a blank cell = %v, want nil", v)
	}
}

// Partitioning on a domain key sends padded and unpadded records to the same
// partition, so the records of one domain key meet in one partition.
func TestDomainKeyPartitionIgnoresPadding(t *testing.T) {
	source := dkTestSource("sha1", map[string][]string{"Member": {"first"}})
	ctx := &BuilderContext{done: make(chan struct{})}
	h, err := ctx.NewHashEvaluator(source, &HashExpression{DomainKey: "Member", NbrJetsPartitionsAny: 1000})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := h.ComputeHash([]any{"m123", "", "", "", ""})
	b, _ := h.ComputeHash([]any{" m123  ", "", "", "", ""})
	if a != b {
		t.Errorf("padded record in partition %v, unpadded in %v", b, a)
	}
}

// A one-part domain key under hashing override none is used as it is: it may
// hold a domain key already computed, and is neither upper-cased nor trimmed.
func TestOnePartOverrideNoneKeyIsUsedAsIs(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"Member": {"first"}})
	if got := hashDomainKey(t, source, "Member", []any{" abc ", "", "", "", ""}); got != " abc " {
		t.Errorf("domain key %q, want the value as it is", got)
	}
}
