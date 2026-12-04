package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// Client-supplied lookups (lookup_overlay_manifest.go): a workspace declares
// lookups whose files the client's workspace supplies and pins in
// lookups/manifest.yaml.

const (
	codesCsv = "CODE,DESCRIPTION\nZZ001,first code\nZZ002,second code\nZZ003,\"third, quoted\"\n"
	ratesCsv = "CODE,RATE\nZZ001,1.5\nZZ002,2.25\n"
)

// clientLookupTables declares two client-supplied lookups and an ordinary one.
func clientLookupTables() []*rete.LookupTableNode {
	return []*rete.LookupTableNode{
		{
			Name:           "example:CodeLookup",
			CsvFile:        "lookups/example_codes/codes.csv",
			ClientSupplied: "example_codes",
			Key:            []string{"CODE"},
			Columns:        []rete.LookupTableColumn{{Name: "DESCRIPTION", Type: "text"}},
		},
		{
			Name:           "example:RateLookup",
			CsvFile:        "lookups/example_rates/rates.csv",
			ClientSupplied: "example_rates",
			Key:            []string{"CODE"},
			Columns:        []rete.LookupTableColumn{{Name: "RATE", Type: "double"}},
		},
		{
			Name:    "example:OrdinaryLookup",
			CsvFile: "lookups/ordinary.csv",
			Key:     []string{"CODE"},
			Columns: []rete.LookupTableColumn{{Name: "NAME", Type: "text"}},
		},
	}
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// overlayEntryYaml is one manifest entry; a field set to "-" is left out.
type overlayEntryYaml struct {
	id, standin, version, retrieved, sha, rows string
	extra                                      string
}

func (e overlayEntryYaml) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "  - id: %s\n", e.id)
	for _, kv := range [][2]string{{"standin", e.standin}, {"version", e.version}, {"retrieved", e.retrieved}, {"sha256", e.sha}, {"row_count", e.rows}} {
		if kv[1] != "-" {
			fmt.Fprintf(&b, "    %s: %s\n", kv[0], kv[1])
		}
	}
	b.WriteString(e.extra)
	return b.String()
}

func codesEntry() overlayEntryYaml {
	return overlayEntryYaml{id: "example_codes", standin: "true", version: `"synthetic-1"`, retrieved: "2026-12-01", sha: sha256Hex(codesCsv), rows: "3"}
}

func ratesEntry() overlayEntryYaml {
	return overlayEntryYaml{id: "example_rates", standin: "false", version: `"2027.1"`, retrieved: "2026-11-30", sha: sha256Hex(ratesCsv), rows: "2",
		extra: "    source_url: https://example.org/rates\n"}
}

func writeManifest(t *testing.T, wsDir string, entries ...overlayEntryYaml) {
	t.Helper()
	var b strings.Builder
	b.WriteString("# The client's lookup overlay manifest.\noverlay_version: 1\ndescription: test\ntables:\n")
	for _, e := range entries {
		b.WriteString(e.String())
	}
	writeFile(t, wsDir, lookupOverlayManifestPath, b.String())
}

// clientFixture is a workspace supplying both client lookups, pinned.
func clientFixture(t *testing.T) string {
	t.Helper()
	wsDir := t.TempDir()
	writeFile(t, wsDir, "lookups/example_codes/codes.csv", codesCsv)
	writeFile(t, wsDir, "lookups/example_rates/rates.csv", ratesCsv)
	writeFile(t, wsDir, "lookups/ordinary.csv", "CODE,NAME\nA,alpha\n")
	writeManifest(t, wsDir, codesEntry(), ratesEntry())
	return wsDir
}

func ensureErr(t *testing.T, tables []*rete.LookupTableNode, wsDir string) *ClientLookupError {
	t.Helper()
	_, err := ensureLookupDb(tables, wsDir, filepath.Join(wsDir, "lookup.db"))
	if err == nil {
		t.Fatal("the compile must refuse")
	}
	var cerr *ClientLookupError
	if !errors.As(err, &cerr) {
		t.Fatalf("want a *ClientLookupError, got %T: %v", err, err)
	}
	if _, statErr := os.Stat(filepath.Join(wsDir, "lookup.db")); statErr == nil {
		t.Errorf("a refused compile must not write lookup.db")
	}
	return cerr
}

