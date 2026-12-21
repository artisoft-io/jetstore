package workspace

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/csv"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"

	// The "sqlite" driver lookup.db is written and fingerprinted with. It was
	// registered by the Go engine's lookup table manager until that engine's
	// deletion (October 2026), which this package relied on without importing it.
	_ "modernc.org/sqlite"
)

// This file contains functions to package lookup tables into lookup.db

// Example of create table statement:
//
// DROP TABLE IF EXISTS "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG";
// CREATE TABLE "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG" (
//    __key__            INTEGER,
//    "jets:key"         TEXT NOT NULL,
//*    "NF_FEE"  REAL,
//*    "ONF_FEE"  REAL
//  );
//
// CREATE INDEX IF NOT EXISTS "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG_idx"
// 	ON "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG" ("jets:key");
//
// CREATE INDEX IF NOT EXISTS "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG_key_idx"
// 	ON "PHYSICIAN_FEE_SCHEDULE_LOOKUP_CONFIG" ("__key__");
//
// Column marked with * are specific to the lookup table
//
// From the original python code:
// To convert from the jetrule type to sqlite type
// def _convert_jetrule_type(self, jr_type: str) -> str:
//   if jr_type in  ['text', 'resource', 'date', 'datetime'] :
//       sqlite_type = 'TEXT'
//   elif jr_type in ['int','bool','uint', 'long', 'ulong']:
///        sqlite_type = 'INTEGER'
//   elif jr_type == 'double':
//        sqlite_type = 'REAL'
//   else:
//       raise Exception('_convert_jetrule_type: Type not supported: ' + jr_type)
//   return sqlite_type

// PackageLookupTablesToSqlite rebuilds the workspace's lookup.db
// unconditionally. The compile calls EnsureLookupDb, which skips the rebuild
// when the inputs are unchanged (lookup_db_fingerprint.go).
func PackageLookupTablesToSqlite(lookupTables []*rete.LookupTableNode) error {
	wsDir := fmt.Sprintf("%s/%s", workspaceHome, wprefix)
	tables := lookupDbTables(uniqueLookupTables(lookupTables))
	clientLookups, _, err := checkClientSuppliedLookups(tables, wsDir)
	if err != nil {
		return err
	}
	sqliteVersion, err := sqliteLibraryVersion()
	if err != nil {
		return fmt.Errorf("while reading the sqlite library version: %w", err)
	}
	fingerprint, err := lookupDbFingerprintWith(tables, wsDir, sqliteVersion, clientLookups)
	if err != nil {
		fingerprint = ""
	}
	return packageLookupTables(tables, wsDir, filepath.Join(wsDir, "lookup.db"), fingerprint, sqliteVersion, clientLookups)
}

// packageLookupTables builds lookup.db from tables, which must already be
// deduplicated, and records fingerprint in it when there is one.
//
// **It builds a new file and renames it over dbPath**, where it used to drop
// and recreate each table inside the existing file. That left a lookup removed
// from the rules in lookup.db for good, let a damaged file break the build, and
// meant a rebuild over an old file did not produce the bytes of a fresh one —
// which is what a skipped rebuild has to equal. The rename also means a failed
// build leaves the previous lookup.db in place rather than half of a new one.
//
// clientLookups are the checked client-supplied lookups
// (checkClientSuppliedLookups), recorded in clientLookupsTable; nil for a
// workspace with none, which then gets no such table.
func packageLookupTables(tables []*rete.LookupTableNode, wsDir, dbPath, fingerprint, sqliteVersion string, clientLookups []ClientLookupRecord) error {
	buildPath := dbPath + ".building"
	for _, p := range []string{buildPath, buildPath + "-journal", buildPath + "-wal", buildPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("while removing %s: %v", p, err)
		}
	}
	if err := buildLookupDb(tables, wsDir, buildPath, fingerprint, sqliteVersion, clientLookups); err != nil {
		os.Remove(buildPath)
		return err
	}
	// A journal left beside the old file by a crash would be replayed into the
	// new one on its next open.
	for _, p := range []string{dbPath + "-journal", dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("while removing %s: %v", p, err)
		}
	}
	if err := os.Rename(buildPath, dbPath); err != nil {
		return fmt.Errorf("while moving the new lookup.db into place: %v", err)
	}
	return nil
}

