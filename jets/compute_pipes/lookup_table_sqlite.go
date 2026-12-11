package compute_pipes

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/artisoft-io/jetstore/jets/referencedb"
)

// A sqlite_lookup reads a table of the reference database key by key, in place.
//
// **Nothing is loaded.** The reference database (jets/referencedb) is built at
// the image build from the tables a workspace declares with
// `$database = "reference"`, for tables too large to hold in memory on every
// node. A sql_lookup or an s3_csv_lookup loads its whole table into a map at
// the step's start; a sqlite_lookup only checks that its table is in the file
// and prepares one statement, and each Lookup is one indexed read of the file.
//
// The file holds each table in lookup.db's layout: __key__, "jets:key" (the
// table's key columns joined with nothing between them, which is how a lookup
// column transformation joins its lookup_key), then the value columns with
// their declared types. A key with several rows returns its first, in the
// file's order, which is the row the rule engine's lookup reads for that key.
//
// The configuration:
//
//	{"key": "pair_edits", "type": "sqlite_lookup", "table": "example:PairEdits",
//	 "lookup_values": ["modifier_allowed", "effective_date"]}
//
// table is the reference table's name, as the workspace declares it.
// lookup_values names the columns a lookup returns, in order; absent, every
// value column is returned, in the table's order. query, csv_source,
// columns and lookup_key are not read.

// LookupTableSqlite is a sqlite_lookup.
type LookupTableSqlite struct {
	spec       *LookupSpec
	stmt       *sql.Stmt
	values     []string
	columnsMap map[string]int
	size       int64
}

// referenceDbs holds one handle per reference database path for the life of
// the process, with its prepared statements, so that a warm Lambda reuses them
// rather than opening the file again for each invocation's lookups.
var referenceDbs = struct {
	sync.Mutex
	dbs   map[string]*sql.DB
	stmts map[string]*sql.Stmt
}{
	dbs:   make(map[string]*sql.DB),
	stmts: make(map[string]*sql.Stmt),
}