func assertContains(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in:\n%s", w, s)
		}
	}
}

func readClientLookupRecords(t *testing.T, dbPath string) []ClientLookupRecord {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT lookup_name, manifest_id, csv_file, standin, version, retrieved, sha256, row_count, source_url
FROM "__jets_client_lookups__" ORDER BY lookup_name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var recs []ClientLookupRecord
	for rows.Next() {
		var r ClientLookupRecord
		var standin int
		var url sql.NullString
		if err := rows.Scan(&r.LookupName, &r.ManifestID, &r.CsvFile, &standin, &r.Version, &r.Retrieved, &r.Sha256, &r.RowCount, &url); err != nil {
			t.Fatal(err)
		}
		r.Standin = standin == 1
		r.SourceURL = url.String
		recs = append(recs, r)
	}
	return recs
}

func TestClientLookupsCompileWhenSuppliedAndPinned(t *testing.T) {
	wsDir := clientFixture(t)
	// An entry no lookup names is noted, not refused: the manifest may be
	// shared with other tools reading the same files.
	other := overlayEntryYaml{id: "other_table", standin: "false", version: `"1"`, retrieved: "2026-01-01", sha: sha256Hex("x"), rows: "0"}
	writeManifest(t, wsDir, codesEntry(), ratesEntry(), other)
	res := ensure(t, clientLookupTables(), wsDir)
	if !res.Rebuilt {
		t.Fatalf("first build must rebuild: %+v", res)
	}
	assertContains(t, res.String(),
		"2 client-supplied lookup(s) checked against lookups/manifest.yaml, 1 of them stand-ins",
		"pins entries no client-supplied lookup names, not checked or recorded: other_table")

	dbPath := filepath.Join(wsDir, "lookup.db")
	got := readClientLookupRecords(t, dbPath)
	want := []ClientLookupRecord{
		{LookupName: "example:CodeLookup", ManifestID: "example_codes", CsvFile: "lookups/example_codes/codes.csv",
			Standin: true, Version: "synthetic-1", Retrieved: "2026-12-01", Sha256: sha256Hex(codesCsv), RowCount: 3},
		{LookupName: "example:RateLookup", ManifestID: "example_rates", CsvFile: "lookups/example_rates/rates.csv",
			Standin: false, Version: "2027.1", Retrieved: "2026-11-30", Sha256: sha256Hex(ratesCsv), RowCount: 2,
			SourceURL: "https://example.org/rates"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("recorded entries:\n got %+v\nwant %+v", got, want)
	}
	// The lookups themselves are packaged as any other.
	names := tableNames(t, dbPath)
	for _, n := range []string{"example:CodeLookup", "example:RateLookup", "example:OrdinaryLookup", clientLookupsTable} {
		if !slices.Contains(names, n) {
			t.Errorf("lookup.db has no table %s: %v", n, names)
		}
	}
	// Unchanged inputs skip the rebuild, and the records stay.
	if res := ensure(t, clientLookupTables(), wsDir); res.Rebuilt {
		t.Errorf("unchanged inputs must skip: %+v", res)
	}
	if got := readClientLookupRecords(t, dbPath); len(got) != 2 {
		t.Errorf("records after a skipped build: %+v", got)
	}
}

func TestClientLookupsManifestChangeRebuilds(t *testing.T) {
	wsDir := clientFixture(t)
	ensure(t, clientLookupTables(), wsDir)
	// The file is unchanged; only what the manifest says about it changed.
	e := codesEntry()
	e.standin, e.version = "false", `"2027.2"`
	writeManifest(t, wsDir, e, ratesEntry())
	if res := ensure(t, clientLookupTables(), wsDir); !res.Rebuilt {
		t.Fatalf("a changed manifest entry must rebuild: %+v", res)
	}
	got := readClientLookupRecords(t, filepath.Join(wsDir, "lookup.db"))
	if got[0].Standin || got[0].Version != "2027.2" {
		t.Errorf("record not updated: %+v", got[0])
	}
	// A comment in the manifest is not an input: it does not rebuild.
	writeManifest(t, wsDir, e, ratesEntry())
	raw := readBytes(t, filepath.Join(wsDir, lookupOverlayManifestPath))
	writeFile(t, wsDir, lookupOverlayManifestPath, "# reviewed\n"+string(raw))
	if res := ensure(t, clientLookupTables(), wsDir); res.Rebuilt {
		t.Errorf("a comment must not rebuild: %+v", res)
	}
}

func TestClientLookupsAbsentAreAllNamed(t *testing.T) {
	wsDir := t.TempDir()
	writeFile(t, wsDir, "lookups/ordinary.csv", "CODE,NAME\nA,alpha\n")
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	if got := cerr.Absent(); !slices.Equal(got, []string{"example:CodeLookup", "example:RateLookup"}) {
		t.Errorf("absent lookups: %v", got)
	}
	msg := cerr.Error()
	assertContains(t, msg,
		"client-supplied lookups refused, 2 problem(s)",
		"looked for at "+filepath.Join(wsDir, lookupOverlayManifestPath),
		`lookup example:CodeLookup, manifest entry "example_codes": the file is absent: lookups/example_codes/codes.csv, looked for at `+filepath.Join(wsDir, "lookups/example_codes/codes.csv"),
		`lookup example:RateLookup, manifest entry "example_rates": the file is absent: lookups/example_rates/rates.csv, looked for at `+filepath.Join(wsDir, "lookups/example_rates/rates.csv"),
		"expected in lookups/manifest.yaml:",
		"- id: example_codes",
		"- id: example_rates",
		"standin: <true for a fabricated stand-in, false for the real table>",
		"sha256: <SHA-256 of the file>",
		"never skipped or replaced by a stand-in")

	// With the manifest present and its entries there, the files are still
	// named, and no entry is asked for.
	writeManifest(t, wsDir, codesEntry(), ratesEntry())
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	if got := cerr.Absent(); len(got) != 2 {
		t.Errorf("absent lookups with a manifest: %v", got)
	}
	if strings.Contains(cerr.Error(), "expected in") {
		t.Errorf("an entry already there must not be asked for:\n%s", cerr.Error())
	}
}

func TestClientLookupsDigestMismatchIsRefused(t *testing.T) {
	wsDir := clientFixture(t)
	// Same row count, different bytes.
	writeFile(t, wsDir, "lookups/example_rates/rates.csv", "CODE,RATE\nZZ001,1.5\nZZ002,9.99\n")
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	if len(cerr.Problems) != 1 || cerr.Problems[0].Lookup != "example:RateLookup" {
		t.Fatalf("want one problem naming example:RateLookup: %+v", cerr.Problems)
	}
	assertContains(t, cerr.Error(), "lookups/example_rates/rates.csv does not match its entry: sha256 is", sha256Hex(ratesCsv)+" in the manifest")
}

func TestClientLookupsRowCountMismatchIsRefused(t *testing.T) {
	wsDir := clientFixture(t)
	e := codesEntry()
	e.rows = "4"
	writeManifest(t, wsDir, e, ratesEntry())
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	if len(cerr.Problems) != 1 || cerr.Problems[0].Lookup != "example:CodeLookup" {
		t.Fatalf("want one problem naming example:CodeLookup: %+v", cerr.Problems)
	}
	assertContains(t, cerr.Error(), "3 rows on disk, row_count 4 in the manifest")
}

func TestClientLookupsSuppliedFileWithoutEntryIsRefused(t *testing.T) {
	wsDir := clientFixture(t)
	writeManifest(t, wsDir, codesEntry())
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	if len(cerr.Problems) != 1 || cerr.Problems[0].Lookup != "example:RateLookup" {
		t.Fatalf("want one problem naming example:RateLookup: %+v", cerr.Problems)
	}
	// The expected entry carries what the compile measured.
	assertContains(t, cerr.Error(), "is supplied but lookups/manifest.yaml has no entry for it",
		"- id: example_rates", "sha256: "+sha256Hex(ratesCsv), "row_count: 2")

	// No manifest at all: every supplied file is refused.
	if err := os.Remove(filepath.Join(wsDir, lookupOverlayManifestPath)); err != nil {
		t.Fatal(err)
	}
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	if len(cerr.Problems) != 2 {
		t.Fatalf("want both lookups refused: %+v", cerr.Problems)
	}
	assertContains(t, cerr.Error(), "is supplied but there is no lookups/manifest.yaml to pin it")
}

func TestClientLookupsStandinIsRequired(t *testing.T) {
	wsDir := clientFixture(t)
	e := codesEntry()
	e.standin = "-"
	writeManifest(t, wsDir, e, ratesEntry())
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	if len(cerr.Problems) != 1 || cerr.Problems[0].Entry != "example_codes" {
		t.Fatalf("want one problem naming the entry: %+v", cerr.Problems)
	}
	assertContains(t, cerr.Error(), `entry "example_codes": does not declare standin`, "there is no default")

	// An entry no lookup names is held to the format too.
	other := overlayEntryYaml{id: "other_table", standin: "-", version: "-", retrieved: "-", sha: "-", rows: "-"}
	writeManifest(t, wsDir, codesEntry(), ratesEntry(), other)
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(), `entry "other_table": does not declare standin`)

	e.standin = "yes"
	writeManifest(t, wsDir, e, ratesEntry())
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(), `standin is "yes"; it must be true or false`)
}

