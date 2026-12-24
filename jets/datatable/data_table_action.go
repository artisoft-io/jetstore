package datatable

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/csv"
	"github.com/artisoft-io/jetstore/jets/dbutils"
	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/user"
	"github.com/artisoft-io/jetstore/jets/utils/jcsv"

	// lru "github.com/hashicorp/golang-lru"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Environment and settings needed
// Note CpipesEnv is used ONLY in dev mode to pass environment variables to local_test_driver
type DataTableContext struct {
	Dbpool         *pgxpool.Pool
	DevMode        bool
	UsingSshTunnel bool
	UnitTestDir    *string
	AdminEmail     *string
	CpipesEnv      map[string]any
}

// NewDataTableContext keeps the adminEmail it is given (the apiserver's
// -adminEmail flag) and falls back to user.AdminLoginFromEnv only when none is
// given, nil or empty.
func NewDataTableContext(dbpool *pgxpool.Pool, devMode bool, usingSshTunnel bool,
	unitTestDir *string, adminEmail *string) *DataTableContext {

	if adminEmail == nil || *adminEmail == "" {
		v := user.AdminLoginFromEnv()
		adminEmail = &v
	}
	return &DataTableContext{
		Dbpool:         dbpool,
		DevMode:        devMode,
		UsingSshTunnel: usingSshTunnel,
		UnitTestDir:    unitTestDir,
		AdminEmail:     adminEmail,
	}
}

// sql access builder
// SkipThrottling indicates not to put pipeline in pending
type DataTableAction struct {
	Action            string            `json:"action"`
	WorkspaceName     string            `json:"workspaceName"`
	WorkspaceBranch   string            `json:"workspaceBranch"`
	FeatureBranch     string            `json:"featureBranch"`
	RawQuery          string            `json:"query"`
	RawQueryMap       map[string]string `json:"query_map"`
	Columns           []Column          `json:"columns"`
	FromClauses       []FromClause      `json:"fromClauses"`
	WhereClauses      []WhereClause     `json:"whereClauses"`
	WithClauses       []WithClause      `json:"withClauses"`
	DistinctOnClauses []string          `json:"distinctOnClauses"`
	SortColumn        string            `json:"sortColumn"`
	SortColumnTable   string            `json:"sortColumnTable"`
	SortAscending     bool              `json:"sortAscending"`
	Offset            int               `json:"offset"`
	Limit             int               `json:"limit"`
	// used for raw_query & raw_query_tool action only
	RequestColumnDef bool `json:"requestColumnDef"`
	// other non-query properties
	SkipThrottling bool             `json:"skipThrottling"`
	Data           []map[string]any `json:"data"`
	// columnTypes holds the type OID of each selected column, read by
	// describeColumnTypes for the sort column, the tiebreaker and the DISTINCT
	// ON expressions; nil until then.
	columnTypes []uint32
}
type Column struct {
	Table        string `json:"table"`
	Column       string `json:"column"`
	CalculatedAs string `json:"calculatedAs"`
}
type FromClause struct {
	Schema  string `json:"schema"`
	Table   string `json:"table"`
	AsTable string `json:"asTable"`
}
type WithClause struct {
	Name string `json:"name"`
	Stmt string `json:"stmt"`
}
type WhereClause struct {
	Table       string   `json:"table"`
	Column      string   `json:"column"`
	Values      []string `json:"values"`
	NotInValues []string `json:"not_in_values"`
	JoinWith    string   `json:"joinWith"`
	Like        string   `json:"like"`
	Ge          string   `json:"ge"`
	Le          string   `json:"le"`
	// Adding a simple or clause
	OrWith *WhereClause `json:"orWith"`
}

// DataTableColumnDef used when returning the column definition
// obtained from db catalog
type DataTableColumnDef struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	Tooltips  string `json:"tooltips"`
	IsNumeric bool   `json:"isnumeric"`
}

func (dc *DataTableColumnDef) String() string {
	var buf strings.Builder
	buf.WriteString("DataTableColumnDef( Index: ")
	buf.WriteString(strconv.Itoa(dc.Index))
	buf.WriteString(", Name: ")
	buf.WriteString(dc.Name)
	buf.WriteString(", Label: ")
	buf.WriteString(dc.Label)
	buf.WriteString(", Tooltip: ")
	buf.WriteString(dc.Tooltips)
	buf.WriteString(")")
	return buf.String()

}

// resolveLiveRegistry reads jetsapi.input_registry in place of the view of its
// live rows, jetsapi.input_registry_live, where the view does not exist: on a
// database the migration has not reached, where no registration is marked
// deleted and the table's rows are the live ones. The table is aliased with the
// view's name, so the columns and where clauses that name the view resolve. A
// screen that lists the live registrations names the view, and keeps working
// when the code is deployed before the migration runs.
func (dtq *DataTableAction) resolveLiveRegistry(ctx context.Context, db inputregistry.Querier) error {
	for i := range dtq.FromClauses {
		fc := &dtq.FromClauses[i]
		if fc.Schema != "jetsapi" || fc.Table != "input_registry_live" {
			continue
		}
		rel, err := inputregistry.LiveRelation(ctx, db)
		if err != nil {
			return err
		}
		if rel == inputregistry.Table {
			fc.Table = "input_registry"
			if fc.AsTable == "" {
				fc.AsTable = "input_registry_live"
			}
		}
	}
	return nil
}

// Return DataTableAction query and stmt to get the number of rows
func (dtq *DataTableAction) buildQuery() (string, string) {
	// Build the query
	// SELECT DISTINCT ON ("table"."key") "key", "user_name", "client", "process", "status", "submitted_at" FROM "jetsapi"."pipelines" ORDER BY "key" ASC OFFSET 5 LIMIT 10;
	var buf strings.Builder

	// Start with the WITH statements
	withClause := dtq.makeWithClause()
	buf.WriteString(withClause)
	buf.WriteString(" SELECT ")
	distinctOn := dtq.makeDistinctOnClauses()
	selectColumns := dtq.makeSelectColumns()
	buf.WriteString(distinctOn)
	buf.WriteString(selectColumns)

	buf.WriteString(" FROM ")
	fromClause := dtq.makeFromClauses()
	buf.WriteString(fromClause)
	buf.WriteString(" ")

	whereClause := dtq.makeWhereClause()
	buf.WriteString(whereClause)
	if len(dtq.SortColumn) > 0 {
		buf.WriteString(" ORDER BY ")
		buf.WriteString(dtq.sortTerms())
		buf.WriteString(dtq.sortTiebreaker())
	}
	buf.WriteString(" LIMIT ")
	buf.WriteString(fmt.Sprintf("%d", dtq.Limit))
	buf.WriteString(" OFFSET ")
	buf.WriteString(fmt.Sprintf("%d", dtq.Offset))

	// Query for number of rows
	var stmt string

	if len(distinctOn) > 0 {
		// A DISTINCT ON read returns one row per distinct combination of every
		// DISTINCT ON column, a NULL being one value. The count is of the same
		// select, without its order and page, so it de-duplicates exactly as
		// the read does. Until 2026-11-29 it was count(distinct <first
		// column>), which ignored the other columns and left out NULL.
		stmt = fmt.Sprintf("%s SELECT count(*) FROM (SELECT %s%s FROM %s %s) AS distinct_on",
			withClause, distinctOn, selectColumns, fromClause, whereClause)
	} else {
		stmt = fmt.Sprintf("%s SELECT count(*) FROM %s %s", withClause, fromClause, whereClause)
	}
	return buf.String(), stmt
}

// sortTerms is what ORDER BY starts with, before the tiebreaker: the requested
// sort, `"t"."a"` or `"t"."a" DESC `.
//
// A DISTINCT ON read is refused by PostgreSQL unless its ORDER BY starts with
// every DISTINCT ON expression, in any order and either direction, each the
// same expression as in DISTINCT ON. So its ORDER BY leads with the DISTINCT ON
// expressions as makeDistinctOnClauses writes them (distinctOnExpressions): the
// one whose name is the sort column first, in the requested direction, the
// others after it, ascending. When none is the sort column, the requested sort
// follows them. Until 2026-11-29 the requested sort led and the tiebreaker
// followed, so a DISTINCT ON column whose type the sort or the tiebreaker cast
// (`"t"."b"`, `"b"::int4`, for the text output column "b"::text that DISTINCT
// ON "b" then named) did not match, and the read failed.
func (dtq *DataTableAction) sortTerms() string {
	direction := ""
	if !dtq.SortAscending {
		direction = " DESC "
	}
	sortColumn := dtq.sortColumnIdentifier()
	if len(dtq.DistinctOnClauses) == 0 {
		return sortColumn + direction
	}
	bare := pgx.Identifier{dtq.SortColumn}.Sanitize()
	terms := dtq.distinctOnExpressions()
	for i, clause := range dtq.DistinctOnClauses {
		name := distinctOnName(clause)
		if name == sortColumn || (len(dtq.SortColumnTable) == 0 && name == bare) {
			lead := []string{strings.TrimSpace(terms[i] + direction)}
			return strings.Join(append(append(lead, terms[:i]...), terms[i+1:]...), ", ")
		}
	}
	return strings.Join(terms, ", ") + ", " + strings.TrimSpace(sortColumn+direction)
}