func buildLookupDb(tables []*rete.LookupTableNode, wsDir, dbPath, fingerprint, sqliteVersion string, clientLookups []ClientLookupRecord) error {
	lookupDb, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("while opening lookup.db: %v", err)
	}
	defer lookupDb.Close()

	// For each lookup table, create the table in lookup.db
	for _, lookupTbl := range tables {
		log.Printf("Processing lookup table %s", lookupTbl.Name)
		createStmt := makeCreateStatement(lookupTbl)
		_, err = lookupDb.Exec(createStmt)
		if err != nil {
			log.Println("Create statement was:", createStmt)
			return fmt.Errorf("while creating lookup table %s: %v", lookupTbl.Name, err)
		}

		// Load the data file to memory
		switch {
		case len(lookupTbl.CsvFile) > 0:
			filePath := fmt.Sprintf("%s/%s", wsDir, lookupTbl.CsvFile)
			// Load the CSV file into memory
			fs, err := os.Open(filePath)
			if err != nil {
				return fmt.Errorf("while opening lookup table csv file %s: %v", filePath, err)
			}
			defer fs.Close()
			reader := csv.NewReader(fs)
			reader.LazyQuotesSpecial = true
			records, err := reader.ReadAll()
			if err != nil {
				return fmt.Errorf("while reading lookup table csv file %s: %v", filePath, err)
			}
			if len(records) < 1 {
				return fmt.Errorf("lookup table csv file %s is empty", filePath)
			}
			// First row is the header
			header := records[0]
			// Map header name to position
			headerPos := make(map[string]int)
			for i, colName := range header {
				headerPos[colName] = i
			}
			// Prepare the insert statement
			var buf strings.Builder
			buf.WriteString("INSERT INTO ")
			buf.WriteString(sqliteIdent(lookupTbl.Name))
			buf.WriteString(" VALUES ")
			outputRec := make([]string, len(lookupTbl.Columns)+2)
			var keyPos []int
			// Determine the position of the key columns
			for _, key := range lookupTbl.Key {
				if pos, exists := headerPos[key]; exists {
					keyPos = append(keyPos, pos)
				} else {
					return fmt.Errorf("key column %s not found in csv file %s for lookup table %s", key, filePath, lookupTbl.Name)
				}
			}
			// keep track of the rowid for each unique jets:key
			// rowid starts at 1
			rowIdByJetsKey := make(map[string]int)
			// A composite key's columns are joined with no separator, and the
			// engine computes the key it looks up the same way, so the format
			// cannot change under the lookup.db files already deployed. Two key
			// tuples joining to one jets:key would be served as one key, the
			// rows of both under it: refused here instead, naming both
			// (compositeKeyCollision).
			firstKeyByJetsKey := make(map[string]compositeKeyRow)
			// For each record, map the columns to the output record
			isFirst := true
			for irec, record := range records[1:] {
				if !isFirst {
					buf.WriteString(",\n")
				} else {
					buf.WriteString("\n")
				}
				isFirst = false

				// Prepare the output record
				// First column is __key__ is the rowid of each unique jets:key
				// Second column is "jets:key"
				// This may be a composite column, compute the "jets:key" value
				if len(keyPos) == 1 {
					outputRec[1] = quote(record[keyPos[0]])
				} else {
					var keyParts []string
					for _, kp := range keyPos {
						keyParts = append(keyParts, record[kp])
					}
					jetsKey := strings.Join(keyParts, "")
					if err := compositeKeyCollision(firstKeyByJetsKey, jetsKey, keyParts, irec+2); err != nil {
						return fmt.Errorf("lookup table %s, csv file %s: %v", lookupTbl.Name, filePath, err)
					}
					outputRec[1] = quote(jetsKey)
				}
				// Get the rowid for this jets:key
				if rid, exists := rowIdByJetsKey[outputRec[1]]; exists {
					// Existing jets:key, use the existing rowid
					outputRec[0] = strconv.Itoa(rid)
				} else {
					// New jets:key, assign a new rowid
					newRowId := len(rowIdByJetsKey) + 1
					rowIdByJetsKey[outputRec[1]] = newRowId
					outputRec[0] = strconv.Itoa(newRowId)
				}

				// Other columns
				for i, col := range lookupTbl.Columns {
					if pos, exists := headerPos[col.Name]; exists {
						// Convert the value to the appropriate type based on col.Type
						val := record[pos]
						switch col.Type {
						case "text", "string", "resource", "date", "datetime":
							outputRec[i+2] = quote(val)
						case "int", "int32", "int64", "uint", "long", "ulong", "double":
							// Written unquoted, so an empty cell used to leave a
							// bare ",," and stop the compile with a syntax error.
							// Empty or the text NULL is NULL, as for bool, and
							// anything that is not a number stops the compile,
							// naming where.
							v, err := numericLookupCell(val, col.Type)
							if err != nil {
								return fmt.Errorf("lookup table %s, csv file %s, row %d, column %s: %v",
									lookupTbl.Name, filePath, irec+2, col.Name, err)
							}
							outputRec[i+2] = v
						case "bool":
							// Empty or the text NULL is null (isNullCell), and
							// anything outside the accepted spellings stops the
							// compile, naming where.
							// The engine serves a NULL bool column as rdf null.
							b, err := rdf.ParseBool(val)
							switch {
							case isNullCell(val) || errors.Is(err, rdf.ErrNullBool):
								outputRec[i+2] = "NULL"
							case err != nil:
								return fmt.Errorf("lookup table %s, csv file %s, row %d, column %s: %v",
									lookupTbl.Name, filePath, irec+2, col.Name, err)
							case b:
								outputRec[i+2] = "1"
							default:
								outputRec[i+2] = "0"
							}
						default:
							outputRec[i+2] = quote(val) // Default to string
						}
					} else {
						outputRec[i+2] = "''" // Column not found, set to NULL
					}
				}
				buf.WriteString("(")
				buf.WriteString(strings.Join(outputRec, ","))
				buf.WriteString(")")

			}
			buf.WriteString(";\n")
			// Execute the insert statement, unless the file has a header and no
			// record: the table is then left empty. An INSERT with no row is a
			// syntax error, which used to stop the compile.
			if len(records) > 1 {
				_, err = lookupDb.Exec(buf.String())
				if err != nil {
					return fmt.Errorf("while inserting record into lookup table %s: %v", lookupTbl.Name, err)
				}
			}

			log.Printf("Inserted %d records into lookup table %s from csv file %s", len(records)-1, lookupTbl.Name, filePath)
		default:
			return fmt.Errorf("no data file specified or file type not supported for lookup table %s", lookupTbl.Name)
		}
	}
	// Which manifest entry pinned each client-supplied lookup, so a run can say
	// which version of a table answered (lookup_overlay_manifest.go).
	if len(clientLookups) > 0 {
		if err = writeClientLookupRecords(lookupDb, clientLookups); err != nil {
			return fmt.Errorf("while recording the client-supplied lookups: %v", err)
		}
	}
	// Last, so a file cut short is unlikely to carry it.
	if fingerprint != "" {
		if err = writeLookupDbFingerprint(lookupDb, fingerprint, sqliteVersion); err != nil {
			return fmt.Errorf("while recording the lookup.db fingerprint: %v", err)
		}
	}
	return lookupDb.Close()
}

