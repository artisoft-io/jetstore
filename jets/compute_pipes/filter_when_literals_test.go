package compute_pipes

import (
	"encoding/json"
	"strings"
	"testing"
)

// A filter whose when compares a column with an unquoted word failed inside a
// running task with "expecting an int: <word>", naming neither the filter nor
// the column. The start now refuses it, naming both.
func TestFilterWhenLiteralNamesTheFilterAndTheColumn(t *testing.T) {
	for what, c := range map[string]struct{ when, want string }{
		"an unquoted word": {
			`{"lhs": {"type": "select", "expr": "status"}, "op": "==", "rhs": {"type": "value", "expr": "ACTIVE"}}`,
			"the filter writing to channel 'kept': its when compares with column 'status' a value that does not parse " +
				"(error: expecting an int: ACTIVE): a text value is quoted, as in 'ACTIVE'"},
		"a word in a static list, under not": {
			`{"arg": {"lhs": {"type": "select", "expr": "code"}, "op": "in",
			  "rhs": {"type": "static_list", "expr_list": ["'A'", "B"]}}, "op": "not"}`,
			"compares with column 'code' a value that does not parse (error: expecting an int: B)"},
		"a quoted word": {
			`{"lhs": {"type": "select", "expr": "status"}, "op": "==", "rhs": {"type": "value", "expr": "'ACTIVE'"}}`, ""},
		"numbers, null and an env var": {
			`{"lhs": {"lhs": {"type": "select", "expr": "n"}, "op": ">", "rhs": {"type": "value", "expr": "1.5"}},
			  "op": "or", "rhs": {"lhs": {"type": "select", "expr": "m"}, "op": "!=", "rhs": {"type": "static_list",
			  "expr_list": ["1", "NULL", "$CODES"]}}}`, ""},
	} {
		doc := `{"cluster_config": {}, "conditional_pipes_config": [{"step_name": "s", "pipes_config": [{"type": "fan_out",
		  "input_channel": {"type": "input", "name": "input_row"}, "apply": [{"type": "filter",
		  "filter_config": {"when": ` + c.when + `}, "output_channel": {"name": "kept"}}]}]}]}`
		var cfg ComputePipesConfig
		if err := json.Unmarshal([]byte(doc), &cfg); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		err := (&CpipesStartup{}).ValidatePipeSpecConfig(&cfg, nil)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", what, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want an error containing %q", what, err, c.want)
		}
	}
}
