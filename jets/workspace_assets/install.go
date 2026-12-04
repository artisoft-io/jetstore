// Package workspace_assets installs the JetStore-owned workspace assets into a
// client workspace, and refuses to do it silently over a local edit.
//
// The assets are committed under data_model/, pipes_config/, user_flows/ and
// table_configs/ — the data-model generator itself stays off the deployment
// path, so nothing here runs Python and nothing here reads the workspace it is
// installing into. They are embedded
// rather than copied out of the source tree so the install depends on the binary
// alone: `Dockerfile.cpipes_builder`'s `COPY jets` puts the files in the builder
// image, `go:embed` puts them in the binary, and `Dockerfile.compile_ws` needs to
// know no path but the workspace's.
//
// # Four directories, one mechanism
//
// data_model/ carries the platform base model and the generated agentic model.
// pipes_config/ carries the pipeline configurations JetStore owns — jets_loader,
// which every workspace had its own identical copy of, and the pipelines the
// platform itself runs. user_flows/ carries the wizards: the projections a
// template generates and the ported application flows. table_configs/
// carries the table documents those flows draw.
//
// All four are installed the same way and guarded the same way; they differ in
// one detail only, which is that a .jr file can carry a comment header and the
// three JSON groups cannot carry one that survives a round trip through a JSON
// editor. See TokenedAssets below.
//
// **The count of directories has been wrong in this comment twice**, once when
// user_flows was added and once when table_configs was, both times because the
// heading said "Two" and nothing reads a heading when adding a slice element.
// It is a count of AssetGroups; if you add one, it is here.
//
// # The guard
//
// A client workspace commits its copy of these files, because a knowledge
// engineer running compile_workspace locally needs them present.
// Committed and overwritten at build time is the whole arrangement: the copy is
// for ergonomics, the install is for authority. That leaves three states an
// existing file can be in, and they must not be treated alike:
//
//   - identical to what is being installed — the normal case, nothing to do;
//   - different, but matching the hash the last install recorded in that
//     directory's jets_assets_manifest.json — stale, not edited, so the new
//     version replaces it. This is how a JetStore change reaches a client;
//   - different, and *not* what the last install left behind — someone edited a
//     file they do not own, or the path was theirs before JetStore claimed it.
//     The install fails, naming every such file, and the build stops.
//
// The third case is not hypothetical. A client workspace's `data_model/jets_model.jr`
// carried a four-line `iWorkBook` extension appended in place, load-bearing in
// three rule trees; an install that overwrote it would have produced a compile
// failure on an undeclared resource somewhere far from the cause. That is the
// outcome this guard exists to prevent, and the migration that answers it moves
// the extension to a client-owned file that imports the JetStore one.
//
// In data_model, a file with no ownership token in it is diagnosed differently
// from one that has the token but unexpected content: the first was never
// installed by JetStore, the second was and has been edited since. In
// pipes_config that distinction is not available — a `.pc.json` is machine-read
// configuration and carries no header — so the manifest is the only evidence
// there, and the diagnosis says so rather than claiming the file is not
// JetStore's. Both cases still refuse; only the wording differs.
//
// # The guard is checked across both directories before anything is written
//
// A conflict anywhere refuses the whole install, not the directory it was found
// in. A workspace with a good data model and an edited pipeline configuration is
// no more consistent than one with the reverse, and reporting half of it would
// invite a second build to discover the other half.
//
// # Retirement: the install deletes, on the same evidence it overwrites on
//
// **Until 2026-10-01 nothing here deleted a file**,
// so an asset dropped from the embed stayed installed in every workspace that
// already had it — and a user flow stays loadable by URL for as long as its
// documents are on disk. RetiredAssets lists the paths JetStore used to install
// and no longer ships, and the install treats each the way it treats an update,
// with absence as the new version:
//
//   - not there — nothing to do, and nothing reported;
//   - there, and matching the hash the last install recorded — stale, not edited,
//     so it is deleted and its manifest entry goes with it (Removed);
//   - there, and not what the last install left — someone edited it, or it was
//     never JetStore's. A conflict, exactly as for an update, and the build stops.
//
// The manifest is the whole of the evidence for a retired asset, in every group:
// its embedded bytes are gone, so there is nothing else to compare against. And
// a retired path is never removed from RetiredAssets: a workspace not installed
// since the retirement still holds the file, and the list is the only thing that
// still knows the path was JetStore's.
//
// # A second asset package
//
// Since 2026-12-03 the same install also installs an asset package that is not
// JetStore's: read from a directory the build provides rather than from the
// embed, installed only into a workspace whose workspace_control.json names it
// and its version, guarded and retired the same way, with a manifest of its own.
// A path claimed by two packages, JetStore being one, refuses the install. See
// package.go. JetStore's own assets are installed as described above whether a
// workspace names a package or not.
package workspace_assets

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// The glob deliberately does not embed README.md: what is in a directory and
// what is installed into a workspace are not the same set, and each README is
// JetStore's own documentation of the convention.
//
// user_flows names its four suffixes rather than taking *.json, and that is the
// same rule one step further on: the directory is where a generator writes, so
// the glob has to say what a document is instead of trusting whatever lands
// there. A .pc.json dropped beside a projection would otherwise install as a
// user flow.
//
// table_configs names its one suffix for the same reason and a weaker one: no
// generator writes there, so the risk is a stray file rather than a stray
// output. It is a separate group rather than a fourth suffix under user_flows
// because a table document is installed into a *different* workspace directory
// — `table_configs/`, which is where `FlowStore.loadTables` reads — and Dir is
// both the source and the destination.
//
//go:embed data_model/*.jr data_model/*.json pipes_config/*.json
//go:embed user_flows/*.uf.json user_flows/*.ua.json user_flows/*.form.json user_flows/*.apply.json
//go:embed table_configs/*.tc.json
var assetFS embed.FS

