package compute_pipes

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
)

// This file contains the pre-processing functions a key expression may wrap a
// column in, e.g. format_date(dob) or remove_mi(name). ParsePreprocessingExpressions
// is their one parser and has four callers:
//
//   - the hash column evaluator (NewHashEvaluator, column_evaluators_hash.go):
//     its composite_expr and alternate_composite_expr, and, when it names a
//     domain_key, the columns of that object type's domain key (the source's
//     domain_keys, which compute_domain_key then hashes as a domain key);
//   - the map_reduce column evaluator (BuildMapReduceTCEvaluator,
//     column_evaluators_map_reduce.go): its alternate_map_on;
//   - the sort and group_by operators, through newDomainKeyValue (below),
//     whenever they sort or group on a domain_key;
//   - the merge operator (newMergeKeyEvaluator, pipe_transformation_merge.go),
//     for a merge keyed on group_by_name or group_by_pos columns.
//
// format_date writes a date as YYYYMMDD. A value that is not a date (anything
// rdf.ParseDateComponents refuses, which since 2026-11-28 includes an impossible
// day and a year below 1400) writes an empty part and is not an error, so the
// key is still made from its other parts. This is the only format_date: jets/schema
// had a second one, which refused such a value, until 2026-11-28.
//
// A key that is upper-cased (toUpper) is a key normalised for matching, and its
// text parts are also trimmed of surrounding white space, as a text cell is when
// it is cast (castToRdfTypeFromTxt): "123 " and "123" are one key, as they are one
// value once cast, and a part that is only white space writes nothing, as a null
// does. Until 2026-12-04 such a key was made from the raw, untrimmed value, so two
// records the rules read as the same entity had two domain keys and grouped apart.
// A key that is not upper-cased (a merge on columns, and a one-part domain key
// under hashing override none, which may hold a key already computed) is used as
// it is.
//
// Each function reads a column past the end of the record as a null (sortKeyAt,
// as sort_by reads it), so a record too short to have the column writes what a
// null writes: nothing. Until 2026-11-29 such a record panicked (index out of
// range) wherever a key went through these functions: a sort or a group_by on a
// domain key, the hash operator, and a merge key entry with a function.

var preprocessingFncRe *regexp.Regexp

func init() {
	preprocessingFncRe = regexp.MustCompile(`^(.*?)\((.*?)\)$`)
}

type PreprocessingFunction interface {
	ApplyPF(buf *bytes.Buffer, input *[]any) error
	String() string
}

// ParsePreprocessingExpressions reads each entry of inputExprs as a part of a key
// on columns. An entry that names a column is that column, even when its name has
// parentheses in it (amount (usd)); any other entry is read as fnc(column), where
// fnc is format_date or remove_mi. This is the one rule every key follows: the
// hash operator's composite_expr, alternate_composite_expr and domain keys, the
// map_reduce alternate_map_on, and the domain key value sort and group_by use.
// Until 2026-11-28 the column was looked up only when the entry did not read as
// fnc(column), so a column whose name has parentheses was refused here, while
// sort and group_by, which looked the column up first, accepted it.
func ParsePreprocessingExpressions(inputExprs []string, toUpper bool, columns *map[string]int) ([]PreprocessingFunction, error) {
	preprocessingFncs := make([]PreprocessingFunction, len(inputExprs))
	for i := range inputExprs {
		// An entry that names a column is that column.
		if pos, ok := (*columns)[inputExprs[i]]; ok {
			preprocessingFncs[i] = &DefaultPF{
				inputPos: pos,
				toUpper:  toUpper,
			}
			continue
		}
		// Otherwise the processing function and its column
		v := preprocessingFncRe.FindStringSubmatch(inputExprs[i])
		if len(v) < 3 {
			return nil, fmt.Errorf("error in ParsePreprocessingExpressions: column %s not found", inputExprs[i])
		}
		pos, ok := (*columns)[v[2]]
		if !ok {
			return nil,
				fmt.Errorf("error in ParsePreprocessingExpressions: column %s not found, taken from %s", v[2], inputExprs[i])
		}
		switch strings.ToLower(v[1]) {
		case "format_date":
			preprocessingFncs[i] = &FormatDatePF{inputPos: pos}
		case "remove_mi":
			preprocessingFncs[i] = &RemoveMiPF{
				inputPos: pos,
				toUpper:  toUpper,
			}
		default:
			return nil,
				fmt.Errorf("error in ParsePreprocessingExpressions: key definition has an unknown preprocessing function %s",
					inputExprs[i])
		}
	}
	return preprocessingFncs, nil
}

// DefaultPF is when there is no preprocessing function, simply add the value to the byte buffer.
// With toUpper a string is trimmed and upper-cased (see the top of this file).
type DefaultPF struct {
	inputPos int
	toUpper  bool
}