// sortColumnIdentifier names the sort column for ORDER BY.
// makeSelectColumns casts every plain column to text and keeps its name, and
// PostgreSQL resolves a bare ORDER BY name to an output column before a table
// column, so a numeric column sorted as text (10 before 8). A plain selected
// column is therefore qualified: by the table the request names, else by the
// column's own table, else by the only FROM entry. A calculated column keeps
// its bare name, which is its output name and the only one it has.
//
// A read with several FROM entries has no only entry, so a plain column that
// names no table has no table to qualify it with. Since 2026-11-29 such a
// column is cast to its own type, as describeColumnTypes read it, when the type
// is one tiebreakTypes orders (`"n"::int4`): the cast makes the term an
// expression, which PostgreSQL resolves against the FROM columns, so a number
// sorts as a number and a date as a date. Any other type, text among them,
// keeps the bare name and its text order, which is its own order already. So
// does a read whose types were not read (the workspace's SQLite database, whose
// query has no text casts). In a DISTINCT ON read the sort column follows the
// DISTINCT ON expressions (sortTerms), so it is cast there too.
func (dtq *DataTableAction) sortColumnIdentifier() string {
	if len(dtq.SortColumnTable) > 0 {
		return pgx.Identifier{dtq.SortColumnTable, dtq.SortColumn}.Sanitize()
	}
	for i := range dtq.Columns {
		col := &dtq.Columns[i]
		if col.Column != dtq.SortColumn || len(col.CalculatedAs) > 0 {
			continue
		}
		if len(col.Table) > 0 {
			return pgx.Identifier{col.Table, dtq.SortColumn}.Sanitize()
		}
		if len(dtq.FromClauses) == 1 {
			table := dtq.FromClauses[0].Table
			if len(dtq.FromClauses[0].AsTable) > 0 {
				table = dtq.FromClauses[0].AsTable
			}
			if len(table) > 0 {
				return pgx.Identifier{table, dtq.SortColumn}.Sanitize()
			}
		}
		if i < len(dtq.columnTypes) {
			if typ, ok := tiebreakTypes[dtq.columnTypes[i]]; ok {
				return dtq.plainColumnIdentifier(i) + "::" + typ.cast
			}
		}
	}
	return pgx.Identifier{dtq.SortColumn}.Sanitize()
}

// sortTiebreaker returns what follows the requested sort in ORDER BY: every
// plain selected column, in its select-list order, ascending. A column whose
// type describeColumnTypes read as one PostgreSQL orders (tiebreakTypes) is
// ordered in that type, numbers as numbers and dates as dates
// (`, "t"."key"::int4`); any other plain column by its output position, which
// makeSelectColumns selects as text (`, 3`).
//
// The requested sort alone is not a total order. Rows that tie on it (every row
// of a domain table sorted on a column that is empty throughout, say) come back
// in whatever order the plan produces, which may differ from one execution to
// the next, so LIMIT/OFFSET paging can repeat one row and skip another.
//
// Ordering on every selected column makes the order total on what the page
// shows: two rows that still tie are identical on every column the caller sees,
// so which comes first cannot be observed and paging cannot repeat or skip a
// visible row. A typed column whose equal values can print differently (1.0 and
// 1.00) is followed by its text as well, to keep that true. It is chosen over
// the table's own key because the query serves views and tables with no primary
// key, joins of several FROM entries, and the workspace's SQLite database as
// well as PostgreSQL.
//
// Ordering by the text alone, as every column was until 2026-11-29, put a key
// 10 before 9, so the steps of a one-shard run, which tie on the shard and
// follow the key, came out of order where the keys crossed a power of ten. The
// cast to the column's own type makes the term an expression, which PostgreSQL
// resolves against the FROM columns rather than the text output column of the
// same name. Any type not in tiebreakTypes, json, which has no order, and an
// array among them, keeps the text order, which every type has. So does a read
// whose types were not read: the workspace's SQLite database, whose query
// loses its text casts and so orders the positions by value already. A calculated column is left out, since its
// type may have no ordering (json) and it is derived from the row anyway.
// The requested sort and a DISTINCT ON prefix still come first (sortTerms), so
// the order the user asked for is unchanged; ties are only cut where they were
// arbitrary.
// SELECT * (no columns named) has no positions to name and keeps the requested
// sort alone.
func (dtq *DataTableAction) sortTiebreaker() string {
	var buf strings.Builder
	for i := range dtq.Columns {
		if len(dtq.Columns[i].CalculatedAs) > 0 {
			continue
		}
		if i < len(dtq.columnTypes) {
			if typ, ok := tiebreakTypes[dtq.columnTypes[i]]; ok {
				fmt.Fprintf(&buf, ", %s::%s", dtq.plainColumnIdentifier(i), typ.cast)
				if !typ.printsEqualValuesApart {
					continue
				}
			}
		}
		fmt.Fprintf(&buf, ", %d", i+1)
	}
	return buf.String()
}

// tiebreakType is how sortTiebreaker orders a column of one type: the cast
// that names the type, and whether two values equal in the type can print
// differently, so that the text must follow to keep the order total on what the
// page shows.
type tiebreakType struct {
	cast                   string
	printsEqualValuesApart bool
}

// tiebreakTypes are the types sortTiebreaker orders a column in, by type OID:
// numbers, dates and times, and booleans. Text types are left to the text
// order, which is theirs already; a type not listed, json, an array, a domain
// or an enum among them, keeps the text order.
var tiebreakTypes = map[uint32]tiebreakType{
	pgtype.BoolOID:        {"bool", false},
	pgtype.Int2OID:        {"int2", false},
	pgtype.Int4OID:        {"int4", false},
	pgtype.Int8OID:        {"int8", false},
	pgtype.OIDOID:         {"oid", false},
	pgtype.Float4OID:      {"float4", true}, // 0 and -0
	pgtype.Float8OID:      {"float8", true},
	pgtype.NumericOID:     {"numeric", true}, // 1.0 and 1.00
	pgtype.DateOID:        {"date", false},
	pgtype.TimeOID:        {"time", false},
	pgtype.TimetzOID:      {"timetz", false},
	pgtype.TimestampOID:   {"timestamp", false},
	pgtype.TimestamptzOID: {"timestamptz", false},
	pgtype.IntervalOID:    {"interval", true}, // 1 day and 24:00:00
}

// statementDescriber is what a read on PostgreSQL runs in, its transaction,
// which can describe a statement without running it.
type statementDescriber interface {
	Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error)
}

// describeColumnTypes reads the type of each plain selected column, for the
// sort column (sortColumnIdentifier), the tiebreaker (sortTiebreaker) and the
// DISTINCT ON expressions (distinctOnExpressions), by
// describing a statement that selects them from the request's FROM entries,
// and its WITH clauses, without the text cast:
// PostgreSQL parses it and returns the columns' types, and runs nothing. So
// it serves a view, a join and a WITH name as it does a table, with no
// catalogue lookup. A read with no sort and no DISTINCT ON has no tiebreaker
// and reads nothing.
//
// The statement selects what the read selects, from what it reads, so it fails
// only where the read would, and the error is returned as the read's.
func (dtq *DataTableAction) describeColumnTypes(ctx context.Context, db statementDescriber) error {
	dtq.columnTypes = nil
	if len(dtq.SortColumn) == 0 && len(dtq.DistinctOnClauses) == 0 {
		return nil
	}
	plain := make([]int, 0, len(dtq.Columns))
	for i := range dtq.Columns {
		if len(dtq.Columns[i].CalculatedAs) == 0 {
			plain = append(plain, i)
		}
	}
	if len(plain) == 0 {
		return nil
	}
	var buf strings.Builder
	buf.WriteString(dtq.makeWithClause())
	buf.WriteString(" SELECT ")
	for j, i := range plain {
		if j > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(dtq.plainColumnIdentifier(i))
	}
	buf.WriteString(" FROM ")
	buf.WriteString(dtq.makeFromClauses())
	buf.WriteString(" LIMIT 0")
	sd, err := db.Prepare(ctx, "", buf.String())
	if err != nil {
		return err
	}
	if len(sd.Fields) != len(plain) {
		return nil
	}
	types := make([]uint32, len(dtq.Columns))
	for j, i := range plain {
		types[i] = sd.Fields[j].DataTypeOID
	}
	dtq.columnTypes = types
	return nil
}

// buildReadQuery is buildQuery for a read on PostgreSQL, in db: it reads the
// types of the selected columns first (describeColumnTypes), so the sort
// column, the tiebreaker and the DISTINCT ON expressions order each column in
// its own type.
func (dtq *DataTableAction) buildReadQuery(ctx context.Context, db statementDescriber) (string, string, error) {
	if err := dtq.describeColumnTypes(ctx, db); err != nil {
		return "", "", err
	}
	query, stmt := dtq.buildQuery()
	return query, stmt, nil
}

// defaultSortColumn is the sort column of a read that names no columns, whose
// columns are the table's (getColumnsDefinitions): the column the request sorts
// on when it is one of them, so a header click on a server-defined table sorts
// that table, else the first column. A requested name that is not a column of
// the table is not used, since it would reach ORDER BY.
func defaultSortColumn(requested string, columnsDef []DataTableColumnDef) string {
	if requested != "" {
		for i := range columnsDef {
			if columnsDef[i].Name == requested {
				return requested
			}
		}
	}
	return columnsDef[0].Name
}

// Get Column definition
func (dtq *DataTableAction) getColumnsDefinitions(dbpool *pgxpool.Pool) ([]DataTableColumnDef, error) {

	var columnsDef []DataTableColumnDef
	// Get table column definition
	//* TODO use cache
	tableSchema, err := schema.GetTableSchema(dbpool, dtq.FromClauses[0].Schema, dtq.FromClauses[0].Table)
	if err != nil {
		return nil, fmt.Errorf("while schema.GetTableSchema for %s.%s: %v", dtq.FromClauses[0].Schema, dtq.FromClauses[0].Table, err)
	}
	columnsDef = make([]DataTableColumnDef, 0, len(tableSchema.Columns))
	for _, colDef := range tableSchema.Columns {
		columnsDef = append(columnsDef, DataTableColumnDef{
			Name:      colDef.ColumnName,
			Label:     colDef.ColumnName,
			Tooltips:  colDef.ColumnName,
			IsNumeric: dbutils.IsNumeric(colDef.DataType)})
		dtq.Columns = append(dtq.Columns, Column{Column: colDef.ColumnName})
	}
	sort.Slice(columnsDef, func(l, r int) bool { return columnsDef[l].Name < columnsDef[r].Name })
	// need to reset the column index due to the sort
	for i := range columnsDef {
		columnsDef[i].Index = i
	}
	dtq.Columns = make([]Column, 0, len(tableSchema.Columns))
	for i := range columnsDef {
		dtq.Columns = append(dtq.Columns, Column{Column: columnsDef[i].Name})
	}

	return columnsDef, nil
}

func (dtq *DataTableAction) makeSelectColumns() string {
	if len(dtq.Columns) == 0 {
		return "*"
	}
	var buf strings.Builder
	buf.WriteString(" ")
	isFirst := true
	for i := range dtq.Columns {
		if !isFirst {
			buf.WriteString(", ")
		}
		isFirst = false
		if len(dtq.Columns[i].CalculatedAs) > 0 {
			buf.WriteString(dtq.Columns[i].CalculatedAs)
			buf.WriteString(" AS ")
			buf.WriteString(selectedColumnName(dtq.Columns[i].Column))
		} else {
			buf.WriteString(dtq.plainColumnIdentifier(i))
			buf.WriteString("::text")
		}
	}
	return buf.String()
}

