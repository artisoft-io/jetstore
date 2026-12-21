package compute_pipes

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

var configTrapCodes = []string{
	"cpipes_config_unquoted_literal",
	"cpipes_config_unquoted_number_list",
	"cpipes_config_select_env_var",
	"cpipes_config_output_channel_name",
	"cpipes_config_stage_read_columns",
	"cpipes_config_rule_config_type",
}

// trapFindings are the findings of the save check that warn of a configuration
// trap, as "code path".
func trapFindings(t *testing.T, content string) []string {
	t.Helper()
	var out []string
	for _, f := range ValidateConfigDocument(content) {
		if !slices.Contains(configTrapCodes, f.Code) {
			continue
		}
		if f.Severity != wsvalidate.Warning {
			t.Errorf("%s at %s is not a warning: %+v", f.Code, f.Path, f)
		}
		out = append(out, f.Code+" "+f.Path)
	}
	return out
}

// trapDoc is a one-step document whose fan_out pipe applies apply.
func trapDoc(channels, apply string) string {
	return fmt.Sprintf(`{"cluster_config": {}, "channels": [%s],
	  "conditional_pipes_config": [{"step_name": "s", "pipes_config": [{"type": "fan_out",
	    "input_channel": {"type": "input", "name": "input_row"}, "apply": [%s]}]}]}`, channels, apply)
}

const trapMapRecord = `{"type": "map_record", "columns": [%s],
  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s1"}}`

