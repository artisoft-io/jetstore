package workspace_assets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A second asset package, installed beside JetStore's own (2026-12-03).
//
// JetStore's assets are one package: embedded in the binary, installed into
// every workspace. A second package is a reference workspace's content —
// a data model, rules, pipeline configurations, public lookups, flows, table
// documents, registry rows and reports — that several client workspaces take
// at a version of their choosing. It differs from JetStore's in three ways and
// is the same in everything else:
//
//   - **It is read from a directory the build provides, not from the binary.**
//     The build fetches the release the workspace pins and passes its directory
//     (Options.PackagesDir; the command's -packages flag or PackagesDirEnv).
//     How the release reaches the build is the deployment's business; JetStore
//     reads a directory.
//   - **It is installed only into a workspace that names it.** The workspace's
//     workspace_control.json carries
//
//     "asset_packages": [{"name": "example_pkg", "version": "1.2.0"}]
//
//     and a workspace naming none receives nothing and reads no packages
//     directory. A workspace naming a package and version the build does not
//     provide fails, naming both (MissingPackageError).
//   - **Its files may be nested**, because a rule tree is: the package's tree
//     mirrors workspace-relative paths, under PackageDirs only.
//
// The same: the three states of an existing file (identical, stale against the
// last install's manifest and replaced, edited and refused by name), the same
// retirement on the manifest's evidence, the same -force, and the same
// all-or-nothing install, with JetStore's assets, in Install.
//
// **Its record never mixes with JetStore's.** Each package has its own
// manifest, at PackageManifestPath in the workspace, which also records the
// package's name and version. JetStore's manifests stay in its group
// directories and list JetStore's assets only.
//
// **One path, one owner.** Two packages claiming one path refuse the install,
// naming the path and both (ClaimError), whether the two are JetStore and a
// package or two packages. JetStore's claim is every path it ships, every path
// it has retired, and its manifests; a package's is every path it ships and
// every path its last install recorded, so that a path one package has just
// dropped is not taken by another in the same install.

const (
	// PackageDescriptorName is the file at a package's root that names it:
	//
	//	{"name": "example_pkg", "version": "1.2.0"}
	//
	// The install checks it against what the workspace names, so a directory
	// holding the wrong release fails rather than installing it.
	PackageDescriptorName = "jets_asset_package.json"

	// PackagesDirEnv names the packages directory when the command's -packages
	// flag does not.
	PackagesDirEnv = "JETS_ASSET_PACKAGES_DIR"

	// PackageManifestDir is the workspace directory holding one manifest per
	// installed package, <name>.manifest.json. No package may ship into it.
	PackageManifestDir = "asset_packages"

	// PackageOwnershipToken is carried by every package file whose kind can
	// carry a comment (PackageTokenedSuffixes): a `#` comment in a .jr, a `--`
	// comment in a .sql. Its absence from a file at a path a package owns
	// means the package never put that file there. JetStore's own token is
	// OwnershipToken, and the two are distinct so that neither reads as the
	// other's evidence.
	PackageOwnershipToken = "jets-package-asset"

	// workspaceControlName is the workspace file that names the packages.
	workspaceControlName = "workspace_control.json"

	packageManifestComment = "Written by install_workspace_assets. Records the hash of each " +
		"file of this asset package as installed, so the next install can tell a stale copy " +
		"(replaced) from a locally edited one (build fails). Commit it with the files."
)

// PackageDirs are the workspace directories a package installs into. A
// package's tree mirrors the workspace: its file jet_rules/pricing/main.jr is
// installed as the workspace's jet_rules/pricing/main.jr. Anything else at the
// package's root (its descriptor, a README, a directory not listed here) is not
// installed.
//
// lookups/ is for the public lookup files a package may ship; a lookup a
// client must supply under licence is not in the package at all.
// process_config/ carries registry rows as .sql: update_db -initWorkspaceDb
// loads every file in that directory but base__workspace_init_db.sql, so a
// package's file there is loaded with the client's own, and is named so that
// it collides with none of them. Since 2026-12-03 the base init
// (-initBaseWorkspaceDb, which a compile and a release run) also loads every
// .sql under process_config/ that a package's manifest records, after the
// workspace's base script (update_db's packageInitScripts), so a package's
// registry is current at every compile. reports/ carries report SQL; reports/config.json
// is the workspace's and a package that ships one claims it.
var PackageDirs = []string{
	"data_model",
	"jet_rules",
	"pipes_config",
	"lookups",
	"user_flows",
	"table_configs",
	"process_config",
	"reports",
}

