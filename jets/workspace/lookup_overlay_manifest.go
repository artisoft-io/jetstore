package workspace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/csv"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"go.yaml.in/yaml/v3"
)

// Client-supplied lookups and the lookup overlay manifest.
//
// **A workspace may declare a lookup whose file it does not ship.** A reference
// workspace, installed into several client workspaces, names the table and its
// columns; each client's own workspace holds the file. The declaration says so
// with $client_supplied, naming the file's entry in the overlay manifest:
//
//	lookup_table example:CodeLookup {
//	  $csv_file = "lookups/example_codes/codes.csv",
//	  $client_supplied = "example_codes",
//	  $key = ["CODE"],
//	  $columns = ["DESCRIPTION" as text]
//	};
//
// **The lookup overlay manifest is lookups/manifest.yaml in the client's
// workspace.** It pins each supplied file: which release it is, when it was
// retrieved, its SHA-256 and its row count (records after the header), and
// whether it is a fabricated stand-in rather than the real table:
//
//	overlay_version: 1
//	tables:
//	  - id: example_codes
//	    standin: false
//	    version: "2027.1"
//	    retrieved: 2027-01-04
//	    sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
//	    row_count: 11482
//	    source_url: https://example.org/codes   # optional
//
// **What the compile does with them** (checkClientSuppliedLookups):
//
//   - every client-supplied lookup is checked before lookup.db is built, and
//     every problem is reported in one error naming the lookup, the path looked
//     in and the manifest entry expected — where an absent file used to stop the
//     compile at the first one, with an os.Open error;
//   - a supplied file must have an entry, and the entry must pin it (version,
//     retrieved, sha256, row_count), and the file's digest and row count must
//     match it;
//   - the entries are recorded in lookup.db, in clientLookupsTable, so that a
//     run can say which version of a table answered.
//
// **A stand-in is the workspace's declaration, never a fallback.** `standin` is
// required in every entry, with no default; JetStore records it and never
// substitutes a stand-in, or anything else, for an absent file. Whatever
// convention marks a stand-in's rows (a reserved code range, say) is the
// reference workspace's to test, not the packager's to enforce.
//
// **A workspace with no client-supplied lookup never reads the manifest**, so
// one without $client_supplied builds exactly as before, byte for byte: no
// table is added to lookup.db and nothing is added to its fingerprint.

// lookupOverlayManifestPath is the overlay manifest, relative to the
// workspace root.
const lookupOverlayManifestPath = "lookups/manifest.yaml"

// clientLookupsTable is the lookup.db table recording the manifest entry of
// every client-supplied lookup the file was built from, one row per lookup.
// The double underscores keep it out of the namespace of lookup names, as for
// lookupDbMetaTable.
const clientLookupsTable = "__jets_client_lookups__"

// overlayEntryID is the form of a manifest entry id.
var overlayEntryID = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var overlaySha256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// The keys an overlay manifest and its entries may carry; anything else is
// refused by name. An entry pins a table and declares whether it is a stand-in;
// it never redefines one.
var (
	overlayTopKeys   = []string{"overlay_version", "description", "tables"}
	overlayEntryKeys = []string{"id", "standin", "version", "retrieved", "sha256", "row_count", "source_url"}
)

// ClientLookupRecord is one client-supplied lookup as lookup.db records it: the
// lookup, the file it was built from, and the manifest entry that pinned it.
type ClientLookupRecord struct {
	LookupName string `json:"lookup_name"`
	ManifestID string `json:"manifest_id"`
	CsvFile    string `json:"csv_file"`
	Standin    bool   `json:"standin"`
	Version    string `json:"version"`
	Retrieved  string `json:"retrieved"`
	Sha256     string `json:"sha256"`
	RowCount   int64  `json:"row_count"`
	SourceURL  string `json:"source_url,omitempty"`
}