// AssetGroup is one directory of JetStore-owned assets. Dir is both where the
// assets live here and where they are installed inside the workspace.
type AssetGroup struct {
	Dir string

	// TokenedAssets says every asset in this group carries OwnershipToken, so
	// its absence from a file at a reserved path is evidence that JetStore
	// never put that file there. It is true for data_model, whose assets are
	// .jr and hand-editable JSON written with a header, and false for
	// pipes_config: a .pc.json is read by the pipeline builder and by the
	// workspace IDE, and a token planted in it would be one more field for a
	// config author — or a config-generating model — to reproduce or lose.
	// Where it is false the manifest carries the whole of the evidence.
	//
	// It is false for user_flows too, and for a harder reason than
	// pipes_config's (2026-08-25). A .uf.json has nowhere to put a
	// token: userflow.schema.json, form.schema.json and action.schema.json all
	// set additionalProperties false at their root, so a field JetStore adds
	// for its own bookkeeping is refused by the save-path validator. The
	// browser is no help either, in the direction that reads as help — the Zod
	// objects are not strict, so a token would be stripped there rather than
	// reported, and a round trip through the editor would quietly remove the
	// evidence. The untokened case is therefore two cases wearing one flag —
	// one where a token would be unwelcome and one where it is not expressible
	// — and the manifest carries both.
	TokenedAssets bool

	// Doc is the remedy printed when this group has a conflict. The advice is
	// group-specific because the extension mechanisms are: a data model is
	// extended by importing it, a pipeline configuration by copying it under a
	// name of your own and registering that name, and a projected user flow by
	// copying the whole four-document set under a key of your own.
	Doc string
}

