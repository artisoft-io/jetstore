package workspace

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/csv"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// The reference database: lookup tables read in place from a file of the image.
//
// **A lookup table may name the database its rows are read from**, with
// $database in its declaration. The only database it can name is the
// reference database:
//
//	lookup_table example:PairEditLookup {
//	  $csv_file = "lookups/pair_edits/pairs.csv",
//	  $client_supplied = "pair_edits",   # optional, as for any lookup
//	  $database = "reference",
//	  $key = ["CODE1", "CODE2"],
//	  $columns = ["INDICATOR" as int, "EFFECTIVE_DATE" as date]
//	};
//
// **Why a second database.** lookup.db is rebuilt by every compile, uploaded to
// the JetStore database, fetched by every node whose workspace version is not
// its image's, and the pipelines' lookups (sql_lookup, s3_csv_lookup) load a
// whole table into every node's memory. That is right for small tables and
// wrong for a licensed code set of millions of rows. The reference database is
// built once, at the image build, outside the workspace tree, and read in place
// key by key by the rule engine and by a pipeline's sqlite_lookup.
//
// **What a compile does with a reference table** (compileWorkspaceV2):
//
//   - every compile records it in workspace.db as it records any lookup, its
//     columns in lookup_columns and its database in lookup_tables.db_name, so
//     the rule engine knows the table, its columns and where its rows are;
//   - no compile packages it into lookup.db or reads its file for lookup.db's
//     fingerprint (lookupDbTables), so a workspace's lookup.db is unchanged by
//     declaring one, and a compile at run time (the apiserver, run_reports)
//     never reads the large file;
//   - the compile given BuildReferenceDb (compile_workspace -reference_db, at
//     the image build) builds the reference database from the tables' files
//     (buildReferenceDb), refusing the build, naming every absent or unpinned
//     file at once, exactly as a client-supplied lookup is refused
//     (checkClientSuppliedLookups) when the table is client-supplied, and naming
//     every absent file when it is not.
//
// **The file holds each table in lookup.db's layout** (__key__, "jets:key",
// then the declared columns, the same SQLite types, the same two indexes), with
// the cells converted exactly as lookup.db's packager converts them
// (referenceCell), so a rule's lookup reads the same row from either database.
// It also holds __jets_reference_tables__ (each table's file, digest and
// counts), __jets_client_lookups__ (the manifest entries of the client-supplied
// ones, as lookup.db does) and __jets_reference_db_meta__ (the format version
// and the SQLite version).

// The reference database's own tables. Double underscores keep them out of the
// namespace of lookup names, as for lookupDbMetaTable.
const (
	referenceDbMetaTable   = "__jets_reference_db_meta__"
	referenceDbTablesTable = "__jets_reference_tables__"
)

// referenceDbFormatVersion versions the builder's output.
const referenceDbFormatVersion = 1

// BuildReferenceDb makes the compile build the reference database at path from
// the reference tables the workspace declares. It is the image build's
// (compile_workspace -reference_db, dockerfiles/Dockerfile.compile_ws); a
// compile without it records the reference tables and reads none of their
// files. A workspace declaring no reference table writes no file.
func BuildReferenceDb(path string) CompileOption {
	return func(o *compileOptions) {
		o.referenceDbPath = path
	}
}

// WriteReferenceSources makes the compile write, at path, the files whose rows
// only the reference database it built holds, one workspace-relative path a
// line, sorted (referenceSources). It is the image build's
// (compile_workspace -reference_sources, dockerfiles/Dockerfile.compile_ws):
// the compute-pipes images leave those files out (Dockerfile.cpipes_ws,
// Dockerfile.cpipes_native_lambda_ws), since nothing there reads them once the
// reference database is built. The file is written whenever the option is
// given, empty when the compile built no reference database.
func WriteReferenceSources(path string) CompileOption {
	return func(o *compileOptions) {
		o.referenceSourcesPath = path
	}
}

