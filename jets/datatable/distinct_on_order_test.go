package datatable

// A DISTINCT ON read's ORDER BY starts with the DISTINCT ON expressions, written
// as DISTINCT ON writes them, so PostgreSQL accepts it whatever the columns'
// types.
//
// Until 2026-11-29 the requested sort led and the tiebreaker followed. The sort
// column is qualified (`"t"."b"`) and the tiebreaker casts a number to its type
// (`"b"::int4`), while DISTINCT ON "b" names the text output column "b"::text,
// so a DISTINCT ON column that is not text matched no leading ORDER BY term and
// the read failed: "SELECT DISTINCT ON expressions must match initial ORDER BY
// expressions". A read without DISTINCT ON is unchanged.
//
// The string tests always run. The PostgreSQL test is skipped unless
// JETS_TEST_DSN names one; see the header of rules_unit_test_runs_test.go.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// A read without DISTINCT ON writes the query it wrote before, byte for byte.
func TestReadWithoutDistinctOnIsUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		action *DataTableAction
		want   string
	}{
		{"one FROM entry, descending, typed", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}},
			Columns:     []Column{{Column: "a"}, {Column: "b"}, {Column: "c"}},
			SortColumn:  "b", Limit: 10, Offset: 20,
			columnTypes: []uint32{pgtype.TextOID, pgtype.Int4OID, pgtype.NumericOID},
		}, ` SELECT  "a"::text, "b"::text, "c"::text FROM "s"."t"  ORDER BY "t"."b" DESC , 1, "b"::int4, "c"::numeric, 3 LIMIT 10 OFFSET 20`},
		{"a join, ascending, a bare typed sort column", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}, {Schema: "s", Table: "u"}},
			Columns:     []Column{{Column: "a"}, {Column: "n"}},
			SortColumn:  "n", SortAscending: true, Limit: 5,
			columnTypes: []uint32{pgtype.TextOID, pgtype.Int8OID},
		}, ` SELECT  "a"::text, "n"::text FROM "s"."t", "s"."u"  ORDER BY "n"::int8, 1, "n"::int8 LIMIT 5 OFFSET 0`},
		{"types not read", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}},
			Columns:     []Column{{Column: "a"}, {Column: "b"}},
			SortColumn:  "a", SortColumnTable: "t", SortAscending: true, Limit: 5,
		}, ` SELECT  "a"::text, "b"::text FROM "s"."t"  ORDER BY "t"."a", 1, 2 LIMIT 5 OFFSET 0`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := c.action.buildQuery(); got != c.want {
				t.Errorf("query\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestOrderByOfADistinctOnRead(t *testing.T) {
	from := []FromClause{{Schema: "s", Table: "t"}}
	cols := []Column{{Column: "a"}, {Column: "b"}, {Column: "id"}}
	types := []uint32{pgtype.TextOID, pgtype.Int4OID, pgtype.Int4OID}
	cases := []struct {
		name   string
		action *DataTableAction
		want   string
	}{
		{"the sort is the first DISTINCT ON column", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "a", SortAscending: true,
		}, `"a", "b", 1, "b"::int4, "id"::int4`},
		{"the sort is a later DISTINCT ON column, descending", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "b",
		}, `"b" DESC, "a", 1, "b"::int4, "id"::int4`},
		{"the sort is not a DISTINCT ON column", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "id",
		}, `"a", "b", "t"."id" DESC, 1, "b"::int4, "id"::int4`},
		{"a DISTINCT ON column that names its table", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "t.b"},
			SortColumn:        "b", SortAscending: true,
		}, `"t"."b", "a", 1, "b"::int4, "id"::int4`},
		{"a sort table that is not the DISTINCT ON one", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"b"},
			SortColumn:        "b", SortColumnTable: "u", SortAscending: true,
		}, `"b", "u"."b", 1, "b"::int4, "id"::int4`},
		{"a join's bare sort column follows, cast to its type", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}, {Schema: "s", Table: "u"}},
			Columns:     cols, columnTypes: types,
			DistinctOnClauses: []string{"a"},
			SortColumn:        "id", SortAscending: true,
		}, `"a", "id"::int4, 1, "b"::int4, "id"::int4`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			query, _ := c.action.buildQuery()
			if !strings.Contains(query, "DISTINCT ON(") {
				t.Fatalf("no DISTINCT ON in %s", query)
			}
			_, after, _ := strings.Cut(query, " ORDER BY ")
			got, _, _ := strings.Cut(after, " LIMIT ")
			if got = strings.TrimSpace(got); got != c.want {
				t.Errorf("ORDER BY %s, want ORDER BY %s", got, c.want)
			}
		})
	}
}

// A read through DoReadAction, as a screen makes it, DISTINCT ON a text column
// and a number: it runs, keeps the row the order puts first in each group, and
// counts the rows it returns.
func TestDistinctOnReadOfATypedColumn(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.distinct_typed`,
		`CREATE TABLE jetsapi.distinct_typed (a text, b int, id int)`,
		`INSERT INTO jetsapi.distinct_typed VALUES ('x', 10, 1), ('x', 9, 2), ('x', 9, 3),
			('y', 1, 4), ('y', 1, 5), (NULL, 2, 6)`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.distinct_typed`) })
	ctx := &DataTableContext{Dbpool: pool}
	for _, c := range []struct {
		name      string
		distinct  []string
		sort      string
		ascending bool
		wantIDs   string
	}{
		// Groups in order of a then b as DISTINCT ON names them (b's text,
		// "10" before "9"); in each, the lowest id.
		{"DISTINCT ON a and b, sorted on a", []string{"a", "b"}, "a", true, "1 2 4 6"},
		// A qualified column is the table's, so it orders as a number.
		{"DISTINCT ON the number, qualified, descending",
			[]string{"distinct_typed.b"}, "b", false, "1 2 6 4"},
		// The groups lead; within each, the highest id.
		{"DISTINCT ON a and b, sorted on another column, descending",
			[]string{"a", "b"}, "id", false, "1 3 5 6"},
	} {
		t.Run(c.name, func(t *testing.T) {
			action := &DataTableAction{
				Action:            "read",
				FromClauses:       []FromClause{{Schema: "jetsapi", Table: "distinct_typed"}},
				Columns:           []Column{{Column: "a"}, {Column: "b"}, {Column: "id"}},
				DistinctOnClauses: c.distinct,
				SortColumn:        c.sort, SortAscending: c.ascending, Limit: 100,
			}
			res, _, err := ctx.DoReadAction(action, token)
			if err != nil {
				t.Fatalf("reading: %v", err)
			}
			rows := *(*res)["rows"].(*[][]any)
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, fmt.Sprint(row[2]))
			}
			if got := strings.Join(ids, " "); got != c.wantIDs {
				t.Errorf("ids %s, want %s", got, c.wantIDs)
			}
			if n := fmt.Sprint((*res)["totalRowCount"]); n != fmt.Sprint(len(rows)) {
				t.Errorf("totalRowCount %s, the read returned %d rows", n, len(rows))
			}
		})
	}
}
