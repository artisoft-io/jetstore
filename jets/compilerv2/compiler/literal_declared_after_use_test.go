package compiler

import (
	"encoding/json"
	"strings"
	"testing"
)

// A LITERAL WRITTEN BEFORE A TYPED DECLARATION OF THE SAME VALUE IS ONE RESOURCE.
//
// `10` in a triple or a rule, then `int limit = 10;`: the literal was a resource
// of its own, with no name, and the declaration found it, gave it its name, and
// added a second resource, the same int with the same name. Both were in the
// model, and in the .jr.json and build/*.rete.json written from it; the terms
// before the declaration used the first and those after it the second.
// workspace.db had one row for the two, because SaveResources writes a resource
// of the same type, name and value once, so the engines read the same rules
// either way. Since 2026-12 the declaration names the literal already there and
// adds nothing, which is what a declaration written first gives. The test
// compares workspace.db too, so that it stays as it was.

// The two sources differ only in where the declaration is: before the triple
// that writes the literal, or after it. Resources are keyed in the order they
// are first seen, and nothing between the two places adds one, so both orders
// give the same keys.
const literalDeclaredFirst = `resource ex:s = "ex:s";
resource ex:q = "ex:q";
int limit = 10;
triple(ex:s, ex:q, 10);
[R1]: (?x ex:q limit) -> (?x ex:s 10);
`

const literalDeclaredAfterUse = `resource ex:s = "ex:s";
resource ex:q = "ex:q";
triple(ex:s, ex:q, 10);
int limit = 10;
[R1]: (?x ex:q limit) -> (?x ex:s 10);
`

func TestLiteralDeclaredAfterUseIsOneResource(t *testing.T) {
	useRepositorySchema(t)
	var models []string
	var dumps []map[string]string
	for _, src := range []string{literalDeclaredFirst, literalDeclaredAfterUse} {
		dir := t.TempDir()
		write(t, dir, "main.jr", src)
		c := NewCompiler(dir, "main.jr", true, false, false)
		if err := c.Compile(); err != nil {
			t.Fatalf("%v\n%s", err, c.ErrorLog().String())
		}
		if log := c.ErrorLog().String(); log != "" {
			t.Errorf("the compile logged\n%s", log)
		}
		var ints []string
		for _, r := range c.JetRuleModel().Resources {
			if r.Type == "int" {
				ints = append(ints, r.Id+"="+r.Value)
			}
		}
		if len(ints) != 1 || ints[0] != "limit=10" {
			t.Errorf("the model's int resources are %v, want [limit=10]", ints)
		}
		b, err := json.Marshal(c.JetRuleModel().Resources)
		if err != nil {
			t.Fatal(err)
		}
		models = append(models, string(b))
		dumps = append(dumps, dumpWorkspaceDB(t, openWorkspaceDB(t, dir)))
	}
	if models[0] != models[1] {
		t.Errorf("the model's resources differ between the two orders:\n%s\n---\n%s", models[0], models[1])
	}
	for table, rows := range dumps[0] {
		if dumps[1][table] != rows {
			t.Errorf("table %s differs between the two orders:\n%s\n---\n%s", table, rows, dumps[1][table])
		}
	}
}

// A declaration that names a literal written before it is still checked against
// the declarations of the same name before it: `int limit = 5;`, then `10`, then
// `int limit = 10;` is a conflict, as it is with no `10` between them. Until
// 2026-12 the second declaration named the literal and was taken without a word,
// and the rules after it read limit as 10.
func TestLiteralDeclaredAfterUseStillConflicts(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.jr", `resource ex:s = "ex:s";
resource ex:q = "ex:q";
int limit = 5;
triple(ex:s, ex:q, 10);
int limit = 10;
`)
	c := NewCompiler(dir, "main.jr", false, false, true)
	if err := c.Compile(); err == nil {
		t.Error("two declarations of limit compiled")
	}
	if log := c.ErrorLog().String(); !strings.Contains(log, "resource Id conflict for Id 'limit'") {
		t.Errorf("the conflict is not reported:\n%s", log)
	}
}

// Two names of one value, `int a = 10;` and `int b = 10;`, are two resources, and
// a declaration of b repeated after a's is b, not a third resource. A name used
// before its declaration is added from the declaration (declaredLater), so this
// is what `b` used before both declarations gave: a second resource b, until
// 2026-12.
func TestRepeatedDeclarationOfASharedValueIsOneResource(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.jr", `resource ex:q = "ex:q";
[R1]: (?x ex:q b) -> (?x ex:q a);
int a = 10;
int b = 10;
`)
	c := NewCompiler(dir, "main.jr", false, false, true)
	if err := c.Compile(); err != nil {
		t.Fatalf("%v\n%s", err, c.ErrorLog().String())
	}
	var ints []string
	for _, r := range c.JetRuleModel().Resources {
		if r.Type == "int" {
			ints = append(ints, r.Id+"="+r.Value)
		}
	}
	if strings.Join(ints, ",") != "b=10,a=10" {
		t.Errorf("the model's int resources are %v, want [b=10 a=10]", ints)
	}
}