// WorkspaceOnlyPaths are paths under PackageDirs that only the workspace may
// hold, so a package that ships one is refused rather than installed.
// lookups/manifest.yaml is the workspace's record of the lookup files it
// supplies under its own licence (the compile checks each supplied file
// against it): a package owning it would decide what the workspace attests.
var WorkspaceOnlyPaths = []string{
	"lookups/manifest.yaml",
}

// PackageTokenedSuffixes are the file kinds that carry PackageOwnershipToken,
// and must: a package whose .jr or .sql file lacks it is refused, because the
// token's absence from a workspace copy is only evidence if every shipped copy
// has it. Every other kind (.json, .csv) is evidenced by the manifest alone,
// as JetStore's .pc.json and user flows are: a JSON document's schema may not
// admit a field for it, and a csv has no comment syntax.
var PackageTokenedSuffixes = []string{".jr", ".sql"}

// isTokenedPackageFile reports whether the package file at the slash-separated
// path rel must carry PackageOwnershipToken.
func isTokenedPackageFile(rel string) bool {
	for _, s := range PackageTokenedSuffixes {
		if strings.HasSuffix(rel, s) {
			return true
		}
	}
	return false
}

// PackageManifestPath is the workspace-relative path of the package name's
// manifest.
func PackageManifestPath(name string) string {
	return PackageManifestDir + "/" + name + ".manifest.json"
}

// PackageRef names a package and the version of it a workspace takes.
type PackageRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (r PackageRef) String() string {
	return fmt.Sprintf("%s version %s", r.Name, r.Version)
}

