package wsfile

import (
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/artisoft-io/jetstore/jets/hub/transport"
)

// The Workspace IDE's section list, and the one fact about a section that the
// client cannot work out for itself.
//
// **The IDE shows a workspace from both sides of the compiler.** The nodes below
// a section heading are the *source* assets that go into compilerv2; the heading
// itself queries `workspace.db`, the *compiled* artifact, which is why the Data
// Model heading opens on Domain Classes and Data Properties rather than on a file
// list. That duality is the feature. What was missing is any statement of which
// sections have a second side at all.
//
// Before this file the section list was eight near-identical VisitDirWrapper
// calls in workspace_data_table_action.go, and the client decided what a heading
// showed by composing `"workspace.<dir>.form"` and looking it up in its own
// registry — so "this section has no compiled view" and "the lookup failed" were
// the same event at both ends, and the second was a throw inside an async menu
// delegate. This table replaced them on 2026-08-25.

// CompiledView names the view of `workspace.db` a section's heading shows, and
// the empty value means the section has none.
//
// **The predicate is: do this section's files compile into `workspace.db`?**
// It is deliberately about the compile relationship and not about subject
// matter. "Is this section an engine resource" is the phrasing that looks
// equivalent and is not: a process sequence is an engine concept, and its files
// compiled into nothing — `rule_sequences` is filled from workspace_control.json's
// inline array by SaveRuleSequences (jets/jetrules/rete/workspace_control.go:26),
// never from the `.jr` under that heading. That section was removed on
// 2026-08-23; the predicate it broke is why this type carries the definition.
//
// The measurement behind the three non-empty values, re-verified 2026-08-25
// against all four workspaces at the commits this branch pins: seed the closure
// with workspace_control.json's `rule_sets`, follow `import`, and the reached
// directories are `data_model` (31 files), `jet_rules` (149) and `lookups` (15).
// `pipes_config`, `process_config` and `reports` are reached zero times in every
// one of the four. **`lookups` is reached by import in three workspaces and by
// `$csv_file` in the fourth** — that workspace declares its lookup tables inside
// `jet_rules/` and keeps only the CSV data under `lookups/` — which is a fact
// about where a workspace puts a declaration rather than about the section, and
// is why this is a property of the section rather than a per-workspace query.
type CompiledView string

const (
	// NoCompiledView is a section whose files do not compile into workspace.db.
	// It is not a gap: there is nothing for a heading to show, ever.
	NoCompiledView CompiledView = ""

	DataModelView CompiledView = "data_model"
	JetRulesView  CompiledView = "jet_rules"
	LookupsView   CompiledView = "lookups"
)

// Section is one heading of the Workspace IDE's file tree.
//
// Adding a row is the whole of adding a section, which is the shape
// workspace_file_validators.go's per-suffix table already took and the only
// interface in this repository that has been extended by a second author and
// held. Filters are matched by suffix.
type Section struct {
	// Dir is the workspace-relative directory, and is also the section node's
	// key and pageMatchKey.
	Dir string
	// Label is what the heading reads in the IDE.
	Label string
	// Filters are the filename suffixes this section lists. A file matching none
	// of them is not shown, and a directory named by no Section is not shown at
	// all however many files it holds.
	Filters []string
	// CompiledView is the workspace.db view this section's heading shows, or
	// NoCompiledView. See the type.
	CompiledView CompiledView
	// Shown, when set, reports whether this stack shows the section at all;
	// unset, it always does. A section not shown is not in the tree, and its
	// files are not listed (ListedInIde), so they cannot be added, saved from
	// the IDE's tree or deleted there. Only the `hub` section sets it.
	Shown func() bool
}

// shown reports whether this stack shows the section (Shown).
func (s Section) shown() bool { return s.Shown == nil || s.Shown() }

// IsSpoke reports whether this stack is a spoke of a hub: its spoke settings
// are set and read (transport.SpokeSettingsFromEnv). Settings that do not
// read are not a spoke here; the apiserver refuses them when it starts the
// hub's loops.
func IsSpoke() bool {
	_, ok, err := transport.SpokeSettingsFromEnv()
	return ok && err == nil
}

// ShownSections are the sections this stack shows, in display order: every
// section of WorkspaceSections but those whose Shown says no.
func ShownSections() []Section {
	out := make([]Section, 0, len(WorkspaceSections))
	for _, s := range WorkspaceSections {
		if s.shown() {
			out = append(out, s)
		}
	}
	return out
}

