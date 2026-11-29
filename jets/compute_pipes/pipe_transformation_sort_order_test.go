package compute_pipes

import (
	"cmp"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests that sort_by orders every value a record can hold in one total order:
// nil first, then the numbers (as numbers, whatever their Go type), then the
// strings and byte strings, then the date-times, then any other value by its
// text; and that where the comparison sort_by used until 2026-11-28 already gave
// a total order (strings, int and int64, float64, date-times) the order is the
// same, record for record.

// keyText writes a key value with its Go type, so that 9 and "9" read apart.
func keyText(v any) string {
	if b, ok := v.([]byte); ok {
		return fmt.Sprintf("[]byte:%s", b)
	}
	return fmt.Sprintf("%T:%v", v, v)
}

// sortByFirst sorts records whose first column holds values with sort_by on that
// column and returns the first column of the output.
func sortByFirst(t *testing.T, values []any) []string {
	t.Helper()
	in := make([]*[]any, 0, len(values))
	for i, v := range values {
		in = append(in, &[]any{v, "x", fmt.Sprint(i)})
	}
	_, out := runSort(t, mergeKeyChannel("in", "none"), &SortSpec{SortByColumn: []string{"first"}}, in)
	got := make([]string, 0, len(out))
	for _, r := range out {
		got = append(got, keyText(r[0]))
	}
	return got
}

// Each type the earlier comparison did not order, in an order it left as it was.
func TestSortByTotalOrder(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		name     string
		in, want []any
	}{
		{"nil with strings", []any{"b", nil, "a"}, []any{nil, "a", "b"}},
		{"nil with numbers", []any{int64(2), nil, int64(1)}, []any{nil, int64(1), int64(2)}},
		{"nil repeated", []any{"a", nil, "b", nil, "a"}, []any{nil, nil, "a", "a", "b"}},
		{"byte strings", []any{[]byte("c"), []byte("a"), []byte("b")}, []any{[]byte("a"), []byte("b"), []byte("c")}},
		{"bools", []any{true, false}, []any{false, true}},
		{"int32", []any{int32(3), int32(1), int32(2)}, []any{int32(1), int32(2), int32(3)}},
		{"uint64", []any{uint64(3), uint64(1), uint64(2)}, []any{uint64(1), uint64(2), uint64(3)}},
		{"float32", []any{float32(2.5), float32(0.5), float32(1.5)}, []any{float32(0.5), float32(1.5), float32(2.5)}},
		{"integer widths", []any{int16(3), uint8(1), int32(2), uint(4)}, []any{uint8(1), int32(2), int16(3), uint(4)}},
		{"int and float64", []any{2, 1.5, 1}, []any{1, 1.5, 2}},
		{"NaN", []any{2.0, nan, 1.0}, []any{nan, 1.0, 2.0}},
		{"strings and numbers", []any{"8", 9, "10"}, []any{9, "10", "8"}},
		{"strings and byte strings", []any{"c", []byte("a"), "b"}, []any{[]byte("a"), "b", "c"}},
	}
	for _, c := range cases {
		want := make([]string, 0, len(c.want))
		for _, v := range c.want {
			want = append(want, keyText(v))
		}
		if got := sortByFirst(t, c.in); !slices.Equal(got, want) {
			t.Errorf("%s: sort_by gives %v, want %v", c.name, got, want)
		}
	}
}

// sortByEarlierOrder is sort_by as it sorted until 2026-11-28 on the values
// where that comparison was a total order (strings, int and int64 together or
// apart, float64, date-times), made stable as sort_by is since 2026-11-29
// (until then records with equal keys came out in an order of the sort's own
// making, so no reference could predict it). The comparison itself, CmpRecord,
// was removed on 2026-11-29 with nothing calling it; earlierOrder is what it did
// on those values.
func sortByEarlierOrder(records []*[]any, sortBy []int) {
	slices.SortStableFunc(records, func(lhs, rhs *[]any) int {
		for _, pos := range sortBy {
			if c := earlierOrder((*lhs)[pos], (*rhs)[pos]); c != 0 {
				return c
			}
		}
		return 0
	})
}