var (
	// A name is a file name in PackageManifestDir and appears in messages, so
	// it is kept to what needs no quoting.
	packageNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	packageVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

func (r PackageRef) validate(where string) error {
	if !packageNameRe.MatchString(r.Name) {
		return fmt.Errorf("%s: asset package name %q is not valid (lower-case letters, digits, '_' and '-')",
			where, r.Name)
	}
	if !packageVersionRe.MatchString(r.Version) {
		return fmt.Errorf("%s: asset package %s has no valid version (got %q)", where, r.Name, r.Version)
	}
	return nil
}

// WorkspacePackages reads the asset packages the workspace at workspaceDir
// names in workspace_control.json's "asset_packages". A workspace with no
// workspace_control.json, or one without the key, names none.
func WorkspacePackages(workspaceDir string) ([]PackageRef, error) {
	where := filepath.Join(workspaceDir, workspaceControlName)
	data, err := os.ReadFile(where)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var wc struct {
		AssetPackages []PackageRef `json:"asset_packages"`
	}
	if err := json.Unmarshal(data, &wc); err != nil {
		return nil, fmt.Errorf("while reading the asset packages %s names: %w", where, err)
	}
	seen := map[string]bool{}
	for _, r := range wc.AssetPackages {
		if err := r.validate(where); err != nil {
			return nil, err
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("%s names asset package %s more than once", where, r.Name)
		}
		seen[r.Name] = true
	}
	return wc.AssetPackages, nil
}

// Package is one package as the build provides it.
type Package struct {
	PackageRef
	// Root is the directory holding PackageDescriptorName.
	Root string
	// Files are the files installed, as slash-separated workspace-relative
	// paths, sorted.
	Files []string
}

// LoadPackage reads the package whose root is root: its descriptor, and the
// files under PackageDirs. Hidden files and directories (a name starting with
// '.') are not part of a package. A symbolic link, or a .jr or .sql without
// PackageOwnershipToken, refuses the package, naming every such file.
func LoadPackage(root string) (*Package, error) {
	descPath := filepath.Join(root, PackageDescriptorName)
	data, err := os.ReadFile(descPath)
	if err != nil {
		return nil, fmt.Errorf("asset package at %s: %w", root, err)
	}
	var ref PackageRef
	if err := json.Unmarshal(data, &ref); err != nil {
		return nil, fmt.Errorf("while reading %s: %w", descPath, err)
	}
	if err := ref.validate(descPath); err != nil {
		return nil, err
	}
	pkg := &Package{PackageRef: ref, Root: root}
	var problems []string
	for _, dir := range PackageDirs {
		top := filepath.Join(root, dir)
		info, err := os.Lstat(top)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			problems = append(problems, dir+": not a directory")
			continue
		}
		err = fs.WalkDir(os.DirFS(root), dir, func(rel string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			switch {
			case d.IsDir():
				return nil
			case d.Type()&fs.ModeSymlink != 0:
				problems = append(problems, rel+": a symbolic link; a package ships files")
				return nil
			case !d.Type().IsRegular():
				problems = append(problems, rel+": not a regular file")
				return nil
			case slices.Contains(WorkspaceOnlyPaths, rel):
				problems = append(problems, rel+": the workspace's own file; a package never ships it")
				return nil
			}
			if isTokenedPackageFile(rel) {
				content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
				if err != nil {
					return err
				}
				if !bytes.Contains(content, []byte(PackageOwnershipToken)) {
					problems = append(problems, rel+": carries no "+PackageOwnershipToken+" header")
					return nil
				}
			}
			pkg.Files = append(pkg.Files, rel)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("while reading asset package %s at %s: %w", ref, root, err)
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("asset package %s at %s is not installable:\n  %s",
			ref, root, strings.Join(problems, "\n  "))
	}
	sort.Strings(pkg.Files)
	return pkg, nil
}

// LoadPackages reads every package in dir: dir itself when it holds a
// PackageDescriptorName, and otherwise each immediate subdirectory that holds
// one. Two copies of one name and version refuse, naming both directories, and
// so does a symbolic link in dir, naming it. Install reads only the packages a
// workspace names (selectPackages); this reads them all.
func LoadPackages(dir string) ([]*Package, error) {
	provided, err := scanPackages(dir)
	if err != nil {
		return nil, err
	}
	var pkgs []*Package
	roots := map[PackageRef]string{}
	for _, pp := range provided {
		if pp.err != nil {
			return nil, pp.err
		}
		if other, ok := roots[pp.ref]; ok {
			return nil, fmt.Errorf("asset package %s is provided twice, at %s and at %s", pp.ref, other, pp.root)
		}
		roots[pp.ref] = pp.root
		pkg, err := LoadPackage(pp.root)
		if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

// providedPackage is a package in the packages directory as its descriptor
// names it, before any of its files is read. err is why its descriptor could
// not be read, and ref is then empty.
type providedPackage struct {
	ref  PackageRef
	root string
	err  error
}

// scanPackages reads the descriptors of the packages in dir, as LoadPackages
// finds them, and nothing else. A symbolic link among dir's entries refuses
// the directory, naming it: a package is a directory of files, and a link
// would install whatever it points at.
func scanPackages(dir string) ([]providedPackage, error) {
	if _, err := os.Stat(filepath.Join(dir, PackageDescriptorName)); err == nil {
		ref, err := readPackageDescriptor(dir)
		return []providedPackage{{ref: ref, root: dir, err: err}}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("asset packages directory: %w", err)
	}
	var (
		provided []providedPackage
		links    []string
	)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		root := filepath.Join(dir, e.Name())
		if e.Type()&fs.ModeSymlink != 0 {
			links = append(links, root)
			continue
		}
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, PackageDescriptorName)); err != nil {
			continue
		}
		ref, err := readPackageDescriptor(root)
		provided = append(provided, providedPackage{ref: ref, root: root, err: err})
	}
	if len(links) > 0 {
		return nil, fmt.Errorf("asset packages directory %s holds symbolic link(s), and a package is a directory of files:\n  %s",
			dir, strings.Join(links, "\n  "))
	}
	return provided, nil
}

// readPackageDescriptor reads and checks the descriptor of the package whose
// root is root.
func readPackageDescriptor(root string) (PackageRef, error) {
	descPath := filepath.Join(root, PackageDescriptorName)
	data, err := os.ReadFile(descPath)
	if err != nil {
		return PackageRef{}, fmt.Errorf("asset package at %s: %w", root, err)
	}
	var ref PackageRef
	if err := json.Unmarshal(data, &ref); err != nil {
		return PackageRef{}, fmt.Errorf("while reading %s: %w", descPath, err)
	}
	if err := ref.validate(descPath); err != nil {
		return PackageRef{}, err
	}
	return ref, nil
}

// MissingPackageError is a workspace naming a package and version the build
// does not provide.
type MissingPackageError struct {
	WorkspaceDir string
	// PackagesDir is the directory the build provided, "" when it gave none.
	PackagesDir string
	Missing     []PackageRef
	// Provided is what PackagesDir does hold.
	Provided []PackageRef
	// Unreadable are the packages in PackagesDir whose descriptor could not
	// be read, as "<root>: <why>": one of them may be the one named.
	Unreadable []string
}

func (e *MissingPackageError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s names %d asset package(s) the build does not provide:\n",
		filepath.Join(e.WorkspaceDir, workspaceControlName), len(e.Missing))
	for _, r := range e.Missing {
		fmt.Fprintf(&b, "  %s\n", r)
	}
	if e.PackagesDir == "" {
		fmt.Fprintf(&b, "No packages directory was given (-packages, or %s): the build must provide "+
			"each package the workspace names, at the version it names.", PackagesDirEnv)
		return b.String()
	}
	if len(e.Provided) == 0 && len(e.Unreadable) == 0 {
		fmt.Fprintf(&b, "%s provides no asset package.", e.PackagesDir)
		return b.String()
	}
	fmt.Fprintf(&b, "%s provides:\n", e.PackagesDir)
	for _, r := range e.Provided {
		fmt.Fprintf(&b, "  %s\n", r)
	}
	if len(e.Unreadable) > 0 {
		b.WriteString("and holds package(s) whose descriptor could not be read:\n")
		for _, u := range e.Unreadable {
			fmt.Fprintf(&b, "  %s\n", u)
		}
	}
	b.WriteString("The build must provide each package the workspace names, at the version it names.")
	return b.String()
}