// referenceSources returns the files, relative to wsDir, whose rows are in the
// reference database res built, and that no table of lookup.db reads: those
// only the image build's compile reads. Nothing when res built no file. A path
// that is not inside wsDir, or that cannot be written as one line, is left
// out, so that a list never names a file outside the workspace.
func referenceSources(lookupTables []*rete.LookupTableNode, wsDir string, res ReferenceDbResult) []string {
	if res.Path == "" {
		return nil
	}
	rel := func(csvFile string) (string, bool) {
		r, err := filepath.Rel(wsDir, filepath.Join(wsDir, csvFile))
		if err != nil || r == "." || r == ".." || strings.HasPrefix(r, "../") || strings.ContainsAny(r, "\n\r") {
			return "", false
		}
		return r, true
	}
	readByLookupDb := make(map[string]bool)
	for _, tbl := range lookupDbTables(uniqueLookupTables(lookupTables)) {
		if r, ok := rel(tbl.CsvFile); ok {
			readByLookupDb[r] = true
		}
	}
	seen := make(map[string]bool)
	var out []string
	for _, t := range res.Tables {
		r, ok := rel(t.CsvFile)
		if !ok || readByLookupDb[r] || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// writeReferenceSources writes sources at path, one a line, creating its
// directory.
func writeReferenceSources(path string, sources []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("while creating the directory of %s: %v", path, err)
	}
	var b strings.Builder
	for _, s := range sources {
		b.WriteString(s + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("while writing the reference tables' source files list: %v", err)
	}
	log.Printf("Reference tables' source files listed in %s: %d", path, len(sources))
	return nil
}

// lookupDbTables returns the tables whose rows go to lookup.db: all but the
// reference tables.
func lookupDbTables(tables []*rete.LookupTableNode) []*rete.LookupTableNode {
	out := make([]*rete.LookupTableNode, 0, len(tables))
	for _, tbl := range tables {
		if !tbl.IsReference() {
			out = append(out, tbl)
		}
	}
	return out
}

// referenceTables returns the tables whose rows go to the reference database.
func referenceTables(tables []*rete.LookupTableNode) []*rete.LookupTableNode {
	var out []*rete.LookupTableNode
	for _, tbl := range tables {
		if tbl.IsReference() {
			out = append(out, tbl)
		}
	}
	return out
}

// ReferenceTableRecord is one reference table as the reference database
// records it in __jets_reference_tables__.
type ReferenceTableRecord struct {
	LookupName   string `json:"lookup_name"`
	CsvFile      string `json:"csv_file"`
	Sha256       string `json:"sha256"`
	RowCount     int64  `json:"row_count"`
	DistinctKeys int64  `json:"distinct_keys"`
}

// ReferenceDbError refuses the reference database build, naming every problem
// at once: the files of the reference tables that are not client-supplied that
// are absent or cannot be read, and, in Client, what
// checkClientSuppliedLookups refuses of the client-supplied ones.
type ReferenceDbError struct {
	Problems []string
	Client   *ClientLookupError
}

func (e *ReferenceDbError) Error() string {
	var b strings.Builder
	n := len(e.Problems)
	if e.Client != nil {
		n += len(e.Client.Problems)
	}
	fmt.Fprintf(&b, "reference database refused, %d problem(s):\n", n)
	for _, p := range e.Problems {
		b.WriteString("  - " + p + "\n")
	}
	if e.Client != nil {
		b.WriteString(e.Client.Error() + "\n")
	}
	b.WriteString("A reference table is never skipped: the workspace supplies every file it declares.")
	return b.String()
}

// Unwrap gives errors.As the client-supplied lookups' refusal.
func (e *ReferenceDbError) Unwrap() error {
	if e.Client == nil {
		return nil
	}
	return e.Client
}

// ReferenceDbResult says what the compile did with the reference tables, for
// the compile log.
type ReferenceDbResult struct {
	Declared []string // the reference tables, by name
	Path     string   // the file built, empty when none was
	Tables   []ReferenceTableRecord
	Bytes    int64
	Elapsed  time.Duration
	Notes    []string
}

func (r ReferenceDbResult) String() string {
	if len(r.Declared) == 0 {
		return ""
	}
	var b strings.Builder
	for _, n := range r.Notes {
		b.WriteString(n + "\n")
	}
	if r.Path == "" {
		fmt.Fprintf(&b, "%d reference table(s) recorded in workspace.db, not packaged into lookup.db: %s; "+
			"their rows are in the reference database, which only the image build makes (compile_workspace -reference_db)\n",
			len(r.Declared), strings.Join(r.Declared, ", "))
		return b.String()
	}
	var rows int64
	for _, t := range r.Tables {
		rows += t.RowCount
	}
	fmt.Fprintf(&b, "Reference database built at %s in %v: %d table(s), %d row(s), %.1f MB\n",
		r.Path, r.Elapsed.Round(time.Millisecond), len(r.Tables), rows, float64(r.Bytes)/1e6)
	for _, t := range r.Tables {
		fmt.Fprintf(&b, "  %s: %d row(s), %d distinct key(s), from %s (sha256 %s)\n",
			t.LookupName, t.RowCount, t.DistinctKeys, t.CsvFile, t.Sha256)
	}
	return b.String()
}

// BuildReferenceDatabase builds the reference database at dbPath from the
// reference tables among lookupTables, whose files are under wsDir, as a
// compile with BuildReferenceDb does. It is the builder without the compile,
// for a test or a tool that has the declarations already.
func BuildReferenceDatabase(lookupTables []*rete.LookupTableNode, wsDir, dbPath string) (ReferenceDbResult, error) {
	if dbPath == "" {
		return ReferenceDbResult{}, errors.New("BuildReferenceDatabase: no path given")
	}
	return ensureReferenceDb(lookupTables, wsDir, dbPath)
}

// ensureReferenceDb is the compile's step for the reference tables: it builds
// the reference database at dbPath when dbPath is given, and otherwise only
// names the tables it did not build.
func ensureReferenceDb(lookupTables []*rete.LookupTableNode, wsDir, dbPath string) (ReferenceDbResult, error) {
	tables := referenceTables(uniqueLookupTables(lookupTables))
	var res ReferenceDbResult
	for _, tbl := range tables {
		res.Declared = append(res.Declared, tbl.Name)
	}
	if dbPath == "" {
		return res, nil
	}
	if len(tables) == 0 {
		log.Printf("No reference table declared, no reference database built at %s", dbPath)
		return res, nil
	}
	start := time.Now()
	records, notes, err := buildReferenceDb(tables, wsDir, dbPath)
	if err != nil {
		return res, err
	}
	res.Notes = notes
	res.Path = dbPath
	res.Tables = records
	if info, err := os.Stat(dbPath); err == nil {
		res.Bytes = info.Size()
	}
	res.Elapsed = time.Since(start)
	// The image build's log: compile_workspace prints no compile log.
	log.Print(res.String())
	return res, nil
}

// buildReferenceDb checks every file tables name and builds the reference
// database at dbPath from them. tables must be reference tables, deduplicated.
// It builds a new file beside dbPath and renames it into place, so a failed
// build leaves no file a reader could open half-built.
func buildReferenceDb(tables []*rete.LookupTableNode, wsDir, dbPath string) ([]ReferenceTableRecord, []string, error) {
	// The client-supplied ones: absent, unpinned or mismatched files refused as
	// for lookup.db; and every absent file of the others. All in one refusal.
	refusal := &ReferenceDbError{}
	clientLookups, notes, err := checkClientSuppliedLookups(tables, wsDir)
	var cerr *ClientLookupError
	switch {
	case errors.As(err, &cerr):
		refusal.Client = cerr
	case err != nil:
		return nil, nil, err
	}
	var problems []string
	for _, tbl := range tables {
		if tbl.ClientSupplied != "" {
			continue
		}
		if tbl.CsvFile == "" {
			problems = append(problems, fmt.Sprintf("reference table %s declares no $csv_file", tbl.Name))
			continue
		}
		p := filepath.Join(wsDir, tbl.CsvFile)
		info, err := os.Stat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			problems = append(problems, fmt.Sprintf("reference table %s: %s: %s, looked for at %s",
				tbl.Name, absentProblem, tbl.CsvFile, p))
		case err != nil:
			problems = append(problems, fmt.Sprintf("reference table %s: %s cannot be read: %v", tbl.Name, tbl.CsvFile, err))
		case info.IsDir():
			problems = append(problems, fmt.Sprintf("reference table %s: %s is a directory", tbl.Name, tbl.CsvFile))
		}
	}
	if len(problems) > 0 || refusal.Client != nil {
		refusal.Problems = problems
		return nil, nil, refusal
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, nil, fmt.Errorf("while creating the reference database's directory: %v", err)
	}
	buildPath := dbPath + ".building"
	for _, p := range []string{buildPath, buildPath + "-journal", buildPath + "-wal", buildPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("while removing %s: %v", p, err)
		}
	}
	records, err := writeReferenceDb(tables, wsDir, buildPath, clientLookups)
	if err != nil {
		os.Remove(buildPath)
		return nil, nil, err
	}
	for _, p := range []string{dbPath + "-journal", dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("while removing %s: %v", p, err)
		}
	}
	if err := os.Rename(buildPath, dbPath); err != nil {
		return nil, nil, fmt.Errorf("while moving the new reference database into place: %v", err)
	}
	return records, notes, nil
}