// WorkspaceSections is the section list the apiserver emits, in display order.
//
// **Twelve sections since 2026-12-20, when `hub` was added, and the first that
// a stack may not show** (Section.Shown): eleven since 2026-11-13, when `docs`
// was added; ten from
// 2026-11-06, when `runbooks` was added; nine from
// 2026-10-27, when `provenance` was added.** It had been
// eight from 2026-08-23, when `process_sequence` was removed and `table_configs`
// added on the same day, so a count carried forward from before that day was
// right by coincidence and its membership wrong.
var WorkspaceSections = []Section{
	{
		// **`.meta.json` and `.schema.json` are the agentic model's two emitted
		// companions**, installed beside `jets_agentic.jr` by the agentic assets and
		// invisible here until 2026-08-26 — the same defect as the missing
		// `.apply.json` below, found by the same test on the same run, in a
		// directory neither project had reason to look at.
		//
		// **The two suffixes are named rather than `.json`**, and that is not
		// fussiness: every asset group's directory also holds
		// `jets_assets_manifest.json`, which belongs to the workspace's bookkeeping
		// rather than to its author. A bare `.json` filter would put it in the tree
		// beside the model, where editing it corrupts the install guard's evidence.
		Dir: "data_model", Label: "Data Model",
		Filters: []string{".jr", ".csv", ".meta.json", ".schema.json"}, CompiledView: DataModelView,
	},
	{
		// **`.jr.sql` was a second filter here until 2026-09-12**, deleted with
		// the experiment it served: no file of that suffix existed in any of
		// the four workspaces or in `workspace_assets`, and nothing but this
		// row and the IDE's language map named it. It surfaced because the
		// save path's new `.sql` validator row matched it — a suffix that
		// exists only in a filter list is a file type the next reader has to
		// rule out. **The IDE had a `.jr.sql` arm, a test and a README
		// paragraph all asserting it must be matched before `.jr` or it "lands
		// in the .jr arm"; `"a.jr.sql".endsWith(".jr")` is false**, so the
		// special case only ever returned what the `.sql` arm would have. This
		// is the one home for that; the other sites point here.
		//
		// **`.tst.json` and `.csv` since 2026-10-11**: the rules unit tests live
		// under `jet_rules/unit_tests/` (workspace.UnitTestsDir, UnitTestSuffix)
		// with their CSV inputs beside them, and were invisible here from the day
		// they shipped, the same missing-suffix defect as `.apply.json` below.
		// `.csv` matches anywhere under jet_rules/, not only under unit_tests/; on
		// that day every CSV there was a test input (5 in jets_ws, 7 in another
		// workspace, none in the other two), so a path-aware filter would guard
		// against nothing.
		//
		// **`optimizer_statistics.json` since 2026-10-26**: the statistics the
		// compiler orders antecedents by (optstats.FileName), committed or synced
		// by a pipeline as an override, and invisible here, so a workspace without
		// git integration could not copy it back to its repository. It is named
		// whole rather than as `.json`, which would also list the compiled
		// `.jr.json` files beside the rules. As a suffix it lists each statistics
		// process's own file too, `<process>.optimizer_statistics.json`
		// (optstats.ProcessFileName).
		Dir: "jet_rules", Label: "Jets Rules",
		Filters: []string{".jr", ".tst.json", ".csv", "optimizer_statistics.json"}, CompiledView: JetRulesView,
	},
	{
		// Declared here, and not built in the Flutter client. That is the state
		// this table exists to make sayable: the view is possible and absent,
		// rather than impossible. **It was built in React on 2026-08-25**
		// (jetsclient_ide/src/screens/views/lookups.view.json
		// and two authored table documents) rather than in the Flutter client,
		// because that app was being retired and a view built there would have
		// been discarded with it (decided 2026-08-23).
		//
		// This comment said the view was scheduled until the work that built it
		// corrected it. A note naming a future trigger goes silent when the trigger
		// passes, so the task that fires it is the only reader that can be relied on.
		Dir: "lookups", Label: "Lookups",
		Filters: []string{".jr", ".csv"}, CompiledView: LookupsView,
	},
	{
		// **`.md` since 2026-10-27**: the one
		// section directory where a workspace keeps a README, measured that day
		// over the four workspaces' tracked files. The other sections hold none,
		// so they do not list `.md`; adding it to one is one filter. A README is
		// shown read-only (ReadOnlySuffixes below).
		Dir: "pipes_config", Label: "Pipes Config",
		Filters: []string{".pc.json", ".md"}, CompiledView: NoCompiledView,
	},
	{
		// **Added 2026-10-27**: the briefing
		// provenance schemas, `provenance/<key>.pv.json` by the convention
		// briefing.DocumentSuffix describes. The save path has validated them
		// since 2026-09-05 and no section listed them, so they could be saved
		// and not opened: the miss this table and the validator table keep
		// having, found by the test that ties the two
		// (TestEveryValidatedFileTypeIsShownInTheIde, in package datatable).
		// The suffix is written out rather than imported, so that this package
		// does not import the agentic briefing package; that test is what keeps
		// the two equal.
		Dir: "provenance", Label: "Provenance",
		Filters: []string{".pv.json"}, CompiledView: NoCompiledView,
	},
	{
		// **This entry is the whole of making a new file type visible**, which is
		// worth saying because a workspace directory that no Section names does
		// not appear in the IDE at all. `user_flows/` was created and would have
		// shipped it invisible without a row. All four suffixes are listed
		// because a flow, its actions and its form are edited together.
		//
		// **`.apply.json` is the fourth and it was missing for a day**, which is
		// the same failure as the missing row, one level down: the template
		// projection added a fourth document kind to this directory and the *embed glob*
		// learned about it — `install.go` names four suffixes — while this filter
		// list did not. So every projected flow shipped with three of its four
		// documents visible and the fourth installed and unopenable. Found
		// 2026-08-26 by running BuildWorkspaceFileStructure over an installed
		// workspace and counting: 42 nodes for 45 documents.
		//
		// The lesson is the one this comment already carried, applied to itself:
		// a *suffix* a directory does not list is as invisible as a directory no
		// Section names, and the two lists that have to agree are in different
		// packages with no check between them.
		Dir: "user_flows", Label: "User Flows",
		Filters: []string{".uf.json", ".ua.json", ".form.json", ".apply.json"}, CompiledView: NoCompiledView,
	},
	{
		// The fifth authored document type (2026-08-23). It sits in its
		// own directory rather than beside the flows because a table
		// configuration is *shared*: two flows may name the same table, so it is
		// keyed by table rather than by flow — which is also why the client
		// resolves it separately (FlowStore.load, jetsclient_ide/src/userflow/store.ts).
		Dir: "table_configs", Label: "Table Configurations",
		Filters: []string{".tc.json"}, CompiledView: NoCompiledView,
	},
	{
		Dir: "process_config", Label: "Process Configuration",
		Filters: []string{"workspace_init_db.sql"}, CompiledView: NoCompiledView,
	},
	{
		// `config.json` is listed by `.json` already; it is named as well
		// (2026-11-14) because it is the report directives, a file type the
		// save path checks (workspace_file_validators.go), and a validated
		// type is listed by name.
		Dir: "reports", Label: "Reports",
		Filters: []string{".sql", ".json", "config.json"}, CompiledView: NoCompiledView,
	},
	{
		// **Added 2026-11-06**: a runbook,
		// `runbooks/<name>.rb.json`, and its steps' SQL, one file per step under
		// `runbooks/<name>/` by default (jets/runbook). Both suffixes are
		// listed because a runbook and its SQL are edited together, as a flow
		// and its form are. Last, so the sections before it keep their order.
		// Nothing compiles it: the executor reads the files when a run starts,
		// and the directory stays out of workspace.tgz.
		Dir: "runbooks", Label: "Runbooks",
		Filters: []string{".rb.json", ".sql"}, CompiledView: NoCompiledView,
	},
	{
		// **Added 2026-11-13**: the workspace's written documentation pages,
		// Markdown with front matter in `docs/` and its subfolders, and the
		// guide's settings file, `docs/workspace_docs.json`. They are merged
		// into the installation's documentation site as the workspace guide at
		// the UI image's build (docs/scripts/workspace_docs.mjs), and until
		// this row a workspace's pages could not be opened in the IDE at all.
		//
		// **A page here is saved, where a `.md` anywhere else is shown
		// read-only**: this is the directory the workspace writes Markdown in
		// on purpose, so IsReadOnly exempts it (WritableMarkdownDir). The
		// settings file is checked on save
		// (jets/datatable/workspace_file_validators.go). A save is an
		// override, as any other file's is: the guide shows it once it is
		// committed to the workspace's repository and the UI image rebuilt.
		// Nothing compiles it. Last, so the sections before it keep their
		// order.
		//
		// **`.mdx` since 2026-11-13, the same day**: the documentation build
		// copies every file under `docs/` into the site, and its loader
		// (Starlight's docsLoader) takes `.mdx` pages as it takes `.md` ones;
		// the generator gives an `index.mdx` the landing page's place as it
		// does an `index.md`. A page in either is checked on save for the
		// front matter the build requires (validateDocsPage,
		// jets/datatable/workspace_docs_page.go).
		Dir: "docs", Label: "Documentation",
		Filters: []string{".md", ".mdx", "workspace_docs.json"}, CompiledView: NoCompiledView,
	},
	{
		// **Added 2026-12-20**: the runbooks a hub may request of this stack,
		// `hub/allowed_requests.json` (jets/hub/control/allowed). The save path
		// checked it from the day it was built, and warned of each step that
		// would run unattended if the hub control role were widened, but no
		// section listed it, so the warnings reached only a direct request. It
		// was left out on purpose then, what a hub may ask of a stack being the
		// operator's decision; it is listed now so that the decision is made
		// where its warnings are shown.
		//
		// **Shown on a spoke only** (IsSpoke): the file means nothing on a
		// stack that no hub asks anything of, and a stack that sets no hub
		// setting sees the tree it saw before. The name is written out, as the
		// `provenance` row writes its suffix, so that this package imports the
		// hub's settings and not its control. Last, so the sections before it
		// keep their order.
		Dir: "hub", Label: "Hub Requests",
		Filters: []string{"allowed_requests.json"}, CompiledView: NoCompiledView, Shown: IsSpoke,
	},
}

