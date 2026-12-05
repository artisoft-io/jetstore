package compute_pipes

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// This file contains function to cast input data into rdf type based on domain classes
type CastToRdfFnc struct {
	property string
	rdfType  string
	isArray  *bool
}

func (c *CastToRdfFnc) String() string {
	tag := ""
	switch {
	case c.isArray == nil:
		tag = "[?]"
	case *c.isArray:
		tag = "[]"
	}
	return fmt.Sprintf("%s (%s%s)", c.property, tag, c.rdfType)
}
func (c *CastToRdfFnc) Cast(v any) (any, error) {
	return CastToRdfType(v, c.rdfType, c.isArray)
}

func NewCastToRdfFnc(property string, rdfType string, isArray *bool) *CastToRdfFnc {
	return &CastToRdfFnc{
		property: property,
		rdfType:  rdfType,
		isArray:  isArray,
	}
}

type CastToRdfTxtFnc struct {
	property string
	rdfType  string
	isArray  *bool
}

func (c *CastToRdfTxtFnc) String() string {
	tag := ""
	switch {
	case c.isArray == nil:
		tag = "[?]"
	case *c.isArray:
		tag = "[]"
	}
	return fmt.Sprintf("%s (%s%s)", c.property, tag, c.rdfType)
}
func (c *CastToRdfTxtFnc) Cast(v string) (any, error) {
	return castToRdfTypeFromTxt(v, c.rdfType, c.isArray)
}

func NewCastToRdfTxtFnc(property string, rdfType string, isArray *bool) *CastToRdfTxtFnc {
	return &CastToRdfTxtFnc{
		property: property,
		rdfType:  rdfType,
		isArray:  isArray,
	}
}

func BuildCastToRdfFunctions(domainClass string, properties []string) ([]*CastToRdfFnc, error) {
	result := make([]*CastToRdfFnc, len(properties))
	// var doNothing CastToRdfFnc = func(v any) (any, error) {
	// 	return v, nil
	// }
	// // initialize the result
	// for i := range result {
	// 	result[i] = doNothing
	// }
	if len(domainClass) == 0 {
		return result, nil
	}
	dpMap, err := GetWorkspaceDataProperties()
	if err != nil {
		return nil, fmt.Errorf("while GetWorkspaceDataProperties: %v", err)
	}
	for i, property := range properties {
		dp := dpMap[property]
		if dp != nil {
			result[i] = NewCastToRdfFnc(property, dp.Type, new(dp.AsArray))
		}
	}
	return result, nil
}

func BuildCastToRdfTxtFunctions(domainClass string, properties []string) ([]*CastToRdfTxtFnc, error) {
	result := make([]*CastToRdfTxtFnc, len(properties))
	if len(domainClass) == 0 {
		return result, nil
	}
	dpMap, err := GetWorkspaceDataProperties()
	if err != nil {
		return nil, fmt.Errorf("while GetWorkspaceDataProperties: %v", err)
	}
	for i, property := range properties {
		dp := dpMap[property]
		if dp != nil {
			result[i] = NewCastToRdfTxtFnc(property, dp.Type, new(dp.AsArray))
		}
	}
	return result, nil
}

// Function to cast [inValue] which is typically a string into the specified [rdfType]
// The returned value will be a slice []any if [isArray] is true.
// If [inValue] is a slice and [isArray] is false, the first element of [inValue] is casted
// to [rdfType] and returned.
// if isArray is nil, return a slice if the input is a slice, otherwise return a single value
// If [inValue] is an empty slice, empty string, or nil value, a nil value is returned.
//
// A []string, as the column functions split_on, unique_split_on and slice_input
// return, is cast as a slice of its elements is: several values for an array
// property, or when isArray is nil and it has more than one element; one value
// otherwise, its first non-blank element. A blank element is a null, as a blank
// string is, and is skipped. Until 2026-12-04 a []string was refused as an
// unknown type, so a map_record column using one of those functions sent every
// record whose input was not blank to its error channel.
func CastToRdfType(inValue any, rdfType string, isArray *bool) (any, error) {
	if inValue == nil {
		return nil, nil
	}

	switch vv := inValue.(type) {
	case string:
		// Delegate to string version
		return castToRdfTypeFromTxt(vv, rdfType, isArray)

	case []any:
		return CastSliceToRdfType(vv, rdfType, isArray)

	case []string:
		return CastSliceToRdfType(stringsAsValues(vv), rdfType, isArray)

	case int:
		return castToRdfTypeFromInt(vv, rdfType, isArray)

	case uint:
		return castToRdfTypeFromUInt(vv, rdfType, isArray)

	case time.Time:
		return castToRdfTypeFromTime(vv, rdfType, isArray)

	case float64:
		return castToRdfTypeFromDouble(vv, rdfType, isArray)
	case float32:
		return castToRdfTypeFromDouble(float64(vv), rdfType, isArray)

	case int32:
		return castToRdfTypeFromInt(int(vv), rdfType, isArray)
	case int64:
		return castToRdfTypeFromInt(int(vv), rdfType, isArray)
	case uint32:
		return castToRdfTypeFromUInt(uint(vv), rdfType, isArray)
	case uint64:
		return castToRdfTypeFromUInt(uint(vv), rdfType, isArray)
	}
	return nil, fmt.Errorf("error: unknown type %T for casting as rdfType %s", inValue, rdfType)
}