// AssetGroups are the directories installed, in install order. Adding one is
// adding a row here plus a line to the embed glob above — and, if its assets
// carry no header, a note in the group's README saying the manifest is the only
// evidence the guard has.
//
// Three as of 2026-08-25, and the third is the first whose assets are written
// by a generator rather than by a person. That is the condition named
// as the moment a second asymmetry would matter: `jets-agentic generate
// --check` accounts for data_model alone, and there is now a second generator
// writing into a second asset directory with nothing checking that what is
// committed is what the generator would emit. The check is owed to
// cpipes-contract rather than to this file, and is not written here.
var AssetGroups = []AssetGroup{
	{
		Dir:           "data_model",
		TokenedAssets: true,
		Doc: "Put your declarations in your own file that imports the JetStore one:\n\n" +
			"    # data_model/<your_workspace>_model.jr\n" +
			"    import \"data_model/jets_model.jr\"\n" +
			"    ... your resources, classes and triples ...\n\n" +
			"then point your rule files at your file instead. Imports are resolved\n" +
			"textually before the parse, so the result is identical to editing in place.",
	},
	{
		Dir:           "pipes_config",
		TokenedAssets: false,
		Doc: "A pipeline configuration JetStore owns is registered in process_config by\n" +
			"JetStore (jets/jets_init_db.sql) and is replaced on every build. To run a\n" +
			"variant, copy it under a name of your own:\n\n" +
			"    cp pipes_config/jets_loader.pc.json pipes_config/<your_workspace>_loader.pc.json\n\n" +
			"and register that file in your workspace's own process_config row. A copy\n" +
			"is not kept in step with the JetStore original; that is the trade.",
	},
	{
		Dir:           "user_flows",
		TokenedAssets: false,
		Doc: "If you needed a change now and JetStore is publishing a fix, do not commit\n" +
			"it. Edit the file in the workspace IDE and leave it there: the save is\n" +
			"recorded in jetsapi.workspace_changes and re-applied over this file at every\n" +
			"container start, and nothing in this install ever sees it. That is what got\n" +
			"committed if you are reading this message.\n\n" +
			"This directory holds two kinds of document and the remedy is otherwise the\n" +
			"same for both. A template's wizard is generated, by `cpipes-contract templates\n" +
			"--project jets/workspace_assets/user_flows`, so editing one is editing the\n" +
			"output of a generator: the change is lost at the next regeneration and the\n" +
			"config the wizard writes stops matching what the template expands to. The\n" +
			"ported flows are hand-written and have no generator, and they are\n" +
			"still JetStore's — they are the application's own screens expressed as\n" +
			"documents, and the escape names they use are resolved by the build.\n\n" +
			"To run a variant of either, author your own flow beside it:\n\n" +
			"    cp user_flows/qc_metrics.uf.json user_flows/<your_workspace>_qc.uf.json\n\n" +
			"and its .ua.json and .form.json under the same key — a projected set has a\n" +
			".apply.json as well, and the documents are read together, so a set missing\n" +
			"one does not load. Your key is yours; the escape names are the build's.\n" +
			"A flow that draws a table needs that table's .tc.json under table_configs/,\n" +
			"which is the group below.",
	},
	{
		Dir:           "table_configs",
		TokenedAssets: false,
		Doc: "If you needed a change now and JetStore is publishing a fix, do not commit\n" +
			"it — edit it in the workspace IDE and leave it as a workspace_changes\n" +
			"override, which this install never sees.\n\n" +
			"A table configuration a JetStore flow draws. `FlowStore.loadTables` reads\n" +
			"these by the key a form's dataTable field names, so a flow whose table is\n" +
			"missing or edited into disagreement fails to load rather than drawing the\n" +
			"wrong columns.\n\n" +
			"To vary one, copy it under a key of your own and point your own flow's form\n" +
			"at that key:\n\n" +
			"    cp table_configs/lfFileKeyStagingTable.tc.json \\\n" +
			"       table_configs/<your_workspace>_file_key_staging.tc.json\n\n" +
			"A table document is keyed by table rather than by flow, so two flows may\n" +
			"name the same one — which is why editing in place is the thing to avoid.",
	},
}

const (
	// ManifestName records what the last install wrote into one directory. It
	// belongs to the workspace, not to JetStore, which is why it is not itself
	// an asset: each workspace's copy describes that workspace's last install
	// and is committed with the assets it describes. There is one per group.
	ManifestName = "jets_assets_manifest.json"

	// OwnershipToken is planted in every data_model asset by the emitters'
	// header (tools/jets_agentic/jets_agentic/header.py). Its absence
	// from a file at a reserved path in a TokenedAssets group means JetStore
	// never put that file there.
	OwnershipToken = "jetstore-owned-asset"

	manifestComment = "Written by install_workspace_assets. Records the hash of each " +
		"JetStore-owned asset as installed, so the next install can tell a stale copy " +
		"(replaced) from a locally edited one (build fails). Commit it with the assets."
)

// Action is what the install did to one asset.
type Action string

const (
	Installed Action = "installed" // the workspace had no copy
	Updated   Action = "updated"   // the workspace had an older, unedited copy
	Unchanged Action = "unchanged" // already byte-identical
	Removed   Action = "removed"   // a retired asset's unedited copy was deleted
)

// RetiredAsset is a path JetStore used to install and no longer ships. Dir is
// one of AssetGroups' directories and Name a file in it, as for an asset.
type RetiredAsset struct {
	Dir  string
	Name string
	// Why is for the reader of this list: when, and what replaced it.
	Why string
}

