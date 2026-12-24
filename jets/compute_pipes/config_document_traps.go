package compute_pipes

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// # Save-time warnings of the pipeline configuration traps
//
// The developer guide's page of pipeline configuration traps
// (docs/.../developer/compute-pipes/configuration-traps.md) records what a
// configuration says that reads one way and runs another. Five of them can be
// seen in the document alone, and configTrapFindings warns of those when the
// workspace IDE saves a .pc.json (ValidateConfigDocument). Each is a warning and
// never refuses the save: the step may be one whose when is never true, and the
// save cannot see what the run supplies (its env, the workspace's classes).
//
//   - trap 1, an unquoted literal: a value leaf, or a static_list entry, that
//     parseValue cannot read, such as an unquoted word, which fails when its
//     expression is built (cpipes_config_unquoted_literal). A filter's when is
//     not walked here: validateFilterWhenLiterals refuses it, as the start does.
//     And a static_list of unquoted numbers that IN compares with a select over
//     a step's rows: a text column holding "01" is never in the list [1]
//     (cpipes_config_unquoted_number_list);
//   - trap 2, a select of $VAR in an expression over a step's rows, where the
//     variable's value is the name of the column to read
//     (cpipes_config_select_env_var). The expressions over the run's env, where
//     the same select reads the variable, are told apart by where they sit
//     (envExpressionFields);
//   - trap 3, an output channel that is not of type sql with no name, or a name
//     equal to its channel_spec_name, which the step's start refuses
//     (validateOutputChConfig), and a site operator's declared channel with no
//     name, not of type sql, which its build refuses
//     (cpipes_config_output_channel_name);
//   - trap 6, a stage read by read_step_id whose channel spec lists other
//     columns, or the same in another order, than the spec of the channel that
//     writes that step id: the values are read into the wrong columns, unchecked
//     (cpipes_config_stage_read_columns). Only specs that list their columns are
//     compared: one with class_name takes them from the workspace at the start;
//   - trap 7, a bare string under rdf:type in a jetrules step's rule_config,
//     asserted as a text literal that no rule on the class matches
//     (cpipes_config_rule_config_type).
//
// Traps 4 and 5 are properties of the values a run produces, not of the
// document, and are not warned of.
func configTrapFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	var findings []wsvalidate.Finding
	findings = append(findings, expressionTrapFindings(cfg)...)
	findings = append(findings, outputChannelNameFindings(cfg)...)
	findings = append(findings, stageReadColumnsFindings(cfg)...)
	findings = append(findings, ruleConfigTypeFindings(cfg)...)
	return findings
}

// configStep is one step of the document with the JSON Pointer of its pipes.
type configStep struct {
	path  string
	pipes []PipeSpec
}

// configSteps are the steps of the document, as allComputePipesSteps lists them,
// each with its path.
func configSteps(cfg *ComputePipesConfig) []configStep {
	steps := make([]configStep, 0, len(cfg.ReducingPipesConfig)+len(cfg.ConditionalPipesConfig)+1)
	if len(cfg.PipesConfig) > 0 {
		steps = append(steps, configStep{"/pipes_config", cfg.PipesConfig})
	}
	for i := range cfg.ReducingPipesConfig {
		steps = append(steps, configStep{fmt.Sprintf("/reducing_pipes_config/%d", i), cfg.ReducingPipesConfig[i]})
	}
	for i := range cfg.ConditionalPipesConfig {
		steps = append(steps, configStep{fmt.Sprintf("/conditional_pipes_config/%d/pipes_config", i),
			cfg.ConditionalPipesConfig[i].PipesConfig})
	}
	return steps
}

// configTransformation is a transformation as a run may build it: an apply as
// written, or that apply with one of its conditional_config entries merged in
// (MergeTransformationSpec), each with the JSON Pointer of the part it came from.
// host is the apply as written, and then the conditional_config entry merged
// into it, nil for the apply itself.
type configTransformation struct {
	path string
	spec *TransformationSpec
	host *TransformationSpec
	then *TransformationSpec
}

