package compiler

import (
	"database/sql"
	"strings"
	"testing"
)

// AN EMPTY LITERAL IS A VALUE, NOT AN ABSENT ONE.
//
// The engine reads a resource row's value column, and a NULL value with no symbol
// is a row it cannot read: it refuses every rule set of the workspace (read_resources_cb,
// jets/rete/rete_meta_store_factory.cc). Until 2026-12 the compiler wrote an empty
// literal's value as NULL, so one "" in one rule file stopped every pipeline of the
// workspace, and bool(""), date("") and datetime("") did the same. It now writes the
// empty string; empty_text_literal_engine_test.go loads the result in the engine.

const emptyTextRule = `@JetCompilerDirective source_file = "empty_text.jr";
	resource ex:q = "ex:q";
	resource ex:s = "ex:s";
	resource ex:e = "ex:e";
	resource ex:never = "ex:never";
	text tz = "";
	[EmptyFilter]: (?x ex:q ?v).[?v == ""] -> (?x ex:s "matched");
	[EmptyObject]: (?x ex:q ?v) -> (?x ex:e tz);
	[EmptyTyped]: (?x ex:never ?v).[?v == date("") or ?v == datetime("") or ?v == bool("")] -> (?x ex:e "");
`

func TestEmptyTextLiteralIsWrittenAsAnEmptyValue(t *testing.T) {
	useRepositorySchema(t)
	dir := t.TempDir()
	write(t, dir, "main.jr", emptyTextRule)
	compileMain(t, dir, "main.jr")
	db := openWorkspaceDB(t, dir)

	rows, err := db.Query("SELECT value FROM resources WHERE type NOT IN ('var', 'resource', 'symbol')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var empty, null int
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		switch {
		case !v.Valid:
			null++
		case v.String == "":
			empty++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if null != 0 {
		t.Errorf("%d literals have a NULL value, which the engine refuses to load", null)
	}
	// "" and tz are one resource, the text with the empty value; then date(""),
	// datetime("") and bool("")
	if empty != 4 {
		t.Errorf("%d literals have the empty value, want 4", empty)
	}
}

// A volatile resource with an empty value names nothing, and is refused where it is
// declared; the engine refused the workspace until 2026-12.
func TestEmptyVolatileResourceIsALocatedError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "main.jr", "# line 1\nvolatile_resource tmp = \"\";\n")
	c := NewCompiler(dir, "main.jr", false, false, true)
	if err := c.Compile(); err == nil {
		t.Fatal("an empty volatile_resource compiled")
	}
	want := "error in main.jr at line 2: volatile_resource tmp has an empty value"
	if log := c.ErrorLog().String(); !strings.Contains(log, want) {
		t.Errorf("error log lacks %q:\n%s", want, log)
	}
}

// A resource declared with an empty value names nothing either, "" as a resource
// and "_0:" as a volatile one, and is refused where it is declared, in the file
// it is written in. Until 2026-12 it was dropped without a word, and a rule that
// used its name used a resource named by itself.
func TestEmptyNamedResourceIsALocatedError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "decls.jr", "# declarations\nresource ex:q = \"ex:q\";\nresource empty = \"\";\nresource emptyVolatile = \"_0:\";\n")
	write(t, dir, "main.jr", "import \"decls.jr\"\n[R1]: (?x ex:q empty) -> (?x ex:q emptyVolatile);\n")
	// autoAddResources on, so that nothing but the declarations is reported
	c := NewCompiler(dir, "main.jr", false, false, true)
	if err := c.Compile(); err == nil {
		t.Fatal("a resource declared with an empty value compiled")
	}
	log := c.ErrorLog().String()
	for _, want := range []string{
		"error in decls.jr at line 3: resource empty has an empty value",
		"error in decls.jr at line 4: resource emptyVolatile has an empty value",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("error log lacks %q:\n%s", want, log)
		}
	}
	// and neither is a declaration a rule's name resolves to
	if _, ok := c.listener.declarations["empty"]; ok {
		t.Error("the declaration collector recorded the empty resource")
	}
	if _, ok := c.listener.declarations["emptyVolatile"]; ok {
		t.Error("the declaration collector recorded the empty volatile resource")
	}
}
