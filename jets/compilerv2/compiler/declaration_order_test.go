package compiler

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// A NAME RESOLVES TO ITS DECLARATION WHEREVER THE DECLARATION IS (declarations.go).
//
// A main rule file imports a file of declarations and a file of rules that use
// them, in either order. Until 2026-12 the rules-first order made a stand-in
// resource of each name the rules used, and each declaration whose type or value
// differed from its name's was then a "resource Id conflict": a resource declared
// with a value other than its name, a volatile resource and a typed literal. Both
// orders now compile to the same workspace.db, apart from what records the order
// of the files: main_support_files, workspace_control, and the key of a rule's
// file in it.

// The declarations are written in the order the rules first use them, so that the
// resources have the same keys whichever file comes first.
const declarationOrderDecls = `int limit = 10;
resource ex:q = "ex:q";
resource ex:named = "http://example.com/named";
volatile_resource tmp = "tmp";
`

const declarationOrderRules = `[R1]: (?x ex:q ?v).[?v > limit] -> (?x tmp ex:named);
[R2]: (?x tmp ?v) -> (?x ex:q 10);
`

func TestDeclarationsResolveInEitherImportOrder(t *testing.T) {
	useRepositorySchema(t)
	var dumps []map[string]string
	for _, order := range [][2]string{{"decls.jr", "rules.jr"}, {"rules.jr", "decls.jr"}} {
		dir := t.TempDir()
		write(t, dir, "decls.jr", declarationOrderDecls)
		write(t, dir, "rules.jr", declarationOrderRules)
		write(t, dir, "main.jr", fmt.Sprintf("import %q\nimport %q\n", order[0], order[1]))
		// autoAddResources off: a name used before its declaration is not an
		// undeclared name, and is not warned about
		c := NewCompiler(dir, "main.jr", true, false, false)
		if err := c.Compile(); err != nil {
			t.Fatalf("%s first: %v\n%s", order[0], err, c.ErrorLog().String())
		}
		if log := c.ErrorLog().String(); log != "" {
			t.Errorf("%s first: the compile logged\n%s", order[0], log)
		}
		db := openWorkspaceDB(t, dir)
		dumps = append(dumps, dumpWorkspaceDB(t, db))

		// the rule compares with the declared int, not with a resource named limit
		labels := queryStrings(t, db, "SELECT normalized_label FROM jet_rules WHERE name = 'R1'")
		if want := "[R1]:(?x02 ex:q ?x01).[(?x01 > int(10))] -> (?x02 tmp ex:named);"; len(labels) != 1 || labels[0] != want {
			t.Errorf("%s first: R1 is %v, want %s", order[0], labels, want)
		}
	}
	for table, rows := range dumps[0] {
		if dumps[1][table] != rows {
			t.Errorf("table %s differs between the two orders:\n%s\n---\n%s", table, rows, dumps[1][table])
		}
	}
}

// dumpWorkspaceDB renders each table of db as text, row by row in rowid order,
// leaving out what records the order of the rule files.
func dumpWorkspaceDB(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := make(map[string]string)
	for _, table := range queryStrings(t, db, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name") {
		if table == "main_support_files" || table == "workspace_control" {
			continue
		}
		rows, err := db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for rows.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range values {
				if cols[i] == "authored_file_key" {
					continue
				}
				if bytes, ok := v.([]byte); ok {
					v = string(bytes)
				}
				fmt.Fprintf(&b, "%v|", v)
			}
			b.WriteString("\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		out[table] = b.String()
	}
	if len(out) == 0 {
		t.Fatal("workspace.db has no tables")
	}
	return out
}

// Two declarations of one name that disagree are a conflict in either order, and
// whether a rule uses the name first does not change that.
func TestDisagreeingDeclarationsStillConflict(t *testing.T) {
	for _, order := range [][2]string{{"a.jr", "b.jr"}, {"b.jr", "a.jr"}} {
		dir := t.TempDir()
		write(t, dir, "a.jr", "int limit = 10;\n")
		write(t, dir, "b.jr", "int limit = 20;\n[R1]: (?x ex:q ?v).[?v > limit] -> (?x ex:q 1);\n")
		write(t, dir, "main.jr", fmt.Sprintf("import %q\nimport %q\n", order[0], order[1]))
		c := NewCompiler(dir, "main.jr", false, false, true)
		if err := c.Compile(); err == nil {
			t.Errorf("%s first: two declarations of limit compiled", order[0])
		}
		if log := c.ErrorLog().String(); !strings.Contains(log, "resource Id conflict for Id 'limit'") {
			t.Errorf("%s first: the conflict is not reported:\n%s", order[0], log)
		}
	}
}