// selectedColumnName is the column a request's column name selects: roles is
// read from encrypted_roles.
func selectedColumnName(column string) string {
	if column == "roles" {
		return "encrypted_roles"
	}
	return column
}

// plainColumnIdentifier names plain column i as makeSelectColumns selects it,
// before its text cast: by its table when it names one.
func (dtq *DataTableAction) plainColumnIdentifier(i int) string {
	column := selectedColumnName(dtq.Columns[i].Column)
	if dtq.Columns[i].Table != "" {
		return pgx.Identifier{dtq.Columns[i].Table, column}.Sanitize()
	}
	return pgx.Identifier{column}.Sanitize()
}

func (dtq *DataTableAction) makeFromClauses() string {
	var buf strings.Builder
	isFirst := true
	for i := range dtq.FromClauses {
		if !isFirst {
			buf.WriteString(", ")
		}
		isFirst = false
		if dtq.FromClauses[i].Schema != "" {
			buf.WriteString(pgx.Identifier{dtq.FromClauses[i].Schema, dtq.FromClauses[i].Table}.Sanitize())
		} else {
			buf.WriteString(pgx.Identifier{dtq.FromClauses[i].Table}.Sanitize())
		}
		if dtq.FromClauses[i].AsTable != "" {
			buf.WriteString(" AS ")
			buf.WriteString(pgx.Identifier{dtq.FromClauses[i].AsTable}.Sanitize())
		}
	}
	return buf.String()
}

func (dtq *DataTableAction) makeDistinctOnClauses() string {
	if len(dtq.DistinctOnClauses) == 0 {
		return ""
	}
	return "DISTINCT ON(" + strings.Join(dtq.distinctOnExpressions(), ", ") + ")"
}

// distinctOnExpressions are the DISTINCT ON expressions, one per DISTINCT ON
// clause. DISTINCT ON and the start of ORDER BY (sortTerms) both write them
// from here, so they are the same expressions.
//
// A clause naming its table, `t.a`, is that table's column, `"t"."a"`, which
// groups and orders in the column's own type. A bare name, `a`, would name the
// output column of that name, which makeSelectColumns selects as text, so a
// number grouped and ordered as text (10 before 9, and 1.0 apart from 1.00).
// Since 2026-11-29 a bare name of a plain selected column whose type
// describeColumnTypes read as one tiebreakTypes orders is that column cast to
// its type, named as the select names it (`"b"::int4`, `"t"."b"::int4`): the
// cast makes it an expression, which PostgreSQL resolves against the FROM
// columns, so it groups and orders as the qualified name does. Any other bare
// name keeps its name: a text column, whose text order is its own already, a
// type with no order listed (json), a calculated column, whose output name is
// the only one it has, a name that is not a selected column, which is the
// table's column already, and every name of a read whose types were not read
// (the workspace's SQLite database).
func (dtq *DataTableAction) distinctOnExpressions() []string {
	terms := make([]string, 0, len(dtq.DistinctOnClauses))
	for _, clause := range dtq.DistinctOnClauses {
		terms = append(terms, dtq.distinctOnExpression(clause))
	}
	return terms
}

// distinctOnName is a DISTINCT ON clause as a name, `t.a` naming its table:
// `"t"."a"`.
func distinctOnName(clause string) string {
	return pgx.Identifier(strings.Split(clause, ".")).Sanitize()
}

// distinctOnExpression is the DISTINCT ON expression of one clause; see
// distinctOnExpressions.
func (dtq *DataTableAction) distinctOnExpression(clause string) string {
	name := distinctOnName(clause)
	if strings.Contains(clause, ".") {
		return name
	}
	for i := range dtq.Columns {
		col := &dtq.Columns[i]
		if col.Column != clause || len(col.CalculatedAs) > 0 {
			continue
		}
		if i < len(dtq.columnTypes) {
			if typ, ok := tiebreakTypes[dtq.columnTypes[i]]; ok {
				return dtq.plainColumnIdentifier(i) + "::" + typ.cast
			}
		}
		break
	}
	return name
}

// makeWithClause writes the request's WITH clauses as one WITH list:
// `WITH a AS (...), b AS (...)`. Until 2026-11-29 each clause had its own
// WITH, which PostgreSQL refuses for a second clause.
func (dtq *DataTableAction) makeWithClause() string {
	if len(dtq.WithClauses) == 0 {
		return ""
	}
	var buf strings.Builder
	buf.WriteString("WITH ")
	for i := range dtq.WithClauses {
		wc := &dtq.WithClauses[i]
		if i > 0 {
			buf.WriteString(", ")
		}
		buf.WriteString(wc.Name)
		buf.WriteString(" AS (")
		buf.WriteString(wc.Stmt)
		buf.WriteString(")")
	}
	return buf.String()
}

func parseWcValue(value string) []string {
	// Check if value contains an pg array encoded into a string
	if value == "{}" {
		return []string{"NULL"}
	} else {
		if strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}") {
			return strings.Split(value[1:len(value)-1], ",")
		}
		return []string{value}
	}
}

// sqlLiteral quotes s as a SQL string literal, doubling its single quotes. That
// is sound only with standard_conforming_strings on, which readOnlyTx sets for
// every read built here, so a backslash in s is an ordinary character.
func sqlLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// visitWhereClause writes one where clause. Its values and like pattern are
// quoted literals (sqlLiteral) and joinWith is quoted as table.column. Ge and le
// are SQL expressions by design (a timestamp literal, now() - interval '1 day'),
// written as sent: the read runs READ ONLY (readOnlyTx), so they cannot write.
func visitWhereClause(buf *strings.Builder, wc *WhereClause) {
	if wc.OrWith != nil {
		buf.WriteString("( ")
	}
	if wc.Table != "" {
		buf.WriteString(pgx.Identifier{wc.Table, wc.Column}.Sanitize())
	} else {
		buf.WriteString(pgx.Identifier{wc.Column}.Sanitize())
	}
	// Check if we have IN (values...) -- indicated by multiple wc.Values
	// Check if value contains an pg array encoded into a string
	var inOp, eqOp string
	var wcValues []string
	switch {
	case len(wc.Values) > 0:
		wcValues = wc.Values
		inOp = " IN ("
		eqOp = " = "
		if len(wc.Values) == 1 {
			wcValues = parseWcValue(wc.Values[0])
		}
	case len(wc.NotInValues) > 0:
		inOp = " NOT IN ("
		eqOp = " != "
		wcValues = wc.NotInValues
		if len(wc.NotInValues) == 1 {
			wcValues = parseWcValue(wc.NotInValues[0])
		}
	}
	switch {
	case len(wc.Like) > 0:
		buf.WriteString(" LIKE ")
		buf.WriteString(sqlLiteral(wc.Like))
		buf.WriteString(" ")
	case len(wc.JoinWith) > 0:
		buf.WriteString(" = ")
		buf.WriteString(pgx.Identifier(strings.Split(wc.JoinWith, ".")).Sanitize())
	case len(wcValues) > 1:
		buf.WriteString(inOp)
		isFirstValue := true
		for j := range wcValues {
			if !isFirstValue {
				buf.WriteString(", ")
			}
			isFirstValue = false
			value := wcValues[j]
			if value == "NULL" {
				buf.WriteString(" NULL ")
			} else {
				buf.WriteString(sqlLiteral(value))
			}
		}
		buf.WriteString(") ")
	case len(wcValues) == 1:
		value := wcValues[0]
		if value == "NULL" {
			buf.WriteString(" is NULL ")
		} else {
			buf.WriteString(eqOp)
			buf.WriteString(sqlLiteral(value))
		}
	case len(wc.Ge) > 0:
		buf.WriteString(" >= ")
		buf.WriteString(wc.Ge)
	case len(wc.Le) > 0:
		buf.WriteString(" <= ")
		buf.WriteString(wc.Le)

	default:
		log.Printf("WARNING visitWhereClause called with unknown structure: %v\n", *wc)
	}
	if wc.OrWith != nil {
		buf.WriteString(" OR ")
		visitWhereClause(buf, wc.OrWith)
		buf.WriteString(" )")
	}
}

func (dtq *DataTableAction) makeWhereClause() string {
	if len(dtq.WhereClauses) == 0 {
		return ""
	}
	var buf strings.Builder
	buf.WriteString(" WHERE ")
	isFirst := true
	for i := range dtq.WhereClauses {
		if !isFirst {
			buf.WriteString(" AND ")
		}
		isFirst = false
		visitWhereClause(&buf, &dtq.WhereClauses[i])
	}
	return buf.String()
}

// Simple definition of sql statement for insert
//
// AdminOnly reserves a statement to the installation admin (user.IsAdmin), whatever
// the caller's roles. No statement sets it since update/users and delete/users moved
// to the user_admin capability (2026-11-07); it stays for a later statement that
// should remain the admin's alone, with ErrAdminOnly and the test that pins its text.
//
// ProtectAdminRow marks a statement that writes jetsapi.users by its user_email
// column. InsertRows refuses the whole request, before any row is written, when any
// row names the installation admin's email -- whoever calls, the admin included -- so
// that the one account defined outside the database cannot be deactivated, stripped
// of its roles or deleted from inside it. A field rather than a test on the
// statement's name, so the next statement that writes users declares it.
type SqlInsertDefinition struct {
	Stmt            string
	ColumnKeys      []string
	AdminOnly       bool
	Capability      string
	ProtectAdminRow bool
	// OwnRowOnly binds every row to the caller: InsertRows writes the caller's
	// email into each row's user_email and refuses a row that names another
	// user (ErrNotOwnRow). For a statement on the caller's own account, such as
	// update/user_git_profile, which every role's user_profile capability reaches.
	OwnRowOnly bool
}

// ErrNotOwnRow is InsertRows' refusal of an OwnRowOnly statement whose row names
// a user other than the caller. A 403 that names the row, as ErrAdminRowProtected
// does, rather than a missing capability the caller holds.
var ErrNotOwnRow = errors.New("error: forbidden, this statement writes the caller's own account only")