// earlierOrder compares two values of the types TestSortByOrderUnchangedWhereTotal
// generates as the comparison sort_by used until 2026-11-28 compared them:
// strings as strings, int and int64 as int64, float64 as float64, date-times
// by their instant.
func earlierOrder(lhs, rhs any) int {
	asInt := func(v any) (int64, bool) {
		switch n := v.(type) {
		case int:
			return int64(n), true
		case int64:
			return n, true
		}
		return 0, false
	}
	if l, ok := asInt(lhs); ok {
		if r, ok := asInt(rhs); ok {
			return cmp.Compare(l, r)
		}
	}
	switch l := lhs.(type) {
	case string:
		return strings.Compare(l, rhs.(string))
	case float64:
		return cmp.Compare(l, rhs.(float64))
	case time.Time:
		return l.Compare(rhs.(time.Time))
	}
	panic(fmt.Sprintf("earlierOrder: %T against %T", lhs, rhs))
}

// Where the earlier comparison was a total order, sort_by gives the same output,
// record for record, ties in arrival order: strings (case kept), int, int64, the two
// together, float64 and date-times, on one column and on two.
func TestSortByOrderUnchangedWhereTotal(t *testing.T) {
	rng := rand.New(rand.NewSource(20261128))
	gen := map[string]func() any{
		"string": func() any {
			var b strings.Builder
			for range rng.Intn(4) {
				b.WriteByte("aAbB1 "[rng.Intn(6)])
			}
			return b.String()
		},
		"int":   func() any { return rng.Intn(20) - 10 },
		"int64": func() any { return int64(rng.Intn(20) - 10) },
		"int and int64": func() any {
			if rng.Intn(2) == 0 {
				return rng.Intn(20) - 10
			}
			return int64(rng.Intn(20) - 10)
		},
		"float64": func() any { return float64(rng.Intn(40)-20) / 4 },
		"time": func() any {
			return time.Date(2026, 1, 1+rng.Intn(10), 0, 0, 0, 0, time.UTC)
		},
	}
	for name, g := range gen {
		for _, n := range []int{5, 50, 500} {
			for _, cols := range [][]string{{"first"}, {"first", "last"}} {
				var in, old []*[]any
				for i := range n {
					r := []any{g(), g(), fmt.Sprint(i)}
					in = append(in, &r)
					c := slices.Clone(r)
					old = append(old, &c)
				}
				sortBy := []int{0}
				if len(cols) == 2 {
					sortBy = []int{0, 1}
				}
				sortByEarlierOrder(old, sortBy)
				_, out := runSort(t, mergeKeyChannel("in", "none"), &SortSpec{SortByColumn: cols}, in)
				for i := range out {
					if out[i][2] != (*old[i])[2] {
						t.Errorf("%s, %d records, sort_by %v: record %d is %v, was %v", name, n, cols, i, out[i], *old[i])
						break
					}
				}
			}
		}
	}
}

