package compiler

import (
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// The list parses, has no repeat, and has the size of the C++ factory: 33 binary and 25
// unary operators on 2026-10-22, 35 binary since to_type_of and cast_to were enabled
// on 2026-11-28, and 36 binary and 27 unary since pow, exp and ln (2026-12-10). OperatorList in jets/rete/operator_list_test.cc is
// what proves the list equals the factory; this only stops a list that parsed as near
// empty from making every other test here vacuous.
func TestOperators_TheList(t *testing.T) {
	count := map[string]int{}
	seen := map[string]bool{}
	for _, op := range engineOperators {
		key := op.exprType + " " + op.name
		if seen[key] {
			t.Errorf("%s is listed twice in operators.txt", key)
		}
		seen[key] = true
		count[op.exprType]++
	}
	if count["binary"] != 36 || count["unary"] != 27 {
		t.Errorf("operators.txt lists %d binary and %d unary operators, want 36 and 27", count["binary"], count["unary"])
	}
}

func TestOperators_ParseRefusesAMalformedLine(t *testing.T) {
	for _, line := range []string{"ternary x", "binary", "binary x y", "unary x writes_graph extra"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("parseOperators accepted %q", line)
				}
			}()
			parseOperators("# comment\n\n" + line + "\n")
		}()
	}
	got := parseOperators("# c\n  binary  +  \nunary lookup_rand writes_graph\n")
	if len(got) != 2 || got[0] != (operatorSpec{"binary", "+", false}) || got[1] != (operatorSpec{"unary", "lookup_rand", true}) {
		t.Errorf("parseOperators: got %+v", got)
	}
}

func TestOperators_UnknownNamesAreErrors(t *testing.T) {
	cases := []struct {
		name, rules string
		want        []string
	}{
		// a misspelt aggregate in a consequent: sum_value for sum_values
		{"misspelt binary in a consequent",
			"[R1]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (?c sum_value ex:code));\n",
			[]string{"rule R1", "sum_value is not a binary operator"}},
		{"unknown unary in a filter",
			"[R2]: (?x rdfType ex:Item).(?x ex:code ?c).[(to_upper_case ?c) == \"A\"] -> (?x ex:ok true);\n",
			[]string{"rule R2", "to_upper_case is not a unary operator"}},
		// names the retired Go engine registered and C++ never did
		{"an operator only the Go engine had",
			"[R3]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (?x max_head_of ex:code));\n",
			[]string{"rule R3", "max_head_of is not a binary operator"}},
		{"another operator only the Go engine had",
			"[R4]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (to_date ?c));\n",
			[]string{"rule R4", "to_date is not a unary operator"}},
		// toText was a grammar keyword no engine registered; it is now an
		// identifier, and still not an operator (to_text is)
		{"toText, the dropped keyword",
			"[R5]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (toText ?c));\n",
			[]string{"rule R5", "toText is not a unary operator"}},
		{"a binary operator called as unary",
			"[R6]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (lookup ?c));\n",
			[]string{"rule R6", "lookup is not a unary operator", "it is a binary operator"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			errs := compileFilterWritesCase(t, c.rules)
			if len(errs) != 1 {
				t.Fatalf("expected one error, got %d: %v", len(errs), errs)
			}
			for _, w := range c.want {
				if !strings.Contains(errs[0], w) {
					t.Errorf("error does not mention %q: %s", w, errs[0])
				}
			}
			if strings.Contains(errs[0], "warning:") {
				t.Errorf("must be an error, not a warning: %s", errs[0])
			}
		})
	}
}

// One error per operator, however often the rule calls it, and every unknown one named.
func TestOperators_EachUnknownNameOnce(t *testing.T) {
	errs := compileFilterWritesCase(t,
		"[R7]: (?x rdfType ex:Item).(?x ex:code ?c).[(no_op1 ?c) and (no_op1 ?c)] -> (?x ex:out (?c no_op2 (no_op1 ?c)));\n")
	if len(errs) != 2 {
		t.Fatalf("expected two errors, got %d: %v", len(errs), errs)
	}
	if !strings.Contains(errs[0], "no_op1 is not a unary") || !strings.Contains(errs[1], "no_op2 is not a binary") {
		t.Errorf("errors do not name both operators in tree order: %v", errs)
	}
}

// Every listed operator compiles, in a filter where it reads and in a consequent.
func TestOperators_EveryListedNameCompiles(t *testing.T) {
	var b strings.Builder
	for i, op := range engineOperators {
		var expr string
		if op.exprType == "binary" {
			expr = "(?c " + op.name + " ex:code)"
		} else {
			expr = "(" + op.name + " ?c)"
		}
		filter := ""
		if !op.writesGraph {
			filter = ".[" + expr + "]"
		}
		b.WriteString("[OK" + string(rune('A'+i/26)) + string(rune('A'+i%26)) + "]: (?x rdfType ex:Item).(?x ex:code ?c)" +
			filter + " -> (?x ex:out " + expr + ");\n")
	}
	if errs := compileFilterWritesCase(t, b.String()); len(errs) != 0 {
		t.Fatalf("expected no error, got %d: %v", len(errs), errs)
	}
}