// selectPackages finds, in packagesDir, the package for each of refs, and
// reads those packages only: a package the workspace does not take is not its
// install's to refuse. Two copies of a named one refuse, naming both.
func selectPackages(workspaceDir, packagesDir string, refs []PackageRef) ([]*Package, error) {
	if packagesDir == "" {
		return nil, &MissingPackageError{WorkspaceDir: workspaceDir, Missing: refs}
	}
	scanned, err := scanPackages(packagesDir)
	if err != nil {
		return nil, err
	}
	roots := map[PackageRef][]string{}
	var (
		provided   []PackageRef
		unreadable []string
	)
	for _, pp := range scanned {
		if pp.err != nil {
			unreadable = append(unreadable, pp.err.Error())
			continue
		}
		if len(roots[pp.ref]) == 0 {
			provided = append(provided, pp.ref)
		}
		roots[pp.ref] = append(roots[pp.ref], pp.root)
	}
	var (
		pkgs    []*Package
		missing []PackageRef
	)
	for _, r := range refs {
		switch rs := roots[r]; len(rs) {
		case 0:
			missing = append(missing, r)
		case 1:
			pkg, err := LoadPackage(rs[0])
			if err != nil {
				return nil, err
			}
			pkgs = append(pkgs, pkg)
		default:
			return nil, fmt.Errorf("asset package %s is provided twice, at %s and at %s", r, rs[0], rs[1])
		}
	}
	if len(missing) > 0 {
		sort.Slice(provided, func(i, j int) bool { return provided[i].String() < provided[j].String() })
		return nil, &MissingPackageError{WorkspaceDir: workspaceDir, PackagesDir: packagesDir,
			Missing: missing, Provided: provided, Unreadable: unreadable}
	}
	return pkgs, nil
}

// packageManifest is a package's record of its last install in one workspace.
// Its assets are keyed by workspace-relative path.
type packageManifest struct {
	Comment string            `json:"_comment"`
	Package string            `json:"package"`
	Version string            `json:"version"`
	Assets  map[string]string `json:"assets"`
	// Retired are the paths an install of this package has retired: recorded
	// by an earlier install and not shipped by a later one (2026-12-03). They
	// are what JetStore's RetiredAssets are for its own assets: the paths an
	// override from the workspace IDE must not write back at a start
	// (Retirements). A path leaves the list when a version ships it again,
	// and is not treated as retired while any manifest records it as an asset
	// (another package, or JetStore, has taken it). Omitted when empty, so that a
	// package that has retired nothing writes the manifest it always wrote.
	Retired []string `json:"retired,omitempty"`
}