// stringsAsValues is values as a []any, a blank element as nil.
func stringsAsValues(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		if strings.TrimSpace(v) != "" {
			out[i] = v
		}
	}
	return out
}

func CastSliceToRdfType(inValue []any, rdfType string, isArray *bool) (any, error) {
	if len(inValue) == 0 {
		return nil, nil
	}
	switch {
	case isArray == nil:
		// if isArray is not specified, we will return a slice if the input is a slice, otherwise return a single value
		result := make([]any, 0, len(inValue))
		for i := range inValue {
			if inValue[i] != nil {
				elm, err := CastToRdfType(inValue[i], rdfType, new(false))
				if err != nil {
					return nil, fmt.Errorf("while casting an array elm: %v", err)
				}
				result = append(result, elm)
			}
		}
		if len(result) == 1 {
			return result[0], nil
		}
		return result, nil
	case *isArray:
		// expecting a slice in inValue, return a slice
		result := make([]any, 0, len(inValue))
		for i := range inValue {
			if inValue[i] != nil {
				elm, err := CastToRdfType(inValue[i], rdfType, new(false))
				if err != nil {
					return nil, fmt.Errorf("while casting an array elm: %v", err)
				}
				result = append(result, elm)
			}
		}
		return result, nil
	default:
		// Not expecting an array, returning the first non nil elm
		for i := range inValue {
			if inValue[i] != nil {
				return CastToRdfType(inValue[i], rdfType, new(false))
			}
		}
		return nil, nil
	}
}

func castToRdfTypeFromTxt(inValue string, rdfType string, isArray *bool) (any, error) {
	inValue = strings.TrimSpace(inValue)
	if len(inValue) == 0 {
		return nil, nil
	}
	if isArray == nil || *isArray {
		// may have a slice in inValue
		if strings.HasPrefix(inValue, "{") && strings.HasSuffix(inValue, "}") {
			if len(inValue) == 2 {
				return nil, nil
			}
			inValue = strings.TrimPrefix(inValue, "{\"")
			inValue = strings.TrimSuffix(inValue, "\"}")
			values := strings.Split(inValue, "\",\"")
			results := make([]any, 0, len(values))
			for i := range values {
				v, err := castToRdfTypeFromTxt(values[i], rdfType, new(false))
				if err != nil {
					return nil, fmt.Errorf("while casting array value: %v", err)
				}
				if v != nil {
					results = append(results, v)
				}
			}
			return results, nil
		} else {
			v, err := castToRdfTypeFromTxt(inValue, rdfType, new(false))
			if err != nil {
				return nil, fmt.Errorf("while casting array value(2): %v", err)
			}
			if isArray != nil && *isArray {
				return []any{v}, nil
			} else {
				return v, nil
			}
		}
	}
	// Not expecting an array, return a single value
	switch rdfType {
	case "text", "string", "resource":
		return inValue, nil

	case "date":
		dt, err := rdf.ParseDate(inValue)
		if err != nil {
			return nil, err
		}
		return *dt, nil

	case "double", "float64":
		return strconv.ParseFloat(inValue, 64)

	case "int", "integer", "int64", "long":
		return utils.String2Int(inValue)

	case "uint", "uint64", "ulong":
		return utils.String2UInt(inValue)

	case "bool":
		// Empty returned nil above. A value outside the accepted spellings is
		// an error, which each caller turns into its own policy:
		// map_record's on_error for client data, a failed read for a typed file.
		b, err := rdf.ParseBool(inValue)
		if err != nil {
			return nil, err
		}
		if b {
			return 1, nil
		}
		return 0, nil

	case "datetime":
		dt, err := rdf.ParseDatetime(inValue)
		if err != nil {
			return nil, err
		}
		return *dt, nil
	}
	return nil, fmt.Errorf("error: unknown rdfType %s for conversion from string", rdfType)
}

// The reverse function to castToRdfTypeFromTxt
// Serialize to text, encoding arrays to be postgresql-compatible
// Which simplifies the encoding / decoding process since
// the array's delimiters is "," (all three charaters).
// Replace null with empty string, convert to string
func encodeRdfTypeToTxt(inValue any) string {
	switch vv := inValue.(type) {
	case string:
		return vv
	case nil:
		return ""
	case []any:
		outValue := make([]string, 0, len(vv))
		for _, v := range vv {
			outValue = append(outValue, encodeRdfTypeToTxt(v))
		}
		return "{\"" + strings.Join(outValue, "\",\"") + "\"}"
	case int:
		return strconv.Itoa(vv)
	case int32:
		return strconv.Itoa(int(vv))
	case int64:
		return strconv.Itoa(int(vv))
	case float64:
		return strconv.FormatFloat(vv, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(vv), 'f', -1, 32)
	case time.Time:
		switch {
		case vv.IsZero():
			return ""
		case vv.Hour() == 0 && vv.Minute() == 0 && vv.Second() == 0 && vv.Nanosecond() == 0:
			return vv.Format("2006-01-02")
		default:
			return vv.Format("2006-01-02T15:04:05")
		}
	case uint:
		return strconv.FormatUint(uint64(vv), 10)
	case uint32:
		return strconv.FormatUint(uint64(vv), 10)
	case uint64:
		return strconv.FormatUint(uint64(vv), 10)
	case bool:
		if vv {
			return "1"
		}
		return "0"
	case []byte:
		return string(vv)
	default:
		return fmt.Sprintf("%v", vv)
	}
}

