package wsfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
)

// The section contract, from the end that produces it.
//
// **No client-side corpus can guard this surface**, and that is the reason these
// tests exist rather than a reason to write them somewhere cheaper. The section
// list is *server data*, so nothing generated from the client's registries
// closes over it. The other end is the Workspace IDE's
// jetsclient_ide/src/screens/sectionContract.ts, which carries the same
// declaration (SERVER_SECTION_DECLARATION) and the same checksum
// (EXPECTED_DECLARATION_CHECKSUM), and whose test,
// jetsclient_ide/src/screens/sectionContract.test.ts, drives the client's half
// against them: every compiled view the server declares is either rendered or
// named as not built. The Flutter app's copy,
// jetsclient/test/workspace_section_contract_test.dart, was this file's mirror
// until jetsclient/ was deleted on 2026-08-26.

// The checksum of SectionDeclaration(), duplicated in sectionContract.ts.
//
// **Change the section table and this test fails; update only this constant and
// the IDE's test fails.** That is the whole mechanism. The declaration is each
// section's directory and compiled view, so a change to a section's Filters or
// Label moves neither end.
//
// `runbooks=` added 2026-11-06, the tenth section:
// fnv1a32:b15ab833 became fnv1a32:d2805ee9. The copy in
// jetsclient_ide/src/screens/sectionContract.ts moves with it. `docs=` added
// 2026-11-13, the eleventh: fnv1a32:d2805ee9 became fnv1a32:1306f111. `hub=`
// added 2026-12-20, the twelfth, shown on a spoke only (Section.Shown) and
// declared on every stack: fnv1a32:1306f111 became fnv1a32:609206cf.
const expectedDeclarationChecksum = "fnv1a32:609206cf"

// fnv1a32 matches fnv1a32 in jetsclient_ide/src/screens/sectionContract.ts,
// hand-rolled there for the same reason it is hand-rolled here: this is drift
// detection between two codebases, not a security boundary.
func fnv1a32(s string) string {
	var hash uint32 = 0x811c9dc5
	for _, b := range []byte(s) {
		hash ^= uint32(b)
		hash *= 16777619
	}
	const hex = "0123456789abcdef"
	out := []byte("fnv1a32:00000000")
	for i := 0; i < 8; i++ {
		out[len(out)-1-i] = hex[(hash>>(4*i))&0xf]
	}
	return string(out)
}

func TestTheSectionDeclarationIsWhatBothEndsAgreedOn(t *testing.T) {
	got := fnv1a32(SectionDeclaration())
	if got != expectedDeclarationChecksum {
		t.Fatalf("the section contract changed.\n"+
			"declaration:\n%s\nchecksum: %s, want %s\n\n"+
			"Update this constant AND SERVER_SECTION_DECLARATION and "+
			"EXPECTED_DECLARATION_CHECKSUM in jetsclient_ide/src/screens/sectionContract.ts, "+
			"whose test decides whether the IDE renders the compiled view you changed.",
			SectionDeclaration(), got, expectedDeclarationChecksum)
	}
}

// ideSectionContract is the Workspace IDE's copy of the section contract,
// relative to this package.
const ideSectionContract = "../../../jetsclient_ide/src/screens/sectionContract.ts"

// The IDE's copy of the declaration is this one, and so is its checksum.
//
// **Each end used to check only itself**: this package's test compared
// SectionDeclaration with expectedDeclarationChecksum, and sectionContract.test.ts
// compared SERVER_SECTION_DECLARATION with EXPECTED_DECLARATION_CHECKSUM. A
// section added here, with this file's constant updated, left the IDE's copy
// behind and both tests passing; the runbooks section was carried across by
// hand. This test reads the IDE's file, so the two copies cannot drift without
// a failure on this side, where the section table is changed.
func TestTheIdeCarriesTheSameSectionDeclaration(t *testing.T) {
	raw, err := os.ReadFile(ideSectionContract)
	if err != nil {
		t.Fatalf("reading the IDE's section contract: %v", err)
	}
	src := string(raw)
	const open = "export const SERVER_SECTION_DECLARATION = ["
	start := strings.Index(src, open)
	if start < 0 {
		t.Fatalf("%s declares no SERVER_SECTION_DECLARATION array", ideSectionContract)
	}
	end := strings.Index(src[start:], `].join("\n")`)
	if end < 0 {
		t.Fatalf(`%s: SERVER_SECTION_DECLARATION is not an array joined with "\n"`, ideSectionContract)
	}
	var lines []string
	for _, m := range regexp.MustCompile(`"([^"\\]*)"`).FindAllStringSubmatch(src[start+len(open):start+end], -1) {
		lines = append(lines, m[1])
	}
	if got, want := strings.Join(lines, "\n"), SectionDeclaration(); got != want {
		t.Errorf("the IDE's SERVER_SECTION_DECLARATION differs from SectionDeclaration().\nIDE:\n%s\nserver:\n%s\n"+
			"Update SERVER_SECTION_DECLARATION and EXPECTED_DECLARATION_CHECKSUM in %s.", got, want, ideSectionContract)
	}
	m := regexp.MustCompile(`export const EXPECTED_DECLARATION_CHECKSUM = "([^"]*)"`).FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("%s declares no EXPECTED_DECLARATION_CHECKSUM", ideSectionContract)
	}
	if m[1] != expectedDeclarationChecksum {
		t.Errorf("the IDE's EXPECTED_DECLARATION_CHECKSUM is %s, this package's is %s", m[1], expectedDeclarationChecksum)
	}
}

