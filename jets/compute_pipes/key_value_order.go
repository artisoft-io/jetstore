package compute_pipes

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"time"
)

// cmpKeyValue orders two values of a key column: the order sort_by sorts records
// in, and the order a merge on columns compares its keys in, so that a merge
// after a sort_by on its columns walks them as they were sorted. It is a total
// order on every value a record can hold, so equal values sort together and a
// sort on several columns, or a merge or group_by after the sort, can rely on it:
//
//   - nil comes before any other value, and equals only nil;
//   - then the numbers, of any Go integer or floating-point type, compared as
//     numbers, exactly (int32(2) equals float64(2), and 2 comes before 2.5); a
//     NaN comes before every other number and equals a NaN;
//   - then the strings and the byte strings, compared byte by byte, case kept (a
//     byte string equals the string of the same bytes);
//   - then the date-times, by their instant;
//   - then any other value (a bool, a slice), by the name of its type, then by
//     its text (fmt.Sprint).
//
// Values of different kinds are never equal: the string "10" is not the number
// 10, and comes after every number. Until 2026-11-28 sort_by compared with
// CmpRecord (a comparison removed on 2026-11-29), which then called nil equal to any value, every value of a type it
// did not handle equal to any other ([]byte, bool, int32, float32, ...), compared
// a string with a number one way as text and the other way as a number, and an
// int with a float64 by truncating the float; none of those is an order, so the
// records came out in an order no later operator could rely on. Strings, int
// and int64 values (together or apart), float64 values that are not NaN, and
// date-times sort exactly as sort_by sorted them then.
func cmpKeyValue(lhs, rhs any) int {
	lr, rr := keyValueRank(lhs), keyValueRank(rhs)
	if lr != rr {
		return cmp.Compare(lr, rr)
	}
	switch lr {
	case keyRankNil:
		return 0
	case keyRankNumber:
		return cmpKeyNumbers(asKeyNumber(lhs), asKeyNumber(rhs))
	case keyRankString:
		return cmpKeyText(lhs, rhs)
	case keyRankTime:
		return lhs.(time.Time).Compare(rhs.(time.Time))
	}
	if c := strings.Compare(reflect.TypeOf(lhs).String(), reflect.TypeOf(rhs).String()); c != 0 {
		return c
	}
	return strings.Compare(fmt.Sprint(lhs), fmt.Sprint(rhs))
}

// sortKeyAt returns the value at pos of a record, nil when the record is shorter.
func sortKeyAt(record *[]any, pos int) any {
	if record == nil || pos >= len(*record) {
		return nil
	}
	return (*record)[pos]
}

// The kinds of value cmpKeyValue orders, in its order.
const (
	keyRankNil = iota
	keyRankNumber
	keyRankString
	keyRankTime
	keyRankOther
)

func keyValueRank(v any) int {
	switch v.(type) {
	case nil:
		return keyRankNil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, float32, float64:
		return keyRankNumber
	case string, []byte:
		return keyRankString
	case time.Time:
		return keyRankTime
	}
	return keyRankOther
}

// keyNumber is a number as a signed integer, an unsigned one, or a float.
type keyNumber struct {
	kind byte // 'i', 'u' or 'f'
	i    int64
	u    uint64
	f    float64
}

func asKeyNumber(v any) keyNumber {
	switch n := v.(type) {
	case int:
		return keyNumber{kind: 'i', i: int64(n)}
	case int8:
		return keyNumber{kind: 'i', i: int64(n)}
	case int16:
		return keyNumber{kind: 'i', i: int64(n)}
	case int32:
		return keyNumber{kind: 'i', i: int64(n)}
	case int64:
		return keyNumber{kind: 'i', i: n}
	case uint:
		return keyNumber{kind: 'u', u: uint64(n)}
	case uint8:
		return keyNumber{kind: 'u', u: uint64(n)}
	case uint16:
		return keyNumber{kind: 'u', u: uint64(n)}
	case uint32:
		return keyNumber{kind: 'u', u: uint64(n)}
	case uint64:
		return keyNumber{kind: 'u', u: n}
	case uintptr:
		return keyNumber{kind: 'u', u: uint64(n)}
	case float32:
		return keyNumber{kind: 'f', f: float64(n)}
	case float64:
		return keyNumber{kind: 'f', f: n}
	}
	panic(fmt.Sprintf("asKeyNumber: %T is not a number", v))
}

// cmpKeyNumbers compares two numbers exactly, whatever their kinds: an integer
// is never rounded to a float, so the order is transitive even past 2^53.
func cmpKeyNumbers(a, b keyNumber) int {
	switch {
	case a.kind == 'f' && b.kind == 'f':
		return cmp.Compare(a.f, b.f) // a NaN first, NaN equal to NaN
	case a.kind == 'f' || b.kind == 'f':
		if a.kind == 'f' && math.IsNaN(a.f) {
			return -1
		}
		if b.kind == 'f' && math.IsNaN(b.f) {
			return 1
		}
		return a.big().Cmp(b.big())
	case a.kind == 'i' && b.kind == 'i':
		return cmp.Compare(a.i, b.i)
	case a.kind == 'u' && b.kind == 'u':
		return cmp.Compare(a.u, b.u)
	case a.kind == 'i': // and b is unsigned
		if a.i < 0 {
			return -1
		}
		return cmp.Compare(uint64(a.i), b.u)
	default: // a is unsigned and b signed
		if b.i < 0 {
			return 1
		}
		return cmp.Compare(a.u, uint64(b.i))
	}
}

// big returns n as an exact big.Float (n is not NaN).
func (n keyNumber) big() *big.Float {
	switch n.kind {
	case 'i':
		return new(big.Float).SetInt64(n.i)
	case 'u':
		return new(big.Float).SetUint64(n.u)
	}
	return new(big.Float).SetFloat64(n.f)
}

// cmpKeyText compares two values that are each a string or a []byte, byte by byte.
func cmpKeyText(lhs, rhs any) int {
	switch l := lhs.(type) {
	case string:
		if r, ok := rhs.(string); ok {
			return strings.Compare(l, r)
		}
		return strings.Compare(l, string(rhs.([]byte)))
	case []byte:
		if r, ok := rhs.([]byte); ok {
			return bytes.Compare(l, r)
		}
		return strings.Compare(string(l), rhs.(string))
	}
	return 0
}