// workspaceRootFiles are the two files listed at the tree's root rather than
// under a heading. They are files and not sections, so they carry no compiled
// view and never could.
var workspaceRootFiles = []struct {
	Key      string
	FileName string
	Label    string
}{
	{"compile_workspace", "compile_workspace.sh", "Compile Workspace Script"},
	{"workspace_control", "workspace_control.json", "Workspace Control"},
}

// RootNoteSuffix is the suffix of the notes listed at the tree's root, after the
// two root files: the workspace's own README, which every one of the four
// workspaces has (2026-10-27). Unlike the two
// root files they are found by listing the root rather than named, because a
// workspace may have none or several. Only the root itself is listed; its
// subdirectories are sections or are not shown.
const RootNoteSuffix = ".md"

// ReadOnlySuffixes are the file types the IDE shows and does not save, and
// IsReadOnly is the test for one. A node for such a file carries `read_only`,
// the editor opens it read-only, and the save path refuses it
// (checkWorkspaceFile, jets/datatable/workspace_file_validators.go).
//
// **`.md` is read-only because nothing checks it and a save would make it an
// override.** The change that added it (2026-10-27) made a README read-only
// unless the validator table has a row for
// it, and a test in package datatable fails if a read-only suffix gains one,
// since the two would then contradict each other. A root README could not be
// saved anyway until 2026-11-14: SaveContent took the database content type
// from the first path segment, and a root file has none. It records a root
// file's override under RootContentType now, so that is no longer a reason.
//
// **Except the workspace's root README, since 2026-11-14**
// (IsRootReadme), as that plan's answer said once a root file saved. It is
// the workspace's own notes, which a Knowledge Engineer keeps up to date in
// the IDE. A save makes it an override, which every start writes back
// (SyncWorkspaceFiles, jets/workspace) and which makes no start-up compile
// (overrideRequiresCompile there): nothing compiles or runs it. A README
// anywhere else, and any other root `.md`, stay read-only.
//
// **Except under WritableMarkdownDir, since 2026-11-13.** A README beside a
// workspace's pipelines is notes kept in its repository; a page under `docs/`
// is the workspace guide's content, written to be edited, and the IDE is where
// a Knowledge Engineer edits the workspace.
//
// **`.mdx` since 2026-11-13**, with the `docs` section's `.mdx` pages: no other
// section lists it, so this only makes the save path refuse one written outside
// `docs/` by a direct request, as it refuses a `.md`. The validator rows for the
// two suffixes are scoped to WritableMarkdownDir, which is how both rules hold.
var ReadOnlySuffixes = []string{".md", ".mdx"}