// RetiredAssets are deleted from a workspace when its copy is unedited; see
// "Retirement" in the package comment. **Append-only**: an entry is what lets an
// install recognise a stale copy in a workspace that has not been installed
// since the retirement, and that may be any number of releases later.
//
// A name here must not also be embedded — Install refuses to run if it is,
// because it would install the file and then delete it.
var RetiredAssets = []RetiredAsset{
	// Retired 2026-10-01. The flow submitted a schema
	// event with a file key the user typed; the Pipeline Status table's *Put
	// Schema Event* dialog does it now, with the key decided by the server.
	{Dir: "user_flows", Name: "registerFileKeyUF.uf.json", Why: "2026-10-01: Put Schema Event on Pipeline Status replaces it"},
	{Dir: "user_flows", Name: "registerFileKeyUF.ua.json", Why: "2026-10-01: Put Schema Event on Pipeline Status replaces it"},
	{Dir: "user_flows", Name: "registerFileKeyUF.form.json", Why: "2026-10-01: Put Schema Event on Pipeline Status replaces it"},
	// Retired 2026-10-01. The three option tables of the
	// add-or-edit steps a UI change removed: Clients & Vendors, Source Configuration and
	// Pipeline Configuration open on their table now, with a + Add button on it.
	{Dir: "table_configs", Name: "ufClientOrVendorOption.tc.json", Why: "2026-10-01: Clients & Vendors opens on the client table"},
	{Dir: "table_configs", Name: "scAddOrEditSourceConfigOption.tc.json", Why: "2026-10-01: Source Configuration opens on its table"},
	{Dir: "table_configs", Name: "pcAddOrEditPipelineConfigOption.tc.json", Why: "2026-10-01: Pipeline Configuration opens on its table"},
	// Release 4.0.4. Start Pipeline no longer chooses merged or historical
	// (injected) data sources: the pipeline configuration names them, with their
	// lookback periods. The step that chose merged sources drew the first two, and
	// the summary listed the historical sources in the third.
	{Dir: "table_configs", Name: "mergeProcessInputTable.tc.json", Why: "2026-10-15, 4.0.4: Start Pipeline no longer chooses merged sources"},
	{Dir: "table_configs", Name: "merged_input_registry_keys.tc.json", Why: "2026-10-15, 4.0.4: Start Pipeline no longer chooses merged sources"},
	{Dir: "table_configs", Name: "spInjectedProcessInput.tc.json", Why: "2026-10-15, 4.0.4: Start Pipeline no longer lists historical sources"},
	// Release 4.1.25. The wizard projected from the map_claim_load_stages
	// template wrote one workspace's pipeline, in that workspace's classes, and
	// had fallen behind its template. It is that workspace's asset now, kept
	// under a key of its own: a copy under this key would be deleted here, or
	// refused when no manifest says the last install left it.
	{Dir: "user_flows", Name: "map_claim_load_stages.uf.json", Why: "4.1.25: a single workspace's wizard, kept by that workspace under its own key"},
	{Dir: "user_flows", Name: "map_claim_load_stages.ua.json", Why: "4.1.25: a single workspace's wizard, kept by that workspace under its own key"},
	{Dir: "user_flows", Name: "map_claim_load_stages.form.json", Why: "4.1.25: a single workspace's wizard, kept by that workspace under its own key"},
	{Dir: "user_flows", Name: "map_claim_load_stages.apply.json", Why: "4.1.25: a single workspace's wizard, kept by that workspace under its own key"},
}

// IsRetired reports whether the workspace-relative fileName is a path in
// RetiredAssets, `user_flows/registerFileKeyUF.uf.json` say. The override sync
// at a start (workspace.SyncWorkspaceFiles) asks it, so that an IDE edit of a
// retired document, kept in jetsapi.workspace_changes, does not write the
// document back after the install deleted it (2026-11-14).
func IsRetired(fileName string) bool {
	cleaned := path.Clean(strings.ReplaceAll(fileName, "\\", "/"))
	for _, r := range RetiredAssets {
		if cleaned == r.Dir+"/"+r.Name {
			return true
		}
	}
	return false
}

// Result reports the disposition of one asset.
type Result struct {
	Dir    string
	Name   string
	Action Action
	// Package is the asset package the file belongs to, "" for JetStore's own
	// assets. A package file's Dir is the directory part of its
	// workspace-relative path, which may be nested (`jet_rules/pricing`), and
	// Name its base name.
	Package string
}

// Conflict is one file the install refuses to overwrite.
type Conflict struct {
	Dir    string
	Name   string
	Path   string
	Reason string
}

