package compiler

import (
	"strings"
	"testing"
)

// An inline literal has no Id and is not registered in ResourceById. Until
// 2026-12 newResource registered every resource that is not a variable, so
// ResourceById[""] named whichever inline literal was created last. Every key
// is the Id of the resource it names, and a literal used before its
// declaration is found under the declared name.
func TestResourceByIdHoldsNoInlineLiteral(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.jr", strings.Join([]string{
		"[R1]: (?s rdf:type acme:A).[?s > 10] -> (?s acme:p int(5)).(?s acme:q \"abc\").(?s acme:r true);",
		"int limit = 10;",
		"resource acme:B = \"acme:B\";",
	}, "\n"))
	c := NewCompiler(dir, "main.jr", false, false, true)
	if err := c.Compile(); err != nil {
		t.Fatalf("compile: %v\n%s", err, c.ErrorLog().String())
	}
	byId := c.listener.resourceManager.ResourceById
	if r, ok := byId[""]; ok {
		t.Errorf("ResourceById[\"\"] = (%s, %q), want no entry", r.Type, r.Value)
	}
	for id, r := range byId {
		if r.Id != id {
			t.Errorf("ResourceById[%q] names a resource with Id %q", id, r.Id)
		}
	}
	inline := 0
	for _, r := range c.listener.jetRuleModel.Resources {
		if r.Type != "var" && len(r.Id) == 0 {
			inline++
		}
	}
	if inline == 0 {
		t.Error("the rule file compiled to no inline literal, so the test checks nothing")
	}
	if r, ok := byId["limit"]; !ok || r.Type != "int" || r.Value != "10" {
		t.Errorf("ResourceById[\"limit\"] = %v, %v, want the int 10", r, ok)
	}
}