// WritableMarkdownDir is the workspace directory whose files are saved
// whatever ReadOnlySuffixes says: the `docs` section's pages.
const WritableMarkdownDir = "docs"

// IsReadOnly reports whether the IDE shows the file at filePath without saving
// it. filePath is the workspace-relative path, `pipes_config/README.md`, with
// forward slashes and not escaped; a bare name is a file at the root. The
// match is by suffix, without case, and a file under WritableMarkdownDir is
// never read-only.
//
// **Without case since 2026-11-14**: it matched as Section.Filters do, case
// and all, so `pipes_config/README.MD` was not read-only and a direct request
// could save it, where `README.md` was refused. The save path's other suffix
// tests (validatorFor and the JSON check, workspace_file_validators.go) already
// ignored case. Section.Filters still match with case: they decide what the IDE
// lists, and the compiler and the documentation build read their files by
// their exact suffixes.
//
// The path is cleaned first, so that `docs/../pipes_config/README.md` is
// judged as the README it names rather than as a page.
func IsReadOnly(filePath string) bool {
	if InDir(filePath, WritableMarkdownDir) || IsRootReadme(filePath) {
		return false
	}
	cleaned := strings.ToLower(cleanWorkspacePath(filePath))
	for _, suffix := range ReadOnlySuffixes {
		if strings.HasSuffix(cleaned, strings.ToLower(suffix)) {
			return true
		}
	}
	return false
}

