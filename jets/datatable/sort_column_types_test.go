package datatable

// The requested sort orders a number as a number and a date as a date when the
// read joins several FROM entries and the sort column names no table.
//
// sortColumnIdentifier qualifies a plain sort column by a table so that ORDER BY
// does not resolve it to the text cast output column of the same name. A read
// with several FROM entries and a column that names no table had nothing to
// qualify it with, so a header click on such a column sorted its text, 10
// before 9. The column is now cast to the type describeColumnTypes read for it.
//
// And a read with two WITH clauses is valid SQL: makeWithClause wrote a WITH
// before each clause, which PostgreSQL refuses for the second.
//
// The string tests always run. The PostgreSQL tests are skipped unless
// JETS_TEST_DSN names one; see the header of rules_unit_test_runs_test.go.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestSortColumnOfAJoinIsCastToItsType(t *testing.T) {
	join := []FromClause{{Schema: "s", Table: "a"}, {Schema: "s", Table: "b"}}
	cases := []struct {
		name   string
		action *DataTableAction
		want   string
	}{
		{"a number", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "label"}, {Column: "n"}},
			SortColumn: "n", SortAscending: true,
			columnTypes: []uint32{pgtype.TextOID, pgtype.Int4OID},
		}, `"n"::int4`},
		{"a timestamp, descending", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "last_update"}},
			SortColumn:  "last_update",
			columnTypes: []uint32{pgtype.TimestampOID},
		}, `"last_update"::timestamp DESC`},
		{"a text column keeps its text order", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "label"}, {Column: "n"}},
			SortColumn: "label", SortAscending: true,
			columnTypes: []uint32{pgtype.TextOID, pgtype.Int4OID},
		}, `"label"`},
		{"a type with no order keeps its text order", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "doc"}},
			SortColumn: "doc", SortAscending: true,
			columnTypes: []uint32{pgtype.JSONOID},
		}, `"doc"`},
		{"types not read, as on SQLite", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "n"}},
			SortColumn: "n", SortAscending: true,
		}, `"n"`},
		// The DISTINCT ON expression leads, cast to its type as the sort
		// column is (since 2026-11-29; it was the bare name, the text column).
		{"a DISTINCT ON read leads with the column it is distinct on, in its type", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "n"}},
			DistinctOnClauses: []string{"n"},
			SortColumn:        "n", SortAscending: true,
			columnTypes: []uint32{pgtype.Int4OID},
		}, `"n"::int4`},
		{"a column that names its table is qualified, not cast", &DataTableAction{
			FromClauses: join, Columns: []Column{{Table: "a", Column: "n"}},
			SortColumn: "n", SortAscending: true,
			columnTypes: []uint32{pgtype.Int4OID},
		}, `"a"."n"`},
		{"one FROM entry is qualified, not cast", &DataTableAction{
			FromClauses: join[:1], Columns: []Column{{Column: "n"}},
			SortColumn: "n", SortAscending: true,
			columnTypes: []uint32{pgtype.Int4OID},
		}, `"a"."n"`},
		{"a calculated column keeps its output name", &DataTableAction{
			FromClauses: join, Columns: []Column{{Column: "n", CalculatedAs: "1 + 1"}},
			SortColumn: "n", SortAscending: true,
			columnTypes: []uint32{0},
		}, `"n"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := orderByOf(t, c.action); got != c.want {
				t.Errorf("ORDER BY %s, want ORDER BY %s", got, c.want)
			}
		})
	}
}

func TestWithClausesAreOneWithList(t *testing.T) {
	action := &DataTableAction{WithClauses: []WithClause{
		{Name: "a", Stmt: "SELECT 1 AS n"}, {Name: "b", Stmt: "SELECT n FROM a"}}}
	if got, want := action.makeWithClause(), "WITH a AS (SELECT 1 AS n), b AS (SELECT n FROM a)"; got != want {
		t.Errorf("makeWithClause() = %s, want %s", got, want)
	}
	action.WithClauses = action.WithClauses[:1]
	if got, want := action.makeWithClause(), "WITH a AS (SELECT 1 AS n)"; got != want {
		t.Errorf("makeWithClause() = %s, want %s", got, want)
	}
	action.WithClauses = nil
	if got := action.makeWithClause(); got != "" {
		t.Errorf("makeWithClause() with no clause = %q, want none", got)
	}
}

// A read through DoReadAction, as a screen makes it, of two tables joined, sorted
// on a column of each that names no table: a number, a date and a text.
func TestJoinSortsItsBareColumnsInTheirTypes(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.sort_join_a`,
		`DROP TABLE IF EXISTS jetsapi.sort_join_b`,
		`CREATE TABLE jetsapi.sort_join_a (a_key int, n int, label text)`,
		`CREATE TABLE jetsapi.sort_join_b (b_key int, d date)`,
		// n crosses powers of ten; d is set so that its order differs from n's.
		`INSERT INTO jetsapi.sort_join_a VALUES (1, 10, 'b'), (2, 9, 'a10'), (3, 100, 'a9'), (4, 8, 'c')`,
		`INSERT INTO jetsapi.sort_join_b VALUES (1, '2026-03-01'), (2, '2026-01-01'), (3, '2026-04-01'), (4, '2026-02-01')`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.sort_join_a`)
		_, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.sort_join_b`)
	})
	ctx := &DataTableContext{Dbpool: pool}
	read := func(sortColumn string, ascending bool) string {
		action := &DataTableAction{
			Action: "read",
			FromClauses: []FromClause{{Schema: "jetsapi", Table: "sort_join_a"},
				{Schema: "jetsapi", Table: "sort_join_b"}},
			WhereClauses: []WhereClause{{Table: "sort_join_a", Column: "a_key", JoinWith: "sort_join_b.b_key"}},
			Columns:      []Column{{Column: "label"}, {Column: "n"}, {Column: "d"}},
			SortColumn:   sortColumn, SortAscending: ascending, Limit: 10,
		}
		return readColumn(t, ctx, token, action, "n")
	}
	for _, c := range []struct {
		sortColumn string
		ascending  bool
		want       string
	}{
		{"n", true, "8 9 10 100"},
		{"n", false, "100 10 9 8"},
		{"d", true, "9 8 10 100"},
		// A text column keeps its text order: a10 before a9.
		{"label", true, "9 100 10 8"},
	} {
		if got := read(c.sortColumn, c.ascending); got != c.want {
			t.Errorf("sorted on %s, ascending %v: got n %s, want %s", c.sortColumn, c.ascending, got, c.want)
		}
	}
}