func configTransformations(cfg *ComputePipesConfig) []configTransformation {
	var out []configTransformation
	for _, step := range configSteps(cfg) {
		for i := range step.pipes {
			for j := range step.pipes[i].Apply {
				host := &step.pipes[i].Apply[j]
				path := fmt.Sprintf("%s/%d/apply/%d", step.path, i, j)
				out = append(out, configTransformation{path, host, host, nil})
				for k, cond := range host.ConditionalConfig {
					if cond == nil {
						continue
					}
					merged := *host
					merged.ConditionalConfig = nil
					if err := MergeTransformationSpec(&merged, &cond.Then); err != nil {
						continue
					}
					out = append(out, configTransformation{fmt.Sprintf("%s/conditional_config/%d/then", path, k),
						&merged, host, &cond.Then})
				}
			}
		}
	}
	return out
}

// ---- traps 1 and 2: the expressions ----

// envExpressionFields are the fields holding an expression evaluated against the
// run's env vars rather than a step's rows: built with no columns, so a select
// reads the env var it names (BuildExprNodeEvaluator). Every other expression of
// the document is over a step's rows.
var envExpressionFields = map[reflect.Type]map[string]bool{
	reflect.TypeFor[ConditionalPipeSpec]():           {"When": true, "UseEcsTasksWhen": true, "UsePythonNodeWhen": true, "AddlEnv": true},
	reflect.TypeFor[TransformationSpec]():            {"When": true},
	reflect.TypeFor[ConditionalTransformationSpec](): {"When": true},
	reflect.TypeFor[ReportCmdSpec]():                 {"When": true},
}

// exprSite is an expression of the document: its root node and JSON Pointer,
// whether it is over the run's env, and whether it is a filter's when.
type exprSite struct {
	path       string
	node       *ExpressionNode
	env        bool
	filterWhen bool
}

var expressionNodeType = reflect.TypeFor[ExpressionNode]()

// configExpressions returns every expression of the document, in document order.
func configExpressions(cfg *ComputePipesConfig) []exprSite {
	var sites []exprSite
	walkExprSites(reflect.ValueOf(cfg), "", false, false, &sites)
	return sites
}

func walkExprSites(v reflect.Value, path string, env, filterWhen bool, sites *[]exprSite) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Type() == expressionNodeType {
		if v.CanAddr() {
			*sites = append(*sites, exprSite{path, v.Addr().Interface().(*ExpressionNode), env, filterWhen})
		}
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		envFields := envExpressionFields[t]
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if f.Anonymous && name == "" {
				walkExprSites(v.Field(i), path, env, filterWhen, sites)
				continue
			}
			if !f.IsExported() {
				continue
			}
			if name == "" {
				name = f.Name
			}
			walkExprSites(v.Field(i), path+"/"+escapePointerSegment(name),
				env || envFields[f.Name],
				filterWhen || (t == reflect.TypeFor[FilterSpec]() && f.Name == "When"), sites)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			walkExprSites(v.Index(i), fmt.Sprintf("%s/%d", path, i), env, filterWhen, sites)
		}
	case reflect.Map:
		keys := v.MapKeys()
		if len(keys) == 0 || keys[0].Kind() != reflect.String {
			return
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, k := range keys {
			// A map value is not addressable; an expression held by value in a map
			// is not walked, and the model has none.
			walkExprSites(v.MapIndex(k), path+"/"+escapePointerSegment(k.String()), env, filterWhen, sites)
		}
	}
}

// walkExprNodes calls fn on node and each node below it that
// BuildExprNodeEvaluator builds, with its JSON Pointer: the default, then the
// arg of a unary node, or the lhs and rhs of a binary one, or the arguments of a
// function leaf.
func walkExprNodes(node *ExpressionNode, path string, fn func(*ExpressionNode, string)) {
	if node == nil {
		return
	}
	fn(node, path)
	walkExprNodes(node.Default, path+"/default", fn)
	switch {
	case node.Arg != nil:
		walkExprNodes(node.Arg, path+"/arg", fn)
	case node.Lhs != nil:
		walkExprNodes(node.Lhs, path+"/lhs", fn)
		walkExprNodes(node.Rhs, path+"/rhs", fn)
	case strings.EqualFold(node.Type, "function"):
		for i := range node.Farg {
			walkExprNodes(&node.Farg[i], fmt.Sprintf("%s/function_arguments/%d", path, i), fn)
		}
	}
}