// ConflictError carries every conflict found, not just the first: a client
// finding out that one of their files was never theirs should find out about
// all of them in one build, not one per build.
type ConflictError struct {
	WorkspaceDir string
	Conflicts    []Conflict
}

func (e *ConflictError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "refusing to install %d JetStore-owned asset(s) over local changes in %s:\n",
		len(e.Conflicts), e.WorkspaceDir)
	seen := map[string]bool{}
	for _, c := range e.Conflicts {
		fmt.Fprintf(&b, "  %s: %s\n", filepath.Join(c.Dir, c.Name), c.Reason)
		seen[c.Dir] = true
	}
	b.WriteString(
		"\nThese paths are owned by JetStore and are overwritten on every build, so a\n" +
			"change made in place is lost and is not what the compiled workspace contains.\n")
	// Only the groups that actually conflicted get their remedy printed; the
	// other one's advice would be noise at the moment someone is reading this.
	for _, g := range AssetGroups {
		if seen[g.Dir] {
			b.WriteString("\n" + g.Doc + "\n")
		}
	}
	b.WriteString(conflictForceAdvice)
	return b.String()
}

// conflictForceAdvice closes the ConflictError message: what the conflict is,
// and when -force is the answer. **Reworded in release 4.1.26.** It said to
// install once with -force for any difference, and -force replaces every file
// listed with JetStore's version, so a change committed to the repository on
// purpose was lost by following it. Since release 4.1.25 the IDE marks the
// files JetStore installs and a save of one is an override, applied over the
// installed file at every start and never seen by the install
// (wsfile.InstalledNote, jets/datatable/wsfile/installed_assets.go), so the
// message says that an override is not what conflicts, and that -force
// leaves overrides alone.
const conflictForceAdvice = "\nWhat conflicts is the copy in the workspace repository, not a change saved in the\n" +
	"workspace IDE: an IDE save is an override in jetsapi.workspace_changes, applied over\n" +
	"the installed file at every start, and this install never sees it.\n" +
	"\nInstall once with -force, and commit the result, only when no difference listed\n" +
	"above is one to keep: copies that predate the manifest, or a change committed by\n" +
	"mistake. -force replaces every file listed with the JetStore version and discards\n" +
	"the repository's copy; it does not touch an IDE override. A change to keep goes\n" +
	"first in a file of your own, as above, and a file of your own at a path JetStore\n" +
	"owns is renamed."