// A merge on columns after a sort_by on the same columns matches every key, for
// every type of value: the two compare in one order.
func TestMergeOnColumnsAgreesWithSortByOnEveryType(t *testing.T) {
	cases := []struct {
		name         string
		main, merged []any // the keys of m0, m1, m2 and of s0, s1, s2
	}{
		{"nil and strings", []any{nil, "a", "b"}, []any{nil, "a", "b"}},
		{"byte strings", []any{[]byte("a"), []byte("b"), []byte("c")}, []any{[]byte("a"), []byte("b"), []byte("c")}},
		{"bools", []any{nil, false, true}, []any{nil, false, true}},
		{"int32", []any{int32(1), int32(2), int32(3)}, []any{int32(1), int32(2), int32(3)}},
		{"int32 and int64", []any{int32(1), int32(2), int32(3)}, []any{int64(1), int64(2), int64(3)}},
		{"int and float64", []any{1, 2, 3}, []any{1.0, 2.0, 3.0}},
		{"float32 and float64", []any{float32(0.5), float32(1.5), float32(2.5)}, []any{0.5, 1.5, 2.5}},
		{"byte strings and strings", []any{[]byte("a"), []byte("b"), []byte("c")}, []any{"a", "b", "c"}},
	}
	// Each stream arrives out of order: the third key, the first, the second.
	scramble := func(keys []any, prefix string) [][]any {
		var r [][]any
		for _, i := range []int{2, 0, 1} {
			r = append(r, []any{keys[i], "x", fmt.Sprintf("%s%d", prefix, i)})
		}
		return r
	}
	for _, c := range cases {
		got := fmt.Sprint(sortThenMerge(t, []string{"first"}, scramble(c.main, "m"), scramble(c.merged, "s")))
		if want := "[[m0 s0] [m1 s1] [m2 s2]]"; got != want {
			t.Errorf("%s: bundles %s, want %s", c.name, got, want)
		}
	}
}

// cmpKeyValue is a total order (reflexive, antisymmetric, transitive) on values
// of every kind a record can hold, mixed: integers past 2^53 against floats,
// NaN and the infinities, strings against byte strings and numbers, date-times,
// and values of other types.
func TestCmpKeyValueIsATotalOrder(t *testing.T) {
	p53 := int64(1) << 53
	t0 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	values := []any{
		nil,
		0, -1, int8(-1), int16(7), int32(7), int64(7), p53, p53 + 1, int64(math.MinInt64),
		uint(7), uint8(0), uint16(7), uint32(7), uint64(math.MaxUint64), uint64(p53 + 1),
		0.0, math.Copysign(0, -1), 0.5, -0.5, 7.0, float32(7), float64(p53), math.Inf(1), math.Inf(-1), math.NaN(),
		"", "10", "9", "a", "A", "ab", []byte("10"), []byte("a"), []byte{},
		t0, t0.Add(time.Second), t0.In(time.FixedZone("x", 3600)),
		true, false, []any{1}, []string{"x"}, struct{}{},
	}
	for _, a := range values {
		if c := cmpKeyValue(a, a); c != 0 {
			t.Errorf("cmpKeyValue(%s, itself) = %d", keyText(a), c)
		}
		for _, b := range values {
			ab, ba := cmpKeyValue(a, b), cmpKeyValue(b, a)
			if ab != -ba {
				t.Errorf("cmpKeyValue(%s, %s) = %d, the other way %d", keyText(a), keyText(b), ab, ba)
			}
			for _, c := range values {
				bc, ac := cmpKeyValue(b, c), cmpKeyValue(a, c)
				if ab <= 0 && bc <= 0 && ac > 0 {
					t.Errorf("not transitive: %s <= %s <= %s, but cmpKeyValue(%s, %s) = %d",
						keyText(a), keyText(b), keyText(c), keyText(a), keyText(c), ac)
				}
			}
		}
	}
	// A few values the order places: nil, numbers, strings, date-times, the rest.
	for _, c := range []struct {
		lhs, rhs any
		want     int
	}{
		{nil, math.Inf(-1), -1},
		{math.NaN(), math.Inf(-1), -1},
		{uint64(math.MaxUint64), math.Inf(1), -1},
		{p53 + 1, float64(p53), 1},
		{int32(7), 7.0, 0},
		{float32(0.5), 0.5, 0},
		{math.Inf(1), "", -1},
		{"z", t0, -1},
		{t0, t0.In(time.FixedZone("x", 3600)), 0},
		{t0, false, -1},
		{false, true, -1},
	} {
		if got := cmpKeyValue(c.lhs, c.rhs); got != c.want {
			t.Errorf("cmpKeyValue(%s, %s) = %d, want %d", keyText(c.lhs), keyText(c.rhs), got, c.want)
		}
	}
}