// isLeaf says whether BuildExprNodeEvaluator reads node as a leaf.
func isLeaf(node *ExpressionNode) bool {
	return node.Arg == nil && node.Lhs == nil
}

// unparsedLiteral returns the first literal of a value or static_list leaf that
// parseValue cannot read, with its error. A value naming an env var ('$') is
// resolved against the run's env and is not read here.
func unparsedLiteral(node *ExpressionNode) (string, error) {
	var literals []string
	switch strings.ToUpper(node.Type) {
	case "VALUE":
		literals = []string{node.Expr}
	case "STATIC_LIST":
		literals = node.ExprList
	}
	for _, v := range literals {
		if v == "" || strings.Contains(v, "$") {
			continue
		}
		if _, err := ExprBuilderContext(nil).parseValue(&v, node.MaxEnvVarSubstitution); err != nil {
			return v, err
		}
	}
	return "", nil
}

// unquotedNumbers returns the entries of a static_list that parseValue reads as
// numbers: not quoted, naming no env var, and parsing as an int or a double.
func unquotedNumbers(node *ExpressionNode) []string {
	var numbers []string
	for _, v := range node.ExprList {
		if v == "" || strings.Contains(v, "$") || strings.HasPrefix(v, "'") {
			continue
		}
		switch v {
		case "NULL", "null", "NaN", "NAN":
			continue
		}
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			numbers = append(numbers, v)
		}
	}
	return numbers
}

func expressionTrapFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	var findings []wsvalidate.Finding
	for _, site := range configExpressions(cfg) {
		walkExprNodes(site.node, site.path, func(node *ExpressionNode, path string) {
			if isLeaf(node) && !site.filterWhen {
				if v, err := unparsedLiteral(node); err != nil {
					findings = append(findings, wsvalidate.Finding{
						Severity: wsvalidate.Warning,
						Code:     "cpipes_config_unquoted_literal",
						Message: fmt.Sprintf("the expression fails when it is built: the literal %q does not parse (%v); "+
							"a text value is quoted, as in '%s'", v, err, strings.Trim(v, "'")),
						Path: path,
					})
				}
			}
			if site.env {
				return
			}
			if isLeaf(node) && strings.EqualFold(node.Type, "select") && strings.HasPrefix(node.Expr, "$") {
				findings = append(findings, wsvalidate.Finding{
					Severity: wsvalidate.Warning,
					Code:     "cpipes_config_select_env_var",
					Message: fmt.Sprintf("in an expression over a step's rows, select %q reads the column named by "+
						"the variable's value, not the value; to use the value, write {\"type\": \"value\", \"expr\": \"%s\"}",
						node.Expr, node.Expr),
					Path: path,
				})
			}
			if node.Lhs != nil && node.Arg == nil && node.Rhs != nil &&
				(strings.EqualFold(node.Op, "IN") || strings.EqualFold(node.Op, "IN_NO_CASE")) &&
				strings.EqualFold(node.Rhs.Type, "static_list") && selectedColumn(node.Lhs) != "" {
				if numbers := unquotedNumbers(node.Rhs); len(numbers) > 0 {
					findings = append(findings, wsvalidate.Finding{
						Severity: wsvalidate.Warning,
						Code:     "cpipes_config_unquoted_number_list",
						Message: fmt.Sprintf("column %q is looked up in a static_list of numbers (%s): a text column "+
							"holding '%s' is never in it; quote a text code, as in \"'%s'\"",
							selectedColumn(node.Lhs), strings.Join(numbers, ", "), numbers[0], numbers[0]),
						Path: path + "/rhs/expr_list",
					})
				}
			}
		})
	}
	return findings
}

// ---- trap 3: an output channel's name ----