// RootReadme is the name of the workspace's root README, matched without
// case.
const RootReadme = "README.md"

// IsRootReadme reports whether the workspace-relative filePath is the
// workspace's root README, `README.md` at the root, without case and after
// cleaning the path as IsReadOnly does: `docs/../README.md` is the root
// README, and `pipes_config/README.md` is not.
func IsRootReadme(filePath string) bool {
	return strings.EqualFold(cleanWorkspacePath(filePath), RootReadme)
}

// GeneratedDocsNames are the names, directly under WritableMarkdownDir, where
// the documentation build writes the workspace guide's generated pages: the
// `reference/` folder, and the two pages that would take its address. The build
// fails when the workspace's `docs/` holds one (generateWorkspaceGuide,
// docs/scripts/workspace_docs.mjs), rather than let a generated page replace a
// written one. Lower case: a name is matched without case, as the site's
// addresses are lower case.
var GeneratedDocsNames = []string{"reference", "reference.md", "reference.mdx"}

// IsGeneratedDocsPath reports whether the file at the workspace-relative
// filePath is in a place of the workspace guide's generated pages
// (GeneratedDocsNames): `docs/reference/rules/x.md`, `docs/reference.md`, or
// `docs/Reference/x.md`. The save path refuses such a file, since the next UI
// image build would fail on it. Added 2026-11-14.
func IsGeneratedDocsPath(filePath string) bool {
	if !InDir(filePath, WritableMarkdownDir) {
		return false
	}
	rel := strings.TrimPrefix(cleanWorkspacePath(filePath), WritableMarkdownDir+"/")
	first := strings.ToLower(strings.SplitN(rel, "/", 2)[0])
	for _, name := range GeneratedDocsNames {
		if first == name {
			return true
		}
	}
	return false
}

// InDir reports whether the file at the workspace-relative filePath is in the
// workspace directory dir or a subfolder of it, after cleaning the path as
// IsReadOnly does: `docs/../jet_rules/a.jr` is not in `docs`.
func InDir(filePath, dir string) bool {
	return strings.HasPrefix(cleanWorkspacePath(filePath), dir+"/")
}

// cleanWorkspacePath is filePath with forward slashes, cleaned.
func cleanWorkspacePath(filePath string) string {
	return path.Clean(strings.ReplaceAll(filePath, "\\", "/"))
}

// ListedInIde reports whether the file tree lists the file at the
// workspace-relative filePath, were it there: one of the files at the root
// (workspaceRootFiles), a note at the root (RootNoteSuffix), or a file in a
// section's directory, at any depth, whose name ends with one of the section's
// Filters. It is the predicate BuildWorkspaceFileStructure applies, asked of a
// path rather than of a directory walk.
//
// **A file is added from the IDE only where the tree lists it**
// (AddWorkspaceFiles, jets/datatable): the IDE opens, edits and deletes the
// files its tree shows, so a file it added anywhere else could be neither
// opened nor deleted from it, only reverted from its changes. Adding is no
// wider than editing.
func ListedInIde(filePath string) bool {
	cleaned := cleanWorkspacePath(filePath)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return false
	}
	if !strings.Contains(cleaned, "/") {
		for _, f := range workspaceRootFiles {
			if cleaned == f.FileName {
				return true
			}
		}
		return strings.HasSuffix(strings.ToLower(cleaned), RootNoteSuffix)
	}
	name := path.Base(cleaned)
	for _, s := range ShownSections() {
		if !InDir(cleaned, s.Dir) {
			continue
		}
		for _, filter := range s.Filters {
			if strings.HasSuffix(name, filter) {
				return true
			}
		}
	}
	return false
}

