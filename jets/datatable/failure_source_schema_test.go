package datatable

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// valueList is the first sentence of the description: its list of values.
var valueList = regexp.MustCompile(`^[^.]*?, one of: ([a-z_]+(?:, [a-z_]+)*)\.`)

// The description of failure_source in jets_schema.json lists the values the
// code writes, and no other: its first sentence, "... one of: a, b, c.", holds
// the FailureSource constants of failure_details.go, read from its source so a
// constant added there fails here until the description lists it.
func TestTheFailureSourceDescriptionNamesEveryValue(t *testing.T) {
	values := failureSourceValues(t)

	data, err := os.ReadFile(filepath.Join("..", "jets_schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tables []struct {
		TableName string `json:"tableName"`
		Columns   []struct {
			ColumnName  string `json:"columnName"`
			Description string `json:"description"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(data, &tables); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, tbl := range tables {
		if tbl.TableName != "pipeline_execution_status" && tbl.TableName != "pipeline_execution_status_archive" {
			continue
		}
		for _, c := range tbl.Columns {
			if c.ColumnName != "failure_source" {
				continue
			}
			checked++
			m := valueList.FindStringSubmatch(c.Description)
			if m == nil {
				t.Errorf("%s.failure_source's description does not open with its list of values: %q", tbl.TableName, c.Description)
				continue
			}
			listed := strings.Split(m[1], ", ")
			slices.Sort(listed)
			want := slices.Sorted(slices.Values(values))
			if !slices.Equal(listed, want) {
				t.Errorf("%s.failure_source's description lists %v, want the FailureSource values %v", tbl.TableName, listed, want)
			}
		}
	}
	if checked != 2 {
		t.Errorf("checked %d failure_source columns, want pipeline_execution_status's and its archive's", checked)
	}
}

// failureSourceValues reads the FailureSource constants of failure_details.go
// from its source, so a constant added there is seen by every test that holds a
// description to them.
func failureSourceValues(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "failure_details.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "FailureSource") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s is not a string literal", name.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				values = append(values, v)
			}
		}
	}
	if len(values) < 8 {
		t.Fatalf("read %d FailureSource values from failure_details.go, want 8 at least: %v", len(values), values)
	}
	return values
}