// namedOutputChannels are the output channels of a transformation the step's
// start passes to validateOutputChConfig, with the JSON Pointer of each below
// the transformation: its output_channel, unless a jetrules step's
// jetrules_config.output_channels or a claim_set_summary merge replaces it; the
// further channels of jetrules, anonymize and clustering; and an authored error
// channel.
func namedOutputChannels(spec *TransformationSpec) map[string]*OutputChannelConfig {
	channels := make(map[string]*OutputChannelConfig)
	switch {
	case spec.Type == "jetrules":
		if spec.JetrulesConfig != nil {
			for i := range spec.JetrulesConfig.OutputChannels {
				channels[fmt.Sprintf("/jetrules_config/output_channels/%d", i)] = &spec.JetrulesConfig.OutputChannels[i]
			}
		}
	case spec.Type == ClaimSetSummaryOperatorType && spec.ClaimSetSummaryConfig != nil &&
		spec.ClaimSetSummaryConfig.Mode == ClaimSetSummaryMerge:
	default:
		channels["/output_channel"] = &spec.OutputChannel
	}
	switch spec.Type {
	case "anonymize":
		if spec.AnonymizeConfig != nil && spec.AnonymizeConfig.KeysOutputChannel != nil {
			channels["/anonymize_config/keys_output_channel"] = spec.AnonymizeConfig.KeysOutputChannel
		}
	case "clustering":
		if spec.ClusteringConfig != nil && spec.ClusteringConfig.CorrelationOutputChannel != nil {
			channels["/clustering_config/correlation_output_channel"] = spec.ClusteringConfig.CorrelationOutputChannel
		}
	}
	if ec := errorChannelConfig(spec); ec != nil {
		channels["/error_channel"] = ec
	}
	return channels
}

// A channel is warned of once, at the first place it is met: a merged
// conditional_config entry shares the channels it does not replace with the
// apply it is merged into, which comes first.
func outputChannelNameFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	var findings []wsvalidate.Finding
	seen := make(map[*OutputChannelConfig]bool)
	for _, tr := range configTransformations(cfg) {
		channels := namedOutputChannels(tr.spec)
		if tr.then != nil && tr.then.Type == "" && tr.then.OutputChannel.Name == "" {
			// The merge kept the apply's output_channel, by value.
			if _, ok := channels["/output_channel"]; ok {
				channels["/output_channel"] = &tr.host.OutputChannel
			}
		}
		paths := make([]string, 0, len(channels))
		for p := range channels {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			ch := channels[p]
			if seen[ch] {
				continue
			}
			seen[ch] = true
			if ch.Type == "sql" || (len(ch.Name) > 0 && ch.Name != ch.SpecName) {
				continue
			}
			findings = append(findings, wsvalidate.Finding{
				Severity: wsvalidate.Warning,
				Code:     "cpipes_config_output_channel_name",
				Message: fmt.Sprintf("the step's start refuses this output channel: its name %q must not be empty "+
					"or the same as its channel_spec_name %q; name it for what it carries in this step, "+
					"such as '%s.out'", ch.Name, ch.SpecName, ch.SpecName),
				Path: tr.path + p,
			})
		}
		// A site operator's declared channels are not validateOutputChConfig's,
		// but for one of type sql, which the start binds to its output_table_key
		// (validateSiteOperator) and so needs no name: the builder refuses one with
		// no name when it resolves them on the node (resolveSiteOutputChannels),
		// and one named as its spec is a channel of the registry like any other.
		for i, ch := range siteOutputChannelConfigs(tr.spec) {
			if seen[ch] {
				continue
			}
			seen[ch] = true
			if len(ch.Name) > 0 || ch.Type == "sql" {
				continue
			}
			findings = append(findings, wsvalidate.Finding{
				Severity: wsvalidate.Warning,
				Code:     "cpipes_config_output_channel_name",
				Message:  "the step fails when it is built on a node: a site_config output channel must have a name",
				Path:     fmt.Sprintf("%s/site_config/output_channels/%d", tr.path, i),
			})
		}
	}
	return findings
}

// ---- trap 6: a stage read by step id ----

