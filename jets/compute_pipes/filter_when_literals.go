package compute_pipes

import (
	"fmt"
	"strings"
)

// validateFilterWhenLiterals refuses a filter whose when compares with a
// literal value that does not parse: parseValue reads a value leaf with no
// env var as a quoted text ('abc'), null, NaN, a double (it has a '.') or an
// int, so an unquoted word fails as "expecting an int". That error came from
// building the filter on a node, inside a running task, and named neither the
// filter nor the column. A literal reads nothing but the document, so a
// filter carrying one fails whatever the run's environment: the start refuses
// it here (ValidatePipeSpecConfig), and the save with it (configDocumentChecks).
//
// Only literals are checked: a value naming an env var ('$') is resolved
// against the run's env, and an expr_proxy is read from it.
func validateFilterWhenLiterals(cpConfig *ComputePipesConfig) error {
	for _, step := range allComputePipesSteps(cpConfig) {
		for i := range step {
			for j := range step[i].Apply {
				if err := checkFilterWhenLiterals(&step[i].Apply[j]); err != nil {
					return err
				}
				for k, cond := range step[i].Apply[j].ConditionalConfig {
					if cond == nil {
						continue
					}
					if err := checkFilterWhenLiterals(&cond.Then); err != nil {
						return fmt.Errorf("%v (conditional_config[%d])", err, k)
					}
				}
			}
		}
	}
	return nil
}

func checkFilterWhenLiterals(spec *TransformationSpec) error {
	if spec.FilterConfig == nil || spec.FilterConfig.When == nil {
		return nil
	}
	if err := checkExprLiterals(spec.FilterConfig.When, ""); err != nil {
		return fmt.Errorf("configuration error: the filter writing to channel '%s': its when %v",
			spec.OutputChannel.Name, err)
	}
	return nil
}

// checkExprLiterals parses every literal value of node, where column is the
// column the node is compared with, when its sibling selects one.
func checkExprLiterals(node *ExpressionNode, column string) error {
	if node == nil {
		return nil
	}
	if err := checkExprLiterals(node.Default, column); err != nil {
		return err
	}
	switch {
	case node.Arg != nil:
		return checkExprLiterals(node.Arg, column)
	case node.Lhs != nil:
		if err := checkExprLiterals(node.Lhs, selectedColumn(node.Rhs)); err != nil {
			return err
		}
		return checkExprLiterals(node.Rhs, selectedColumn(node.Lhs))
	}
	var literals []string
	switch strings.ToUpper(node.Type) {
	case "VALUE":
		literals = []string{node.Expr}
	case "STATIC_LIST":
		literals = node.ExprList
	case "FUNCTION":
		for i := range node.Farg {
			if err := checkExprLiterals(&node.Farg[i], column); err != nil {
				return err
			}
		}
	}
	for _, v := range literals {
		if v == "" || strings.Contains(v, "$") {
			continue
		}
		if _, err := ExprBuilderContext(nil).parseValue(&v, node.MaxEnvVarSubstitution); err != nil {
			against := ""
			if column != "" {
				against = fmt.Sprintf(" with column '%s'", column)
			}
			return fmt.Errorf("compares%s a value that does not parse (%v): a text value is quoted, as in '%s'",
				against, err, strings.Trim(v, "'"))
		}
	}
	return nil
}

// selectedColumn is the column a select leaf names, or "".
func selectedColumn(node *ExpressionNode) string {
	if node != nil && strings.EqualFold(node.Type, "select") {
		return node.Expr
	}
	return ""
}