// bindToCaller writes email into each row's user_email, and reports false,
// writing nothing, when a row names another user. The comparison is exact, as
// the statements' WHERE user_email = $n is.
func bindToCaller(rows []map[string]any, email string) bool {
	for _, row := range rows {
		if v, ok := row["user_email"]; ok && v != nil && v != "" && v != email {
			return false
		}
	}
	for _, row := range rows {
		row["user_email"] = email
	}
	return true
}

// ErrAdminRowProtected is InsertRows' refusal of a ProtectAdminRow statement that
// names the installation admin's row. A 403 with its own message, and deliberately
// not one of VerifyUserPermission's refusals: it says nothing about the caller, who
// may be the admin, and everything about the row, so collapsing it into ErrRefused
// would tell a user administrator they lack a capability they hold.
var ErrAdminRowProtected = errors.New("error: forbidden, the installation admin's account cannot be changed or deleted")

// ErrMalformedRoles is the 400 for an update/users row whose roles are not a list of
// strings. Until a fix InsertRows type-asserted them unchecked, so such a row
// panicked the handler; since user_admin (2026-11-07) that input comes from user
// administrators as well as from the admin.
var ErrMalformedRoles = errors.New("error: bad request, roles must be a list of role names")

// rolesOf reads the roles of an update/users row: a JSON array of strings arrives as
// []any, and a Go caller may pass []string. Anything else is ErrMalformedRoles.
func rolesOf(rolesi any) ([]string, error) {
	switch v := rolesi.(type) {
	case []string:
		return v, nil
	case []any:
		roles := make([]string, len(v))
		for i, r := range v {
			role, ok := r.(string)
			if !ok {
				return nil, fmt.Errorf("%w: element %d is %T", ErrMalformedRoles, i, r)
			}
			roles[i] = role
		}
		return roles, nil
	default:
		return nil, fmt.Errorf("%w: got %T", ErrMalformedRoles, rolesi)
	}
}

// writesAdminRow reports whether any row's user_email is adminEmail. The comparison
// is exact, as user.IsAdmin's is and as the statements' WHERE user_email = $n is, so
// it refuses precisely the rows the statement would have written. An empty
// adminEmail protects nothing: no row can be the admin's when none is configured.
func writesAdminRow(rows []map[string]any, adminEmail string) bool {
	if adminEmail == "" {
		return false
	}
	for _, row := range rows {
		v, ok := row["user_email"]
		if !ok || v == nil {
			continue
		}
		email, ok := v.(string)
		if !ok {
			email = fmt.Sprint(v)
		}
		if email == adminEmail {
			return true
		}
	}
	return false
}

// The four errors VerifyUserPermission returns, as values rather than as calls to
// errors.New, so that a caller can classify one with errors.Is. **The text of each
// is byte-identical to what it replaced**; nothing on the wire moves because of
// this declaration, and that is what makes AuthzStatusFor's claim checkable.
//
// **Three of the four are refusals and the first is not**, which is the split
// a later change added on top of the one below. ErrCapabilityNotConfigured says
// the server is misconfigured; the other three say something about the caller.
//
// **Among the refusals the split that matters is identity against policy, and it
// is not the split the text makes.** ErrNoUserInfo says we could not establish who
// is asking -- a deleted user row, an unreachable database. The two below it say we
// know exactly who is asking and the answer is no. Only the second pair is a 403;
// see AuthzStatusFor.
var (
	// ErrCapabilityNotConfigured is a defect in the *server*, not a refusal of the
	// caller: a SqlInsertDefinition that names no capability. It answers **500**,
	// and it is the only one of the four that does (2026-08-27).
	//
	// **It is unreachable from every caller in this package, re-measured 2026-08-27.**
	// sqlInsertStmts had 58 entries and 58 non-empty Capability fields (38 since
	// the 20 unused WORKSPACE/ statements were removed, 2026-11-14)
	// (jets/datatable/sql_stmts.go, sqlInsertStmts); the two reading "none" are both
	// AdminOnly, so the admin branch decides them. (Since 2026-11-07 none reads
	// "none": those two, update/users and delete/users, require user_admin and are
	// not AdminOnly.) Every ad-hoc definition in this package names a capability
	// literally except requireCapability's, which passes a parameter -- and each of
	// its nine call sites passes one of the three Capability* constants below. So a
	// statement added without a capability is what reaches this, and nothing else does.
	//
	// **The text keeps its "unauthorized" prefix deliberately.** It is pinned by
	// TestTheFourRefusalTextsAreUnchanged, which exists so the promise that no
	// message moved stays checkable, and the clause after the comma is the half an
	// operator needs. Rewording it would spend that guard on a word.
	ErrCapabilityNotConfigured = errors.New("error: unauthorized, configuration error: missing capability on sql statement")
	// ErrNoUserInfo is the identity half: we cannot say who is asking.
	ErrNoUserInfo = errors.New("error: unauthorized, cannot get user info")
	// ErrAdminOnly and ErrMissingCapability are the policy half: we know who is
	// asking and they may not do this.
	ErrAdminOnly         = errors.New("error: unauthorized, only admin can perform statement")
	ErrMissingCapability = errors.New("error: unauthorized, user do not have required capability")
)

// AuthzStatusFor maps a VerifyUserPermission error to the status that describes it.
//
// **This exists because 401 was answering two questions and could only carry one
// answer**. A client cannot distinguish "your session is over,
// sign in again" from "you are signed in and may not do this", so the React app
// signed the user out on both, and a refusal presented as a session failure.
//
// **It was answering three, and the third is why 500 is here** -- fixed on
// 2026-08-27. ErrCapabilityNotConfigured is not an answer about the
// caller at all: it says a SqlInsertDefinition names no capability, which no request
// can cause and no request can repair. Left at 401 it signed out a user for the
// server's mistake, in a corner of exactly that failure. The status split saw it
// and declined it on two grounds -- that it was unreachable, which it still is, and
// that a third status was a decision outside what that task was approved to take.
// The second ground was discharged later.
//
// **One of those grounds has also expired rather than been overruled.** It weighed
// a third status as "a change on a path both clients use"; the React port deleted
// jetsclient on 2026-08-26, so there is one client, and the cost side of that trade
// is gone.
//
// **Reading the response body could not have fixed it**, which is why this is a
// status change rather than a client-side one. requireCapability collapses all
// four errors above into one string, so on /dataTable -- where nearly every post
// goes -- the body does not separate a dead session from a missing capability. It
// separates the middleware from the handler, and a handler refusal *includes* the
// dead-user and database-unavailable cases.
//
// **It is not a new oracle**, measured against the reasoning the earlier
// gate fixes were resolved on. The four gates in jets/apiserver already return two
// distinct messages for exactly this distinction, deliberately (jets/apiserver/api_purgedata.go,
// DoPurgeDataAction, the comment above the IsAdmin check). Splitting the status
// along the line the message already splits along tells a caller nothing the
// message did not. And an unauthenticated caller never reaches a handler gate at
// all, because authh refuses first (jets/apiserver/server.go, authh).
func AuthzStatusFor(err error) int {
	switch {
	case errors.Is(err, ErrCapabilityNotConfigured):
		return http.StatusInternalServerError
	case errors.Is(err, ErrAdminOnly), errors.Is(err, ErrMissingCapability):
		return http.StatusForbidden
	default:
		return http.StatusUnauthorized
	}
}

// ErrRefused is the one message every gate in this package returns when it refuses
// a caller. It is unchanged from the errors.New that stood at each of the fourteen
// sites, and it stays collapsed on purpose: an earlier fix turns on the two gates on
// the insert_raw_rows path being byte-identical, so that neither becomes an oracle
// for whether a mapping exists.
//
// **The status says more than the message does, and that is the whole of the
// change.** RefusalFor is the pair, so a handler cannot take one without the other.
var ErrRefused = errors.New("error: unauthorized, cannot get user info or does not have permission")

// RefusalFor turns a VerifyUserPermission error into the (status, error) a handler
// returns. Every gate in this package goes through it; write_capability_test.go
// asserts that none of them hard-codes http.StatusUnauthorized instead, which is
// the guard against the next handler re-conflating the two.
//
// For the three refusals the returned error is ErrRefused rather than the argument,
// so errors.Is against ErrMissingCapability fails on the *result*. That is
// deliberate: the classification is for the status line, not for the body.
//
// **The configuration error is the exception, and it is the one case where the body
// moves too**. Collapsing it into ErrRefused would answer 500 with
// a sentence asserting the caller is unauthorised -- the misdescription this fix is
// about, surviving the fix. The earlier fix's argument does not reach it either: that argument
// is about two gates on one path staying indistinguishable, and both of those gates
// resolve the *same* SqlInsertDefinition, so a missing capability field is identical
// at both by construction rather than by collapse. Nobody but the operator who
// misconfigured the statement can ever read this string, and it names their mistake.
func RefusalFor(err error) (int, error) {
	if errors.Is(err, ErrCapabilityNotConfigured) {
		return http.StatusInternalServerError, ErrCapabilityNotConfigured
	}
	return AuthzStatusFor(err), ErrRefused
}

// Check that the user has the required permission to execute the action
func (ctx *DataTableContext) VerifyUserPermission(sqlStmt *SqlInsertDefinition, token string) (*user.User, error) {
	// RBAC check
	if sqlStmt.Capability == "" {
		return nil, ErrCapabilityNotConfigured
	}
	// Get user info
	user, err := user.GetUserByToken(ctx.Dbpool, token)
	if err != nil {
		log.Printf("while GetUserByToken: %v", err)
		return nil, ErrNoUserInfo
	}
	switch {
	// Check if stmt is reserved for admin only
	case sqlStmt.AdminOnly && !user.IsAdmin():
		return nil, ErrAdminOnly
	// user missing capability
	case !user.HasCapability(sqlStmt.Capability):
		return nil, ErrMissingCapability
	}
	// All clear, perform action
	return user, nil
}

// var tableSchemaCache *lru.Cache
// func init() {
// 	var err error
// 	tableSchemaCache, err = lru.NewWithEvict(128, func(key, value any) {log.Printf("Cache evicting item with key %v", key)})
// 	if err != nil {
// 		log.Fatal("error: cannot create cache")
// 	}
// }
// func (dataTableAction *DataTableAction) getKey() string {
// 	return dataTableAction.Schema+"_"+dataTableAction.FromClauses[0].Table
// }