// listedColumns returns the columns a channel spec lists in the document, or nil
// when its columns come from elsewhere: a class, the input, or the data.
func listedColumns(cfg *ComputePipesConfig, specName string) []string {
	spec := cfg.GetChannelSpec(specName)
	if spec == nil || spec.ClassName != "" || spec.SameColumnsAsInput || spec.HasDynamicColumns {
		return nil
	}
	return spec.Columns
}

// columnsDifference says how the columns a reader's spec lists differ from the
// writer's, or "" when they are the same.
func columnsDifference(reader, writer []string) string {
	if slices.Equal(reader, writer) {
		return ""
	}
	n := min(len(reader), len(writer))
	for i := range n {
		if reader[i] != writer[i] {
			return fmt.Sprintf("column %d is %q in the reader and %q in the writer", i+1, reader[i], writer[i])
		}
	}
	return fmt.Sprintf("the reader lists %d columns and the writer %d", len(reader), len(writer))
}

func stageReadColumnsFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	type writer struct{ spec, channel string }
	writers := make(map[string][]writer)
	for _, tr := range configTransformations(cfg) {
		for _, ch := range outputChannelConfigs(tr.spec) {
			if ch.Type != "stage" || ch.WriteStepId == "" || ch.SpecName == "" || ch.UseOriginalHeaders {
				continue
			}
			w := writer{ch.SpecName, ch.Name}
			if !slices.Contains(writers[ch.WriteStepId], w) {
				writers[ch.WriteStepId] = append(writers[ch.WriteStepId], w)
			}
		}
	}
	var findings []wsvalidate.Finding
	check := func(ic *InputChannelConfig, path string) {
		if ic.Type != "stage" || ic.ReadStepId == "" {
			return
		}
		readerColumns := listedColumns(cfg, ic.Name)
		if readerColumns == nil {
			return
		}
		for _, w := range writers[ic.ReadStepId] {
			writerColumns := listedColumns(cfg, w.spec)
			if writerColumns == nil {
				continue
			}
			if diff := columnsDifference(readerColumns, writerColumns); diff != "" {
				findings = append(findings, wsvalidate.Finding{
					Severity: wsvalidate.Warning,
					Code:     "cpipes_config_stage_read_columns",
					Message: fmt.Sprintf("channel %q reads step %q, which output channel %q writes with channel spec %q, "+
						"and the two specs list other columns: %s. The stage is read by position and a read by "+
						"read_step_id is not checked, so the values are read into the wrong columns; read it with "+
						"the spec it was written with", ic.Name, ic.ReadStepId, w.channel, w.spec, diff),
					Path: path,
				})
			}
		}
	}
	for _, step := range configSteps(cfg) {
		for i := range step.pipes {
			ic := &step.pipes[i].InputChannel
			path := fmt.Sprintf("%s/%d/input_channel", step.path, i)
			check(ic, path)
			for k := range ic.MergeChannels {
				check(&ic.MergeChannels[k], fmt.Sprintf("%s/merge_channels/%d", path, k))
			}
		}
	}
	return findings
}

// ---- trap 7: a bare string in a rule configuration ----

func ruleConfigTypeFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	var findings []wsvalidate.Finding
	seen := make(map[*JetrulesSpec]bool)
	for _, tr := range configTransformations(cfg) {
		jr := tr.spec.JetrulesConfig
		if tr.spec.Type != "jetrules" || jr == nil || seen[jr] {
			continue
		}
		seen[jr] = true
		for i, entry := range jr.RuleConfig {
			if s, ok := entry["rdf:type"].(string); ok {
				findings = append(findings, wsvalidate.Finding{
					Severity: wsvalidate.Warning,
					Code:     "cpipes_config_rule_config_type",
					Message: fmt.Sprintf("rdf:type %q is asserted as a text, which no rule on a class matches; "+
						"write a resource in the typed form, {\"value\": \"%s\", \"type\": \"resource\"}", s, s),
					Path: fmt.Sprintf("%s/jetrules_config/rule_config/%d/rdf:type", tr.path, i),
				})
			}
		}
	}
	return findings
}
