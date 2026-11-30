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
// A bare DISTINCT ON name of a typed column is that column cast to its type
// (`"b"::int4`) since 2026-11-29, so it groups and orders as the qualified name
// does; until then it was the text output column (10 before 9, and 1.0 apart
// from 1.00).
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
		name     string
		action   *DataTableAction
		distinct string
		want     string
	}{
		{"the sort is the first DISTINCT ON column", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "a", SortAscending: true,
		}, `"a", "b"::int4`, `"a", "b"::int4, 1, "b"::int4, "id"::int4`},
		{"the sort is a later DISTINCT ON column, descending", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "b",
		}, `"a", "b"::int4`, `"b"::int4 DESC, "a", 1, "b"::int4, "id"::int4`},
		{"the sort is not a DISTINCT ON column", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "id",
		}, `"a", "b"::int4`, `"a", "b"::int4, "t"."id" DESC, 1, "b"::int4, "id"::int4`},
		{"a DISTINCT ON column that names its table", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"a", "t.b"},
			SortColumn:        "b", SortAscending: true,
		}, `"a", "t"."b"`, `"t"."b", "a", 1, "b"::int4, "id"::int4`},
		{"a sort table that is not the DISTINCT ON one", &DataTableAction{
			FromClauses: from, Columns: cols, columnTypes: types,
			DistinctOnClauses: []string{"b"},
			SortColumn:        "b", SortColumnTable: "u", SortAscending: true,
		}, `"b"::int4`, `"b"::int4, "u"."b", 1, "b"::int4, "id"::int4`},
		{"a join's bare sort column follows, cast to its type", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}, {Schema: "s", Table: "u"}},
			Columns:     cols, columnTypes: types,
			DistinctOnClauses: []string{"a"},
			SortColumn:        "id", SortAscending: true,
		}, `"a"`, `"a", "id"::int4, 1, "b"::int4, "id"::int4`},
		// A bare DISTINCT ON name of a selected column is that column in its
		// own type, named as the select names it, its table included.
		{"a bare DISTINCT ON name of a column that names its table", &DataTableAction{
			FromClauses:       []FromClause{{Schema: "s", Table: "t"}, {Schema: "s", Table: "u"}},
			Columns:           []Column{{Column: "a"}, {Table: "u", Column: "b"}, {Column: "id"}},
			columnTypes:       types,
			DistinctOnClauses: []string{"b"},
			SortColumn:        "b", SortAscending: true,
		}, `"u"."b"::int4`, `"u"."b"::int4, 1, "u"."b"::int4, "id"::int4`},
		// A type with no order in tiebreakTypes (json, text) keeps the bare
		// name, as does a read whose types were not read (SQLite).
		{"a type that is not cast keeps its name", &DataTableAction{
			FromClauses: from, Columns: []Column{{Column: "a"}, {Column: "doc"}},
			columnTypes:       []uint32{pgtype.TextOID, pgtype.JSONOID},
			DistinctOnClauses: []string{"a", "doc"},
			SortColumn:        "a", SortAscending: true,
		}, `"a", "doc"`, `"a", "doc", 1, 2`},
		{"types not read", &DataTableAction{
			FromClauses: from, Columns: cols,
			DistinctOnClauses: []string{"a", "b"},
			SortColumn:        "b", SortAscending: true,
		}, `"a", "b"`, `"b", "a", 1, 2, 3`},
		// A calculated column has its output name only.
		{"a calculated column keeps its output name", &DataTableAction{
			FromClauses: from, Columns: []Column{{Column: "a"}, {Column: "n", CalculatedAs: "length(a)"}},
			columnTypes:       []uint32{pgtype.TextOID, 0},
			DistinctOnClauses: []string{"n"},
			SortColumn:        "a", SortAscending: true,
		}, `"n"`, `"n", "t"."a", 1`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			query, count := c.action.buildQuery()
			_, afterDistinct, ok := strings.Cut(query, "DISTINCT ON(")
			if !ok {
				t.Fatalf("no DISTINCT ON in %s", query)
			}
			distinct, _, _ := strings.Cut(afterDistinct, ") ")
			if distinct != c.distinct {
				t.Errorf("DISTINCT ON(%s), want DISTINCT ON(%s)", distinct, c.distinct)
			}
			if !strings.Contains(count, "DISTINCT ON("+c.distinct+") ") {
				t.Errorf("count statement %s does not have DISTINCT ON(%s)", count, c.distinct)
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
		// Groups in order of a then b, b as a number (9 before 10, where its
		// text put "10" before "9"); in each, the lowest id.
		{"DISTINCT ON a and b, sorted on a", []string{"a", "b"}, "a", true, "2 1 4 6"},
		// A qualified column is the table's, so it orders as a number.
		{"DISTINCT ON the number, qualified, descending",
			[]string{"distinct_typed.b"}, "b", false, "1 2 6 4"},
		// A bare name orders as the qualified one does.
		{"DISTINCT ON the number, bare, descending",
			[]string{"b"}, "b", false, "1 2 6 4"},
		{"DISTINCT ON the number, bare, ascending",
			[]string{"b"}, "b", true, "4 6 2 1"},
		// The groups lead, b as a number; within each, the highest id.
		{"DISTINCT ON a and b, sorted on another column, descending",
			[]string{"a", "b"}, "id", false, "3 1 5 6"},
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

// A bare DISTINCT ON name groups in the column's own type, as the qualified
// name does: 1.0 and 1.00 are one numeric value and one group, where their
// texts were two. The count is of the same groups.
func TestDistinctOnBareAndQualifiedNamesAgree(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.distinct_numeric`,
		`CREATE TABLE jetsapi.distinct_numeric (x numeric, id int)`,
		`INSERT INTO jetsapi.distinct_numeric VALUES (1.00, 1), (1.0, 2), (10, 3), (9, 4), (NULL, 5)`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.distinct_numeric`) })
	ctx := &DataTableContext{Dbpool: pool}
	read := func(distinct string) (string, string) {
		action := &DataTableAction{
			Action:            "read",
			FromClauses:       []FromClause{{Schema: "jetsapi", Table: "distinct_numeric"}},
			Columns:           []Column{{Column: "x"}, {Column: "id"}},
			DistinctOnClauses: []string{distinct},
			SortColumn:        "x", SortAscending: true, Limit: 100,
		}
		res, _, err := ctx.DoReadAction(action, token)
		if err != nil {
			t.Fatalf("reading DISTINCT ON %s: %v", distinct, err)
		}
		rows := *(*res)["rows"].(*[][]any)
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, fmt.Sprint(row[1]))
		}
		return strings.Join(ids, " "), fmt.Sprint((*res)["totalRowCount"])
	}
	// Groups 1, 9, 10 and NULL, ascending, NULL last. In each the first row by
	// the tiebreaker, which follows a numeric value with its text, so the row
	// of 1.0 (id 2) before the row of 1.00.
	const wantIDs, wantCount = "2 4 3 5", "4"
	for _, distinct := range []string{"x", "distinct_numeric.x"} {
		ids, count := read(distinct)
		if ids != wantIDs || count != wantCount {
			t.Errorf("DISTINCT ON %s: ids %s count %s, want ids %s count %s",
				distinct, ids, count, wantIDs, wantCount)
		}
	}
}
