package compute_pipes

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/utils"
)

// cmpRecordValues holds every type CmpRecord handles (string, int, int64,
// float64, time.Time), nil, and some it does not, with strings that parse as
// numbers and strings that do not.
func cmpRecordValues() []any {
	return []any{
		nil,
		"", "a", "abc", "5", "10", "1.5", "-3", "NaN", "2026-01-01",
		0, 5, -1, 10, 1_700_000_000,
		int64(5), int64(-3), int64(1_700_000_000),
		1.5, 5.0, -0.5, 2.5, math.NaN(), math.Inf(1),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Unix(5, 0).UTC(),
		true, false, []byte("a"), int32(5), float32(1.5), uint(5),
	}
}

func cmpRecordText(v any) string {
	return fmt.Sprintf("%T(%v)", v, v)
}

// CmpRecord is antisymmetric: CmpRecord(a, b) == -CmpRecord(b, a), on every pair
// of values, whatever their types. Until 2026-11-29 it was not across types: a
// string against a number compared as text one way and as a number the other,
// with 0 when the string did not parse; an int against a float64 truncated the
// float one way and not the other; a number against a type it does not handle
// compared with 0 one way and was 0 the other; and a date-time or an unhandled
// value against a string was 0 one way and text the other.
func TestCmpRecordIsAntisymmetric(t *testing.T) {
	values := cmpRecordValues()
	for _, a := range values {
		for _, b := range values {
			if ab, ba := CmpRecord(a, b), CmpRecord(b, a); ab != -ba {
				t.Errorf("CmpRecord(%s, %s) = %d, CmpRecord(%s, %s) = %d",
					cmpRecordText(a), cmpRecordText(b), ab, cmpRecordText(b), cmpRecordText(a), ba)
			}
		}
	}
}

// Where the two orders already agreed (oldCmpRecord(a, b) == -oldCmpRecord(b, a)),
// which is every pair of one type and every pair of an int and an int64, CmpRecord
// gives what it gave.
func TestCmpRecordKeepsEveryAntisymmetricResult(t *testing.T) {
	values := cmpRecordValues()
	kept := 0
	for _, a := range values {
		for _, b := range values {
			old := oldCmpRecord(a, b)
			if old != -oldCmpRecord(b, a) {
				continue
			}
			kept++
			if got := CmpRecord(a, b); got != old {
				t.Errorf("CmpRecord(%s, %s) = %d, was %d", cmpRecordText(a), cmpRecordText(b), got, old)
			}
		}
	}
	if kept == 0 {
		t.Fatal("no pair to check")
	}
}

// Where the two orders disagreed, the rule each pair now follows, in both orders.
func TestCmpRecordAcrossTypes(t *testing.T) {
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		what     string
		lhs, rhs any
		want     int
	}{
		// A string against a number compares as the number it parses as.
		{"a string that parses, against an int", "10", 9, 1},
		{"a string that parses, against an int64", "-3", int64(2), -1},
		{"a string that parses, against a float64", "1.5", 1.25, 1},
		{"a string that parses as a float, against an int: the int's parse truncates it", "1.5", 1, 0},
		// ... and as text when it does not parse, as the string's order compared it.
		{"a string that does not parse, against an int", "abc", 5, 1},
		{"an empty string against an int", "", 5, -1},
		{"a string that does not parse, against a float64", "abc", 1.5, 1},
		// An int and a float64 compare as float64, the float never truncated.
		{"an int against a float64 with a fraction", 1, 1.5, -1},
		{"an int64 against a float64 with a fraction", int64(2), 1.5, 1},
		{"an int against an equal float64", 5, 5.0, 0},
		// A number against a type CmpRecord does not handle is incomparable.
		{"an int against a bool", 5, true, 0},
		{"an int64 against an int32", int64(-3), int32(5), 0},
		{"a float64 against a float32", 1.5, float32(1.5), 0},
		// Any value against a string compares as text, as the string's order compared it.
		{"a date-time against a string", date, "2026", 1},
		{"a byte string against a string: its text is [97]", []byte("a"), "b", -1},
		{"a bool against a string", true, "true", 0},
	}
	for _, c := range cases {
		if got := CmpRecord(c.lhs, c.rhs); got != c.want {
			t.Errorf("%s: CmpRecord(%s, %s) = %d, want %d", c.what, cmpRecordText(c.lhs), cmpRecordText(c.rhs), got, c.want)
		}
		if got := CmpRecord(c.rhs, c.lhs); got != -c.want {
			t.Errorf("%s: CmpRecord(%s, %s) = %d, want %d", c.what, cmpRecordText(c.rhs), cmpRecordText(c.lhs), got, -c.want)
		}
	}
}

// oldCmpRecord is CmpRecord as it compared until 2026-11-29.
func oldCmpRecord(lhs any, rhs any) int {
	var err error
	if lhs == nil || rhs == nil {
		return 0
	}
	switch lhsv := lhs.(type) {
	case string:
		switch rhsv := rhs.(type) {
		case string:
			return strings.Compare(lhsv, rhsv)
		default:
			return strings.Compare(lhsv, fmt.Sprintf("%v", rhsv))
		}
	case int:
		var vv int64
		switch rhsv := rhs.(type) {
		case string:
			v, err := utils.String2Int(rhsv)
			if err != nil {
				return 0
			}
			vv = int64(v)
		case int:
			vv = int64(rhsv)
		case int64:
			vv = rhsv
		case float64:
			vv = int64(rhsv)
		case time.Time:
			vv = rhsv.Unix()
		}
		return cmpInt64(int64(lhsv), vv)
	case int64:
		var vv int64
		switch rhsv := rhs.(type) {
		case string:
			v, err := utils.String2Int(rhsv)
			if err != nil {
				return 0
			}
			vv = int64(v)
		case int:
			vv = int64(rhsv)
		case int64:
			vv = rhsv
		case float64:
			vv = int64(rhsv)
		case time.Time:
			vv = rhsv.Unix()
		}
		return cmpInt64(lhsv, vv)
	case float64:
		var vv float64
		switch rhsv := rhs.(type) {
		case string:
			vv, err = strconv.ParseFloat(rhsv, 64)
			if err != nil {
				return 0
			}
		case int:
			vv = float64(rhsv)
		case int64:
			vv = float64(rhsv)
		case float64:
			vv = rhsv
		case time.Time:
			vv = float64(rhsv.Unix())
		}
		return cmpFloat64(lhsv, vv)
	case time.Time:
		switch rhsv := rhs.(type) {
		case time.Time:
			return lhsv.Compare(rhsv)
		case int:
			return cmpInt64(lhsv.Unix(), int64(rhsv))
		case int64:
			return cmpInt64(lhsv.Unix(), rhsv)
		case float64:
			return cmpFloat64(float64(lhsv.Unix()), rhsv)
		}
	}
	return 0
}