func TestEverySectionIsWellFormedAndDistinct(t *testing.T) {
	seen := make(map[string]bool, len(WorkspaceSections))
	for _, s := range WorkspaceSections {
		if s.Dir == "" || s.Label == "" || len(s.Filters) == 0 {
			t.Errorf("section %+v is missing a directory, a label or a filter", s)
		}
		if seen[s.Dir] {
			// Two rows for one directory would emit the heading twice and give
			// the client two answers to the same question.
			t.Errorf("section %q is declared twice", s.Dir)
		}
		seen[s.Dir] = true
	}
}

// The predicate itself, enforced rather than re-read.
//
// **This is the assertion the whole design rests on**, so it is written as a
// literal set rather than derived from the table it is checking: deriving it
// would make the test agree with whatever the table says. Adding a compiling
// section means editing this list, which is the point at which somebody has to
// answer *do this section's files compile into `workspace.db`?* rather than
// copy the row above.
//
// Measured 2026-08-25 across the corpus's four workspaces at the
// commits checked out that day: seed the closure with workspace_control.json's
// `rule_sets`, follow `import`, and the reached directories are data_model,
// jet_rules and lookups. pipes_config, process_config and reports are reached
// zero times in all four.
func TestExactlyThreeSectionsCompileIntoTheWorkspaceDb(t *testing.T) {
	want := map[string]CompiledView{
		"data_model": DataModelView,
		"jet_rules":  JetRulesView,
		"lookups":    LookupsView,
	}

	got := make(map[string]CompiledView)
	for _, s := range WorkspaceSections {
		if s.CompiledView != NoCompiledView {
			got[s.Dir] = s.CompiledView
		}
	}

	if len(got) != len(want) {
		t.Fatalf("compiled views: got %v, want %v", got, want)
	}
	for dir, view := range want {
		if got[dir] != view {
			t.Errorf("section %q: got compiled view %q, want %q", dir, got[dir], view)
		}
	}
}

// A section node carries its compiled view, and no other node carries one.
//
// The `omitempty` tag is what makes the second half testable from the wire: a
// viewless section and a directory are both silent on the field, so the client's
// "is there a view here" question has one answer shape.
func TestOnlySectionNodesCarryACompiledView(t *testing.T) {
	root := t.TempDir()
	// data_model compiles; pipes_config does not. Give each a file and a
	// subdirectory so the assertion covers all three node types.
	for _, dir := range []string{"data_model/entities", "pipes_config/nested"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		"data_model/classes.jr":             "// a class",
		"data_model/entities/nested.jr":     "// nested",
		"pipes_config/main.pc.json":         "{}",
		"pipes_config/nested/other.pc.json": "{}",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}

	byKey := make(map[string]*WorkspaceNode, len(nodes))
	for _, n := range nodes {
		byKey[n.Key] = n
	}

	if n := byKey["data_model"]; n == nil || n.CompiledView != "data_model" {
		t.Errorf("data_model should carry its compiled view, got %+v", n)
	}
	if n := byKey["pipes_config"]; n == nil || n.CompiledView != "" {
		t.Errorf("pipes_config has no compiled view and must say nothing, got %+v", n)
	}

	// Walk everything below the headings: no dir and no file may claim a view.
	var walk func(*WorkspaceNode)
	walk = func(n *WorkspaceNode) {
		if n.Type != "section" && n.CompiledView != "" {
			t.Errorf("a %s node claims compiled view %q: %+v", n.Type, n.CompiledView, n)
		}
		if n.Children != nil {
			for _, c := range *n.Children {
				walk(c)
			}
		}
	}
	for _, n := range nodes {
		if n.Type == "section" && n.Children != nil {
			for _, c := range *n.Children {
				walk(c)
			}
		} else if n.Type != "section" {
			walk(n)
		}
	}
}