// cast_to and to_type_of compile in a consequent and in a filter, with a type named by
// text, by its number or by a data property (2026-11-28).
func TestOperators_CastsCompile(t *testing.T) {
	rules := "[C1]: (?x rdfType ex:Item).(?x ex:when ?w) -> (?x ex:day (?w cast_to \"date\"));\n" +
		"[C2]: (?x rdfType ex:Item).(?x ex:when ?w) -> (?x ex:day (?w cast_to 9));\n" +
		"[C3]: (?x rdfType ex:Item).(?x ex:when ?w).[(?w to_type_of ex:day) == (?w cast_to \"date\")] -> (?x ex:ok true);\n"
	if errs := compileFilterWritesCase(t, rules); len(errs) != 0 {
		t.Fatalf("expected no error, got %d: %v", len(errs), errs)
	}
}

// exp, ln and pow compile, in a consequent and in a filter (2026-12-10); log is not an
// operator, ln names the natural logarithm.
func TestOperators_ExpLnAndPow(t *testing.T) {
	if errs := compileFilterWritesCase(t,
		"[R8]: (?x rdfType ex:Item).(?x ex:code ?c).[(ln ?c) > 0.5] -> (?x ex:out (((1.0 + ?c) pow 0.4) - (exp ?c)));\n"); len(errs) != 0 {
		t.Fatalf("expected no error, got %v", errs)
	}
	errs := compileFilterWritesCase(t,
		"[R9]: (?x rdfType ex:Item).(?x ex:code ?c) -> (?x ex:out (log ?c));\n")
	if len(errs) != 1 || !strings.Contains(errs[0], "log is not a unary operator") {
		t.Fatalf("expected log to be refused, got %v", errs)
	}
}

// A property named like an operator compiles, and the name means the property where a
// triple's predicate is and the operator where an expression's is: operator names are
// identifiers in the grammar (binaryOp and unaryOp in JetRule.g4), not keywords. A lookup
// column named age_as_of becomes a resource of that name (ExitColumnDefinitions), read
// as a predicate, and a declared resource named age_in_months_as_of is written by a
// consequent whose object calls the operator of that name. Declared, with
// autoAddResources off, so the names resolve to the declarations.
func TestOperators_APropertyNamedLikeAnOperatorCompiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.jr", strings.Join([]string{
		`resource rdfType = "rdf:type";`,
		`resource ex:Item = "ex:Item";`,
		`resource ex:row = "ex:row";`,
		`resource ex:dob = "ex:dob";`,
		`resource ex:dos = "ex:dos";`,
		`resource ex:years = "ex:years";`,
		`resource age_in_months_as_of = "age_in_months_as_of";`,
		`lookup_table ex:MeasureLookup {`,
		`  $csv_file = "lookups/measures.csv",`,
		`  $key = ["lookup_key"],`,
		`  $columns = ["lookup_key" as text, "age_as_of" as text]`,
		`};`,
		`[K1]: (?x rdfType ex:Item).(?x ex:row ?row).(?row age_as_of ?a).[(to_lower ?a) == "period_start"].` +
			`(?x ex:dob ?b).(?x ex:dos ?d) -> (?x ex:years (?b age_as_of ?d)).(?x age_in_months_as_of (?b age_in_months_as_of ?d));`,
	}, "\n"))
	c := NewCompiler(dir, "main.jr", false, false, false)
	if err := c.Compile(); err != nil {
		t.Fatalf("compile: %v\n%s", err, c.ErrorLog().String())
	}
	model := c.JetRuleModel()
	byKey := map[int]string{}
	for _, r := range model.Resources {
		if r.Type == "resource" {
			byKey[r.Key] = r.Value
		}
	}
	var rule *rete.JetruleNode
	for _, r := range model.Jetrules {
		if r.Name == "K1" {
			rule = r
		}
	}
	if rule == nil {
		t.Fatalf("rule K1 is not in the model")
	}
	predicates := map[string]bool{}
	for _, a := range rule.Antecedents {
		predicates[byKey[a.PredicateKey]] = true
	}
	if !predicates["age_as_of"] {
		t.Errorf("no antecedent of K1 reads the property age_as_of: %v", predicates)
	}
	ops := map[string]string{}
	for _, q := range rule.Consequents {
		if q.ObjectExpr == nil || q.ObjectExpr.Type != "binary" {
			t.Errorf("consequent %s: object is not a binary expression: %+v", byKey[q.PredicateKey], q.ObjectExpr)
			continue
		}
		ops[byKey[q.PredicateKey]] = q.ObjectExpr.Op
	}
	want := map[string]string{"ex:years": "age_as_of", "age_in_months_as_of": "age_in_months_as_of"}
	for p, op := range want {
		if ops[p] != op {
			t.Errorf("consequent writing %s: operator %q, want %q (all: %v)", p, ops[p], op, ops)
		}
	}
}