func castToRdfTypeFromInt(inValue int, rdfType string, isArrayP *bool) (any, error) {
	var isArray bool
	if isArrayP != nil {
		isArray = *isArrayP
	}

	switch rdfType {
	case "text", "string":
		if isArray {
			return []any{strconv.Itoa(inValue)}, nil
		}
		return strconv.Itoa(inValue), nil
	case "double", "float64":
		if isArray {
			return []any{float64(inValue)}, nil
		}
		return float64(inValue), nil
	case "int", "integer", "int64", "long":
		if isArray {
			return []any{inValue}, nil
		}
		return inValue, nil
	case "uint", "uint64", "ulong":
		if isArray {
			return []any{uint(inValue)}, nil
		}
		return uint(inValue), nil
	case "bool":
		if inValue > 0 {
			if isArray {
				return []any{1}, nil
			}
			return 1, nil
		}
		if isArray {
			return []any{0}, nil
		}
		return 0, nil
	}
	return nil, fmt.Errorf("error: invalid rdfType (%s) for input value of type int", rdfType)
}

func castToRdfTypeFromUInt(inValue uint, rdfType string, isArrayP *bool) (any, error) {
	var isArray bool
	if isArrayP != nil {
		isArray = *isArrayP
	}

	switch rdfType {
	case "text", "string":
		if isArray {
			return []any{strconv.FormatUint(uint64(inValue), 10)}, nil
		}
		return strconv.FormatUint(uint64(inValue), 10), nil
	case "double", "float64":
		if isArray {
			return []any{float64(inValue)}, nil
		}
		return float64(inValue), nil
	case "int", "integer", "int64", "long":
		if isArray {
			return []any{int(inValue)}, nil
		}
		return int(inValue), nil
	case "uint", "uint64", "ulong":
		if isArray {
			return []any{inValue}, nil
		}
		return inValue, nil
	case "bool":
		if inValue > 0 {
			if isArray {
				return []any{1}, nil
			}
			return 1, nil
		}
		if isArray {
			return []any{0}, nil
		}
		return 0, nil
	}
	return nil, fmt.Errorf("error: invalid rdfType (%s) for input value of type uint", rdfType)
}

func castToRdfTypeFromTime(inValue time.Time, rdfType string, isArrayP *bool) (any, error) {
	var isArray bool
	if isArrayP != nil {
		isArray = *isArrayP
	}

	switch rdfType {
	case "text", "string":
		if isArray {
			return []any{inValue.Format("2006-01-02T15:04:05")}, nil
		}
		return inValue.Format("2006-01-02T15:04:05"), nil
	case "int", "integer", "int64", "long":
		if isArray {
			return []any{int(inValue.UnixMilli())}, nil
		}
		return int(inValue.UnixMilli()), nil
	case "uint", "uint64", "ulong":
		if isArray {
			return []any{uint(inValue.UnixMilli())}, nil
		}
		return uint(inValue.UnixMilli()), nil
	case "bool":
		if inValue.Unix() > 0 {
			if isArray {
				return []any{1}, nil
			}
			return 1, nil
		}
		if isArray {
			return []any{0}, nil
		}
		return 0, nil
	}
	return nil, fmt.Errorf("error: invalid rdfType (%s) for input value of type time.Time", rdfType)
}

func castToRdfTypeFromDouble(inValue float64, rdfType string, isArrayP *bool) (any, error) {
	var isArray bool
	if isArrayP != nil {
		isArray = *isArrayP
	}

	switch rdfType {
	case "text", "string":
		if isArray {
			return []any{strconv.FormatFloat(inValue, 'f', -1, 64)}, nil
		}
		return strconv.FormatFloat(inValue, 'f', -1, 64), nil
	case "double", "float64":
		if isArray {
			return []any{inValue}, nil
		}
		return inValue, nil
	case "int", "integer", "int64", "long":
		if isArray {
			return []any{int(inValue)}, nil
		}
		return int(inValue), nil
	case "uint", "uint64", "ulong":
		if isArray {
			return []any{uint(inValue)}, nil
		}
		return uint(inValue), nil
	case "bool":
		if inValue > 0 {
			if isArray {
				return []any{1}, nil
			}
			return 1, nil
		}
		if isArray {
			return []any{0}, nil
		}
		return 0, nil
	}
	return nil, fmt.Errorf("error: invalid rdfType (%s) for input value of type double", rdfType)
}