// What the client actually parses.
//
// The field is read by name from JSON in Dart, so a rename here is invisible to
// the Go compiler and fatal to the client. This test pins the name.
func TestTheWireFieldIsNamedCompiledView(t *testing.T) {
	root := t.TempDir()
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}

	var decoded []map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}

	// An empty workspace still emits every heading — that is the visitor's failure-mode
	// change, and it is what makes the section list a contract rather than a
	// consequence of what somebody happened to author. Every heading the stack
	// shows, since 2026-12-20 (Section.Shown): what the stack is, not what the
	// workspace holds, decides it.
	if len(decoded) != len(ShownSections())+2 {
		t.Fatalf("want %d sections plus the two root files, got %d",
			len(ShownSections()), len(decoded))
	}

	withView := 0
	for _, n := range decoded {
		v, present := n["compiled_view"]
		if !present {
			continue
		}
		withView++
		if s, ok := v.(string); !ok || s == "" {
			t.Errorf("compiled_view present and not a non-empty string: %v", v)
		}
	}
	if withView != 3 {
		t.Errorf("want the three compiling sections to carry compiled_view, got %d", withView)
	}
}

func TestTheTwoRootFilesAreFilesAndCarryNoView(t *testing.T) {
	root := t.TempDir()
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}

	tail := nodes[len(nodes)-2:]
	for i, want := range []string{"compile_workspace.sh", "workspace_control.json"} {
		n := tail[i]
		if n.Type != "file" || n.PageMatchKey != want || n.CompiledView != "" {
			t.Errorf("root file %d: got %+v, want a viewless file node for %q", i, n, want)
		}
	}
}