// openReferenceDb returns the process's handle on the reference database at
// path, read-only and immutable, opening it on first use. A missing file is an
// error naming the path and how it is made, and is never created.
func openReferenceDb(path string) (*sql.DB, error) {
	referenceDbs.Lock()
	defer referenceDbs.Unlock()
	if db := referenceDbs.dbs[path]; db != nil {
		return db, nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("the reference database '%s' cannot be read (%v): it is built at the image build "+
			"by compile_workspace -reference_db, and %s names another path", path, err, referencedb.EnvVar)
	}
	db, err := sql.Open("sqlite", referencedb.URI(path))
	if err != nil {
		return nil, fmt.Errorf("while opening the reference database '%s': %w", path, err)
	}
	// Every connection reads the same immutable file: keep one per processor
	// rather than the default two, so concurrent lookups do not reopen it.
	db.SetMaxIdleConns(runtime.GOMAXPROCS(0))
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_schema`).Scan(&n); err != nil {
		db.Close()
		return nil, fmt.Errorf("the reference database '%s' is not a database it can read: %w", path, err)
	}
	referenceDbs.dbs[path] = db
	return db, nil
}

// prepareReferenceQuery returns the statement for query on the database at
// path, prepared once per process.
func prepareReferenceQuery(path string, db *sql.DB, query string) (*sql.Stmt, error) {
	referenceDbs.Lock()
	defer referenceDbs.Unlock()
	k := path + "\x00" + query
	if stmt := referenceDbs.stmts[k]; stmt != nil {
		return stmt, nil
	}
	stmt, err := db.Prepare(query)
	if err != nil {
		return nil, err
	}
	referenceDbs.stmts[k] = stmt
	return stmt, nil
}

// sqliteIdent quotes a SQLite identifier: a reference table's name carries a
// ':' and the key column is "jets:key".
func sqliteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// NewLookupTableSqlite prepares the sqlite_lookup spec describes on the
// reference database (referencedb.Path). It refuses a table the file does not
// hold, naming the tables it does, and a lookup_values column the table does
// not have.
func NewLookupTableSqlite(spec *LookupSpec, isVerbose bool) (LookupTable, error) {
	if spec.Table == "" {
		return nil, fmt.Errorf("lookup table %s of type sqlite_lookup names no table", spec.Key)
	}
	path := referencedb.Path()
	db, err := openReferenceDb(path)
	if err != nil {
		return nil, fmt.Errorf("lookup table %s: %w", spec.Key, err)
	}
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, spec.Table)
	if err != nil {
		return nil, fmt.Errorf("lookup table %s: while reading the columns of '%s' in '%s': %w", spec.Key, spec.Table, path, err)
	}
	var tableColumns []string
	for rows.Next() {
		var c string
		if err = rows.Scan(&c); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lookup table %s: while reading the columns of '%s': %w", spec.Key, spec.Table, err)
		}
		tableColumns = append(tableColumns, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup table %s: while reading the columns of '%s': %w", spec.Key, spec.Table, err)
	}
	if len(tableColumns) == 0 {
		return nil, fmt.Errorf("lookup table %s: the reference database '%s' has no table '%s'; it has %s",
			spec.Key, path, spec.Table, referenceTableNames(db))
	}
	isValue := make(map[string]bool)
	var valueColumns []string
	hasKey := false
	for _, c := range tableColumns {
		switch c {
		case "jets:key":
			hasKey = true
		case "__key__":
		default:
			isValue[c] = true
			valueColumns = append(valueColumns, c)
		}
	}
	if !hasKey {
		return nil, fmt.Errorf("lookup table %s: '%s' in '%s' is not a reference table: it has no \"jets:key\" column",
			spec.Key, spec.Table, path)
	}
	values := valueColumns
	if len(spec.LookupValues) > 0 {
		values = spec.LookupValues
		for _, v := range values {
			if !isValue[v] {
				return nil, fmt.Errorf("lookup table %s: lookup_values names '%s', which is not a column of '%s'; its columns are %s",
					spec.Key, v, spec.Table, strings.Join(valueColumns, ", "))
			}
		}
	}
	tbl := &LookupTableSqlite{
		spec:       spec,
		values:     values,
		columnsMap: make(map[string]int, len(values)),
	}
	selected := make([]string, len(values))
	for i, v := range values {
		tbl.columnsMap[v] = i
		selected[i] = sqliteIdent(v)
	}
	if len(selected) == 0 {
		// A table of keys only: a lookup says whether the key is there.
		selected = []string{"1"}
	}
	query := `SELECT ` + strings.Join(selected, ", ") + ` FROM ` + sqliteIdent(spec.Table) +
		` WHERE "jets:key" = ? ORDER BY _rowid_ LIMIT 1`
	if tbl.stmt, err = prepareReferenceQuery(path, db, query); err != nil {
		return nil, fmt.Errorf("lookup table %s: while preparing its read of '%s': %w", spec.Key, spec.Table, err)
	}
	if err = db.QueryRow(`SELECT COALESCE(MAX(__key__), 0) FROM ` + sqliteIdent(spec.Table)).Scan(&tbl.size); err != nil {
		return nil, fmt.Errorf("lookup table %s: while counting the keys of '%s': %w", spec.Key, spec.Table, err)
	}
	if isVerbose {
		fmt.Printf("sqlite_lookup %s: table '%s' in '%s', %d keys, values %v\n", spec.Key, spec.Table, path, tbl.size, values)
	}
	return tbl, nil
}

// referenceTableNames lists the lookup tables the reference database holds,
// for an error message.
func referenceTableNames(db *sql.DB) string {
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE '\_\_jets\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return "tables it could not list: " + err.Error()
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			names = append(names, "'"+n+"'")
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// Lookup reads key's first row, or returns nil when the table has no such key.
// INTEGER values are returned as int, REAL as float64, TEXT as string and
// NULL as nil, as a sql_lookup returns them.
func (tbl *LookupTableSqlite) Lookup(key *string) (*[]any, error) {
	if key == nil {
		return nil, fmt.Errorf("error: cannot do a lookup with a null key for lookup table %s", tbl.spec.Key)
	}
	n := max(len(tbl.values), 1)
	row := make([]any, n)
	dest := make([]any, n)
	for i := range row {
		dest[i] = &row[i]
	}
	err := tbl.stmt.QueryRow(*key).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("while reading key '%s' of lookup table %s: %w", *key, tbl.spec.Key, err)
	}
	row = row[:len(tbl.values)]
	for i, v := range row {
		switch vv := v.(type) {
		case int64:
			row[i] = int(vv)
		case []byte:
			row[i] = string(vv)
		}
	}
	return &row, nil
}

func (tbl *LookupTableSqlite) LookupValue(row *[]any, columnName string) (any, error) {
	pos, ok := tbl.columnsMap[columnName]
	if !ok {
		return nil, fmt.Errorf("error: column named %s is not a column returned by the lookup table %s",
			columnName, tbl.spec.Key)
	}
	return (*row)[pos], nil
}

func (tbl *LookupTableSqlite) ColumnMap() map[string]int {
	return tbl.columnsMap
}

// IsEmptyTable is false: a reference table is never optional.
func (tbl *LookupTableSqlite) IsEmptyTable() bool {
	return false
}

// Size is the number of distinct keys in the table.
func (tbl *LookupTableSqlite) Size() int64 {
	return tbl.size
}

// validateSqliteLookups refuses a sqlite_lookup that names no table. It is one
// of the document-level checks ValidatePipeSpecConfig makes at the start and the
// .pc.json save makes too (configDocumentChecks); that the table is in the
// reference database can be known only where the file is, when the step loads
// its lookups.
func validateSqliteLookups(cpConfig *ComputePipesConfig) error {
	for _, spec := range cpConfig.LookupTables {
		if spec != nil && spec.Type == "sqlite_lookup" && spec.Table == "" {
			return fmt.Errorf("configuration error: lookup table '%s' of type sqlite_lookup names no table: "+
				"table is the name of a reference table, as its workspace declares it", spec.Key)
		}
	}
	return nil
}