// ClientLookupProblem is one reason the compile refuses its client-supplied
// lookups. Lookup is empty for a problem with the manifest itself.
type ClientLookupProblem struct {
	Lookup   string
	Entry    string
	Problem  string
	Expected string // the manifest entry expected, rendered as YAML, when one is owed
}

// ClientLookupError refuses the compile, naming every problem at once.
type ClientLookupError struct {
	ManifestPath string // where the manifest was looked for
	Problems     []ClientLookupProblem
}

func (e *ClientLookupError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "client-supplied lookups refused, %d problem(s); lookup overlay manifest %s, looked for at %s:\n",
		len(e.Problems), lookupOverlayManifestPath, e.ManifestPath)
	for _, p := range e.Problems {
		switch {
		case p.Lookup != "" && p.Entry != "":
			fmt.Fprintf(&b, "  - lookup %s, manifest entry %q: %s\n", p.Lookup, p.Entry, p.Problem)
		case p.Lookup != "":
			fmt.Fprintf(&b, "  - lookup %s: %s\n", p.Lookup, p.Problem)
		case p.Entry != "":
			fmt.Fprintf(&b, "  - %s, entry %q: %s\n", lookupOverlayManifestPath, p.Entry, p.Problem)
		default:
			fmt.Fprintf(&b, "  - %s: %s\n", lookupOverlayManifestPath, p.Problem)
		}
		if p.Expected != "" {
			fmt.Fprintf(&b, "    expected in %s:\n", lookupOverlayManifestPath)
			for _, line := range strings.Split(strings.TrimRight(p.Expected, "\n"), "\n") {
				b.WriteString("      " + line + "\n")
			}
		}
	}
	b.WriteString("A client-supplied lookup is never skipped or replaced by a stand-in: the client's workspace " +
		"supplies each file and pins it in " + lookupOverlayManifestPath + ".")
	return b.String()
}

// Absent names the lookups refused because their file is absent.
func (e *ClientLookupError) Absent() []string {
	var names []string
	for _, p := range e.Problems {
		if strings.HasPrefix(p.Problem, absentProblem) {
			names = append(names, p.Lookup)
		}
	}
	return names
}

const absentProblem = "the file is absent"

// overlayEntry is one entry of the manifest as read. A nil field was absent or
// null.
type overlayEntry struct {
	ID        string
	Standin   *bool
	Version   *string
	Retrieved *string
	Sha256    *string
	RowCount  *int64
	SourceURL *string
	valid     bool
}

// lookupOverlayManifest is the manifest as read: its valid entries by id and
// the problems found reading it.
type lookupOverlayManifest struct {
	entries  map[string]*overlayEntry
	order    []string
	problems []ClientLookupProblem
	readable bool // false when the file could not be read or parsed at all
}

// readLookupOverlayManifest reads and validates the manifest at absPath. It
// returns fs.ErrNotExist when there is none; every other problem is collected
// in the result rather than returned, so it can be reported with the rest.
func readLookupOverlayManifest(absPath string) (*lookupOverlayManifest, error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return &lookupOverlayManifest{problems: []ClientLookupProblem{{Problem: fmt.Sprintf("cannot be read: %v", err)}}}, nil
	}
	m := &lookupOverlayManifest{entries: map[string]*overlayEntry{}}
	fail := func(entry, format string, args ...any) {
		m.problems = append(m.problems, ClientLookupProblem{Entry: entry, Problem: fmt.Sprintf(format, args...)})
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		fail("", "is not valid YAML: %v", err)
		return m, nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		fail("", "does not contain a mapping")
		return m, nil
	}
	m.readable = true
	top, dups := mappingFields(doc.Content[0])
	for _, k := range dups {
		fail("", "declares the key %q more than once", k)
	}
	for k := range top {
		if !contains(overlayTopKeys, k) {
			fail("", "has the key %q, which is not one of %s", k, strings.Join(overlayTopKeys, ", "))
		}
	}
	if n, ok := top["overlay_version"]; ok {
		var v int
		if n.Tag != "!!int" || n.Decode(&v) != nil || v != 1 {
			fail("", "overlay_version is %q; the only version is 1", n.Value)
		}
	}
	tables, ok := top["tables"]
	if !ok || tables.Tag == "!!null" {
		return m, nil
	}
	if tables.Kind != yaml.SequenceNode {
		fail("", "tables is not a list")
		return m, nil
	}
	seen := map[string]int{}
	for i, item := range tables.Content {
		e := readOverlayEntry(item, i, fail)
		if e == nil {
			continue
		}
		seen[e.ID]++
		if seen[e.ID] == 2 {
			fail(e.ID, "is pinned more than once")
		}
		if seen[e.ID] > 1 {
			m.entries[e.ID].valid = false
			continue
		}
		m.entries[e.ID] = e
		m.order = append(m.order, e.ID)
	}
	return m, nil
}

