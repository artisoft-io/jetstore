package datatable

// The row count of a DISTINCT ON read is the number of rows the read returns:
// one per distinct combination of every DISTINCT ON column, a NULL being one
// value as it is to DISTINCT ON.
//
// Until 2026-11-29 the count statement was count(distinct <first column>): it
// ignored every DISTINCT ON column after the first, and count(distinct) leaves
// out NULL, which DISTINCT ON keeps as a group. The count is now of the read's
// own select, DISTINCT ON included, without its order and page. A read without
// DISTINCT ON counts with count(*), unchanged.
//
// The string test always runs. The PostgreSQL test is skipped unless
// JETS_TEST_DSN names one; see the header of rules_unit_test_runs_test.go.

import (
	"context"
	"fmt"
	"testing"
)

func TestCountStatementOfARead(t *testing.T) {
	from := []FromClause{{Schema: "s", Table: "t"}}
	where := []WhereClause{{Column: "k", Values: []string{"1"}}}
	cases := []struct {
		name   string
		action *DataTableAction
		want   string
	}{
		{"no DISTINCT ON", &DataTableAction{FromClauses: from, Columns: []Column{{Column: "a"}}},
			` SELECT count(*) FROM "s"."t" `},
		{"no DISTINCT ON, with a WHERE", &DataTableAction{FromClauses: from, WhereClauses: where,
			Columns: []Column{{Column: "a"}}},
			` SELECT count(*) FROM "s"."t"  WHERE "k" = '1'`},
		{"one DISTINCT ON column", &DataTableAction{FromClauses: from,
			Columns: []Column{{Column: "a"}}, DistinctOnClauses: []string{"a"}},
			` SELECT count(*) FROM (SELECT DISTINCT ON("a") "a"::text FROM "s"."t" ) AS distinct_on`},
		{"two DISTINCT ON columns, one qualified", &DataTableAction{FromClauses: from, WhereClauses: where,
			Columns: []Column{{Column: "a"}, {Column: "b"}}, DistinctOnClauses: []string{"t.a", "b"}},
			` SELECT count(*) FROM (SELECT DISTINCT ON("t"."a", "b") "a"::text, "b"::text FROM "s"."t"  WHERE "k" = '1') AS distinct_on`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, got := c.action.buildQuery(); got != c.want {
				t.Errorf("count statement\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

// A read through DoReadAction, as a screen makes it, DISTINCT ON two columns,
// one of them NULL on some rows: its count is the number of rows it returns.
func TestDistinctOnReadCountsEveryColumn(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.distinct_count`,
		// b is text: a DISTINCT ON read whose later DISTINCT ON column has a
		// type the tiebreaker casts does not run (the ORDER BY prefix differs).
		`CREATE TABLE jetsapi.distinct_count (a text, b text, id int)`,
		// Distinct (a, b): (x,1) (x,2) (y,1) (y,NULL) (NULL,3), five; distinct a
		// leaving out NULL: two.
		`INSERT INTO jetsapi.distinct_count VALUES ('x', '1', 1), ('x', '1', 2), ('x', '2', 3),
			('y', '1', 4), ('y', NULL, 5), ('y', NULL, 6), (NULL, '3', 7)`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.distinct_count`) })
	ctx := &DataTableContext{Dbpool: pool}
	for _, c := range []struct {
		name     string
		distinct []string
		want     int
	}{
		{"one column, NULL a group", []string{"a"}, 3},
		{"two columns", []string{"a", "b"}, 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			action := &DataTableAction{
				Action:            "read",
				FromClauses:       []FromClause{{Schema: "jetsapi", Table: "distinct_count"}},
				Columns:           []Column{{Column: "a"}, {Column: "b"}, {Column: "id"}},
				DistinctOnClauses: c.distinct,
				SortColumn:        "a", SortAscending: true, Limit: 100,
			}
			res, _, err := ctx.DoReadAction(action, token)
			if err != nil {
				t.Fatalf("reading: %v", err)
			}
			rows := len(*(*res)["rows"].(*[][]any))
			if rows != c.want {
				t.Errorf("the read returned %d rows, want %d", rows, c.want)
			}
			if n := fmt.Sprint((*res)["totalRowCount"]); n != fmt.Sprint(rows) {
				t.Errorf("totalRowCount %s, the read returned %d rows", n, rows)
			}
		})
	}
}
