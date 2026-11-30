package datatable

// Paging is deterministic when rows tie on the sort column. buildQuery pages
// with LIMIT/OFFSET, and ordered by the requested sort column alone, so rows
// that tie on it came back in plan order: a page could repeat a row of the
// previous page and the next could skip one. buildQuery now orders by every
// plain selected column after the requested sort (sortTiebreaker).
//
// Since 2026-11-29 a read on PostgreSQL orders each of those columns in its own
// type, numbers as numbers and dates as dates, where it ordered them all as
// text, so a key 10 no longer sorts before 9 (describeColumnTypes).
//
// The string test and the SQLite test always run. The PostgreSQL test is
// skipped unless JETS_TEST_DSN names one; see the header of
// rules_unit_test_runs_test.go.

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSortTiebreakerFollowsTheRequestedSort(t *testing.T) {
	cases := []struct {
		name   string
		action *DataTableAction
		want   string
	}{
		{"every plain column, after the sort", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}},
			Columns:     []Column{{Column: "a"}, {Column: "b"}, {Column: "c"}},
			SortColumn:  "b", SortAscending: true,
		}, `"t"."b", 1, 2, 3`},
		{"descending keeps the sort first", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}},
			Columns:     []Column{{Column: "a"}, {Column: "b"}},
			SortColumn:  "a",
		}, `"t"."a" DESC , 1, 2`},
		{"a calculated column is not a tiebreaker", &DataTableAction{
			FromClauses: []FromClause{{Schema: "s", Table: "t"}},
			Columns:     []Column{{Column: "a"}, {Column: "j", CalculatedAs: "to_json(a)"}, {Column: "c"}},
			SortColumn:  "a", SortAscending: true,
		}, `"t"."a", 1, 3`},
		// The DISTINCT ON expression leads, as DISTINCT ON writes it.
		{"a DISTINCT ON prefix is kept", &DataTableAction{
			FromClauses:       []FromClause{{Schema: "s", Table: "t"}},
			Columns:           []Column{{Column: "a"}, {Column: "b"}},
			DistinctOnClauses: []string{"a"},
			SortColumn:        "a", SortAscending: true,
		}, `"a", 1, 2`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			query, _ := c.action.buildQuery()
			_, after, _ := strings.Cut(query, " ORDER BY ")
			got, _, _ := strings.Cut(after, " LIMIT ")
			if got = strings.TrimSpace(got); got != c.want {
				t.Errorf("ORDER BY %s, want ORDER BY %s", got, c.want)
			}
		})
	}

	// No sort requested, or no columns named: no ORDER BY is added.
	for _, a := range []*DataTableAction{
		{FromClauses: []FromClause{{Schema: "s", Table: "t"}}, Columns: []Column{{Column: "a"}}},
		{FromClauses: []FromClause{{Schema: "s", Table: "t"}}, SortColumn: "a"},
	} {
		query, _ := a.buildQuery()
		if a.SortColumn == "" && strings.Contains(query, "ORDER BY") {
			t.Errorf("no sort requested, yet %s", query)
		}
		if len(a.Columns) == 0 && strings.Contains(query, ", 1") {
			t.Errorf("SELECT * has no positions, yet %s", query)
		}
	}
}

// pageThrough pages through a request whose sort column ties on every row and
// returns the "id" column of each page, joined.
func pageThrough(t *testing.T, action *DataTableAction, pageSize, total int,
	read func(query string) [][]any) []string {
	t.Helper()
	ids := []string{}
	for offset := 0; offset < total; offset += pageSize {
		action.Offset, action.Limit = offset, pageSize
		query, _ := action.buildQuery()
		for _, row := range read(query) {
			ids = append(ids, fmt.Sprint(row[1]))
		}
	}
	return ids
}

// assertEachOnce fails unless the pages, read in order, hold each of 1..n
// exactly once: no row repeated on a later page and none skipped.
func assertEachOnce(t *testing.T, ids []string, n int) {
	t.Helper()
	got := append([]string(nil), ids...)
	want := []string{}
	for i := 1; i <= n; i++ {
		want = append(want, fmt.Sprint(i))
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("paged ids %v, want each of 1..%d once", ids, n)
	}
}