// compositeKeyRow is the first row seen for a composite jets:key: its key
// columns and its line in the csv file.
type compositeKeyRow struct {
	parts []string
	line  int
}

// compositeKeyCollision records the key columns parts of the row at line, whose
// jets:key is jetsKey, and returns an error when an earlier row has the same
// jetsKey from different key columns: ["1","23"] and ["12","3"] both join to
// "123". Rows repeating a key, which a lookup returning several rows has, are
// not a collision.
func compositeKeyCollision(first map[string]compositeKeyRow, jetsKey string, parts []string, line int) error {
	prev, seen := first[jetsKey]
	if !seen {
		first[jetsKey] = compositeKeyRow{parts: parts, line: line}
		return nil
	}
	if slices.Equal(prev.parts, parts) {
		return nil
	}
	return fmt.Errorf("the composite key %s of row %d and the key %s of row %d both make the lookup key %q, "+
		"since the key columns are joined with no separator: the two would be one key; "+
		"change a value so that the joined keys differ",
		quoteParts(prev.parts), prev.line, quoteParts(parts), line, jetsKey)
}

// quoteParts writes key columns as a list of quoted strings, ["1","23"].
func quoteParts(parts []string) string {
	q := make([]string, len(parts))
	for i, p := range parts {
		q[i] = strconv.Quote(p)
	}
	return "[" + strings.Join(q, ",") + "]"
}