// ExecRawQuery ------------------------------------------------------
// These are queries to load reference data for widget, e.g. dropdown list of items
// ExecRawQuery executes the SQL in the request body.
//
// **`capability` is a parameter because the two callers are not equally
// dangerous.** `raw_query` is issued by the UIs on a user's behalf against
// queries the app composed; `raw_query_tool` is the IDE's free-SQL box, where
// the statement is whatever the user typed. They shared a case and a capability
// of none; they now share a case and differ in what they require.
//
// **A raw query on the read capability runs READ ONLY** (readOnlyTx): it is the
// app's own query, always a read, and the read capability is every role's, so
// no statement sent under it may change data. The query tool's, under
// CapabilityQueryTool, is the user's SQL and runs as it always has, except that
// it is cancelled past QueryToolStatementTimeout (execQueryToolStatement).
func (ctx *DataTableContext) ExecRawQuery(dataTableAction *DataTableAction, token, capability string) (results *map[string]any, httpStatus int, err error) {
	// fmt.Println("*** ExecRawQuery called, query:",dataTableAction.RawQuery)
	if code, err2 := ctx.requireCapability(capability, token); err2 != nil {
		return nil, code, err2
	}

	var resultRows *[][]any
	var columnDefs *[]DataTableColumnDef
	var err2 error
	switch capability {
	case CapabilityReadData:
		tx, err3 := readOnlyTx()
		if err3 != nil {
			return nil, http.StatusInternalServerError, err3
		}
		defer tx.Rollback(context.Background())
		resultRows, columnDefs, err2 = execQuery(tx, dataTableAction, &dataTableAction.RawQuery)
	case CapabilityQueryTool:
		// On the IDE login (IDERole), never the apiserver's own pool.
		ide, err3 := ideDB()
		if err3 != nil {
			return nil, http.StatusInternalServerError, err3
		}
		resultRows, columnDefs, err2 = execQueryToolStatement(ide, dataTableAction,
			&dataTableAction.RawQuery, queryToolStatementTimeout)
		if isQueryToolTimeout(err2) {
			// Said as it is, without the generic prefix below.
			return nil, http.StatusInternalServerError, err2
		}
		err2 = withIDEHint(err2)
	default:
		// Every caller passes one of the two above; any other runs nothing
		// rather than the user's SQL on the apiserver's own pool.
		return nil, http.StatusInternalServerError, fmt.Errorf("error: raw query with capability %q is not supported", capability)
	}

	if err2 != nil {
		httpStatus = http.StatusInternalServerError
		err = fmt.Errorf("while executing raw query: %v", err2)
		return
	}

	results = &map[string]any{
		"rows":      resultRows,
		"columnDef": columnDefs,
	}
	httpStatus = http.StatusOK
	return
}

func (ctx *DataTableContext) ExecDataManagementStatement(dataTableAction *DataTableAction, token string) (results *map[string]any, httpStatus int, err error) {
	// fmt.Println("*** ExecDataManagementStatement called, query:",dataTableAction.RawQuery)
	_, err2 := ctx.VerifyUserPermission(&SqlInsertDefinition{Capability: "workspace_ide"}, token)
	if err2 != nil {
		httpStatus, err = RefusalFor(err2)
		return
	}
	// On the IDE login (IDERole), never the apiserver's own pool.
	ide, err2 := ideDB()
	if err2 != nil {
		return nil, http.StatusInternalServerError, err2
	}
	resultRows, columnDefs, err2 := execDDL(ide, dataTableAction, &dataTableAction.RawQuery)
	err2 = withIDEHint(err2)

	if err2 != nil {
		httpStatus = http.StatusInternalServerError
		err = fmt.Errorf("while executing raw query: %v", err2)
		return
	}

	results = &map[string]any{
		"rows":      resultRows,
		"columnDef": columnDefs,
	}
	httpStatus = http.StatusOK
	return
}

// ExecRawQueryMap ------------------------------------------------------
// These are queries to load reference data for widget, e.g. dropdown list of items
func (ctx *DataTableContext) ExecRawQueryMap(dataTableAction *DataTableAction, token string) (results *map[string]any, httpStatus int, err error) {
	if code, err2 := ctx.requireCapability(CapabilityReadData, token); err2 != nil {
		return nil, code, err2
	}
	// The app's own queries on the read capability, so read only, as for
	// ExecRawQuery's raw_query.
	tx, err2 := readOnlyTx()
	if err2 != nil {
		return nil, http.StatusInternalServerError, err2
	}
	defer tx.Rollback(context.Background())
	resultMap := make(map[string]any, len(dataTableAction.RawQueryMap))
	for k, v := range dataTableAction.RawQueryMap {
		resultRows, _, err2 := execQuery(tx, dataTableAction, &v)
		if err2 != nil {
			if strings.Contains(err2.Error(), "SQLSTATE") {
				httpStatus = http.StatusBadRequest
				err = err2
				return
			}
			httpStatus = http.StatusInternalServerError
			err = fmt.Errorf("while executing raw query: %v", err2)
			return
		}
		resultMap[k] = resultRows
	}
	results = &map[string]any{
		"result_map": resultMap,
	}
	httpStatus = http.StatusOK
	return
}

// InsertRawRows ------------------------------------------------------
// Insert row function using a raw text buffer containing cst/tsv rows
// Delegates to InsertRows
func (ctx *DataTableContext) InsertRawRows(dataTableAction *DataTableAction, token string) (results *map[string]any, httpStatus int, err error) {
	httpStatus = http.StatusOK
	// Each request row carries one raw_rows buffer, and its parsed rows replace
	// dataTableAction.Data for the InsertRows call that buffer makes. So the
	// request rows are held here, by value: until release 4.1.25 this was a
	// pointer to dataTableAction.Data, so a second request row was read from the
	// first buffer's parsed rows (refused as missing raw_rows, or an index out of
	// range when the first buffer had one row), and the process mapping's table
	// was read from parsed row irow rather than from the buffer's first row.
	//
	// A request that is malformed (no table, a row without raw_rows or
	// user_email, raw_rows that is not text) is the caller's error and is
	// answered 400. Until release 4.1.26 the last two were answered 500, and a
	// request with no table panicked the handler.
	if len(dataTableAction.FromClauses) == 0 {
		log.Printf("Error insert_raw_rows request has no table")
		httpStatus = http.StatusBadRequest
		err = errors.New("error, the request names no table")
		return
	}
	requestTable := dataTableAction.FromClauses[0].Table
	inData := dataTableAction.Data
	for irow := range inData {

		buf := inData[irow]["raw_rows"]
		userEmail := inData[irow]["user_email"]
		if buf == nil || userEmail == nil {
			log.Printf("Error request is missing raw_rows or user_email from request with Table %s", requestTable)
			httpStatus = http.StatusBadRequest
			err = errors.New("error, the request is missing raw_rows or user_email")
			return
		}
		var byteBuf []byte
		switch bb := buf.(type) {
		case string:
			// Got raw_rows -- convert to list of rows
			byteBuf = []byte(bb)
		case []byte:
			byteBuf = bb
		default:
			log.Printf("Error raw_rows is invalid type %T", buf)
			httpStatus = http.StatusBadRequest
			err = errors.New("error, raw_rows in the request is not text")
			return
		}
		// byteBuf as the raw_rows
		var sepFlag jcsv.Chartype
		sepFlag, err = jcsv.DetectDelimiter(byteBuf)
		if err != nil {
			log.Printf("Error while detecting delimiters for raw_rows: %v", err)
			httpStatus = http.StatusBadRequest
			err = errors.New("error while detecting delimiters for raw_rows")
			return
		}
		r := csv.NewReader(bytes.NewReader(byteBuf))
		r.Comma = rune(sepFlag)
		// r.ReuseRecord = true
		headers, err2 := r.Read()
		if err2 == io.EOF {
			log.Printf("Error raw_rows contain no data")
			httpStatus = http.StatusBadRequest
			err = errors.New("error, raw_rows from request contain no data")
			return
		}
		// Put the parsed row as elm back in dataTableAction.Data
		dataTableAction.Data = make([]map[string]any, 0)
		for {
			record, err2 := r.Read()
			if err2 == io.EOF {
				break
			}
			if err2 != nil {
				log.Printf("Error parsing raw_rows: %v", err2)
				httpStatus = http.StatusBadRequest
				err = fmt.Errorf("error while parsing raw_rows: %v", err2)
				return
			}
			row := make(map[string]any)
			for i := range headers {
				if record[i] == "" {
					row[headers[i]] = nil
				} else {
					row[headers[i]] = record[i]
				}
			}
			row["user_email"] = userEmail
			dataTableAction.Data = append(dataTableAction.Data, row)
		}
		if len(dataTableAction.Data) == 0 {
			log.Printf("Error raw_rows contain no data (2)")
			httpStatus = http.StatusBadRequest
			err = errors.New("error, raw_rows from request contain no data")
			return
		}

		// Pre-Processing hook
		switch requestTable {
		case "raw_rows/process_mapping":
			// Authorize before the destructive step, not after it.
			//
			// The DELETE below commits, and until 2026-08-24 the only capability
			// check on this path was the one inside InsertRows, which runs after it.
			// A caller who failed that check therefore got the mapping deleted and
			// nothing inserted to replace it -- on a target chosen by the pasted
			// document, since table_name is derived from its own columns. Ask the
			// same question first.
			//
			// Deliberately the same *SqlInsertDefinition that InsertRows looks up
			// for the table this arm sets below, so the two cannot drift into
			// requiring different capabilities. InsertRows keeps its own check;
			// this is a second gate, not a move.
			sqlStmt, ok := sqlInsertStmts["process_mapping"]
			if !ok {
				httpStatus = http.StatusBadRequest
				err = errors.New("error: unknown table")
				return
			}
			if _, err2 := ctx.VerifyUserPermission(sqlStmt, token); err2 != nil {
				log.Printf("while VerifyUserPermission: %v", err2)
				httpStatus, err = RefusalFor(err2)
				return
			}
			// Put the table name in each row, from this buffer's first row
			tableName, derived, err2 := processMappingTableName(dataTableAction.Data[0])
			if err2 != nil {
				httpStatus, err = http.StatusBadRequest, err2
				return
			}
			if derived {
				for _, row := range dataTableAction.Data {
					row["table_name"] = tableName
				}
			}
			// Remove existing rows in database
			stmt := `DELETE FROM jetsapi.process_mapping 
			WHERE table_name = $1`
			_, err = ctx.Dbpool.Exec(context.Background(), stmt, tableName)
			if err != nil {
				log.Printf("Error while deleting from process_mapping: %v", err)
				httpStatus = http.StatusBadRequest
				return
			}
			dataTableAction.FromClauses[0].Table = "process_mapping"
		}
		// send it through InsertRow
		results, httpStatus, err = ctx.InsertRows(dataTableAction, token)
		if err != nil {
			log.Printf("while calling InsertRows: %v", err)
			return
		}
	}
	return
}