func TestTiedRowsPageOnceEachOnSQLite(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE tied (empty TEXT, id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	// Inserted in reverse, so the plan order is not the tiebreaker order.
	for i := 23; i >= 1; i-- {
		if _, err = db.Exec(`INSERT INTO tied VALUES ('', ?)`, i); err != nil {
			t.Fatal(err)
		}
	}
	action := &DataTableAction{
		FromClauses: []FromClause{{Table: "tied"}},
		Columns:     []Column{{Column: "empty"}, {Column: "id"}},
		SortColumn:  "empty", SortAscending: true,
	}
	ids := pageThrough(t, action, 5, 23, func(query string) [][]any {
		rows, err := execWorkspaceQuery(db, action, &query)
		if err != nil {
			t.Fatalf("%v\n%s", err, query)
		}
		return *rows
	})
	assertEachOnce(t, ids, 23)
}

func TestTiedRowsPageOnceEachOnPostgreSQL(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	for _, s := range []string{
		`DROP VIEW IF EXISTS public.tied_view`,
		`DROP TABLE IF EXISTS public.tied`,
		// No primary key, no unique column but id, and a sort column that is
		// empty for every row.
		`CREATE TABLE public.tied (empty text, id int, payload text)`,
		`INSERT INTO public.tied SELECT '', k, md5(k::text) FROM generate_series(23, 1, -1) AS k`,
		`CREATE VIEW public.tied_view AS SELECT empty, id, payload FROM public.tied`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	read := func(action *DataTableAction) func(string) [][]any {
		return func(query string) [][]any {
			rows, _, err := execQuery(pool, action, &query)
			if err != nil {
				t.Fatalf("%v\n%s", err, query)
			}
			return *rows
		}
	}
	for _, table := range []string{"tied", "tied_view"} {
		t.Run(table, func(t *testing.T) {
			action := &DataTableAction{
				FromClauses: []FromClause{{Schema: "public", Table: table}},
				Columns: []Column{{Column: "empty"}, {Column: "id"},
					// A calculated json column has no ordering operator; it is
					// selected but is not part of the tiebreaker.
					{Column: "doc", CalculatedAs: "json_build_object('id', id)"}},
				SortColumn: "empty", SortAscending: true,
			}
			assertEachOnce(t, pageThrough(t, action, 5, 23, read(action)), 23)
		})
	}

	// DISTINCT ON the sort column still parses, and keeps one row per value.
	action := &DataTableAction{
		FromClauses:       []FromClause{{Schema: "public", Table: "tied"}},
		Columns:           []Column{{Column: "empty"}, {Column: "id"}},
		DistinctOnClauses: []string{"empty"},
		SortColumn:        "empty", SortAscending: true, Limit: 10,
	}
	query, _ := action.buildQuery()
	rows, _, err := execQuery(pool, action, &query)
	if err != nil {
		t.Fatalf("DISTINCT ON: %v\n%s", err, query)
	}
	if len(*rows) != 1 || fmt.Sprint((*rows)[0][1]) != "1" {
		t.Errorf("DISTINCT ON empty: got %v, want the one row with the lowest id in text order, 1", *rows)
	}
}

// A read that names no columns (a server-defined table, such as a domain
// table's Table View) sorts on the column the request names when the table has
// it; it always sorted on the first column, whatever the user pressed.
func TestDefaultSortColumnKeepsARequestedColumnOfTheTable(t *testing.T) {
	defs := []DataTableColumnDef{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	for requested, want := range map[string]string{
		"b":                  "b",
		"c":                  "c",
		"":                   "a",
		"not_a_column":       "a",
		`b" DESC; DROP x --`: "a",
	} {
		if got := defaultSortColumn(requested, defs); got != want {
			t.Errorf("defaultSortColumn(%q) = %q, want %q", requested, got, want)
		}
	}
}

// End to end on PostgreSQL, through DoReadAction: the requested column is the
// sort, and the table's first column is used only when none, or one the table
// does not have, is requested.
func TestReadWithNoColumnsSortsOnTheRequestedColumn(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	if _, err := pool.Exec(bg, "CREATE SCHEMA IF NOT EXISTS jetsapi"); err != nil {
		t.Fatal(err)
	}
	defs := jetsSchemaTables(t)
	for _, name := range []string{"users", "roles", "role_capability"} {
		if _, err := pool.Exec(bg, "DROP TABLE IF EXISTS jetsapi."+name); err != nil {
			t.Fatal(err)
		}
		if err := defs[name].UpdateTableSchema(pool, true); err != nil {
			t.Fatalf("creating jetsapi.%s: %v", name, err)
		}
	}
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.unnamed_cols`,
		`CREATE TABLE jetsapi.unnamed_cols (a text, b int)`,
		`INSERT INTO jetsapi.unnamed_cols VALUES ('x', 3), ('y', 1), ('z', 2)`,
		`INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
			VALUES ('reader@test', 'Reader', 'x', 1, '{reader}')`,
		`INSERT INTO jetsapi.role_capability (role, capability) VALUES ('reader', 'jetstore_read')`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.unnamed_cols`) })
	previousAdmin, previousSecret := user.AdminEmail, user.ApiSecret
	user.AdminEmail, user.ApiSecret = "admin@test", "sort-test"
	t.Cleanup(func() { user.AdminEmail, user.ApiSecret = previousAdmin, previousSecret })
	token, err := user.CreateToken("reader@test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := &DataTableContext{Dbpool: pool}
	read := func(sort string) string {
		t.Helper()
		res, _, err := ctx.DoReadAction(&DataTableAction{
			Action:      "read",
			FromClauses: []FromClause{{Schema: "jetsapi", Table: "unnamed_cols"}},
			SortColumn:  sort, SortAscending: true, Limit: 10,
		}, token)
		if err != nil {
			t.Fatalf("reading sorted on %q: %v", sort, err)
		}
		var got []string
		for _, row := range *(*res)["rows"].(*[][]any) {
			got = append(got, fmt.Sprint(row[0])) // a, the first column by name
		}
		return strings.Join(got, " ")
	}
	if got := read("b"); got != "y z x" {
		t.Errorf("sorted on b: %s, want y z x", got)
	}
	if got := read(""); got != "x y z" {
		t.Errorf("no sort requested: %s, want x y z (the first column, a)", got)
	}
	if got := read("nope"); got != "x y z" {
		t.Errorf("an unknown column: %s, want x y z", got)
	}
}

// readerToken signs in a reader, holding jetstore_read only, for a read through
// DoReadAction, and returns its token.
func readerToken(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	bg := context.Background()
	if _, err := pool.Exec(bg, "CREATE SCHEMA IF NOT EXISTS jetsapi"); err != nil {
		t.Fatal(err)
	}
	defs := jetsSchemaTables(t)
	for _, name := range []string{"users", "roles", "role_capability"} {
		if _, err := pool.Exec(bg, "DROP TABLE IF EXISTS jetsapi."+name); err != nil {
			t.Fatal(err)
		}
		if err := defs[name].UpdateTableSchema(pool, true); err != nil {
			t.Fatalf("creating jetsapi.%s: %v", name, err)
		}
	}
	for _, s := range []string{
		`INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
			VALUES ('reader@test', 'Reader', 'x', 1, '{reader}')`,
		`INSERT INTO jetsapi.role_capability (role, capability) VALUES ('reader', 'jetstore_read')`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	previousAdmin, previousSecret := user.AdminEmail, user.ApiSecret
	user.AdminEmail, user.ApiSecret = "admin@test", "sort-test"
	t.Cleanup(func() { user.AdminEmail, user.ApiSecret = previousAdmin, previousSecret })
	token, err := user.CreateToken("reader@test")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// readColumn reads the request through DoReadAction, as the screen does, and
// returns the named column of the rows, in order.
func readColumn(t *testing.T, ctx *DataTableContext, token string, action *DataTableAction, name string) string {
	t.Helper()
	pos := -1
	for i, c := range action.Columns {
		if c.Column == name {
			pos = i
		}
	}
	if pos < 0 {
		t.Fatalf("the request selects no %s", name)
	}
	res, _, err := ctx.DoReadAction(action, token)
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	values := []string{}
	for _, row := range *(*res)["rows"].(*[][]any) {
		values = append(values, fmt.Sprint(row[pos]))
	}
	return strings.Join(values, " ")
}

// Pipeline Execution Details sorts on the shard alone, so the steps of a run
// on one shard all tie on it and follow the tiebreaker, whose first column is
// the row's key. Each step's worker inserts its row when it starts, so the key
// is the order the steps ran in. Ordered as text, a key 10 came before 9, and a
// run whose keys cross a power of ten listed its steps out of order.
func TestOneShardRunListsItsStepsInStepOrder(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	defs := jetsSchemaTables(t)
	if _, err := pool.Exec(bg, "DROP TABLE IF EXISTS jetsapi.pipeline_execution_details"); err != nil {
		t.Fatal(err)
	}
	if err := defs["pipeline_execution_details"].UpdateTableSchema(pool, true); err != nil {
		t.Fatal(err)
	}
	// Five steps on shard 0, keys 8 to 12 in the order they ran.
	if _, err := pool.Exec(bg, `INSERT INTO jetsapi.pipeline_execution_details
			(key, pipeline_config_key, pipeline_execution_status_key, client, process_name,
			 main_input_session_id, session_id, source_period_key, status, user_email,
			 shard_id, cpipes_step_index, start_time, last_update)
			SELECT k, 1, 1, 'c', 'p', 's0', 's1', 1, 'completed', 'u@test', 0, k - 8, now(), now()
			FROM generate_series(8, 12) AS k`); err != nil {
		t.Fatal(err)
	}
	action, _ := readRequestFromFile(t, pipelineExecDetailsDoc, map[string]string{"session_id": "s1"})
	ctx := &DataTableContext{Dbpool: pool}
	if got := readColumn(t, ctx, token, action, "cpipes_step_index"); got != "0 1 2 3 4" {
		t.Errorf("the steps of a one-shard run: got step indexes %s, want 0 1 2 3 4", got)
	}
}

// The tiebreaker orders each plain column in its own type: numbers as numbers
// and dates as dates. A column whose type has no order PostgreSQL can use
// (json) or that is an array keeps its text order, and does not fail the read.
func TestTiebreakerOrdersEachColumnInItsOwnType(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	token := readerToken(t, pool)
	for _, s := range []string{
		`DROP TABLE IF EXISTS jetsapi.typed_ties`,
		`CREATE TABLE jetsapi.typed_ties (empty text, j json, a int[], n int, d date, x numeric, f float8, id int)`,
		// The values of j and a are chosen to sort alike in any collation.
		// n crosses a power of ten; the two rows with n = 200 differ on d; the
		// three with n = 7 differ on x, two of them equal as numbers and not as
		// text, and those two on f.
		`INSERT INTO jetsapi.typed_ties VALUES
			('', '[0]', '{0}', 10, '2026-01-01', 1, 0, 1),
			('', '[0]', '{0}', 9, '2026-01-01', 1, 0, 2),
			('', '[0]', '{0}', 100, '2026-01-01', 1, 0, 3),
			('', '[0]', '{0}', 7, '2026-01-01', 1.00, 0, 4),
			('', '[0]', '{0}', 7, '2026-01-01', 1.0, 0, 5),
			('', '[0]', '{0}', 7, '2026-01-01', 1.0, -1.5, 6),
			('', '[0]', '{0}', 200, '2026-02-10', 1, 0, 7),
			('', '[0]', '{0}', 200, '2026-02-09', 1, 0, 8),
			('', '[10]', '{0}', 1, '2026-01-01', 1, 0, 9),
			('', '[9]', '{0}', 1, '2026-01-01', 1, 0, 10),
			('', '[0]', '{10}', 1, '2026-01-01', 1, 0, 11),
			('', '[0]', '{9}', 1, '2026-01-01', 1, 0, 12)`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() { _, _ = pool.Exec(bg, `DROP TABLE IF EXISTS jetsapi.typed_ties`) })
	ctx := &DataTableContext{Dbpool: pool}
	action := func() *DataTableAction {
		return &DataTableAction{
			Action:      "read",
			FromClauses: []FromClause{{Schema: "jetsapi", Table: "typed_ties"}},
			Columns: []Column{{Column: "empty"}, {Column: "j"}, {Column: "a"}, {Column: "n"},
				{Column: "d"}, {Column: "x"}, {Column: "f"}, {Column: "id"}},
			SortColumn: "empty", SortAscending: true, Limit: 20,
		}
	}
	// j as text, [0] before [10] before [9]; a as text, {0} before {10}
	// before {9}; then n as a number, d as a date, x as a number and then as
	// text (1.0 before 1.00), and f as a number.
	want := "6 5 4 2 1 3 8 7 11 12 9 10"
	if got := readColumn(t, ctx, token, action(), "id"); got != want {
		t.Errorf("tied on the sort column: got ids %s, want %s", got, want)
	}

	// Paging still lists every row once.
	a := action()
	ids := []string{}
	for offset := 0; offset < 12; offset += 5 {
		a.Offset, a.Limit = offset, 5
		ids = append(ids, strings.Fields(readColumn(t, ctx, token, a, "id"))...)
	}
	assertEachOnce(t, ids, 12)
}

// With the column types read, a typed column is ordered in its type, followed
// by its text where equal values can print differently; any other plain column
// keeps its position, a calculated one is left out.
func TestSortTiebreakerOrdersTheTypesItRead(t *testing.T) {
	action := &DataTableAction{
		FromClauses: []FromClause{{Schema: "s", Table: "t"}},
		Columns: []Column{{Column: "a"}, {Table: "t", Column: "key"}, {Column: "j"},
			{Column: "c", CalculatedAs: "count(*)"}, {Column: "x"}, {Column: "roles"}},
		SortColumn: "a", SortAscending: true,
		columnTypes: []uint32{25, 23, 114, 0, 1700, 1082},
	}
	want := `, 1, "t"."key"::int4, 3, "x"::numeric, 5, "encrypted_roles"::date`
	if got := action.sortTiebreaker(); got != want {
		t.Errorf("sortTiebreaker() = %s, want %s", got, want)
	}
	// Types not read: the text order of every plain column, as on SQLite.
	action.columnTypes = nil
	if got := action.sortTiebreaker(); got != ", 1, 2, 3, 5, 6" {
		t.Errorf("sortTiebreaker() with no types = %s, want , 1, 2, 3, 5, 6", got)
	}
}

// The types are read from what the read selects, so a view, a join of two FROM
// entries whose columns name no table, a WITH name and a DISTINCT ON read are
// typed as a table is; a read that fails fails on the types with the same
// error.
func TestColumnTypesAreReadForEveryShapeOfRead(t *testing.T) {
	pool := rutDB(t)
	bg := context.Background()
	for _, s := range []string{
		`DROP VIEW IF EXISTS public.typed_view`,
		`DROP TABLE IF EXISTS public.typed_a`,
		`DROP TABLE IF EXISTS public.typed_b`,
		`CREATE TABLE public.typed_a (empty text, n int, doc json)`,
		`CREATE TABLE public.typed_b (m int, label text)`,
		`INSERT INTO public.typed_a SELECT '', k, '{}' FROM unnest(ARRAY[10, 9, 100, 8]) AS k`,
		`INSERT INTO public.typed_b VALUES (1, 'one')`,
		`CREATE VIEW public.typed_view AS SELECT empty, n, doc FROM public.typed_a`,
	} {
		if _, err := pool.Exec(bg, s); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
	t.Cleanup(func() {
		for _, s := range []string{`DROP VIEW IF EXISTS public.typed_view`,
			`DROP TABLE IF EXISTS public.typed_a`, `DROP TABLE IF EXISTS public.typed_b`} {
			_, _ = pool.Exec(bg, s)
		}
	})
	read := func(t *testing.T, action *DataTableAction, pos int) (string, error) {
		t.Helper()
		tx, err := pool.Begin(bg)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(bg)
		query, _, err := action.buildReadQuery(bg, tx)
		if err != nil {
			return "", err
		}
		rows, _, err := execQuery(tx, action, &query)
		if err != nil {
			t.Fatalf("%v\n%s", err, query)
		}
		values := []string{}
		for _, row := range *rows {
			values = append(values, fmt.Sprint(row[pos]))
		}
		return strings.Join(values, " "), nil
	}
	cols := []Column{{Column: "empty"}, {Column: "doc"}, {Column: "n"}}
	for name, action := range map[string]*DataTableAction{
		"a view": {FromClauses: []FromClause{{Schema: "public", Table: "typed_view"}}},
		"a join, no table named": {FromClauses: []FromClause{
			{Schema: "public", Table: "typed_a"}, {Schema: "public", Table: "typed_b"}}},
		"a WITH name": {WithClauses: []WithClause{{Name: "w", Stmt: "SELECT * FROM public.typed_a"}},
			FromClauses: []FromClause{{Table: "w"}}},
		// One row for the one value of empty: the row with the lowest n as a
		// number, 8, where the text order kept 10.
		"DISTINCT ON the column that ties": {FromClauses: []FromClause{{Schema: "public", Table: "typed_a"}},
			DistinctOnClauses: []string{"empty"}},
	} {
		t.Run(name, func(t *testing.T) {
			action.Columns, action.SortColumn, action.SortAscending, action.Limit = cols, "empty", true, 10
			want := "8 9 10 100"
			if len(action.DistinctOnClauses) > 0 {
				want = "8"
			}
			got, err := read(t, action, 2)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("got n %s, want %s", got, want)
			}
		})
	}

	action := &DataTableAction{FromClauses: []FromClause{{Schema: "public", Table: "typed_a"}},
		Columns: []Column{{Column: "no_such_column"}}, SortColumn: "no_such_column", Limit: 10}
	if _, err := read(t, action, 0); err == nil || !strings.Contains(err.Error(), `"no_such_column" does not exist`) {
		t.Errorf("reading a column that does not exist: got %v, want the error the read gives", err)
	}
}