func TestClientLookupsUnpinnedEntryIsRefused(t *testing.T) {
	wsDir := clientFixture(t)
	e := codesEntry()
	e.version, e.sha = "null", "-"
	writeManifest(t, wsDir, e, ratesEntry())
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(), "the entry does not pin lookups/example_codes/codes.csv: version, sha256 missing or null",
		"sha256: "+sha256Hex(codesCsv), "standin: true")
}

func TestClientLookupsManifestFormat(t *testing.T) {
	wsDir := clientFixture(t)
	e := codesEntry()
	e.extra = "    licence: public\n"
	dup := ratesEntry()
	r := ratesEntry()
	r.retrieved, r.sha = "2026-13-01", "ABC"
	writeFile(t, wsDir, lookupOverlayManifestPath, "overlay_version: 2\nlicence: x\ntables:\n"+e.String()+r.String()+dup.String())
	cerr := ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(),
		`overlay_version is "2"; the only version is 1`,
		`has the key "licence", which is not one of`,
		`entry "example_codes": has the key "licence": an entry pins a table`,
		`entry "example_rates": retrieved is "2026-13-01", which is not a date`,
		`entry "example_rates": sha256 is "ABC"`,
		`entry "example_rates": is pinned more than once`)

	writeFile(t, wsDir, lookupOverlayManifestPath, "tables:\n  - id: example_codes\n    id: example_codes\n    standin: true\n")
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(), `declares the key "id" more than once`)

	writeFile(t, wsDir, lookupOverlayManifestPath, "tables: [unclosed\n")
	cerr = ensureErr(t, clientLookupTables(), wsDir)
	assertContains(t, cerr.Error(), "lookups/manifest.yaml: is not valid YAML")
}