// The root files carry their size, as every other file node does; the tree
// showed both as 0 B because these two nodes were built without a stat. A root
// file that is absent still yields its node, with no size.
func TestTheRootFilesCarryTheirSize(t *testing.T) {
	root := t.TempDir()
	script := "#!/bin/bash\necho compile\n"
	if err := os.WriteFile(filepath.Join(root, "compile_workspace.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}
	sizes := map[string]int64{}
	for _, n := range nodes[len(nodes)-2:] {
		sizes[n.PageMatchKey] = n.Size
	}
	if got := sizes["compile_workspace.sh"]; got != int64(len(script)) {
		t.Errorf("compile_workspace.sh: size %d, want %d", got, len(script))
	}
	if got, ok := sizes["workspace_control.json"]; !ok || got != 0 {
		t.Errorf("an absent workspace_control.json: size %d (present %v), want a node of size 0", got, ok)
	}
}

// Every asset the installer puts in a workspace is visible in the IDE.
//
// **The two lists are in different packages and nothing joined them until this
// test.** `workspace_assets.AssetGroups` decides what is written into a
// workspace; `WorkspaceSections` decides what the file tree shows. They agree by
// convention, and on 2026-08-26 they did not: `.apply.json` was added to the
// embed glob and not to the `user_flows` filters, so the fourth document of every
// projected flow was installed and unopenable — 45 documents, 42 nodes.
//
// The assertion is one-directional on purpose. A section may list a suffix the
// installer never writes (a workspace authors its own flows, and should), but a
// suffix JetStore *installs* and the IDE cannot show is a file a knowledge
// engineer is told to edit and cannot find.
func TestEveryInstalledAssetIsVisibleInTheIde(t *testing.T) {
	filtersByDir := map[string]map[string]bool{}
	for _, s := range WorkspaceSections {
		set := map[string]bool{}
		for _, f := range s.Filters {
			set[f] = true
		}
		filtersByDir[s.Dir] = set
	}

	for _, g := range workspace_assets.AssetGroups {
		filters, hasSection := filtersByDir[g.Dir]
		if !hasSection {
			t.Errorf("%s is installed into every workspace and no Section names it, so the IDE does not show the directory at all", g.Dir)
			continue
		}
		names, err := workspace_assets.Names(g.Dir)
		if err != nil {
			t.Fatalf("listing %s: %v", g.Dir, err)
		}
		for _, name := range names {
			if !matchesAFilter(name, filters) {
				t.Errorf("%s/%s is installed and no filter of the %q section lists its suffix; it is invisible in the IDE",
					g.Dir, name, g.Dir)
			}
		}
	}
}

// matchesAFilter reports whether any filter is a suffix of name, which is how
// Section.Filters is applied. Longest match is not needed: the question is
// whether *some* filter shows the file.
func matchesAFilter(name string, filters map[string]bool) bool {
	for filter := range filters {
		if strings.HasSuffix(name, filter) {
			return true
		}
	}
	return false
}

// A workspace's READMEs and root notes are in the tree, read-only, and nothing
// else is marked so (2026-10-27). **Except the root README, which is saved
// since 2026-11-14** (IsRootReadme).
//
// The root README is listed after the two root files, and the one under
// `pipes_config/` inside its section, which is where the four workspaces keep
// theirs. A `.md` in a directory no section names stays out, as every other
// file there does.
func TestReadmesAreListedReadOnly(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"pipes_config", "jet_rules", "notes"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		"README.md":              "# ws",
		"CHANGES.md":             "# changes",
		"workspace_control.json": "{}",
		"pipes_config/README.md": "# pipes",
		"pipes_config/a.pc.json": "{}",
		"jet_rules/a.jr":         "# rules",
		"notes/README.md":        "# not a section",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}

	readOnly := map[string]bool{}
	var walk func(*WorkspaceNode)
	walk = func(n *WorkspaceNode) {
		if n.Type == "file" {
			readOnly[n.RouteParams["file_name"]] = n.ReadOnly
		}
		if n.Children != nil {
			for _, c := range *n.Children {
				walk(c)
			}
		}
	}
	for _, n := range nodes {
		walk(n)
	}

	want := map[string]bool{
		"README.md":                false,
		"CHANGES.md":               true,
		"pipes_config%2FREADME.md": true,
		"pipes_config%2Fa.pc.json": false,
		"jet_rules%2Fa.jr":         false,
		"compile_workspace.sh":     false,
		"workspace_control.json":   false,
	}
	if len(readOnly) != len(want) {
		t.Errorf("file nodes: got %v, want %v", readOnly, want)
	}
	for name, ro := range want {
		got, listed := readOnly[name]
		if !listed {
			t.Errorf("%s is not in the tree", name)
		} else if got != ro {
			t.Errorf("%s: read_only %v, want %v", name, got, ro)
		}
	}

	// The notes follow the two root files, in name order.
	tail := nodes[len(nodes)-2:]
	if tail[0].Label != "CHANGES.md" || tail[1].Label != "README.md" {
		t.Errorf("root notes: got %q, %q, want CHANGES.md, README.md", tail[0].Label, tail[1].Label)
	}

	// On the wire the flag is `read_only`, and absent when false.
	encoded, err := json.Marshal(tail[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"read_only":true`) {
		t.Errorf("a root note node encodes as %s, want read_only true", encoded)
	}
	encoded, err = json.Marshal(nodes[len(nodes)-3])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "read_only") {
		t.Errorf("a writable file node encodes as %s, want no read_only", encoded)
	}
}

// The `runbooks` section lists a runbook and its
// steps' SQL in the runbook's own folder, and nothing else there: not a run's
// result, which is never a workspace file, nor a stray file.
func TestRunbooksAreListedWithTheirSql(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "runbooks", "health_check"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"runbooks/health_check.rb.json",
		"runbooks/health_check/recent.sql",
		"runbooks/health_check.rbr.json",
		"runbooks/notes.txt",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nodes, err := BuildWorkspaceFileStructure(root, "ws")
	if err != nil {
		t.Fatal(err)
	}
	var section *WorkspaceNode
	for _, n := range nodes {
		if n.Key == "runbooks" {
			section = n
		}
	}
	if section == nil || section.Type != "section" || section.Label != "Runbooks" || section.CompiledView != "" {
		t.Fatalf("runbooks section: %+v", section)
	}
	var files []string
	var walk func(*WorkspaceNode)
	walk = func(n *WorkspaceNode) {
		if n.Type == "file" {
			files = append(files, n.RouteParams["file_name"])
		}
		if n.Children != nil {
			for _, c := range *n.Children {
				walk(c)
			}
		}
	}
	walk(section)
	want := "runbooks%2Fhealth_check%2Frecent.sql,runbooks%2Fhealth_check.rb.json" // the folder's node sorts first
	if got := strings.Join(files, ","); got != want {
		t.Errorf("runbooks files: got %s, want %s", got, want)
	}
}

// A root note's suffix is matched without case, as IsReadOnly matches it
// (2026-11-14): `NOTES.MD` is listed, read-only, and a file with another
// suffix is not. `readme.md` is listed too, and saved, as the root README.
func TestARootNoteIsFoundWithoutCase(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"NOTES.MD", "readme.md", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("# n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notes := visitRootNotes(root, "ws")
	if len(notes) != 2 || notes[0].Label != "NOTES.MD" || notes[1].Label != "readme.md" {
		t.Fatalf("root notes: got %d, want NOTES.MD and readme.md", len(notes))
	}
	if !notes[0].ReadOnly || notes[1].ReadOnly {
		t.Errorf("read_only: NOTES.MD %v, readme.md %v, want true and false", notes[0].ReadOnly, notes[1].ReadOnly)
	}
}