func quote(s string) string {
	if "NULL" == strings.ToUpper(s) {
		return "NULL"
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// sqliteIdent quotes name as an SQL identifier: in double quotes, with an
// embedded double quote doubled. Go's %q is not SQL quoting: it writes a
// backslash escape for a double quote, a backslash or a non-printable
// character, which SQLite reads as part of the name or as the end of it.
//
// For a name holding none of those, the two spell it the same, byte for byte.
// That is why moving the CREATE statements off %q needed no
// lookupDbFormatVersion bump, although their text is stored in lookup.db's
// sqlite_schema: on 2026-11-14 every lookup table and column name in four
// workspaces (52 tables, 172 columns) gave the same statements both ways.
func sqliteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func makeCreateStatement(lookupTbl *rete.LookupTableNode) string {
	var buf strings.Builder
	tbl := sqliteIdent(lookupTbl.Name)

	buf.WriteString("DROP TABLE IF EXISTS " + tbl + ";\n")
	buf.WriteString("CREATE TABLE " + tbl + " (\n")
	buf.WriteString("    __key__            INTEGER,\n")
	buf.WriteString("    \"jets:key\"         TEXT NOT NULL,\n")
	isFirst := true
	for _, col := range lookupTbl.Columns {
		if !isFirst {
			buf.WriteString(",\n")
		}
		isFirst = false
		// Convert jetrule type to sql type
		sqlType := convertJetruleType(col.Type)
		buf.WriteString("    " + sqliteIdent(col.Name) + " " + sqlType)
	}
	buf.WriteString(");\n")

	buf.WriteString("CREATE INDEX IF NOT EXISTS " + sqliteIdent(lookupTbl.Name+"_idx") + " ON " + tbl + " (\"jets:key\");\n")
	buf.WriteString("CREATE INDEX IF NOT EXISTS " + sqliteIdent(lookupTbl.Name+"_key_idx") + " ON " + tbl + " (__key__);\n")

	return buf.String()
}

// isNullCell reports whether a cell of a number or bool lookup column is null:
// empty or blank, or the text NULL in any case, trimmed. A text column reads
// NULL in any case as null too (quote), so a file that writes NULL for a
// missing value packages the same in every column; until 2026-12-10 the text
// NULL in a number or bool column stopped the compile, while an empty cell was
// null.
func isNullCell(val string) bool {
	s := strings.TrimSpace(val)
	return s == "" || strings.EqualFold(s, "NULL")
}

// numericLookupCell returns the SQL literal for a cell of an integer or double
// lookup column: NULL when the cell is null (isNullCell: empty, blank or the
// text NULL), which the engine serves as rdf null like any SQL NULL, else the
// number as written, once it parses.
// A value that does not parse is an error: it used to go into the insert as it
// was, where SQLite read it as an identifier, an expression or a syntax error.
// An integer is read as a 64-bit signed integer, SQLite's INTEGER, and a double
// must be finite, since SQLite has no literal for NaN or infinity.
func numericLookupCell(val, colType string) (string, error) {
	if isNullCell(val) {
		return "NULL", nil
	}
	s := strings.TrimSpace(val)
	if colType == "double" {
		// ParseFloat also reads hexadecimal and underscored forms, which
		// SQLite does not: the text is written into the insert as it is.
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || strings.ContainsAny(s, "xX_") {
			return "", fmt.Errorf("%q is not a finite number", val)
		}
		return s, nil
	}
	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		return "", fmt.Errorf("%q is not an integer", val)
	}
	return s, nil
}

func convertJetruleType(jrType string) string {
	switch jrType {
	case "text", "string", "resource", "date", "datetime":
		return "TEXT"
	case "int", "int64", "int32", "bool", "uint", "long", "ulong":
		return "INTEGER"
	case "double":
		return "REAL"
	default:
		log.Printf("WARNING convertJetruleType: Type not supported: %s", jrType)
		return "TEXT"
	}
}