// A read with two WITH clauses, the second reading the first, runs and counts.
func TestReadWithTwoWithClauses(t *testing.T) {
	pool := rutDB(t)
	token := readerToken(t, pool)
	ctx := &DataTableContext{Dbpool: pool}
	action := &DataTableAction{
		Action: "read",
		WithClauses: []WithClause{
			{Name: "w1", Stmt: "SELECT k FROM generate_series(1, 12) AS k"},
			{Name: "w2", Stmt: "SELECT k FROM w1 WHERE k > 8"},
		},
		FromClauses: []FromClause{{Table: "w2"}},
		Columns:     []Column{{Column: "k"}},
		SortColumn:  "k", SortAscending: true, Limit: 10,
	}
	res, _, err := ctx.DoReadAction(action, token)
	if err != nil {
		t.Fatalf("reading with two WITH clauses: %v", err)
	}
	var got []string
	for _, row := range *(*res)["rows"].(*[][]any) {
		got = append(got, fmt.Sprint(row[0]))
	}
	if strings.Join(got, " ") != "9 10 11 12" {
		t.Errorf("got k %s, want 9 10 11 12", strings.Join(got, " "))
	}
	if n := fmt.Sprint((*res)["totalRowCount"]); n != "4" {
		t.Errorf("totalRowCount %s, want 4", n)
	}
}