// readOverlayEntry reads entry i of tables. It returns nil when the entry has
// no usable id; an entry with an id and a problem is returned not valid, so a
// lookup naming it is not reported a second time as having no entry.
func readOverlayEntry(item *yaml.Node, i int, fail func(entry, format string, args ...any)) *overlayEntry {
	if item.Kind != yaml.MappingNode {
		fail("", "tables[%d] is not a mapping", i)
		return nil
	}
	fields, dups := mappingFields(item)
	idNode, ok := fields["id"]
	if !ok || idNode.Kind != yaml.ScalarNode || idNode.Tag != "!!str" || !overlayEntryID.MatchString(idNode.Value) {
		id := ""
		if ok {
			id = idNode.Value
		}
		fail("", "tables[%d] has id %q, which is not a lowercase letter followed by lowercase letters, digits and underscores", i, id)
		return nil
	}
	e := &overlayEntry{ID: idNode.Value, valid: true}
	bad := func(format string, args ...any) {
		e.valid = false
		fail(e.ID, format, args...)
	}
	for _, k := range dups {
		bad("declares the key %q more than once", k)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !contains(overlayEntryKeys, k) {
			bad("has the key %q: an entry pins a table (%s) and declares standin, and never redefines one",
				k, strings.Join(overlayEntryKeys[2:], ", "))
		}
	}
	// standin: required, no default. A permissive default is the silent failure:
	// a fabricated table recorded as the real release.
	if n, ok := fields["standin"]; !ok {
		bad("does not declare standin; every entry declares it, true for a fabricated stand-in and false for the real table, and there is no default")
	} else {
		var v bool
		if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(&v) != nil {
			bad("standin is %q; it must be true or false", n.Value)
		} else {
			e.Standin = &v
		}
	}
	str := func(key string) (*string, *yaml.Node) {
		n, ok := fields[key]
		if !ok || n.Tag == "!!null" {
			return nil, nil
		}
		v := n.Value
		return &v, n
	}
	if v, n := str("version"); n != nil {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
			bad("version is %q, which is not a string; quote it", n.Value)
		} else {
			e.Version = v
		}
	}
	if v, n := str("retrieved"); n != nil {
		if _, err := time.Parse(time.DateOnly, n.Value); n.Kind != yaml.ScalarNode || err != nil {
			bad("retrieved is %q, which is not a date (YYYY-MM-DD)", n.Value)
		} else {
			e.Retrieved = v
		}
	}
	if v, n := str("sha256"); n != nil {
		if n.Kind != yaml.ScalarNode || !overlaySha256.MatchString(n.Value) {
			bad("sha256 is %q, which is not a lowercase hex SHA-256 digest", n.Value)
		} else {
			e.Sha256 = v
		}
	}
	if _, n := str("row_count"); n != nil {
		var v int64
		if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&v) != nil || v < 0 {
			bad("row_count is %q, which is not a count", n.Value)
		} else {
			e.RowCount = &v
		}
	}
	if v, n := str("source_url"); n != nil {
		if n.Kind != yaml.ScalarNode || !strings.HasPrefix(n.Value, "https://") {
			bad("source_url is %q, which is not an https URL", n.Value)
		} else {
			e.SourceURL = v
		}
	}
	return e
}