// Names lists the assets in one group, sorted.
func Names(dir string) ([]string, error) {
	entries, err := assetFS.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Asset returns one embedded asset's bytes.
func Asset(dir, name string) ([]byte, error) {
	return assetFS.ReadFile(filepath.Join(dir, name))
}

type manifest struct {
	Comment string            `json:"_comment"`
	Assets  map[string]string `json:"assets"`
}

// Options tunes an install. The zero value is what the build runs.
type Options struct {
	// DryRun reports what would happen and writes nothing.
	DryRun bool
	// Force adopts the JetStore version over a conflicting file, discarding the
	// workspace's copy. It exists for the one-time adoption of a workspace whose
	// copies predate the manifest, or whose copy was committed by mistake, and
	// is not for the build: a build that needs it is a build that is about to
	// lose someone's work. It does not touch an IDE override, which is in
	// jetsapi.workspace_changes and not in the directory it installs into.
	// It applies to an asset package's files as it does to JetStore's.
	Force bool
	// PackagesDir is the directory the build provides the asset packages in
	// (see package.go). It is read only when the workspace names a package in
	// workspace_control.json, and a workspace that names one with no
	// PackagesDir given fails, naming the package.
	PackagesDir string
}

// Install writes every asset into its directory under workspaceDir, refusing to
// overwrite a file that is neither JetStore's nor what the last install left.
// On conflict nothing is written at all — the guard is checked over every group
// before the first byte lands, so a failed install does not leave a workspace
// half-updated in one directory or updated in one and not the other.
//
// **Since 2026-12-03 it installs the asset packages the workspace names too**
// (package.go), under the same guard and in the same all-or-nothing step: a
// conflict in a package refuses JetStore's assets as well, and the reverse. A
// workspace naming no package is installed exactly as before, and a refusal of
// JetStore's assets alone is still a *ConflictError; when more than one kind
// of refusal is found, they are joined (errors.Join) and each is found with
// errors.As.
func Install(workspaceDir string, opts Options) ([]Result, error) {
	if info, err := os.Stat(workspaceDir); err != nil {
		return nil, fmt.Errorf("workspace %s: %w", workspaceDir, err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("workspace %s is not a directory", workspaceDir)
	}
	// The packages the workspace names, and the build's copy of each, before
	// anything else: a workspace naming a package the build does not provide
	// is a build configured wrongly, and nothing is worth comparing until it
	// is not. A workspace naming none reads no packages directory at all.
	refs, err := WorkspacePackages(workspaceDir)
	if err != nil {
		return nil, err
	}
	var pkgs []*Package
	if len(refs) > 0 {
		if pkgs, err = selectPackages(workspaceDir, opts.PackagesDir, refs); err != nil {
			return nil, err
		}
	}

	plan, results, conflicts, err := planJetStore(workspaceDir, opts)
	if err != nil {
		return nil, err
	}
	var errs []error
	if len(conflicts) > 0 {
		errs = append(errs, &ConflictError{WorkspaceDir: workspaceDir, Conflicts: conflicts})
	}
	var pkgPlans []*packagePlan
	if len(pkgs) > 0 {
		claims, err := checkClaims(workspaceDir, pkgs)
		if err != nil {
			return nil, err
		}
		if len(claims) > 0 {
			errs = append(errs, &ClaimError{Claims: claims})
		}
		for _, pkg := range pkgs {
			pp, pkgResults, pkgConflicts, err := planPackage(workspaceDir, pkg, opts)
			if err != nil {
				return nil, err
			}
			results = append(results, pkgResults...)
			if len(pkgConflicts) > 0 {
				errs = append(errs, &PackageConflictError{
					WorkspaceDir: workspaceDir, Package: pkg.PackageRef, Conflicts: pkgConflicts})
			}
			pkgPlans = append(pkgPlans, pp)
		}
	}
	switch len(errs) {
	case 0:
	case 1:
		// One kind of refusal is returned as itself, so that a workspace naming
		// no package fails exactly as it did before packages existed.
		return results, errs[0]
	default:
		return results, errors.Join(errs...)
	}
	if opts.DryRun {
		return results, nil
	}
	if err := plan.apply(workspaceDir); err != nil {
		return nil, err
	}
	for _, pp := range pkgPlans {
		if err := pp.apply(workspaceDir); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// jetstorePlan is what an install of JetStore's own assets would write and
// delete, per group, once every group (and every package) has been found clean.
type jetstorePlan struct {
	pending   map[string]map[string][]byte
	manifests map[string]manifest
	// removals are retired assets whose copy is what the last install left.
	removals map[string][]string
}

// planJetStore compares every JetStore asset with the workspace's copy and
// decides what the install does to it. It writes nothing.
func planJetStore(workspaceDir string, opts Options) (*jetstorePlan, []Result, []Conflict, error) {
	var (
		results   []Result
		conflicts []Conflict
		plan      = &jetstorePlan{
			pending:   map[string]map[string][]byte{},
			manifests: map[string]manifest{},
			removals:  map[string][]string{},
		}
	)

	for _, g := range AssetGroups {
		names, err := Names(g.Dir)
		if err != nil {
			return nil, nil, nil, err
		}
		targetDir := filepath.Join(workspaceDir, g.Dir)
		prev, err := readManifest(targetDir)
		if err != nil {
			return nil, nil, nil, err
		}
		groupPending := map[string][]byte{}
		next := manifest{Comment: manifestComment, Assets: map[string]string{}}
		shipped := make(map[string]bool, len(names))
		for _, name := range names {
			shipped[name] = true
		}

		for _, name := range names {
			want, err := Asset(g.Dir, name)
			if err != nil {
				return nil, nil, nil, err
			}
			wantSum := sum(want)
			next.Assets[name] = wantSum
			path := filepath.Join(targetDir, name)

			got, err := os.ReadFile(path)
			switch {
			case os.IsNotExist(err):
				groupPending[name] = want
				results = append(results, Result{Dir: g.Dir, Name: name, Action: Installed})
				continue
			case err != nil:
				return nil, nil, nil, err
			}

			gotSum := sum(got)
			switch {
			case gotSum == wantSum:
				results = append(results, Result{Dir: g.Dir, Name: name, Action: Unchanged})
			case opts.Force || prev.Assets[name] == gotSum:
				groupPending[name] = want
				results = append(results, Result{Dir: g.Dir, Name: name, Action: Updated})
			default:
				conflicts = append(conflicts, Conflict{
					Dir: g.Dir, Name: name, Path: path,
					Reason: reason(got, prev.Assets[name] != "", g.TokenedAssets),
				})
			}
		}
		// Retired assets. `next` is built from the embedded names alone, so a
		// retired name never reaches the new manifest: deleting the file and
		// dropping its entry are one decision, and a refused install writes
		// neither.
		var groupRemovals []string
		for _, r := range RetiredAssets {
			if r.Dir != g.Dir {
				continue
			}
			if shipped[r.Name] {
				return nil, nil, nil, fmt.Errorf("%s is both shipped and listed in RetiredAssets",
					filepath.Join(r.Dir, r.Name))
			}
			path := filepath.Join(targetDir, r.Name)
			got, err := os.ReadFile(path)
			switch {
			case os.IsNotExist(err):
				continue
			case err != nil:
				return nil, nil, nil, err
			}
			recorded := prev.Assets[r.Name]
			if opts.Force || (recorded != "" && sum(got) == recorded) {
				groupRemovals = append(groupRemovals, r.Name)
				results = append(results, Result{Dir: g.Dir, Name: r.Name, Action: Removed})
				continue
			}
			conflicts = append(conflicts, Conflict{
				Dir: g.Dir, Name: r.Name, Path: path,
				Reason: retiredReason(recorded != ""),
			})
		}
		plan.removals[g.Dir] = groupRemovals
		plan.pending[g.Dir] = groupPending
		plan.manifests[g.Dir] = next
	}
	return plan, results, conflicts, nil
}

// apply writes what planJetStore decided.
func (p *jetstorePlan) apply(workspaceDir string) error {
	for _, g := range AssetGroups {
		targetDir := filepath.Join(workspaceDir, g.Dir)
		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return err
		}
		for name, data := range p.pending[g.Dir] {
			if err := os.WriteFile(filepath.Join(targetDir, name), data, 0644); err != nil {
				return err
			}
		}
		for _, name := range p.removals[g.Dir] {
			if err := os.Remove(filepath.Join(targetDir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := writeManifest(targetDir, p.manifests[g.Dir]); err != nil {
			return err
		}
	}
	return nil
}

// reason names which conflict this is, because the fix differs. In a group
// whose assets carry no ownership token there are only two states to tell
// apart, not three, and saying "JetStore did not install this" on the evidence
// of a missing header JetStore never writes would be a false diagnosis.
func reason(got []byte, hadManifestEntry bool, tokened bool) string {
	if tokened && !bytes.Contains(got, []byte(OwnershipToken)) {
		return "a file JetStore did not install (it carries no " + OwnershipToken +
			" header) sits at a path JetStore owns"
	}
	if hadManifestEntry {
		return "a JetStore-installed file has been modified since it was installed"
	}
	return "a JetStore-owned file differs from the one being installed, and no " +
		ManifestName + " entry says what the last install left here"
}

// retiredReason is reason's counterpart for a path JetStore no longer ships. There is no
// header to consult — the asset's bytes have left the embed — so the manifest
// is the only evidence, and the two cases are the two a manifest can tell apart.
func retiredReason(hadManifestEntry bool) string {
	if hadManifestEntry {
		return "a file JetStore has retired has been modified since it was installed, " +
			"so it is not deleted; move your change to a file of your own and delete this one"
	}
	return "a file sits at a path JetStore has retired, and no " + ManifestName +
		" entry says the last install left it there; if it is yours, rename it"
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func readManifest(targetDir string) (manifest, error) {
	data, err := os.ReadFile(filepath.Join(targetDir, ManifestName))
	return decodeManifest(data, err)
}

// decodeManifest is readManifest's reading of a manifest's bytes, data, as
// read with err, for readManifestFS too: an absent manifest is an empty one.
func decodeManifest(data []byte, err error) (manifest, error) {
	m := manifest{Assets: map[string]string{}}
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		// A manifest we cannot read is not a reason to guess: treat it as
		// absent, which makes every difference a conflict rather than an
		// overwrite.
		return manifest{Assets: map[string]string{}}, nil
	}
	if m.Assets == nil {
		m.Assets = map[string]string{}
	}
	return m, nil
}

func writeManifest(targetDir string, m manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(targetDir, ManifestName), append(data, '\n'), 0644)
}