// processMappingTableName is the table a pasted process mapping replaces, read
// from its first row: client_org_object_type, or client_object_type when org is
// empty, when the row has client and object_type (derived, and then written into
// every row), else its table_name. A row with neither is refused, naming the
// fields it lacks, before the mapping's DELETE: table_name was type-asserted and
// panicked the handler when absent.
func processMappingTableName(row map[string]any) (tableName string, derived bool, err error) {
	text := func(k string) string {
		s, _ := row[k].(string)
		return s
	}
	client, org, objectType := text("client"), text("org"), text("object_type")
	if client != "" && objectType != "" {
		if org == "" {
			return fmt.Sprintf("%s_%s", client, objectType), true, nil
		}
		return fmt.Sprintf("%s_%s_%s", client, org, objectType), true, nil
	}
	if tableName = text("table_name"); tableName != "" {
		return tableName, false, nil
	}
	var missing []string
	for _, k := range []string{"client", "object_type", "table_name"} {
		if text(k) == "" {
			missing = append(missing, k)
		}
	}
	return "", false, fmt.Errorf("error: the process mapping names no table: it needs client and object_type, or table_name, "+
		"and its first row has no %s", strings.Join(missing, ", no "))
}

// InsertRows ------------------------------------------------------
// Main insert row function with pre processing hooks for validating/authorizing the request
// Main insert row function with post processing hooks for starting pipelines
// Inserting rows using pre-defined sql statements, keyed by table name provided in dataTableAction
func (ctx *DataTableContext) InsertRows(dataTableAction *DataTableAction, token string) (results *map[string]any, httpStatus int, err error) {
	returnedKey := make([]int, len(dataTableAction.Data))
	results = &map[string]any{
		"returned_keys": &returnedKey,
	}

	httpStatus = http.StatusOK
	sqlStmt, ok := sqlInsertStmts[dataTableAction.FromClauses[0].Table]
	if !ok {
		httpStatus = http.StatusBadRequest
		err = errors.New("error: unknown table")
		return
	}
	caller, err2 := ctx.VerifyUserPermission(sqlStmt, token)
	if err2 != nil {
		log.Printf("while VerifyUserPermission: %v", err2)
		httpStatus, err = RefusalFor(err2)
		return
	}
	// A statement on the caller's own account writes only the caller's row.
	if sqlStmt.OwnRowOnly && !bindToCaller(dataTableAction.Data, caller.Email) {
		log.Printf("InsertRows: %s refused, a row names another user", dataTableAction.FromClauses[0].Table)
		httpStatus, err = http.StatusForbidden, ErrNotOwnRow
		return
	}
	// The installation admin's row is not written by a ProtectAdminRow statement,
	// whoever calls: the whole request is refused before its first row is written.
	if sqlStmt.ProtectAdminRow && writesAdminRow(dataTableAction.Data, user.AdminEmail) {
		log.Printf("InsertRows: %s refused, a row names the installation admin", dataTableAction.FromClauses[0].Table)
		httpStatus, err = http.StatusForbidden, ErrAdminRowProtected
		return
	}

	// The domain key repair writes no row of its own: it brings file
	// registrations into line with their source configuration
	// (input_registry_domain_keys.go).
	if dataTableAction.FromClauses[0].Table == RepairDomainKeysTable {
		httpStatus, err = ctx.repairDomainKeysAction(dataTableAction, caller.Email, results)
		return
	}

	// Check if we delegate to InsertPipelineExecutionStatus
	switch dataTableAction.FromClauses[0].Table {
	case "input_loader_status", "pipeline_execution_status":
		var peKey int
		for irow := range dataTableAction.Data {
			peKey, httpStatus, err = ctx.InsertPipelineExecutionStatus(dataTableAction, irow, results, token)
			if err != nil {
				return
			}
			returnedKey[irow] = peKey
		}
		return
	}

	// update/users: the roles go to column encrypted_roles (stored as written; the
	// encryption the column is named for was never done). Every row is checked before
	// the first is written, so malformed roles refuse the whole request with 400.
	if dataTableAction.FromClauses[0].Table == "update/users" {
		for irow := range dataTableAction.Data {
			rolesi := dataTableAction.Data[irow]["roles"]
			if rolesi == nil {
				continue
			}
			var roles []string
			roles, err = rolesOf(rolesi)
			if err != nil {
				log.Printf("InsertRows: update/users refused, row %d: %v", irow, err)
				httpStatus = http.StatusBadRequest
				return
			}
			dataTableAction.Data[irow]["encrypted_roles"] = roles
		}
	}

	row := make([]any, len(sqlStmt.ColumnKeys))
	for irow := range dataTableAction.Data {
		// Pre-Processing hook
		dbUpdateDone := false
		switch {
		case writesDomainKeys(dataTableAction.FromClauses[0].Table):
			// Populate calculated column domain_keys
			if err = populateDomainKeys(dataTableAction.Data[irow]); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}
			// The feed profile is refused here, with its findings, rather than
			// by the database (source_config_feed_profile.go).
			if err = normaliseFeedProfile(dataTableAction.Data[irow]); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}
			// So is a list of excluded file names register keys could not use
			// (source_config_exclude_file_names.go).
			if err = normaliseExcludeFileNames(dataTableAction.Data[irow]); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}

		case globalConfigStatements[dataTableAction.FromClauses[0].Table]:
			// A global configuration is refused here, with the reason, rather
			// than stored and then stopping every run it reaches (global_config.go).
			if err = normaliseGlobalConfig(dataTableAction.Data[irow]); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}

		case dataTableAction.FromClauses[0].Table == "client_registry":
			// A client whose name differs from an existing one's only in
			// letter case is refused here, naming it (client_name_case.go).
			if httpStatus, err = ctx.clientNameCaseClash(dataTableAction.Data[irow]["client"]); err != nil {
				return
			}

		case crossClientChecks[dataTableAction.FromClauses[0].Table]:
			// No pipeline configuration reads another client's process input
			// (pipeline_config_inputs.go).
			if httpStatus, err = refuseCrossClientInputs(ctx.Dbpool, dataTableAction.FromClauses[0].Table,
				dataTableAction.Data[irow]); err != nil {
				return
			}

		case strings.HasSuffix(dataTableAction.FromClauses[0].Table, "user_git_profile"):
			gitToken := dataTableAction.Data[irow]["git_token"]
			if gitToken != nil && gitToken != "" {
				// Update with encrypted token
				dataTableAction.Data[irow]["git_token"], err = user.EncryptGitToken(gitToken.(string))
				if err != nil {
					err = fmt.Errorf("while encrypting the git token: %v", err)
					return
				}
			}
		}
		if !dbUpdateDone {
			// Proceed at doing the db update
			for jcol, colKey := range sqlStmt.ColumnKeys {
				row[jcol] = dataTableAction.Data[irow][colKey]
			}

			// fmt.Printf("Insert Row with stmt %s\n", sqlStmt.Stmt)
			// fmt.Printf("Insert Row on table %s: %v\n", dataTableAction.FromClauses[0].Table, row)
			// Executing the InserRow Stmt
			if strings.Contains(sqlStmt.Stmt, "RETURNING key") {
				err = ctx.Dbpool.QueryRow(context.Background(), sqlStmt.Stmt, row...).Scan(&returnedKey[irow])
			} else {
				_, err = ctx.Dbpool.Exec(context.Background(), sqlStmt.Stmt, row...)
			}
			if err != nil {
				log.Printf("While inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
				if refusal := lowerClientViolation(dataTableAction.Data[irow]["client"], err); refusal != nil {
					httpStatus, err = http.StatusBadRequest, refusal
					return
				} else if strings.Contains(err.Error(), "duplicate key value") {
					httpStatus = http.StatusConflict
					err = errors.New("duplicate key value")
					return
				} else if refusal := checkViolation(dataTableAction.FromClauses[0].Table, err); refusal != nil {
					httpStatus, err = http.StatusBadRequest, refusal
					return
				} else {
					httpStatus = http.StatusInternalServerError
					err = fmt.Errorf("while inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
					return
				}
			}
		}
	}
	// Post Processing Hook
	return
}

// writesDomainKeys names the source_config statements that store domain_keys,
// the column the pre-processing hook computes from domain_keys_json: the insert
// and the update. delete/source_config is not one of them. Its statement reads
// only key, and its row is the screen's whole state, where a selected row's
// columns arrive as single-element arrays; matching it by suffix sent it through
// the hook's string conversions, which panicked (2026-10-16, a 502 at a client).
func writesDomainKeys(table string) bool {
	return table == "source_config" || table == "update/source_config"
}

// populateDomainKeys sets row["domain_keys"] from row["domain_keys_json"]: the
// keys of its object, less the jets:hashing_override instruction, or the row's
// object_type when the json is absent, a string or an array. A value of the
// wrong type is an error, not a panic.
func populateDomainKeys(row map[string]any) error {
	objectType, ok := row["object_type"].(string)
	if !ok {
		return fmt.Errorf("source_config: object_type must be a string, got %T", row["object_type"])
	}
	if row["domain_keys_json"] == nil {
		row["domain_keys"] = []string{objectType}
		return nil
	}
	domainKeysJson, ok := row["domain_keys_json"].(string)
	if !ok {
		return fmt.Errorf("source_config: domain_keys_json must be a string, got %T", row["domain_keys_json"])
	}
	var f any
	if err := json.Unmarshal([]byte(domainKeysJson), &f); err != nil {
		return fmt.Errorf("while parsing domainKeysJson using json parser: %v", err)
	}
	// Extract the domain keys structure from the json
	switch value := f.(type) {
	case string, []any:
		row["domain_keys"] = []string{objectType}
	case map[string]any:
		keys := make([]string, 0, len(value))
		for k := range value {
			if k != "jets:hashing_override" {
				keys = append(keys, k)
			}
		}
		row["domain_keys"] = keys
	default:
		return fmt.Errorf("domainKeysJson contains %v which is of a type that is not supported", value)
	}
	return nil
}