func TestConfigTrapWarnings(t *testing.T) {
	const outSpec = `{"name": "out", "columns": ["a", "b"]}`
	column := func(c string) string { return trapDoc(outSpec, fmt.Sprintf(trapMapRecord, c)) }
	const colPath = "/conditional_pipes_config/0/pipes_config/0/apply/0"
	for what, c := range map[string]struct {
		content string
		want    []string
	}{
		// Trap 1: an unquoted word, in a case column's when.
		"an unquoted word in a case column": {
			column(`{"name": "a", "type": "case", "case_expr": [{"when": {"lhs": {"type": "select", "expr": "status"},
			  "op": "==", "rhs": {"type": "value", "expr": "ACTIVE"}}, "then": [{"name": "a", "type": "value", "expr": "1"}]}]}`),
			[]string{"cpipes_config_unquoted_literal " + colPath + "/columns/0/case_expr/0/when/rhs"}},
		"a quoted word in a case column": {
			column(`{"name": "a", "type": "case", "case_expr": [{"when": {"lhs": {"type": "select", "expr": "status"},
			  "op": "==", "rhs": {"type": "value", "expr": "'ACTIVE'"}}, "then": [{"name": "a", "type": "value", "expr": "1"}]}]}`),
			nil},
		"an unquoted word in a static_list of an eval_expr": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "status"},
			  "op": "IN", "rhs": {"type": "static_list", "expr_list": ["'A'", "B"]}}}`),
			[]string{"cpipes_config_unquoted_literal " + colPath + "/columns/0/eval_expr/rhs"}},
		"an unquoted word in a step's when": {
			`{"cluster_config": {}, "conditional_pipes_config": [{"step_name": "s",
			  "when": {"lhs": {"type": "select", "expr": "$MODE"}, "op": "==", "rhs": {"type": "value", "expr": "FULL"}},
			  "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"}, "apply": []}]}]}`,
			[]string{"cpipes_config_unquoted_literal /conditional_pipes_config/0/when/rhs"}},
		"an env var and a number are not words": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "n"},
			  "op": "==", "rhs": {"type": "value", "expr": "${LIMIT}", "default": {"type": "value", "expr": "1.5"}}}}`),
			nil},
		// Trap 1: a static_list of unquoted numbers looked up by IN.
		"a list of unquoted numbers compared with a select": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "code"},
			  "op": "IN", "rhs": {"type": "static_list", "expr_list": ["01", "02"]}}}`),
			[]string{"cpipes_config_unquoted_number_list " + colPath + "/columns/0/eval_expr/rhs/expr_list"}},
		"a list of quoted codes compared with a select": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "code"},
			  "op": "IN", "rhs": {"type": "static_list", "expr_list": ["'01'", "'02'"]}}}`),
			nil},
		"a number compared with ==": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "n"},
			  "op": "==", "rhs": {"type": "value", "expr": "1"}}}`),
			nil},
		"a list of numbers in a step's when, over the env": {
			`{"cluster_config": {}, "conditional_pipes_config": [{"step_name": "s",
			  "when": {"lhs": {"type": "select", "expr": "nbr_partitions"}, "op": "IN", "rhs": {"type": "static_list", "expr_list": ["1", "2"]}},
			  "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"}, "apply": []}]}]}`,
			nil},
		// Trap 2: a select of $VAR over a step's rows, and over the env.
		"a select of an env var in a filter": {
			trapDoc(outSpec, `{"type": "filter", "filter_config": {"when": {"lhs": {"type": "select", "expr": "$CODE"},
			  "op": "==", "rhs": {"type": "value", "expr": "'x'"}}},
			  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			[]string{"cpipes_config_select_env_var " + colPath + "/filter_config/when/lhs"}},
		"a select of an env var in a transformation's when and a conditional_config": {
			trapDoc(outSpec, `{"type": "map_record", "columns": [],
			  "when": {"lhs": {"type": "select", "expr": "$CODE"}, "op": "==", "rhs": {"type": "value", "expr": "'x'"}},
			  "conditional_config": [{"when": {"lhs": {"type": "select", "expr": "${MODE}"}, "op": "==", "rhs": {"type": "value", "expr": "'y'"}},
			    "then": {"columns": []}}],
			  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			nil},
		"a select of an env var in addl_env": {
			`{"cluster_config": {}, "conditional_pipes_config": [{"step_name": "s",
			  "addl_env": [{"case_expr": [{"when": {"lhs": {"type": "select", "expr": "$MODE"}, "op": "==", "rhs": {"type": "value", "expr": "'a'"}},
			    "then": [{"name": "$X", "type": "value", "expr": "'1'"}]}]}],
			  "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"}, "apply": []}]}]}`,
			nil},
		"a value of an env var in a row expression": {
			column(`{"name": "a", "type": "eval", "eval_expr": {"lhs": {"type": "select", "expr": "code"},
			  "op": "==", "rhs": {"type": "value", "expr": "${CODE}"}}}`),
			nil},
		// Trap 3: an output channel's name.
		"an output channel named as its spec": {
			trapDoc(outSpec, `{"type": "map_record", "columns": [],
			  "output_channel": {"type": "stage", "name": "out", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/output_channel"}},
		"an output channel with no name": {
			trapDoc(outSpec, `{"type": "map_record", "columns": [],
			  "output_channel": {"type": "stage", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/output_channel"}},
		"a jetrules output channel named as its spec": {
			trapDoc(outSpec, `{"type": "jetrules", "jetrules_config": {"process_name": "p",
			  "output_channels": [{"type": "stage", "name": "out", "channel_spec_name": "out", "write_step_id": "s1"}]}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/jetrules_config/output_channels/0"}},
		"a conditional_config output channel named as its spec": {
			trapDoc(outSpec, `{"type": "map_record", "columns": [],
			  "conditional_config": [{"when": {"type": "value", "expr": "1"},
			    "then": {"output_channel": {"type": "stage", "name": "out", "channel_spec_name": "out", "write_step_id": "s1"}}}],
			  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/conditional_config/0/then/output_channel"}},
		"an output channel a conditional_config keeps is warned of once": {
			trapDoc(outSpec, `{"type": "map_record", "columns": [],
			  "conditional_config": [{"when": {"type": "value", "expr": "1"}, "then": {"columns": []}}],
			  "output_channel": {"type": "stage", "name": "out", "channel_spec_name": "out", "write_step_id": "s1"}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/output_channel"}},
		"a sql channel and a jetrules step's own output_channel have no name": {
			`{"cluster_config": {}, "channels": [{"name": "out", "columns": ["a"]}],
			  "output_tables": [{"key": "out", "name": "public.out", "channel_spec_name": "out", "columns": [{"name": "a", "rdf_type": "text"}]}],
			  "conditional_pipes_config": [{"step_name": "s", "pipes_config": [{"type": "fan_out",
			    "input_channel": {"type": "input", "name": "input_row"}, "apply": [
			      {"type": "map_record", "columns": [], "output_channel": {"type": "sql", "output_table_key": "out"}},
			      {"type": "jetrules", "jetrules_config": {"process_name": "p",
			        "output_channels": [{"type": "stage", "name": "out.r", "channel_spec_name": "out", "write_step_id": "s2"}]}}]}]}]}`,
			nil},
		"a site operator's channel with no name, and one named as its spec": {
			trapDoc(outSpec, `{"type": "ex_op", "site_config": {"output_channels": [
			  {"type": "stage", "channel_spec_name": "out", "write_step_id": "s1"},
			  {"type": "stage", "name": "out", "channel_spec_name": "out", "write_step_id": "s2"}]},
			  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s3"}}`),
			[]string{"cpipes_config_output_channel_name " + colPath + "/site_config/output_channels/0"}},
		"a site operator's sql channel with no name": {
			`{"cluster_config": {}, "channels": [{"name": "out", "columns": ["a"]}],
			  "output_tables": [{"key": "out_t", "name": "public.out", "channel_spec_name": "out", "columns": [{"name": "a", "rdf_type": "text"}]}],
			  "conditional_pipes_config": [{"step_name": "s", "pipes_config": [{"type": "fan_out",
			    "input_channel": {"type": "input", "name": "input_row"}, "apply": [
			      {"type": "ex_op", "site_config": {"output_channels": [{"type": "sql", "output_table_key": "out_t"}]},
			       "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s3"}}]}]}]}`,
			nil},
		// Trap 6: a stage read by step id.
		"a stage read by step id with the columns in another order": {
			`{"cluster_config": {}, "channels": [{"name": "w", "columns": ["a", "b"]}, {"name": "r", "columns": ["b", "a"]}],
			  "conditional_pipes_config": [
			    {"step_name": "one", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"},
			      "apply": [{"type": "map_record", "columns": [], "output_channel": {"type": "stage", "name": "w.s", "channel_spec_name": "w", "write_step_id": "s1"}}]}]},
			    {"step_name": "two", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "stage", "name": "r", "read_step_id": "s1"},
			      "apply": []}]}]}`,
			[]string{"cpipes_config_stage_read_columns /conditional_pipes_config/1/pipes_config/0/input_channel"}},
		"a stage read by step id with fewer columns, as a merge channel": {
			`{"cluster_config": {}, "channels": [{"name": "w", "columns": ["a", "b"]}, {"name": "r", "columns": ["a"]}],
			  "conditional_pipes_config": [
			    {"step_name": "one", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"},
			      "apply": [{"type": "map_record", "columns": [], "output_channel": {"type": "stage", "name": "w.s", "channel_spec_name": "w", "write_step_id": "s1"}}]}]},
			    {"step_name": "two", "pipes_config": [{"type": "merge_files", "input_channel": {"type": "stage", "name": "w", "read_step_id": "s1",
			      "merge_channels": [{"type": "stage", "name": "r", "read_step_id": "s1"}]}, "apply": []}]}]}`,
			[]string{"cpipes_config_stage_read_columns /conditional_pipes_config/1/pipes_config/0/input_channel/merge_channels/0"}},
		"a stage read by step id with the writer's spec, or a class": {
			`{"cluster_config": {}, "channels": [{"name": "w", "columns": ["a", "b"]}, {"name": "same", "columns": ["a", "b"]},
			    {"name": "c", "class_name": "ex:C"}],
			  "conditional_pipes_config": [
			    {"step_name": "one", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row"},
			      "apply": [{"type": "map_record", "columns": [], "output_channel": {"type": "stage", "name": "w.s", "channel_spec_name": "w", "write_step_id": "s1"}}]}]},
			    {"step_name": "two", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "stage", "name": "same", "read_step_id": "s1"}, "apply": []}]},
			    {"step_name": "three", "pipes_config": [{"type": "fan_out", "input_channel": {"type": "stage", "name": "c", "read_step_id": "s1"}, "apply": []}]}]}`,
			nil},
		// Trap 7: a bare string under rdf:type.
		"a bare string under rdf:type": {
			trapDoc(outSpec, `{"type": "jetrules", "jetrules_config": {"process_name": "p",
			  "rule_config": [{"jets:key": "cfg", "rdf:type": "ex:RunConfig", "ex:label": "a text"}],
			  "output_channels": [{"type": "stage", "name": "out.r", "channel_spec_name": "out", "write_step_id": "s1"}]}}`),
			[]string{"cpipes_config_rule_config_type " + colPath + "/jetrules_config/rule_config/0/rdf:type"}},
		"a typed resource under rdf:type": {
			trapDoc(outSpec, `{"type": "jetrules", "jetrules_config": {"process_name": "p",
			  "rule_config": [{"jets:key": "cfg", "rdf:type": {"value": "ex:RunConfig", "type": "resource"}}],
			  "output_channels": [{"type": "stage", "name": "out.r", "channel_spec_name": "out", "write_step_id": "s1"}]}}`),
			nil},
	} {
		t.Run(what, func(t *testing.T) {
			got := trapFindings(t, c.content)
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A filter's when is refused by the save for an unparsed literal
// (validateFilterWhenLiterals), so the warning does not repeat it.
func TestConfigTrapWarningsLeaveTheFilterWhenToTheError(t *testing.T) {
	content := trapDoc(`{"name": "out", "columns": ["a"]}`, `{"type": "filter", "filter_config": {"when":
	  {"lhs": {"type": "select", "expr": "status"}, "op": "==", "rhs": {"type": "value", "expr": "ACTIVE"}}},
	  "output_channel": {"type": "stage", "name": "out.s", "channel_spec_name": "out", "write_step_id": "s1"}}`)
	if got := trapFindings(t, content); len(got) != 0 {
		t.Errorf("got %q, want no warning", got)
	}
	if errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(content)); len(errs) != 1 || errs[0].Code != "cpipes_config_filter_when" {
		t.Errorf("got errors %+v, want the filter's one", errs)
	}
}

// None of the warnings fires on a configuration of the corpus, every one of which
// runs: a warning there would be a false one. It skips unless JETS_PC_CORPUS_DIR
// names the directory to walk, as error_channel_default_corpus_test.go does.
func TestCorpusHasNoConfigTrapWarning(t *testing.T) {
	dir := corpusDir(t)
	files := corpusFiles(t, dir)
	for _, f := range files {
		content, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range trapFindings(t, string(content)) {
			t.Errorf("%s: %s", strings.TrimPrefix(f, dir), w)
		}
	}
	t.Logf("%d configurations", len(files))
}