// mappingFields returns a mapping node's values by key, and the keys it
// declares more than once: a second entry for one key would otherwise silently
// replace the first.
func mappingFields(n *yaml.Node) (map[string]*yaml.Node, []string) {
	fields := make(map[string]*yaml.Node, len(n.Content)/2)
	var dups []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i].Value
		if _, ok := fields[k]; ok {
			dups = append(dups, k)
			continue
		}
		fields[k] = n.Content[i+1]
	}
	return fields, dups
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// clientLookupFile is what the compile measured of a supplied file.
type clientLookupFile struct {
	sha256   string
	rowCount int64
}

// measureClientLookupFile returns the file's SHA-256 and its row count: the
// records the lookup packager reads from it, after the header.
func measureClientLookupFile(absPath string) (clientLookupFile, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return clientLookupFile{}, err
	}
	defer f.Close()
	h := sha256.New()
	reader := csv.NewReader(io.TeeReader(f, h))
	reader.LazyQuotesSpecial = true
	reader.ReuseRecord = true
	var records int64
	var readErr error
	for {
		_, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			readErr = err
			break
		}
		records++
	}
	// The reader may stop before the end of the file; the digest is of all of it.
	if _, err := io.Copy(h, f); err != nil {
		return clientLookupFile{}, err
	}
	m := clientLookupFile{sha256: hex.EncodeToString(h.Sum(nil))}
	if readErr != nil {
		return m, fmt.Errorf("cannot be read as csv: %v", readErr)
	}
	if records > 0 {
		m.rowCount = records - 1
	}
	return m, nil
}

// expectedOverlayEntry renders the manifest entry a lookup is owed. Values the
// compile could measure are filled in; the rest are placeholders.
func expectedOverlayEntry(id string, measured *clientLookupFile, have *overlayEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- id: %s\n", id)
	if have != nil && have.Standin != nil {
		fmt.Fprintf(&b, "  standin: %t\n", *have.Standin)
	} else {
		b.WriteString("  standin: <true for a fabricated stand-in, false for the real table>\n")
	}
	if have != nil && have.Version != nil {
		fmt.Fprintf(&b, "  version: %q\n", *have.Version)
	} else {
		b.WriteString("  version: \"<the release supplied>\"\n")
	}
	if have != nil && have.Retrieved != nil {
		fmt.Fprintf(&b, "  retrieved: %s\n", *have.Retrieved)
	} else {
		b.WriteString("  retrieved: <YYYY-MM-DD>\n")
	}
	if measured != nil {
		fmt.Fprintf(&b, "  sha256: %s\n", measured.sha256)
		fmt.Fprintf(&b, "  row_count: %d\n", measured.rowCount)
	} else {
		b.WriteString("  sha256: <SHA-256 of the file>\n")
		b.WriteString("  row_count: <records after the header>\n")
	}
	return b.String()
}

// clientLookupPathProblem says what is wrong with a client-supplied lookup's
// $csv_file, or "" when nothing is. The file sits under lookups/, beside the
// manifest that pins it, inside the workspace.
func clientLookupPathProblem(csvFile string) string {
	clean := path.Clean(csvFile)
	switch {
	case csvFile == "" || filepath.IsAbs(csvFile) || clean != csvFile:
		return fmt.Sprintf("$csv_file %q is not a clean path relative to the workspace", csvFile)
	case !strings.HasPrefix(clean, "lookups/"):
		return fmt.Sprintf("$csv_file %q is not under lookups/, where the client's workspace supplies it beside %s",
			csvFile, lookupOverlayManifestPath)
	case clean == lookupOverlayManifestPath:
		return fmt.Sprintf("$csv_file %q is the overlay manifest itself", csvFile)
	}
	return ""
}