// utility methods
// querier is what execQuery runs on: the pool, or a read's transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// readOnlyTx opens the transaction a data-table read runs in. The read's SQL is
// built from fragments the client sends (WithClauses, calculated columns, ge and
// le), so it runs READ ONLY and no fragment can write: a data-modifying WITH is
// refused by PostgreSQL. standard_conforming_strings is set on for it, so the
// where clause's quoted values (sqlLiteral) are escaped whatever the server's
// default. It runs on the reader login (ReaderRole, restricted_logins.go), so it
// reads only what that role may, and nothing in the statement can switch to a
// role that may read more: the login is a member of nothing else. Before the
// logins are open it fails rather than running on the apiserver's own pool.
// The caller rolls it back; a read commits nothing.
func readOnlyTx() (pgx.Tx, error) {
	pool, err := readerDB()
	if err != nil {
		return nil, err
	}
	tx, err := pool.BeginTx(context.Background(), pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("while starting the read: %w", err)
	}
	if _, err = tx.Exec(context.Background(), "SET LOCAL standard_conforming_strings TO on"); err != nil {
		_ = tx.Rollback(context.Background())
		return nil, fmt.Errorf("while starting the read: %w", err)
	}
	return tx, nil
}

func execQuery(dbpool querier, dataTableAction *DataTableAction, query *string) (*[][]any, *[]DataTableColumnDef, error) {
	// //DEV
	// fmt.Print("\n*** UI Query:\n", *query, "\n\n")
	resultRows := make([][]any, 0, dataTableAction.Limit)
	var columnDefs []DataTableColumnDef
	rows, err := dbpool.Query(context.Background(), *query, stringResultFormats())
	if err != nil {
		log.Printf("While executing dataTable query: %v", err)
		return nil, nil, err
	}
	defer rows.Close()
	fd := rows.FieldDescriptions()
	nCol := len(fd)
	if dataTableAction.RequestColumnDef {
		columnDefs = make([]DataTableColumnDef, nCol)
		for i := range fd {
			columnDefs[i].Index = i
			columnDefs[i].Name = string(fd[i].Name)
			columnDefs[i].Label = columnDefs[i].Name
			// fmt.Println("*** ColumnName",columnDefs[i].Name,"oid",fd[i].DataTypeOID)
			dataType := dbutils.DataTypeFromOID(fd[i].DataTypeOID)
			if dbutils.IsNumeric(dataType) {
				columnDefs[i].IsNumeric = true
			}

			isArray := ""
			if dbutils.IsArrayFromOID(fd[i].DataTypeOID) {
				isArray = "array of "
			}
			columnDefs[i].Tooltips = fmt.Sprintf("DataType oid %d, size %d (%s%s)",
				fd[i].DataTypeOID, fd[i].DataTypeSize,
				isArray,
				dataType,
			)
		}
	}
	for rows.Next() {
		dataRow := make([]any, nCol)
		for i := 0; i < nCol; i++ {
			dataRow[i] = &sql.NullString{}
		}
		// scan the row
		if err = rows.Scan(dataRow...); err != nil {
			log.Printf("While scanning the row: %v", err)
			return nil, nil, err
		}
		flatRow := make([]any, nCol)
		for i := 0; i < nCol; i++ {
			ns := dataRow[i].(*sql.NullString)
			if ns.Valid {
				flatRow[i] = ns.String
			} else {
				flatRow[i] = nil
			}
		}
		resultRows = append(resultRows, flatRow)
	}
	// An error raised while the rows stream, such as a read-only refusal, ends
	// the loop above without a row; it is reported here, not dropped.
	if err = rows.Err(); err != nil {
		log.Printf("While reading the dataTable query's rows: %v", err)
		return nil, nil, err
	}
	return &resultRows, &columnDefs, nil
}

func execWorkspaceQuery(db *sql.DB, dataTableAction *DataTableAction, query *string) (*[][]any, error) {
	if query == nil {
		return nil, fmt.Errorf("query is nil")
	}
	*query = strings.ReplaceAll(*query, "::text", "")
	// //DEV
	// fmt.Println("\n*** UI Workspace Query:\n", *query)
	resultRows := make([][]any, 0, dataTableAction.Limit)
	rows, err := db.Query(*query)
	if err != nil {
		log.Printf("While executing dataTable query: %v", err)
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		log.Printf("While getting the columns of the resultset: %v", err)
		return nil, err
	}
	nCol := len(columns)
	for rows.Next() {
		dataRow := make([]any, nCol)
		for i := 0; i < nCol; i++ {
			dataRow[i] = &sql.NullString{}
		}
		// scan the row
		if err = rows.Scan(dataRow...); err != nil {
			log.Printf("While scanning the row: %v", err)
			return nil, err
		}
		flatRow := make([]any, nCol)
		for i := 0; i < nCol; i++ {
			ns := dataRow[i].(*sql.NullString)
			if ns.Valid {
				flatRow[i] = ns.String
			} else {
				flatRow[i] = nil
			}
		}
		resultRows = append(resultRows, flatRow)
	}
	return &resultRows, nil
}

func execDDL(dbpool *pgxpool.Pool, _ *DataTableAction, query *string) (*[][]any, *[]DataTableColumnDef, error) {
	// //DEV
	// fmt.Println("\n*** UI Query:\n", *query)
	results, err := dbpool.Exec(context.Background(), *query)
	if err != nil {
		log.Printf("While executing dataTable query: %v", err)
		return nil, nil, err
	}
	columnDefs := []DataTableColumnDef{{
		Index:     0,
		Name:      "results",
		Label:     "Results",
		Tooltips:  "Exec result",
		IsNumeric: false,
	}}
	resultRows := make([][]any, 1)
	resultRows[0] = make([]any, 1)
	resultRows[0][0] = results.String()
	return &resultRows, &columnDefs, nil
}

// Capabilities required to read through /dataTable.
//
// **These were already declared and granted; they were simply never checked.**
// `jets_init_db.sql:48` documents `jetstore_read` as "read data in JetStore" and
// grants it to `ops_user`, `client_advocate` and `knowledge_engineer` — every
// human role. The same block documents `workspace_ide` as covering "the query
// tool", which is what `raw_query_tool` is. So this is not a new policy; it is
// the policy the seed file states, enforced.
//
// `system_role` holds neither, and holds only `run_pipelines`. It appears
// nowhere in Go and issues no read: `DoReadAction` has one caller
// (`api_tables.go`), reached from the two web UIs with a human's token.
const (
	// CapabilityReadData gates the structured read path and the queries the UIs
	// issue on a user's behalf.
	CapabilityReadData = "jetstore_read"
	// CapabilityQueryTool gates the free-SQL query tool, per the seed file's own
	// description of workspace_ide.
	CapabilityQueryTool = "workspace_ide"
	// CapabilityRunPipelines gates the actions that load files and run pipelines,
	// and the destruction of what a load produced. It is what
	// sqlInsertStmts["pipeline_execution_status"] and
	// sqlInsertStmts["input_loader_status"] already require, named here for the two
	// paths that reach the same authority without resolving a statement: DropTable
	// below, and the inline resubmit_pipeline arm in jets/apiserver.
	CapabilityRunPipelines = "run_pipelines"
	// CapabilityDeleteSession gates preview_session_deletion and delete_sessions,
	// and, with CapabilityClientConfig, the client, org and source
	// configuration purges and their previews.
	CapabilityDeleteSession = "delete_session"
	// CapabilityClientConfig is what the client and source configuration
	// statements of sql_stmts.go require, named here for the client, org and
	// source configuration purges, which delete that configuration without resolving one.
	CapabilityClientConfig = "client_config"
)

// requireCapability is the read-side counterpart of VerifyUserPermission's use
// on the write side. It exists so that every read path gates identically and the
// set of them is greppable.
func (ctx *DataTableContext) requireCapability(capability, token string) (int, error) {
	if _, err := ctx.VerifyUserPermission(&SqlInsertDefinition{Capability: capability}, token); err != nil {
		return RefusalFor(err)
	}
	return http.StatusOK, nil
}

// RequireCapability is requireCapability's exported form, for the arms of the
// /dataTable dispatch that jets/apiserver handles inline rather than through a
// method on this type. There are two — resubmit_pipeline and
// fetch_file_from_stage — and both were reachable by any authenticated caller
// because a watched list of method names could not see them (found by a sweep).
//
// It is a wrapper rather than a rename so that the refusal is byte-identical to
// the one every gated method in this package returns, and so that the read-side
// test's grep for the unexported name keeps working.
func (ctx *DataTableContext) RequireCapability(capability, token string) (int, error) {
	return ctx.requireCapability(capability, token)
}