// decodePackageManifest reads a package manifest's bytes as decodeManifest
// reads a group's: absent or unreadable is empty, so every difference is a
// conflict rather than an overwrite. A recorded path that is not a clean
// relative path under PackageDirs is dropped, since the install would not
// write it and must not delete it.
func decodePackageManifest(data []byte, err error) (packageManifest, error) {
	m := packageManifest{Assets: map[string]string{}}
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return packageManifest{Assets: map[string]string{}}, nil
	}
	assets := map[string]string{}
	for rel, hash := range m.Assets {
		if hash != "" && isPackagePath(rel) {
			assets[rel] = hash
		}
	}
	m.Assets = assets
	m.Retired = cleanRetired(m.Retired, assets)
	return m, nil
}

// cleanRetired is retired with every path that is not a package path, or that
// assets records, removed, de-duplicated and sorted.
func cleanRetired(retired []string, assets map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, rel := range retired {
		if !isPackagePath(rel) || assets[rel] != "" || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

// isPackagePath reports whether rel is a clean, slash-separated path of a file
// under one of PackageDirs.
func isPackagePath(rel string) bool {
	if rel == "" || path.Clean(rel) != rel || path.IsAbs(rel) || strings.HasPrefix(rel, "../") {
		return false
	}
	top, rest, ok := strings.Cut(rel, "/")
	if !ok || rest == "" {
		return false
	}
	for _, d := range PackageDirs {
		if d == top {
			return true
		}
	}
	return false
}

func readPackageManifest(workspaceDir, name string) (packageManifest, error) {
	data, err := os.ReadFile(filepath.Join(workspaceDir, filepath.FromSlash(PackageManifestPath(name))))
	return decodePackageManifest(data, err)
}

// installedPackageManifests reads every package manifest in the workspace,
// by package name. The manifests are the evidence of what is installed, as
// for JetStore's: a package the workspace has stopped naming still owns what
// its last install recorded until that record is removed.
func installedPackageManifests(workspace fs.FS) (map[string]packageManifest, error) {
	entries, err := fs.ReadDir(workspace, PackageManifestDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]packageManifest{}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".manifest.json")
		if e.IsDir() || !ok || !packageNameRe.MatchString(name) {
			continue
		}
		data, err := fs.ReadFile(workspace, PackageManifestDir+"/"+e.Name())
		m, err := decodePackageManifest(data, err)
		if err != nil {
			return nil, err
		}
		out[name] = m
	}
	return out, nil
}

// packagePlan is what installing one package would write and delete.
type packagePlan struct {
	pkg      *Package
	pending  map[string][]byte
	removals []string
	manifest packageManifest
}