func (pf *DefaultPF) ApplyPF(buf *bytes.Buffer, input *[]any) error {
	switch vv := sortKeyAt(input, pf.inputPos).(type) {
	case string:
		if pf.toUpper {
			buf.WriteString(strings.ToUpper(strings.TrimSpace(vv)))
		} else {
			buf.WriteString(vv)
		}
	case []byte:
		buf.Write(vv)
	case nil:
		// do nothing
	case time.Time:
		buf.WriteString(strconv.FormatInt(vv.Unix(), 10))
	default:
		fmt.Fprintf(buf, "%v", vv)
	}
	return nil
}
func (pf *DefaultPF) String() string {
	return fmt.Sprintf("DefaultPF(inputPos=%d,toUpper=%v)", pf.inputPos, pf.toUpper)
}

// FormatDatePF writes a date as YYYYMMDD: a string through rdf.ParseDateComponents,
// a time.Time by its date. A string that is not a date writes nothing and returns
// no error, deliberately: the key keeps its other parts (see the top of this file).
type FormatDatePF struct {
	inputPos int
}

func (pf *FormatDatePF) ApplyPF(buf *bytes.Buffer, input *[]any) error {
	switch vv := sortKeyAt(input, pf.inputPos).(type) {
	case string:
		y, m, d, err := rdf.ParseDateComponents(vv)
		if err != nil {
			// Not a date: an empty part, and not an error.
			return nil
		}
		fmt.Fprintf(buf, "%d%02d%02d", y, m, d)
	case []byte:
		buf.Write(vv)
	case nil:
		// do nothing
	case time.Time:
		fmt.Fprintf(buf, "%d%02d%02d", vv.Year(), vv.Month(), vv.Day())
	default:
		fmt.Fprintf(buf, "%v", vv)
	}
	return nil
}
func (pf *FormatDatePF) String() string {
	return fmt.Sprintf("FormatDatePF(inputPos=%d)", pf.inputPos)
}

// RemoveMiPF remove last 2 char if last-1 is a space, e.g. "martin f" becomes "martin".
// With toUpper the value is trimmed first (see the top of this file), so
// "martin f " becomes "MARTIN" as "martin f" does.
type RemoveMiPF struct {
	inputPos int
	toUpper  bool
}

var spc byte

func init() {
	s := []byte(" ")
	spc = s[0]
}

func (pf *RemoveMiPF) ApplyPF(buf *bytes.Buffer, input *[]any) error {
	v := sortKeyAt(input, pf.inputPos)
	if v == nil {
		return nil
	}
	value, ok := v.(string)
	if !ok {
		// return fmt.Errorf("error: in FormatDatePF the input date is not a string: %v", v)
		return nil
	}
	if pf.toUpper {
		value = strings.ToUpper(strings.TrimSpace(value))
	}
	l := len(value)
	if l > 2 {
		v := value[l-2]
		if v == spc {
			value = value[:l-2]
		}
	}
	buf.WriteString(value)
	return nil
}
func (pf *RemoveMiPF) String() string {
	return fmt.Sprintf("RemoveMiPF(inputPos=%d,toUpper=%v)", pf.inputPos, pf.toUpper)
}

// domainKeyValue computes, for one record, the value a domain key is made of:
// each key_expr entry through its pre-processing function, upper-cased and joined
// by the domain key separator exactly as NewHashEvaluator does when a hash column
// computes that domain key (compute_domain_key). With jets:hashing_override none
// this string is the domain key itself; otherwise the domain key is its sha1 or md5
// hash, so two records have the same domain key when, and only when, they have the
// same domainKeyValue.
type domainKeyValue struct {
	parts   []PreprocessingFunction
	delimit string
}

// domainKeyToUpper is the upper-case rule of a domain key computed as a domain
// key, the one rule NewHashEvaluator (compute_domain_key) and newDomainKeyValue
// share: every part is upper-cased, except a one-part key when the domain keys'
// hashing override is none, whose one column is used as it is (it may hold a
// domain key already computed, which may be a hash).
func domainKeyToUpper(spec *DomainKeysSpec, keyExpr []string) bool {
	if spec != nil && spec.HashingOverride == "none" {
		return len(keyExpr) > 1
	}
	return true
}

// newDomainKeyValue builds the domainKeyValue of keyExpr on source, upper-cased
// by domainKeyToUpper as NewHashEvaluator does for compute_domain_key, its parts
// read by ParsePreprocessingExpressions as NewHashEvaluator reads them (an entry
// that is a column of source is that column, even when its name has parentheses
// in it). A key_expr with no entries is refused, as the hash operator refuses it.
func newDomainKeyValue(source *InputChannel, keyExpr []string) (*domainKeyValue, error) {
	if len(keyExpr) == 0 {
		return nil, fmt.Errorf("the domain key has no columns")
	}
	toUpper := domainKeyToUpper(source.DomainKeySpec, keyExpr)
	parts, err := ParsePreprocessingExpressions(keyExpr, toUpper, source.Columns)
	if err != nil {
		return nil, err
	}
	return &domainKeyValue{parts: parts, delimit: DomainKeyDelimit}, nil
}

// value returns the record's domain key value; see domainKeyValue.
func (dkv *domainKeyValue) value(input *[]any) (string, error) {
	var buf bytes.Buffer
	if err := makeAlternateKey(&buf, &dkv.parts, dkv.delimit, input); err != nil {
		return "", err
	}
	return buf.String(), nil
}