// DoReadAction ------------------------------------------------------
func (ctx *DataTableContext) DoReadAction(dataTableAction *DataTableAction, token string) (*map[string]any, int, error) {
	if code, err := ctx.requireCapability(CapabilityReadData, token); err != nil {
		return nil, code, err
	}

	// to package up the result
	results := make(map[string]any)

	var columnsDef []DataTableColumnDef
	var err error

	if err = dataTableAction.resolveLiveRegistry(context.Background(), ctx.Dbpool); err != nil {
		return nil, http.StatusInternalServerError, err
	}

	if len(dataTableAction.Columns) == 0 {
		// Get table column definition
		columnsDef, err = dataTableAction.getColumnsDefinitions(ctx.Dbpool)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}

		dataTableAction.SortColumn = defaultSortColumn(dataTableAction.SortColumn, columnsDef)
		results["columnDef"] = columnsDef

		// Add table's label
		if dataTableAction.FromClauses[0].Schema == "public" {
			results["label"] = fmt.Sprintf("Table %s", dataTableAction.FromClauses[0].Table)
		} else {
			results["label"] = fmt.Sprintf("Table %s.%s", dataTableAction.FromClauses[0].Schema, dataTableAction.FromClauses[0].Table)
		}
	}

	// Get table schema
	// //*
	// value, ok := tableSchemaCache.Get(dataTableAction.getKey())
	// if !ok {
	// 	// Not in cache
	// 	//*
	// 	log.Println("DataTableSchema key",dataTableAction.getKey(),"is not in the cache")
	// 	tableSchema, err := schema.GetTableSchema(ctx.Dbpool, dataTableAction.Schema, dataTableAction.FromClauses[0].Table)
	// 	if err != nil {
	// 		log.Printf("While schema.GetTableSchema for %s.%s: %v", dataTableAction.Schema, dataTableAction.FromClauses[0].Table, err)
	// 		ERROR(w, http.StatusInternalServerError, errors.New("error while schema.GetTableSchema"))
	// 	}
	// 	value = *tableSchema
	// 	tableSchemaCache.Add(dataTableAction.getKey(), value)
	// }
	// tableDefinition, ok := value.(schema.TableDefinition)
	// if !ok {
	// 	log.Println("While casting cache value to schema.TableDefinition")
	// 	ERROR(w, http.StatusInternalServerError, errors.New("error while schema.GetTableSchema2"))
	// }
	// //*

	// Perform the query, and the count below, read only (readOnlyTx)
	tx, err := readOnlyTx()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	defer tx.Rollback(context.Background())

	// Build the query
	query, stmt, err := dataTableAction.buildReadQuery(context.Background(), tx)
	if err != nil {
		return nil, http.StatusInternalServerError,
			fmt.Errorf("while executing query from tables %s: %v", dataTableAction.FromClauses[0].Table, err)
	}
	resultRows, _, err := execQuery(tx, dataTableAction, &query)
	if err != nil {
		return nil, http.StatusInternalServerError,
			fmt.Errorf("while executing query from tables %s: %v", dataTableAction.FromClauses[0].Table, err)
	}

	// Check if need to decrypt output colum: encrypted_role -> role
	rolesPos := -1
	for i := range dataTableAction.Columns {
		if dataTableAction.Columns[i].Column == "roles" {
			rolesPos = i
			goto gotRolesPos
		}
	}
gotRolesPos:
	if rolesPos >= 0 {
		// email, _ := user.ExtractTokenID(token)
		for i := range *resultRows {
			if (*resultRows)[i][rolesPos] != nil {
				encryptedRole := (*resultRows)[i][rolesPos].(string)
				// decrypt encryptedRole
				// @**@ on read: decrypt encryptedRole
				// role := user.DecryptWithEmail(encryptedRole, email)
				role := encryptedRole
				(*resultRows)[i][rolesPos] = role
			}
		}
	}

	// get the total nbr of row
	var totalRowCount int
	err = tx.QueryRow(context.Background(), stmt).Scan(&totalRowCount)
	if err != nil {
		return nil, http.StatusInternalServerError,
			fmt.Errorf("while getting total row count from tables %s: %v", dataTableAction.FromClauses[0].Table, err)
	}

	results["totalRowCount"] = totalRowCount
	results["rows"] = resultRows
	return &results, http.StatusOK, nil
}

// DoPreviewFileAction ------------------------------------------------------
func (ctx *DataTableContext) DoPreviewFileAction(dataTableAction *DataTableAction, token string) (*map[string]any, int, error) {
	if code, err := ctx.requireCapability(CapabilityReadData, token); err != nil {
		return nil, code, err
	}

	// Validation
	if len(dataTableAction.WhereClauses) == 0 ||
		len(dataTableAction.WhereClauses[0].Values) == 0 ||
		dataTableAction.WhereClauses[0].Column != "file_key" {
		return nil, http.StatusBadRequest, fmt.Errorf("invalid request, expecting file_key in where clause")
	}
	awsBucket := os.Getenv("JETS_BUCKET")
	awsRegion := os.Getenv("JETS_REGION")
	if awsBucket == "" || awsRegion == "" {
		return nil, http.StatusInternalServerError, fmt.Errorf("missing env JETS_BUCKET or JETS_REGION")
	}

	// to package up the result
	fileKey := dataTableAction.WhereClauses[0].Values[0]
	results := map[string]any{
		"label": fmt.Sprintf("Preview of %s", fileKey),
	}
	results["columnDef"] = []DataTableColumnDef{
		{
			Name:      "line",
			Label:     "Line",
			IsNumeric: false,
		},
	}

	// Download object using a download manager to a temp file (fileHd)
	fileHd, err := os.CreateTemp("", "jetstore")
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("failed to open temp input file: %v", err)
	}
	// fmt.Println("Temp input file name:", fileHd.Name())
	defer os.Remove(fileHd.Name())

	// Download the object
	nsz, err := awsi.DownloadFromS3(awsBucket, awsRegion, fileKey, fileHd)
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("failed to download input file: %v", err)
	}
	log.Println("downloaded", nsz, "bytes from s3")

	// Read the file
	fileHd.Seek(0, 0)
	fileScanner := bufio.NewScanner(fileHd)
	resultRows := make([][]any, 0, dataTableAction.Limit)
	nbrLines := 0

	fileScanner.Split(bufio.ScanLines)

	done := false
	for !done && fileScanner.Scan() {
		row := []any{
			fileScanner.Text(),
		}
		resultRows = append(resultRows, row)
		nbrLines += 1
		if nbrLines == dataTableAction.Limit {
			done = true
		}
	}
	results["totalRowCount"] = nbrLines
	results["rows"] = resultRows
	return &results, http.StatusOK, nil
}

// DropTable ------------------------------------------------------
// Drop the staging table named in the request. Reached from the Drop Staging
// Table button of two flows: configureFilesUF
// (jetsclient/lib/modules/user_flows/configure_files/form_action_delegates.dart,
// the ActionKeys.dropTable arm) and loadFilesUF (.../load_files/, ActionKeys.lfDropTable).
//
// **It took a token and never read it, so every authenticated caller of any role
// could drop any table.** Fixed 2026-08-25.
//
// **On the capability, because it was a choice rather than a lookup.** The two
// call sites sit beside arms requiring different things -- configure_files writes
// source_config and delete/source_config, both client_config; load_files writes
// input_loader_status, which is run_pipelines. run_pipelines is taken, on two
// grounds. What a staging table holds is *loaded data* rather than client
// configuration, and run_pipelines is the seed file's own name for the authority
// that loads it. And every role that reaches either screen already holds it
// (jets/jets_init_db.sql grants it to all four seeded roles), whereas
// client_config would take the button away from ops_user, whose role description
// is "load files and execute pipelines" -- a policy narrowing this change has no
// mandate for.
//
// **What that does and does not buy, stated plainly.** All four seeded roles hold
// run_pipelines, so the gate refuses none of them today; what it refuses is a role
// that holds none, and roles are data. The gate closes "any authenticated caller
// of any role" and it does not make this function safe for a caller who holds
// run_pipelines, because nothing bounds *which* table may be named -- see the TODO
// below.
func (ctx *DataTableContext) DropTable(dataTableAction *DataTableAction, token string) (results *map[string]any, httpStatus int, err error) {
	if code, err2 := ctx.requireCapability(CapabilityRunPipelines, token); err2 != nil {
		return nil, code, err2
	}
	// **Which tables it may drop: a staging table, and nothing else** (2026-11-11).
	// Until then any table could be named, jetsapi.users as easily as a staging
	// table. A staging table is in public and is the table_name of a source
	// configuration; the loader creates it, so this runs on the apiserver's own
	// pool, which owns it, and not on the IDE login, which may drop only what it
	// created. The button is used when a file's columns differ from the previous
	// files': the staging table is dropped and the loader re-creates it.
	for ipos := range dataTableAction.Data {
		tableName, ok := dataTableAction.Data[ipos]["tableName"].(string)
		if !ok {
			httpStatus = http.StatusBadRequest
			err = fmt.Errorf("error: tableName argument is not provided, or is not a string")
			return
		}
		schemaName, ok := dataTableAction.Data[ipos]["schemaName"].(string)
		if !ok {
			// Both call sites send "public" explicitly; the default is kept for a
			// request that omits it, as the unchecked assertion this replaces did.
			schemaName = "public"
		}
		if schemaName != "public" {
			httpStatus = http.StatusBadRequest
			err = fmt.Errorf("error: Drop Staging Table drops a staging table, in schema public, not a table in %s", schemaName)
			return
		}
		var isStaging bool
		err = ctx.Dbpool.QueryRow(context.Background(),
			"SELECT EXISTS (SELECT 1 FROM jetsapi.source_config WHERE table_name = $1)", tableName).Scan(&isStaging)
		if err != nil {
			httpStatus = http.StatusInternalServerError
			err = fmt.Errorf("while checking that %s is a staging table: %v", tableName, err)
			return
		}
		if !isStaging {
			httpStatus = http.StatusBadRequest
			err = fmt.Errorf("error: %s is not the staging table of a source configuration", tableName)
			return
		}
		// Sanitised rather than interpolated, which is what ResetDomainTables
		// (jets/apiserver/api_purgedata.go) has always done for the same statement.
		stmt := fmt.Sprintf("DROP TABLE %s", pgx.Identifier{schemaName, tableName}.Sanitize())
		_, err = ctx.Dbpool.Exec(context.Background(), stmt)
		if err != nil && !strings.Contains(err.Error(), "does not exist") {
			httpStatus = http.StatusBadRequest
			return
		}

		//* No longer needed with cpipes model, reinstate?
		// // Delete entry in input_registry, if any, for tableName
		// // Get all corresponding session_id and delete them from session_registry
		// stmt = fmt.Sprintf(`DELETE FROM jetsapi.session_registry sr
		// 	USING jetsapi.input_registry ir
		// 	WHERE ir.table_name = '%s'
		// 		AND sr.session_id=ir.session_id;
		// 	DELETE FROM jetsapi.input_registry WHERE table_name='%s';`,
		// 	tableName.(string), tableName.(string))
		// _, err = ctx.Dbpool.Exec(context.Background(), stmt)
		// if err != nil {
		// 	return nil, http.StatusInternalServerError, fmt.Errorf("while droping tables: %v", err)
		// }
	}

	results = &map[string]any{}
	httpStatus = http.StatusOK
	return
}