// planPackage compares every file of pkg with the workspace's copy, and every
// path the last install recorded and pkg no longer ships, as planJetStore does
// for JetStore's assets. It writes nothing.
func planPackage(workspaceDir string, pkg *Package, opts Options) (*packagePlan, []Result, []Conflict, error) {
	prev, err := readPackageManifest(workspaceDir, pkg.Name)
	if err != nil {
		return nil, nil, nil, err
	}
	plan := &packagePlan{
		pkg:     pkg,
		pending: map[string][]byte{},
		manifest: packageManifest{Comment: packageManifestComment, Package: pkg.Name,
			Version: pkg.Version, Assets: map[string]string{}},
	}
	var (
		results   []Result
		conflicts []Conflict
	)
	result := func(rel string, a Action) Result {
		return Result{Dir: path.Dir(rel), Name: path.Base(rel), Action: a, Package: pkg.Name}
	}
	conflict := func(rel, target, reason string) Conflict {
		return Conflict{Dir: path.Dir(rel), Name: path.Base(rel), Path: target, Reason: reason}
	}
	shipped := make(map[string]bool, len(pkg.Files))
	for _, rel := range pkg.Files {
		shipped[rel] = true
		want, err := os.ReadFile(filepath.Join(pkg.Root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, nil, nil, err
		}
		wantSum := sum(want)
		plan.manifest.Assets[rel] = wantSum
		target := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		got, err := os.ReadFile(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			plan.pending[rel] = want
			results = append(results, result(rel, Installed))
			continue
		case err != nil:
			return nil, nil, nil, err
		}
		gotSum := sum(got)
		switch {
		case gotSum == wantSum:
			results = append(results, result(rel, Unchanged))
		case opts.Force || prev.Assets[rel] == gotSum:
			plan.pending[rel] = want
			results = append(results, result(rel, Updated))
		default:
			conflicts = append(conflicts, conflict(rel, target,
				packageReason(pkg.Name, got, prev.Assets[rel] != "", isTokenedPackageFile(rel))))
		}
	}
	// Retirement: a path the last install recorded and this version does not
	// ship. The manifest is the whole evidence, as for JetStore's
	// RetiredAssets, and the path leaves the manifest with the file.
	retired := make([]string, 0, len(prev.Assets))
	for rel := range prev.Assets {
		if !shipped[rel] {
			retired = append(retired, rel)
		}
	}
	sort.Strings(retired)
	// The new manifest keeps what earlier installs retired, and adds what this
	// one retires, whether or not the workspace still holds a copy: an IDE
	// override of the path must not bring it back either way.
	plan.manifest.Retired = cleanRetired(append(append([]string{}, prev.Retired...), retired...),
		plan.manifest.Assets)
	for _, rel := range retired {
		target := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		got, err := os.ReadFile(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, nil, nil, err
		}
		if opts.Force || sum(got) == prev.Assets[rel] {
			plan.removals = append(plan.removals, rel)
			results = append(results, result(rel, Removed))
			continue
		}
		conflicts = append(conflicts, conflict(rel, target,
			"a file this package no longer ships has been modified since it was installed, "+
				"so it is not deleted; move your change to a file of your own and delete this one"))
	}
	return plan, results, conflicts, nil
}

// apply writes what planPackage decided, and the package's manifest.
func (p *packagePlan) apply(workspaceDir string) error {
	for rel, data := range p.pending {
		target := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return err
		}
	}
	for _, rel := range p.removals {
		if err := os.Remove(filepath.Join(workspaceDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	target := filepath.Join(workspaceDir, filepath.FromSlash(PackageManifestPath(p.pkg.Name)))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p.manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(data, '\n'), 0644)
}

// packageReason is reason for a package's file.
func packageReason(name string, got []byte, hadManifestEntry, tokened bool) string {
	if tokened && !bytes.Contains(got, []byte(PackageOwnershipToken)) {
		return "a file the asset package did not install (it carries no " + PackageOwnershipToken +
			" header) sits at a path the package owns"
	}
	if hadManifestEntry {
		return "a file installed by the asset package has been modified since it was installed"
	}
	return "a file differs from the asset package's, and no " + PackageManifestPath(name) +
		" entry says what the last install left here"
}

// PackageConflictError is ConflictError for one package's files.
type PackageConflictError struct {
	WorkspaceDir string
	Package      PackageRef
	Conflicts    []Conflict
}

func (e *PackageConflictError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "refusing to install %d file(s) of asset package %s over local changes in %s:\n",
		len(e.Conflicts), e.Package, e.WorkspaceDir)
	for _, c := range e.Conflicts {
		fmt.Fprintf(&b, "  %s: %s\n", path.Join(c.Dir, c.Name), c.Reason)
	}
	fmt.Fprintf(&b, "\nThese paths are owned by asset package %s and are overwritten on every build,\n"+
		"so a change made in place is lost and is not what the compiled workspace contains.\n"+
		"Put a change in a file of your own beside the package's, under a name of your own,\n"+
		"and import or register that file instead: a rule file imports the package's, a\n"+
		"pipeline configuration or a flow is copied under your own key. A fix the package\n"+
		"needs is a new release of the package, taken by changing the version in\n"+
		"workspace_control.json.\n", e.Package.Name)
	b.WriteString("\nWhat conflicts is the copy in the workspace repository, not a change saved in the\n" +
		"workspace IDE, which is an override this install never sees. Install once with\n" +
		"-force, and commit the result, only when no difference listed above is one to keep:\n" +
		"-force replaces every file listed with the package's version.")
	return b.String()
}

// Claim is one workspace path that more than one package ships or owns.
type Claim struct {
	Path string
	// Owners are "JetStore" and package names with their versions, in the order
	// found: JetStore first, then the packages in the order the workspace
	// names them.
	Owners []string
}

// ClaimError refuses an install in which a path has two owners.
type ClaimError struct {
	Claims []Claim
}

func (e *ClaimError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "refusing to install: %d path(s) are claimed by more than one asset package:\n", len(e.Claims))
	for _, c := range e.Claims {
		fmt.Fprintf(&b, "  %s: claimed by %s\n", c.Path, strings.Join(c.Owners, " and by "))
	}
	b.WriteString("\nA workspace path belongs to one package, so the install cannot tell whose version\n" +
		"to keep. The package that shipped the path second must rename its file; until it does,\n" +
		"a workspace cannot take both. -force does not change this.\n" +
		"\nA package installed earlier and no longer named keeps its paths through its manifest.\n" +
		"If the workspace has dropped or renamed it, delete that manifest and the files it\n" +
		"records, in one commit, and install again.")
	return b.String()
}