func writeReferenceDb(tables []*rete.LookupTableNode, wsDir, dbPath string, clientLookups []ClientLookupRecord) ([]ReferenceTableRecord, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("while opening the reference database: %v", err)
	}
	defer db.Close()
	// One connection: the temporary tables are the connection's.
	db.SetMaxOpenConns(1)
	// A file built once and then only read: no journal, so no journal file is
	// ever left beside it for an immutable reader to miss.
	for _, pragma := range []string{
		"PRAGMA journal_mode=OFF",
		"PRAGMA synchronous=OFF",
		"PRAGMA locking_mode=EXCLUSIVE",
		"PRAGMA cache_size=-262144",
	} {
		if _, err := db.Exec(pragma); err != nil {
			return nil, fmt.Errorf("while preparing the reference database (%s): %v", pragma, err)
		}
	}
	records := make([]ReferenceTableRecord, 0, len(tables))
	for _, tbl := range tables {
		rec, err := writeReferenceTable(db, tbl, wsDir)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].LookupName < records[j].LookupName })
	if err := writeReferenceTableRecords(db, records); err != nil {
		return nil, fmt.Errorf("while recording the reference tables: %v", err)
	}
	if len(clientLookups) > 0 {
		if err := writeClientLookupRecords(db, clientLookups); err != nil {
			return nil, fmt.Errorf("while recording the client-supplied reference tables: %v", err)
		}
	}
	sqliteVersion, err := sqliteLibraryVersion()
	if err != nil {
		return nil, fmt.Errorf("while reading the sqlite library version: %w", err)
	}
	meta := sqliteIdent(referenceDbMetaTable)
	if _, err := db.Exec(`CREATE TABLE ` + meta + ` (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return nil, err
	}
	if _, err := db.Exec(`INSERT INTO `+meta+` VALUES ('format_version', ?), ('sqlite_version', ?)`,
		strconv.Itoa(referenceDbFormatVersion), sqliteVersion); err != nil {
		return nil, err
	}
	return records, db.Close()
}

// writeReferenceTable loads one table: its rows into a temporary table in the
// file's order, then into the table with __key__ numbered by each key's first
// appearance, as lookup.db numbers it, then the two indexes. Rows are streamed:
// neither the file nor its keys are held in memory.
func writeReferenceTable(db *sql.DB, tbl *rete.LookupTableNode, wsDir string) (ReferenceTableRecord, error) {
	rec := ReferenceTableRecord{LookupName: tbl.Name, CsvFile: tbl.CsvFile}
	filePath := filepath.Join(wsDir, tbl.CsvFile)
	log.Printf("Building reference table %s from %s", tbl.Name, filePath)
	digest, err := fileSha256(filePath)
	if err != nil {
		return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
	}
	rec.Sha256 = hex.EncodeToString(digest)

	name := sqliteIdent(tbl.Name)
	var cols, colsTyped []string
	for _, col := range tbl.Columns {
		cols = append(cols, sqliteIdent(col.Name))
		colsTyped = append(colsTyped, sqliteIdent(col.Name)+" "+convertJetruleType(col.Type))
	}
	stage := sqliteIdent("__jets_stage__")
	stageCols := append([]string{`"jets:key" TEXT NOT NULL`}, colsTyped...)
	stmts := []string{
		`DROP TABLE IF EXISTS temp.` + stage,
		`CREATE TEMP TABLE ` + stage + ` (` + strings.Join(stageCols, ", ") + `)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
		}
	}

	f, err := os.Open(filePath)
	if err != nil {
		return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.LazyQuotesSpecial = true
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err == io.EOF {
		return rec, fmt.Errorf("reference table %s: csv file %s is empty", tbl.Name, filePath)
	}
	if err != nil {
		return rec, fmt.Errorf("reference table %s: while reading csv file %s: %v", tbl.Name, filePath, err)
	}
	headerPos := make(map[string]int, len(header))
	for i, h := range header {
		headerPos[h] = i
	}
	keyPos := make([]int, 0, len(tbl.Key))
	for _, key := range tbl.Key {
		pos, ok := headerPos[key]
		if !ok {
			return rec, fmt.Errorf("key column %s not found in csv file %s for lookup table %s", key, filePath, tbl.Name)
		}
		keyPos = append(keyPos, pos)
	}
	// A declared column the file lacks is '' in every row, as lookup.db writes it.
	colPos := make([]int, len(tbl.Columns))
	for i, col := range tbl.Columns {
		pos, ok := headerPos[col.Name]
		if !ok {
			pos = -1
		}
		colPos[i] = pos
	}

	tx, err := db.Begin()
	if err != nil {
		return rec, err
	}
	defer tx.Rollback()
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(tbl.Columns)+1), ", ")
	ins, err := tx.Prepare(`INSERT INTO ` + stage + ` VALUES (` + placeholders + `)`)
	if err != nil {
		return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
	}
	defer ins.Close()
	args := make([]any, len(tbl.Columns)+1)
	parts := make([]string, len(keyPos))
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return rec, fmt.Errorf("reference table %s: while reading csv file %s: %v", tbl.Name, filePath, err)
		}
		rec.RowCount++
		line := rec.RowCount + 1 // the header is row 1
		for i, kp := range keyPos {
			parts[i] = record[kp]
		}
		// jets:key is the key columns' values joined with nothing between, as
		// lookup.db joins them, and NULL is refused, as its NOT NULL refuses it.
		key := strings.Join(parts, "")
		if strings.ToUpper(key) == "NULL" {
			return rec, fmt.Errorf("lookup table %s, csv file %s, row %d: the key is %q, which lookup.db reads as NULL",
				tbl.Name, filePath, line, key)
		}
		args[0] = key
		for i, col := range tbl.Columns {
			if colPos[i] < 0 {
				args[i+1] = ""
				continue
			}
			v, err := referenceCell(record[colPos[i]], col.Type)
			if err != nil {
				return rec, fmt.Errorf("lookup table %s, csv file %s, row %d, column %s: %v",
					tbl.Name, filePath, line, col.Name, err)
			}
			args[i+1] = v
		}
		if _, err := ins.Exec(args...); err != nil {
			return rec, fmt.Errorf("lookup table %s, csv file %s, row %d: %v", tbl.Name, filePath, line, err)
		}
	}
	if err := ins.Close(); err != nil {
		return rec, err
	}

	// The table, in lookup.db's layout (makeCreateStatement), filled in the
	// file's order with each key's __key__ the rank of its first row.
	createCols := append([]string{"__key__            INTEGER", `"jets:key"         TEXT NOT NULL`}, colsTyped...)
	selCols := append([]string{"k.n", `s."jets:key"`}, prefixed("s.", cols)...)
	keys := sqliteIdent("__jets_keys__")
	stmts = []string{
		`CREATE TABLE ` + name + ` (` + strings.Join(createCols, ", ") + `)`,
		`DROP TABLE IF EXISTS temp.` + keys,
		`CREATE TEMP TABLE ` + keys + ` AS SELECT "jets:key" AS k, ROW_NUMBER() OVER (ORDER BY MIN(rowid)) AS n FROM ` +
			stage + ` GROUP BY "jets:key"`,
		`CREATE UNIQUE INDEX temp.` + sqliteIdent("__jets_keys_k__") + ` ON ` + keys + ` (k)`,
		`INSERT INTO ` + name + ` SELECT ` + strings.Join(selCols, ", ") + ` FROM ` + stage + ` AS s JOIN ` + keys +
			` AS k ON k.k = s."jets:key" ORDER BY s.rowid`,
		`DROP TABLE temp.` + stage,
		`DROP TABLE temp.` + keys,
		`CREATE INDEX ` + sqliteIdent(tbl.Name+"_idx") + ` ON ` + name + ` ("jets:key")`,
		`CREATE INDEX ` + sqliteIdent(tbl.Name+"_key_idx") + ` ON ` + name + ` (__key__)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
		}
	}
	if err := tx.QueryRow(`SELECT COALESCE(MAX(__key__), 0) FROM ` + name).Scan(&rec.DistinctKeys); err != nil {
		return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return rec, fmt.Errorf("reference table %s: %v", tbl.Name, err)
	}
	log.Printf("Reference table %s: %d row(s), %d distinct key(s), from %s", tbl.Name, rec.RowCount, rec.DistinctKeys, filePath)
	return rec, nil
}

func prefixed(prefix string, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = prefix + n
	}
	return out
}

// referenceCell is a cell's value as lookup.db's packager writes it
// (buildLookupDb), as a value to bind rather than as SQL text: text is NULL
// when it reads NULL in any case and is otherwise as written; an integer or
// double is NULL when empty or NULL in any case (isNullCell) and an error when
// it is not a number (numericLookupCell); a bool is NULL when empty or NULL, 1
// or 0, and an error outside the accepted spellings (rdf.ParseBool).
func referenceCell(val, colType string) (any, error) {
	switch colType {
	case "int", "int32", "int64", "uint", "long", "ulong", "double":
		s, err := numericLookupCell(val, colType)
		if err != nil {
			return nil, err
		}
		if s == "NULL" {
			return nil, nil
		}
		if colType == "double" {
			return strconv.ParseFloat(s, 64)
		}
		return strconv.ParseInt(s, 10, 64)
	case "bool":
		b, err := rdf.ParseBool(val)
		switch {
		case isNullCell(val) || errors.Is(err, rdf.ErrNullBool):
			return nil, nil
		case err != nil:
			return nil, err
		case b:
			return int64(1), nil
		default:
			return int64(0), nil
		}
	default:
		// text, string, resource, date, datetime, and any other type, which
		// lookup.db also writes as text
		if strings.ToUpper(val) == "NULL" {
			return nil, nil
		}
		return val, nil
	}
}

func writeReferenceTableRecords(db *sql.DB, records []ReferenceTableRecord) error {
	tbl := sqliteIdent(referenceDbTablesTable)
	if _, err := db.Exec(`CREATE TABLE ` + tbl + ` (
    lookup_name   TEXT PRIMARY KEY,
    csv_file      TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    row_count     INTEGER NOT NULL,
    distinct_keys INTEGER NOT NULL
);`); err != nil {
		return err
	}
	for _, r := range records {
		if _, err := db.Exec(`INSERT INTO `+tbl+` VALUES (?, ?, ?, ?, ?)`,
			r.LookupName, r.CsvFile, r.Sha256, r.RowCount, r.DistinctKeys); err != nil {
			return fmt.Errorf("lookup %s: %v", r.LookupName, err)
		}
	}
	return nil
}