// visitRootNotes returns a file node for each RootNoteSuffix file directly in
// root, in name order. A root that cannot be read yields none, as an absent
// section directory yields an empty section (visitDir).
func visitRootNotes(root, workspaceName string) []*WorkspaceNode {
	entries, err := os.ReadDir(root)
	if err != nil {
		log.Printf("workspace root %q cannot be listed, reporting no notes: %v", root, err)
		return nil
	}
	var notes []*WorkspaceNode
	for _, e := range entries {
		name := e.Name()
		// Without case, as IsReadOnly matches it: a `README.MD` is a note too.
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(name), RootNoteSuffix) {
			continue
		}
		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		notes = append(notes, &WorkspaceNode{
			Key:          name,
			Type:         "file",
			PageMatchKey: name,
			Label:        name,
			Size:         size,
			ReadOnly:     IsReadOnly(name),
			RoutePath:    "/workspace/:workspace_name/home",
			RouteParams: map[string]string{
				"workspace_name": workspaceName,
				"file_name":      url.QueryEscape(name),
				"label":          name,
			},
		})
	}
	return notes
}

// Visit walks one section's directory and returns its node, stamped with the
// section's compiled view.
//
// A directory that does not exist yields an empty section rather than an error;
// see visitDir for why that failure mode had to change.
func (s Section) Visit(root, workspaceName string) (*WorkspaceNode, error) {
	filters := s.Filters
	node, err := VisitDirWrapper(root, s.Dir, s.Label, &filters, workspaceName)
	if err != nil {
		return nil, err
	}
	node.CompiledView = string(s.CompiledView)
	return node, nil
}

// BuildWorkspaceFileStructure returns the whole `workspace_file_structure`
// payload for one workspace: every section this stack shows (ShownSections) in
// order, then the two root files, then the root's notes (visitRootNotes).
//
// It is a free function over a filesystem path rather than a method on the HTTP
// context so that it can be tested against a workspace built in t.TempDir() —
// which is the only end of this contract the server can prove on its own.
func BuildWorkspaceFileStructure(root, workspaceName string) ([]*WorkspaceNode, error) {
	resultData := make([]*WorkspaceNode, 0, len(WorkspaceSections)+len(workspaceRootFiles))

	for _, section := range ShownSections() {
		node, err := section.Visit(root, workspaceName)
		if err != nil {
			return nil, err
		}
		resultData = append(resultData, node)
	}

	for _, f := range workspaceRootFiles {
		// Sized as every other file node is (visitDir, visitRootNotes); a root
		// file that is absent keeps its node, with no size.
		var size int64
		if info, err := os.Stat(filepath.Join(root, f.FileName)); err == nil {
			size = info.Size()
		}
		resultData = append(resultData, &WorkspaceNode{
			Key:          f.Key,
			Type:         "file",
			PageMatchKey: f.FileName,
			Label:        f.Label,
			Size:         size,
			RoutePath:    "/workspace/:workspace_name/home",
			RouteParams: map[string]string{
				"workspace_name": workspaceName,
				"file_name":      url.QueryEscape(f.FileName),
				"label":          f.FileName,
			},
		})
	}

	resultData = append(resultData, visitRootNotes(root, workspaceName)...)
	markInstalledAssets(root, resultData)

	return resultData, nil
}

// SectionDeclaration renders the section contract as the canonical string both
// ends check themselves against: one `dir=compiledView` per section, in display
// order, newline separated.
//
// **It exists because no client-side corpus can enumerate this surface.** The
// section list is server data, so the Flutter app's five generated corpora — all
// built by walking client registries — close over none of it. The Dart test
// `jetsclient/test/workspace_section_contract_test.dart` carries a copy of this
// declaration and a checksum of it, and this package's test carries the same
// checksum; changing the table above fails the Go test, and updating the Go test
// alone fails the Dart one.
//
// It declares every section, those a stack may not show (Section.Shown)
// included: it is the set of headings the server may send.
func SectionDeclaration() string {
	out := make([]byte, 0, 256)
	for _, s := range WorkspaceSections {
		out = append(out, s.Dir...)
		out = append(out, '=')
		out = append(out, string(s.CompiledView)...)
		out = append(out, '\n')
	}
	return string(out)
}
