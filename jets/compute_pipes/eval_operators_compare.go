package compute_pipes

import (
	"fmt"
	"strconv"
	"time"

	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// The comparisons opEqual, opLT and opLE (eval_operators.go) share the reading
// of their two sides, so that every pair of types one of them accepts one way
// round it accepts the other way round, and answers as its mirror does.
//
// A side is a text, a date (time.Time), or a number of one of five Go types
// (int, int64, uint, uint64, float64). Two numbers compare by value: as doubles
// when either is a float64, otherwise exactly, a negative int being less than
// every uint and equal to none. A text against a number is read as that number,
// and a text against a date is read as a date.
//
// An error names the two sides in the order they were given, and a text that
// does not read as the other side's type carries the parse error.

// cmpNumber is a numeric side of a comparison, read from one of the five Go
// types. Exactly one of i, u and f is meaningful, as kind says.
type cmpNumber struct {
	kind cmpNumberKind
	i    int64
	u    uint64
	f    float64
}

type cmpNumberKind int

const (
	cmpSigned cmpNumberKind = iota
	cmpUnsigned
	cmpFloat
)

// asCmpNumber returns v as a number, and false when v is not one of the five
// numeric types a comparison accepts.
func asCmpNumber(v any) (cmpNumber, bool) {
	switch vv := v.(type) {
	case int:
		return cmpNumber{kind: cmpSigned, i: int64(vv)}, true
	case int64:
		return cmpNumber{kind: cmpSigned, i: vv}, true
	case uint:
		return cmpNumber{kind: cmpUnsigned, u: uint64(vv)}, true
	case uint64:
		return cmpNumber{kind: cmpUnsigned, u: vv}, true
	case float64:
		return cmpNumber{kind: cmpFloat, f: vv}, true
	}
	return cmpNumber{}, false
}

func (n cmpNumber) float() float64 {
	switch n.kind {
	case cmpSigned:
		return float64(n.i)
	case cmpUnsigned:
		return float64(n.u)
	}
	return n.f
}

// compareIntegers returns -1, 0 or 1 for a against b, neither being a float:
// by sign first, so that a negative int is less than every uint.
func compareIntegers(a, b cmpNumber) int {
	switch {
	case a.kind == cmpSigned && b.kind == cmpSigned:
		return compareOrdered(a.i, b.i)
	case a.kind == cmpUnsigned && b.kind == cmpUnsigned:
		return compareOrdered(a.u, b.u)
	case a.kind == cmpSigned:
		if a.i < 0 {
			return -1
		}
		return compareOrdered(uint64(a.i), b.u)
	default:
		if b.i < 0 {
			return 1
		}
		return compareOrdered(a.u, uint64(b.i))
	}
}

func compareOrdered[T int64 | uint64](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// lessNumbers is a < b, or a <= b when orEqual. Doubles compare with Go's <
// and <=, so a NaN on either side is false, and two doubles that are only
// nearly equal are not equal here (opEqual's rdf.NearlyEqual is not used).
func lessNumbers(a, b cmpNumber, orEqual bool) bool {
	if a.kind == cmpFloat || b.kind == cmpFloat {
		if orEqual {
			return a.float() <= b.float()
		}
		return a.float() < b.float()
	}
	c := compareIntegers(a, b)
	return c < 0 || (orEqual && c == 0)
}

// equalNumbers is a == b: rdf.NearlyEqual when either is a double.
func equalNumbers(a, b cmpNumber) bool {
	if a.kind == cmpFloat || b.kind == cmpFloat {
		return rdf.NearlyEqual(a.float(), b.float())
	}
	return compareIntegers(a, b) == 0
}

// cmpTypeWord names a side's type in a comparison's error, with the article
// of "string not a ...".
func cmpTypeWord(v any) (word, article string) {
	switch v.(type) {
	case string:
		return "string", "a"
	case int:
		return "int", "an"
	case int64:
		return "int64", "an"
	case uint:
		return "uint", "a"
	case uint64:
		return "uint64", "a"
	case float64:
		return "double", "a"
	case time.Time:
		return "datetime", "a"
	}
	return fmt.Sprintf("%T", v), "a"
}

// textAsCmpNumber reads text as the type of like: strconv.ParseFloat against a
// double, utils.String2Int against an int or an int64, and against a uint or a
// uint64 strconv.ParseUint, else utils.String2Int, so that "-1" is a negative
// number rather than a large unsigned one.
func textAsCmpNumber(text string, like cmpNumber) (cmpNumber, error) {
	switch like.kind {
	case cmpFloat:
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return cmpNumber{}, err
		}
		return cmpNumber{kind: cmpFloat, f: f}, nil
	case cmpUnsigned:
		if u, err := strconv.ParseUint(text, 10, 64); err == nil {
			return cmpNumber{kind: cmpUnsigned, u: u}, nil
		}
	}
	v, err := utils.String2Int(text)
	if err != nil {
		return cmpNumber{}, err
	}
	return cmpNumber{kind: cmpSigned, i: int64(v)}, nil
}

// textAsCmpDate reads text as a date, as rdf.ParseDate does.
func textAsCmpDate(text string) (time.Time, error) {
	v, err := rdf.ParseDate(text)
	if err != nil {
		return time.Time{}, err
	}
	return *v, nil
}

// cmpSides is the two sides of a comparison read as one kind: two texts, two
// dates or two numbers.
type cmpSides struct {
	kind       cmpSidesKind
	ls, rs     string
	lt, rt     time.Time
	lnum, rnum cmpNumber
}

type cmpSidesKind int

const (
	cmpTexts cmpSidesKind = iota
	cmpDates
	cmpNumbers
)

// readCmpSides reads lhs and rhs, neither nil, for the operator name (opEqual,
// opLT or opLE), or returns the operator's error.
func readCmpSides(name string, lhs, rhs any) (cmpSides, error) {
	lnum, lnumOk := asCmpNumber(lhs)
	rnum, rnumOk := asCmpNumber(rhs)
	switch lhsv := lhs.(type) {
	case string:
		switch rhsv := rhs.(type) {
		case string:
			return cmpSides{kind: cmpTexts, ls: lhsv, rs: rhsv}, nil
		case time.Time:
			v, err := textAsCmpDate(lhsv)
			if err != nil {
				return cmpSides{}, fmt.Errorf("%s string and datetime, string not a datetime: %v", name, err)
			}
			return cmpSides{kind: cmpDates, lt: v, rt: rhsv}, nil
		}
		if rnumOk {
			v, err := textAsCmpNumber(lhsv, rnum)
			if err != nil {
				word, article := cmpTypeWord(rhs)
				return cmpSides{}, fmt.Errorf("%s string and %s, string not %s %s: %v", name, word, article, word, err)
			}
			return cmpSides{kind: cmpNumbers, lnum: v, rnum: rnum}, nil
		}
		return cmpSides{}, fmt.Errorf("%s string and %T, rejected", name, rhs)

	case time.Time:
		switch rhsv := rhs.(type) {
		case string:
			v, err := textAsCmpDate(rhsv)
			if err != nil {
				return cmpSides{}, fmt.Errorf("%s datetime and string, string not a datetime: %v", name, err)
			}
			return cmpSides{kind: cmpDates, lt: lhsv, rt: v}, nil
		case time.Time:
			return cmpSides{kind: cmpDates, lt: lhsv, rt: rhsv}, nil
		}
		return cmpSides{}, fmt.Errorf("%s datetime and %T, rejected", name, rhs)
	}
	if lnumOk {
		if rnumOk {
			return cmpSides{kind: cmpNumbers, lnum: lnum, rnum: rnum}, nil
		}
		if rhsv, ok := rhs.(string); ok {
			v, err := textAsCmpNumber(rhsv, lnum)
			if err != nil {
				word, article := cmpTypeWord(lhs)
				return cmpSides{}, fmt.Errorf("%s %s and string, string not %s %s: %v", name, word, article, word, err)
			}
			return cmpSides{kind: cmpNumbers, lnum: lnum, rnum: v}, nil
		}
		return cmpSides{}, fmt.Errorf("%s %T and %T, rejected", name, lhs, rhs)
	}
	return cmpSides{}, fmt.Errorf("%s incompatible types: %T and %T, rejected", name, lhs, rhs)
}

// less is lhs < rhs, or lhs <= rhs when orEqual.
func (s cmpSides) less(orEqual bool) bool {
	switch s.kind {
	case cmpTexts:
		if orEqual {
			return s.ls <= s.rs
		}
		return s.ls < s.rs
	case cmpDates:
		return s.lt.Before(s.rt) || (orEqual && s.lt.Equal(s.rt))
	}
	return lessNumbers(s.lnum, s.rnum, orEqual)
}

// equal is lhs == rhs.
func (s cmpSides) equal() bool {
	switch s.kind {
	case cmpTexts:
		return s.ls == s.rs
	case cmpDates:
		return s.lt.Equal(s.rt)
	}
	return equalNumbers(s.lnum, s.rnum)
}

func cmpResult(b bool) any {
	if b {
		return 1
	}
	return 0
}