func TestClientLookupsDeclarationIsChecked(t *testing.T) {
	wsDir := clientFixture(t)
	tables := clientLookupTables()
	tables[0].CsvFile = "data/codes.csv"
	tables[1].ClientSupplied = "Example-Rates"
	cerr := ensureErr(t, tables, wsDir)
	assertContains(t, cerr.Error(),
		`lookup example:CodeLookup, manifest entry "example_codes": $csv_file "data/codes.csv" is not under lookups/`,
		`lookup example:RateLookup, manifest entry "Example-Rates": $client_supplied is not a manifest entry id`)
}

// A workspace declaring no client-supplied lookup builds as it did: the
// manifest is not read, even when one is there and is not valid, no table is
// added, and the fingerprint is the one it always was.
func TestOrdinaryWorkspaceIgnoresTheManifest(t *testing.T) {
	wsDir, tables := lookupFixture(t)
	writeFile(t, wsDir, lookupOverlayManifestPath, "not: [valid\n")
	res := ensure(t, tables, wsDir)
	if len(res.Notes) != 0 {
		t.Errorf("no notes expected: %v", res.Notes)
	}
	names := tableNames(t, filepath.Join(wsDir, "lookup.db"))
	if slices.Contains(names, clientLookupsTable) {
		t.Errorf("an ordinary workspace must not get %s: %v", clientLookupsTable, names)
	}
	v, err := sqliteLibraryVersion()
	if err != nil {
		t.Fatal(err)
	}
	want, err := lookupDbFingerprint(uniqueLookupTables(tables), wsDir, v)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fingerprint != want {
		t.Errorf("fingerprint changed for an ordinary workspace")
	}
}