// checkClientSuppliedLookups checks every client-supplied lookup in tables
// (already deduplicated) against the files in wsDir and the overlay manifest,
// and returns the records lookup.db keeps of them, sorted by lookup name, and
// notes for the compile log. It returns a *ClientLookupError naming every
// problem, or nothing at all when tables declare no client-supplied lookup,
// in which case the manifest is not read.
func checkClientSuppliedLookups(tables []*rete.LookupTableNode, wsDir string) ([]ClientLookupRecord, []string, error) {
	var supplied []*rete.LookupTableNode
	for _, tbl := range tables {
		if tbl.ClientSupplied != "" {
			supplied = append(supplied, tbl)
		}
	}
	if len(supplied) == 0 {
		return nil, nil, nil
	}
	manifestAbs := filepath.Join(wsDir, lookupOverlayManifestPath)
	cerr := &ClientLookupError{ManifestPath: manifestAbs}
	manifest, err := readLookupOverlayManifest(manifestAbs)
	manifestAbsent := errors.Is(err, fs.ErrNotExist)
	if err != nil && !manifestAbsent {
		return nil, nil, err
	}
	if manifest != nil {
		cerr.Problems = append(cerr.Problems, manifest.problems...)
	}

	fileOfEntry := map[string]string{}
	usedEntries := map[string]bool{}
	var records []ClientLookupRecord
	for _, tbl := range supplied {
		id := tbl.ClientSupplied
		problem := func(p, expected string) {
			cerr.Problems = append(cerr.Problems, ClientLookupProblem{Lookup: tbl.Name, Entry: id, Problem: p, Expected: expected})
		}
		if !overlayEntryID.MatchString(id) {
			problem("$client_supplied is not a manifest entry id: a lowercase letter followed by lowercase letters, digits and underscores", "")
			continue
		}
		if p := clientLookupPathProblem(tbl.CsvFile); p != "" {
			problem(p, "")
			continue
		}
		usedEntries[id] = true
		if other, ok := fileOfEntry[id]; ok && other != tbl.CsvFile {
			problem(fmt.Sprintf("names the entry that pins %s, but reads %s: one entry pins one file", other, tbl.CsvFile), "")
			continue
		}
		fileOfEntry[id] = tbl.CsvFile

		var entry *overlayEntry
		if manifest != nil {
			entry = manifest.entries[id]
		}
		fileAbs := filepath.Join(wsDir, tbl.CsvFile)
		measured, err := measureClientLookupFile(fileAbs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// The entry is expected too, unless it is already there.
			expected := ""
			if entry == nil {
				expected = expectedOverlayEntry(id, nil, nil)
			}
			problem(fmt.Sprintf("%s: %s, looked for at %s; the client's workspace supplies it", absentProblem, tbl.CsvFile, fileAbs), expected)
			continue
		case err != nil && measured.sha256 == "":
			problem(fmt.Sprintf("%s cannot be read: %v", tbl.CsvFile, err), "")
			continue
		case err != nil:
			problem(fmt.Sprintf("%s %v", tbl.CsvFile, err), "")
			continue
		}
		switch {
		case manifestAbsent:
			problem(fmt.Sprintf("%s is supplied but there is no %s to pin it", tbl.CsvFile, lookupOverlayManifestPath),
				expectedOverlayEntry(id, &measured, nil))
			continue
		case !manifest.readable:
			// Reported once, as a problem with the manifest.
			continue
		case entry == nil:
			problem(fmt.Sprintf("%s is supplied but %s has no entry for it", tbl.CsvFile, lookupOverlayManifestPath),
				expectedOverlayEntry(id, &measured, nil))
			continue
		case !entry.valid:
			// Reported with the entry.
			continue
		}
		var unpinned []string
		if entry.Version == nil {
			unpinned = append(unpinned, "version")
		}
		if entry.Retrieved == nil {
			unpinned = append(unpinned, "retrieved")
		}
		if entry.Sha256 == nil {
			unpinned = append(unpinned, "sha256")
		}
		if entry.RowCount == nil {
			unpinned = append(unpinned, "row_count")
		}
		if len(unpinned) > 0 {
			problem(fmt.Sprintf("the entry does not pin %s: %s missing or null", tbl.CsvFile, strings.Join(unpinned, ", ")),
				expectedOverlayEntry(id, &measured, entry))
			continue
		}
		mismatch := false
		if *entry.Sha256 != measured.sha256 {
			problem(fmt.Sprintf("%s does not match its entry: sha256 is %s on disk, %s in the manifest",
				tbl.CsvFile, measured.sha256, *entry.Sha256), "")
			mismatch = true
		}
		if *entry.RowCount != measured.rowCount {
			problem(fmt.Sprintf("%s does not match its entry: %d rows on disk, row_count %d in the manifest",
				tbl.CsvFile, measured.rowCount, *entry.RowCount), "")
			mismatch = true
		}
		if mismatch {
			continue
		}
		rec := ClientLookupRecord{
			LookupName: tbl.Name,
			ManifestID: id,
			CsvFile:    tbl.CsvFile,
			Standin:    *entry.Standin,
			Version:    *entry.Version,
			Retrieved:  *entry.Retrieved,
			Sha256:     *entry.Sha256,
			RowCount:   *entry.RowCount,
		}
		if entry.SourceURL != nil {
			rec.SourceURL = *entry.SourceURL
		}
		records = append(records, rec)
	}
	if len(cerr.Problems) > 0 {
		return nil, nil, cerr
	}
	sort.Slice(records, func(i, j int) bool { return records[i].LookupName < records[j].LookupName })

	standins := 0
	for _, r := range records {
		if r.Standin {
			standins++
		}
	}
	notes := []string{fmt.Sprintf("%d client-supplied lookup(s) checked against %s, %d of them stand-ins",
		len(records), lookupOverlayManifestPath, standins)}
	var unused []string
	if manifest == nil {
		return records, notes, nil
	}
	for _, id := range manifest.order {
		if !usedEntries[id] {
			unused = append(unused, id)
		}
	}
	if len(unused) > 0 {
		notes = append(notes, fmt.Sprintf("%s pins entries no client-supplied lookup names, not checked or recorded: %s",
			lookupOverlayManifestPath, strings.Join(unused, ", ")))
	}
	return records, notes, nil
}

// writeClientLookupRecords records the client-supplied lookups in lookup.db.
func writeClientLookupRecords(db *sql.DB, records []ClientLookupRecord) error {
	tbl := sqliteIdent(clientLookupsTable)
	_, err := db.Exec(`CREATE TABLE ` + tbl + ` (
    lookup_name TEXT PRIMARY KEY,
    manifest_id TEXT NOT NULL,
    csv_file    TEXT NOT NULL,
    standin     INTEGER NOT NULL,
    version     TEXT NOT NULL,
    retrieved   TEXT NOT NULL,
    sha256      TEXT NOT NULL,
    row_count   INTEGER NOT NULL,
    source_url  TEXT
);`)
	if err != nil {
		return err
	}
	for _, r := range records {
		var url any
		if r.SourceURL != "" {
			url = r.SourceURL
		}
		standin := 0
		if r.Standin {
			standin = 1
		}
		_, err = db.Exec(`INSERT INTO `+tbl+` VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.LookupName, r.ManifestID, r.CsvFile, standin, r.Version, r.Retrieved, r.Sha256, r.RowCount, url)
		if err != nil {
			return fmt.Errorf("lookup %s: %v", r.LookupName, err)
		}
	}
	return nil
}
