package schema

import (
	"reflect"
	"testing"
)

// What a migration counts of a unique index it is to create: its expressions,
// split at their top-level commas, its predicate, and the columns it reads.
func TestParseUniqueIndex(t *testing.T) {
	for def, want := range map[string]struct {
		exprs          []string
		all, predicate string
		ok             bool
	}{
		"UNIQUE INDEX t_uidx ON jetsapi.t (lower(client))":               {[]string{"lower(client)"}, "lower(client)", "", true},
		"unique index t_uidx ON jetsapi.t (a, coalesce(b, ','))":         {[]string{"a", "coalesce(b, ',')"}, "a, coalesce(b, ',')", "", true},
		"UNIQUE INDEX t_uidx ON jetsapi.t USING btree (a) WHERE (b > 0)": {[]string{"a"}, "a", "(b > 0)", true},
		"UNIQUE INDEX t_uidx ON jetsapi.t (a) INCLUDE (b)":               {nil, "", "", false},
		"INDEX t_idx ON jetsapi.t (a)":                                   {nil, "", "", false},
		"UNIQUE INDEX t_uidx ON jetsapi.t (a":                            {nil, "", "", false},
	} {
		exprs, all, predicate, ok := parseUniqueIndex(def)
		if !reflect.DeepEqual(exprs, want.exprs) || all != want.all || predicate != want.predicate || ok != want.ok {
			t.Errorf("%q: got %q, %q, %q, %v; want %q, %q, %q, %v", def, exprs, all, predicate, ok,
				want.exprs, want.all, want.predicate, want.ok)
		}
	}
	td := TableDefinition{TableName: "t", Columns: []ColumnDefinition{
		{ColumnName: "client"}, {ColumnName: "org"}, {ColumnName: "clientele", Deleted: true}, {ColumnName: "details"}}}
	for exprs, want := range map[string]string{
		"lower(client)":        `"client"::text`,
		`lower("client"), org`: `ROW("client", "org")::text`,
		"length(name)":         `"t"::text`,
	} {
		if got := td.indexColumnsText(exprs); got != want {
			t.Errorf("%q: got %s, want %s", exprs, got, want)
		}
	}
}