// jetstoreOwner names JetStore's own assets in a Claim.
const jetstoreOwner = "JetStore"

// jetstoreClaims are the workspace paths JetStore's install owns: every asset
// it ships, every one it has retired, and each group's manifest.
func jetstoreClaims() (map[string]bool, error) {
	claims := map[string]bool{}
	for _, g := range AssetGroups {
		names, err := Names(g.Dir)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			claims[g.Dir+"/"+n] = true
		}
		claims[g.Dir+"/"+ManifestName] = true
	}
	for _, r := range RetiredAssets {
		claims[r.Dir+"/"+r.Name] = true
	}
	return claims, nil
}

// checkClaims finds every path of the workspace claimed by more than one of
// JetStore, pkgs, and the packages installed earlier. A package's claim is
// what it ships now and what its last install in this workspace recorded.
//
// **A package installed earlier and no longer named still owns its paths**,
// through its manifest, which InstalledAsset and the IDE read whether the
// workspace names the package or not. So a workspace that drops or renames a
// package and takes another shipping one of its paths is refused here, naming
// both, rather than refused as an edit of the new package's file, or, under
// -force, left with two manifests recording the path. -force does not bypass
// this. A claim between two such earlier packages alone is not this install's
// to report.
func checkClaims(workspaceDir string, pkgs []*Package) ([]Claim, error) {
	js, err := jetstoreClaims()
	if err != nil {
		return nil, err
	}
	owners := map[string][]string{}
	// current is a path claimed by JetStore or by a package being installed.
	current := map[string]bool{}
	for p := range js {
		owners[p] = []string{jetstoreOwner}
		current[p] = true
	}
	named := map[string]bool{}
	for _, pkg := range pkgs {
		named[pkg.Name] = true
		prev, err := readPackageManifest(workspaceDir, pkg.Name)
		if err != nil {
			return nil, err
		}
		owner := pkg.PackageRef.String()
		claimed := map[string]bool{}
		for _, rel := range pkg.Files {
			claimed[rel] = true
		}
		for rel := range prev.Assets {
			claimed[rel] = true
		}
		for rel := range claimed {
			owners[rel] = append(owners[rel], owner)
			current[rel] = true
		}
	}
	installed, err := installedPackageManifests(os.DirFS(workspaceDir))
	if err != nil {
		return nil, err
	}
	for _, name := range sortedNames(installed) {
		if named[name] {
			continue
		}
		m := installed[name]
		owner := fmt.Sprintf("%s version %s, installed earlier and no longer named (%s)",
			name, m.Version, PackageManifestPath(name))
		for rel := range m.Assets {
			owners[rel] = append(owners[rel], owner)
		}
	}
	var claims []Claim
	for p, o := range owners {
		if len(o) > 1 && current[p] {
			claims = append(claims, Claim{Path: p, Owners: o})
		}
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].Path < claims[j].Path })
	return claims, nil
}
