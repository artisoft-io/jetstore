package workspace_assets

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The package these tests install, as its files: one per directory a
// reference workspace needs, nested where a rule tree is, the tokened kinds
// carrying the token and the others not.
func examplePackageFiles(version string) map[string]string {
	return map[string]string{
		"data_model/example_pkg_model.jr":                  "# " + PackageOwnershipToken + ": example_pkg\nclass a {}\n",
		"jet_rules/pricing/main.jr":                        "# " + PackageOwnershipToken + ": example_pkg " + version + "\nrule r {}\n",
		"jet_rules/pricing/helpers.jr":                     "# " + PackageOwnershipToken + "\n",
		"pipes_config/example_pkg_loader.pc.json":          `{"version": "` + version + `"}`,
		"lookups/public_codes.csv":                         "code,label\n1,one\n",
		"user_flows/example_pkg_flow.uf.json":              `{"flow": "example"}`,
		"table_configs/example_pkg_table.tc.json":          `{"table": "example"}`,
		"process_config/example_pkg_workspace_init_db.sql": "-- " + PackageOwnershipToken + "\nSELECT 1\n",
		"reports/example_pkg_report.sql":                   "-- " + PackageOwnershipToken + "\nSELECT 2\n",
	}
}

// writePackage writes a package named name at version into root, with the
// given files, plus what a package's root may hold and is not installed: a
// README, a directory outside PackageDirs, and a hidden file.
func writePackage(t *testing.T, root, name, version string, files map[string]string) {
	t.Helper()
	desc, _ := json.Marshal(PackageRef{Name: name, Version: version})
	all := map[string]string{
		PackageDescriptorName:    string(desc),
		"README.md":              "# not installed",
		"docs/notes.md":          "not installed",
		"jet_rules/.gitkeep":     "",
		"workspace_control.json": `{"workspace_name": "the_reference"}`,
	}
	for k, v := range files {
		all[k] = v
	}
	for rel, content := range all {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// nameInControl writes the workspace's workspace_control.json, in the shape a
// workspace's has, naming refs ("asset_packages" is left out when there are
// none, as in a workspace that names none).
func nameInControl(t *testing.T, ws string, refs ...PackageRef) {
	t.Helper()
	wc := map[string]any{
		"workspace_name": "a_client_ws",
		"rule_sets":      []string{"jet_rules/main.jr"},
		"rule_sequences": []any{},
	}
	if len(refs) > 0 {
		wc["asset_packages"] = refs
	}
	data, _ := json.MarshalIndent(wc, "", "  ")
	if err := os.WriteFile(filepath.Join(ws, workspaceControlName), data, 0644); err != nil {
		t.Fatal(err)
	}
}

var examplePkg = PackageRef{Name: "example_pkg", Version: "1.0.0"}

// packagesDir is a packages directory holding example_pkg at the given
// versions, one subdirectory each, as a build that fetched them provides it.
func packagesDir(t *testing.T, versions ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, v := range versions {
		writePackage(t, filepath.Join(dir, "example_pkg-"+v), "example_pkg", v, examplePackageFiles(v))
	}
	return dir
}

func readPkgManifest(t *testing.T, ws, name string) packageManifest {
	t.Helper()
	m, err := readPackageManifest(ws, name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func packageResults(results []Result) map[string]Action {
	out := map[string]Action{}
	for _, r := range results {
		if r.Package != "" {
			out[r.Dir+"/"+r.Name] = r.Action
		}
	}
	return out
}

// A workspace naming the package gets every file of it, at its
// workspace-relative path, and nothing from the package root that is not
// under PackageDirs. Its record is a manifest of its own; JetStore's manifests
// do not mention it. A second install changes nothing.
func TestAWorkspaceNamingAPackageGetsItInstalled(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	pkgs := packagesDir(t, "1.0.0")

	results, err := Install(ws, Options{PackagesDir: pkgs})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	files := examplePackageFiles("1.0.0")
	got := packageResults(results)
	if len(got) != len(files) {
		t.Errorf("package results %v, want one per file of %d", got, len(files))
	}
	for rel, content := range files {
		if got[rel] != Installed {
			t.Errorf("%s: %q, want installed", rel, got[rel])
		}
		data, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(rel)))
		if err != nil || string(data) != content {
			t.Errorf("%s: %q, %v", rel, data, err)
		}
	}
	for _, notInstalled := range []string{"README.md", "docs/notes.md", "jet_rules/.gitkeep", PackageDescriptorName} {
		if _, err := os.Stat(filepath.Join(ws, notInstalled)); err == nil {
			t.Errorf("%s was installed; only PackageDirs' files are", notInstalled)
		}
	}
	m := readPkgManifest(t, ws, "example_pkg")
	if m.Package != "example_pkg" || m.Version != "1.0.0" || len(m.Assets) != len(files) {
		t.Errorf("package manifest: %+v", m)
	}
	for _, g := range AssetGroups {
		jm, err := readManifest(filepath.Join(ws, g.Dir))
		if err != nil {
			t.Fatal(err)
		}
		for name := range jm.Assets {
			if strings.Contains(name, "example_pkg") {
				t.Errorf("JetStore's %s manifest records the package's %s", g.Dir, name)
			}
		}
	}

	results, err = Install(ws, Options{PackagesDir: pkgs})
	if err != nil {
		t.Fatalf("second Install: %v", err)
	}
	for rel, a := range packageResults(results) {
		if a != Unchanged {
			t.Errorf("second install: %s %s, want unchanged", rel, a)
		}
	}
}

// A workspace naming no package receives nothing, whatever the build
// provides, and its install is JetStore's alone, result for result. That is so
// with no workspace_control.json, and with one in a workspace's ordinary shape.
func TestAWorkspaceNamingNoPackageReceivesNothing(t *testing.T) {
	pkgs := packagesDir(t, "1.0.0")
	for _, withControl := range []bool{false, true} {
		ws, plain := newWorkspace(t), newWorkspace(t)
		if withControl {
			nameInControl(t, ws)
			nameInControl(t, plain)
		}
		results, err := Install(ws, Options{PackagesDir: pkgs})
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		want, err := Install(plain, Options{})
		if err != nil {
			t.Fatalf("Install without packages: %v", err)
		}
		if !reflect.DeepEqual(results, want) {
			t.Errorf("control %v: results differ from an install with no packages directory", withControl)
		}
		for rel := range examplePackageFiles("1.0.0") {
			if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel))); err == nil {
				t.Errorf("control %v: %s installed into a workspace naming no package", withControl, rel)
			}
		}
		if _, err := os.Stat(filepath.Join(ws, PackageManifestDir)); err == nil {
			t.Errorf("control %v: %s written into a workspace naming no package", withControl, PackageManifestDir)
		}
	}
}

// A workspace naming a package or version the build does not provide fails,
// naming both, and says what the build does provide; with no packages
// directory at all it says so. Nothing is written.
func TestANamedPackageTheBuildDoesNotProvideFailsNamingBoth(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, PackageRef{Name: "example_pkg", Version: "2.0.0"})
	pkgs := packagesDir(t, "1.0.0")

	_, err := Install(ws, Options{PackagesDir: pkgs})
	var missing *MissingPackageError
	if !errors.As(err, &missing) {
		t.Fatalf("got %v, want a MissingPackageError", err)
	}
	for _, want := range []string{"example_pkg version 2.0.0", "provides:", "example_pkg version 1.0.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, "data_model", ManifestName)); err == nil {
		t.Error("JetStore's assets were installed although the install failed")
	}

	_, err = Install(ws, Options{})
	if !errors.As(err, &missing) || !strings.Contains(err.Error(), "example_pkg version 2.0.0") ||
		!strings.Contains(err.Error(), PackagesDirEnv) {
		t.Errorf("with no packages directory: %v", err)
	}

	nameInControl(t, ws, PackageRef{Name: "other_pkg", Version: "1.0.0"})
	_, err = Install(ws, Options{PackagesDir: pkgs})
	if !errors.As(err, &missing) || !strings.Contains(err.Error(), "other_pkg version 1.0.0") {
		t.Errorf("an unknown name: %v", err)
	}
}

// An installed file edited in the workspace stops the install, naming the
// file, and nothing at all is written, JetStore's assets included. That holds
// for a tokened file and for one evidenced by the manifest alone. A file
// carrying no token at a tokened path is diagnosed as never installed.
func TestAnEditedPackageFileStopsTheInstallNamingIt(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	if _, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.0")}); err != nil {
		t.Fatal(err)
	}
	edit := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(ws, filepath.FromSlash(rel)), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	edit("jet_rules/pricing/main.jr", "# "+PackageOwnershipToken+"\nrule mine {}\n")
	edit("lookups/public_codes.csv", "code,label\n1,mine\n")
	edit("process_config/example_pkg_workspace_init_db.sql", "SELECT 'no token'\n")
	// A JetStore asset deleted, so that a write of anything would show.
	if err := os.Remove(filepath.Join(ws, "data_model", "jets_model.jr")); err != nil {
		t.Fatal(err)
	}
	before := readPkgManifest(t, ws, "example_pkg")
	nameInControl(t, ws, PackageRef{Name: "example_pkg", Version: "1.0.1"})

	_, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.1")})
	var conflict *PackageConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("got %v, want a PackageConflictError", err)
	}
	if conflict.Package != (PackageRef{Name: "example_pkg", Version: "1.0.1"}) {
		t.Errorf("conflict names %v", conflict.Package)
	}
	msg := err.Error()
	for _, want := range []string{
		"jet_rules/pricing/main.jr: a file installed by the asset package has been modified",
		"lookups/public_codes.csv: a file installed by the asset package has been modified",
		"process_config/example_pkg_workspace_init_db.sql: a file the asset package did not install",
		"example_pkg version 1.0.1",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if len(conflict.Conflicts) != 3 {
		t.Errorf("%d conflicts, want 3: %+v", len(conflict.Conflicts), conflict.Conflicts)
	}
	if _, err := os.Stat(filepath.Join(ws, "data_model", "jets_model.jr")); err == nil {
		t.Error("JetStore's asset was written although the package's install was refused")
	}
	if after := readPkgManifest(t, ws, "example_pkg"); !reflect.DeepEqual(before, after) {
		t.Error("the package manifest changed although the install was refused")
	}

	// -force adopts the package's version.
	if _, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.1"), Force: true}); err != nil {
		t.Fatalf("Install -force: %v", err)
	}
	if got := readPkgManifest(t, ws, "example_pkg"); got.Version != "1.0.1" {
		t.Errorf("after -force the manifest records %q", got.Version)
	}
}

// A new release of the package replaces the workspace's unedited copies of
// what changed, and retires what it no longer ships: deleted when unedited,
// refused by name when edited, and dropped from the manifest with the file.
func TestANewReleaseReplacesStaleFilesAndRetiresDroppedOnes(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	if _, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.0")}); err != nil {
		t.Fatal(err)
	}

	v2 := examplePackageFiles("2.0.0")
	delete(v2, "jet_rules/pricing/helpers.jr")
	delete(v2, "user_flows/example_pkg_flow.uf.json")
	v2["jet_rules/pricing/new.jr"] = "# " + PackageOwnershipToken + "\n"
	dir := t.TempDir()
	writePackage(t, filepath.Join(dir, "example_pkg"), "example_pkg", "2.0.0", v2)
	nameInControl(t, ws, PackageRef{Name: "example_pkg", Version: "2.0.0"})

	// One of the two dropped files edited first: the release is refused.
	flow := filepath.Join(ws, "user_flows", "example_pkg_flow.uf.json")
	if err := os.WriteFile(flow, []byte(`{"flow": "mine"}`), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := Install(ws, Options{PackagesDir: dir})
	var conflict *PackageConflictError
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(),
		"user_flows/example_pkg_flow.uf.json: a file this package no longer ships has been modified") {
		t.Fatalf("an edited dropped file: %v", err)
	}
	if err := os.WriteFile(flow, []byte(`{"flow": "example"}`), 0644); err != nil {
		t.Fatal(err)
	}

	results, err := Install(ws, Options{PackagesDir: dir})
	if err != nil {
		t.Fatalf("Install 2.0.0: %v", err)
	}
	got := packageResults(results)
	want := map[string]Action{
		"jet_rules/pricing/main.jr":               Updated,
		"jet_rules/pricing/new.jr":                Installed,
		"jet_rules/pricing/helpers.jr":            Removed,
		"user_flows/example_pkg_flow.uf.json":     Removed,
		"pipes_config/example_pkg_loader.pc.json": Updated,
		"data_model/example_pkg_model.jr":         Unchanged,
	}
	for rel, a := range want {
		if got[rel] != a {
			t.Errorf("%s: %q, want %q", rel, got[rel], a)
		}
	}
	for _, rel := range []string{"jet_rules/pricing/helpers.jr", "user_flows/example_pkg_flow.uf.json"} {
		if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s was not retired", rel)
		}
	}
	data, _ := os.ReadFile(filepath.Join(ws, "jet_rules", "pricing", "main.jr"))
	if !strings.Contains(string(data), "2.0.0") {
		t.Errorf("main.jr not replaced: %q", data)
	}
	m := readPkgManifest(t, ws, "example_pkg")
	if m.Version != "2.0.0" || len(m.Assets) != len(v2) {
		t.Errorf("manifest after 2.0.0: version %q, %d assets, want %d", m.Version, len(m.Assets), len(v2))
	}
	if _, ok := m.Assets["jet_rules/pricing/helpers.jr"]; ok {
		t.Error("a retired file is still in the manifest")
	}
}

// A path claimed by two packages refuses the install, naming the path and
// both, for JetStore and a package and for two packages, and writes nothing.
func TestAPathClaimedByTwoPackagesRefusesNamingBoth(t *testing.T) {
	ws := newWorkspace(t)
	dir := t.TempDir()
	files := examplePackageFiles("1.0.0")
	files["data_model/jets_model.jr"] = "# " + PackageOwnershipToken + "\n"
	writePackage(t, filepath.Join(dir, "example_pkg"), "example_pkg", "1.0.0", files)
	writePackage(t, filepath.Join(dir, "second_pkg"), "second_pkg", "0.1.0", map[string]string{
		"lookups/public_codes.csv": "code\n",
		"lookups/second.csv":       "code\n",
	})
	second := PackageRef{Name: "second_pkg", Version: "0.1.0"}
	nameInControl(t, ws, examplePkg, second)

	_, err := Install(ws, Options{PackagesDir: dir})
	var claim *ClaimError
	if !errors.As(err, &claim) {
		t.Fatalf("got %v, want a ClaimError", err)
	}
	gotClaims := map[string][]string{}
	for _, c := range claim.Claims {
		gotClaims[c.Path] = c.Owners
	}
	wantClaims := map[string][]string{
		"data_model/jets_model.jr": {"JetStore", "example_pkg version 1.0.0"},
		"lookups/public_codes.csv": {"example_pkg version 1.0.0", "second_pkg version 0.1.0"},
	}
	if !reflect.DeepEqual(gotClaims, wantClaims) {
		t.Errorf("claims %v, want %v", gotClaims, wantClaims)
	}
	for _, want := range []string{
		"data_model/jets_model.jr: claimed by JetStore and by example_pkg version 1.0.0",
		"lookups/public_codes.csv: claimed by example_pkg version 1.0.0 and by second_pkg version 0.1.0",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(ws, "data_model"))
	if len(entries) != 0 {
		t.Errorf("a refused install wrote %d file(s) into data_model", len(entries))
	}
}

// The package itself is refused when a file whose kind carries the token
// does not, or when it ships a link; and when two copies of one release are
// provided.
func TestAMalformedPackageIsRefused(t *testing.T) {
	root := t.TempDir()
	files := examplePackageFiles("1.0.0")
	files["jet_rules/untokened.jr"] = "rule r {}\n"
	files["reports/untokened.sql"] = "SELECT 1\n"
	writePackage(t, root, "example_pkg", "1.0.0", files)
	_, err := LoadPackage(root)
	if err == nil {
		t.Fatal("a package with untokened .jr and .sql files was loaded")
	}
	for _, want := range []string{"jet_rules/untokened.jr: carries no", "reports/untokened.sql: carries no"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}

	dir := packagesDir(t, "1.0.0")
	writePackage(t, filepath.Join(dir, "copy"), "example_pkg", "1.0.0", examplePackageFiles("1.0.0"))
	if _, err := LoadPackages(dir); err == nil || !strings.Contains(err.Error(), "provided twice") {
		t.Errorf("two copies of one release: %v", err)
	}

	link := t.TempDir()
	writePackage(t, link, "example_pkg", "1.0.0", examplePackageFiles("1.0.0"))
	if err := os.Symlink("/etc/hostname", filepath.Join(link, "lookups", "linked.csv")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPackage(link); err == nil || !strings.Contains(err.Error(), "lookups/linked.csv: a symbolic link") {
		t.Errorf("a package shipping a link: %v", err)
	}

	attesting := t.TempDir()
	files = examplePackageFiles("1.0.0")
	files["lookups/manifest.yaml"] = "tables: []\n"
	writePackage(t, attesting, "example_pkg", "1.0.0", files)
	if _, err := LoadPackage(attesting); err == nil ||
		!strings.Contains(err.Error(), "lookups/manifest.yaml: the workspace's own file") {
		t.Errorf("a package shipping the workspace's lookup manifest: %v", err)
	}

	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg, examplePkg)
	if _, err := WorkspacePackages(ws); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Errorf("a package named twice: %v", err)
	}
	nameInControl(t, ws, PackageRef{Name: "../escape", Version: "1"})
	if _, err := WorkspacePackages(ws); err == nil {
		t.Error("a package name that is a path was accepted")
	}
}

// A package's files are owned as JetStore's are: InstalledHash returns the
// version the package installed, at a nested path and beside JetStore's own
// assets, and InstalledFiles lists them with the package and version. The
// workspace's own files stay unowned.
func TestAPackagesFilesAreOwned(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	if _, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.0")}); err != nil {
		t.Fatal(err)
	}
	m := readPkgManifest(t, ws, "example_pkg")
	for rel := range examplePackageFiles("1.0.0") {
		hash, owned, err := InstalledHash(ws, rel)
		if err != nil || !owned || hash != m.Assets[rel] {
			t.Errorf("InstalledHash(%s) = %q, %v, %v", rel, hash, owned, err)
		}
	}
	if _, owned, _ := InstalledHash(ws, "data_model/jets_model.jr"); !owned {
		t.Error("JetStore's own asset is no longer owned")
	}
	for _, mine := range []string{"jet_rules/pricing/mine.jr", "data_model/mine.jr", PackageManifestPath("example_pkg")} {
		if _, owned, _ := InstalledHash(ws, mine); owned {
			t.Errorf("%s reported owned", mine)
		}
	}

	files, err := InstalledFiles(os.DirFS(ws))
	if err != nil {
		t.Fatal(err)
	}
	var pkgFiles []string
	for rel, f := range files {
		if f.Package == "" {
			continue
		}
		if f.Package != "example_pkg" || f.Version != "1.0.0" {
			t.Errorf("%s: %+v", rel, f)
		}
		if !f.Manifest {
			pkgFiles = append(pkgFiles, rel)
		} else if rel != PackageManifestPath("example_pkg") {
			t.Errorf("%s listed as a manifest", rel)
		}
	}
	sort.Strings(pkgFiles)
	var want []string
	for rel := range examplePackageFiles("1.0.0") {
		want = append(want, rel)
	}
	sort.Strings(want)
	if !reflect.DeepEqual(pkgFiles, want) {
		t.Errorf("InstalledFiles' package files %v, want %v", pkgFiles, want)
	}
	if f := files["jet_rules/pricing/main.jr"]; f.Group.Dir != "jet_rules" {
		t.Errorf("a nested file's group is %q", f.Group.Dir)
	}
}

// A refusal of JetStore's assets and one of a package's in the same install
// are both reported, and each is found with errors.As.
func TestJetStoreAndPackageConflictsAreReportedTogether(t *testing.T) {
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	if err := os.WriteFile(filepath.Join(ws, "data_model", "jets_model.jr"), []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "lookups"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "lookups", "public_codes.csv"), []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := Install(ws, Options{PackagesDir: packagesDir(t, "1.0.0")})
	var js *ConflictError
	var pkg *PackageConflictError
	if !errors.As(err, &js) || !errors.As(err, &pkg) {
		t.Fatalf("got %v, want both refusals", err)
	}
	if !strings.Contains(err.Error(), "data_model/jets_model.jr") || !strings.Contains(err.Error(), "lookups/public_codes.csv") {
		t.Errorf("message does not name both files:\n%s", err)
	}
	if _, err := os.Stat(filepath.Join(ws, PackageManifestDir)); err == nil {
		t.Error("a refused install wrote the package's manifest")
	}
}

// A workspace that switches from one package to another shipping one of its
// paths is refused naming both, because the earlier package's manifest still
// owns the path; -force does not bypass it, and nothing is written. That is
// the same for a rename, where every path is shared. Deleting the earlier
// package's manifest and the files it records releases them.
func TestSwitchingOrRenamingAPackageRefusesNamingBoth(t *testing.T) {
	for _, rename := range []bool{false, true} {
		ws := newWorkspace(t)
		dir := t.TempDir()
		old := examplePackageFiles("1.0.0")
		writePackage(t, filepath.Join(dir, "old_pkg"), "old_pkg", "1.0.0", old)
		newFiles := map[string]string{"lookups/public_codes.csv": "code\n", "lookups/new.csv": "code\n"}
		if rename {
			newFiles = old
		}
		writePackage(t, filepath.Join(dir, "new_pkg"), "new_pkg", "1.0.0", newFiles)
		nameInControl(t, ws, PackageRef{Name: "old_pkg", Version: "1.0.0"})
		if _, err := Install(ws, Options{PackagesDir: dir}); err != nil {
			t.Fatal(err)
		}
		nameInControl(t, ws, PackageRef{Name: "new_pkg", Version: "1.0.0"})
		for _, force := range []bool{false, true} {
			_, err := Install(ws, Options{PackagesDir: dir, Force: force})
			var claim *ClaimError
			if !errors.As(err, &claim) {
				t.Fatalf("rename %v, force %v: got %v, want a ClaimError", rename, force, err)
			}
			if !rename && len(claim.Claims) != 1 || rename && len(claim.Claims) != len(old) {
				t.Errorf("rename %v, force %v: %d claims", rename, force, len(claim.Claims))
			}
			want := "lookups/public_codes.csv: claimed by new_pkg version 1.0.0 and by old_pkg version 1.0.0, " +
				"installed earlier and no longer named (asset_packages/old_pkg.manifest.json)"
			if !strings.Contains(err.Error(), want) {
				t.Errorf("rename %v, force %v: message lacks %q:\n%s", rename, force, want, err)
			}
			if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(PackageManifestPath("new_pkg")))); err == nil {
				t.Errorf("rename %v, force %v: the new package's manifest was written", rename, force)
			}
		}

		// Releasing the earlier package's paths lets the new one install.
		m := readPkgManifest(t, ws, "old_pkg")
		for rel := range m.Assets {
			if err := os.Remove(filepath.Join(ws, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(filepath.Join(ws, filepath.FromSlash(PackageManifestPath("old_pkg")))); err != nil {
			t.Fatal(err)
		}
		if _, err := Install(ws, Options{PackagesDir: dir}); err != nil {
			t.Errorf("rename %v: after releasing the earlier package: %v", rename, err)
		}
	}
}

// Two earlier packages recording one path, which only a hand-edited manifest
// or an install before the claim check could leave, are read in name order:
// the answer does not depend on map order.
func TestTheIDEReadsPackageManifestsInNameOrder(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, PackageManifestDir), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b_pkg", "a_pkg", "c_pkg"} {
		data, _ := json.Marshal(packageManifest{Package: name, Version: "1",
			Assets: map[string]string{"lookups/shared.csv": "hash-" + name}})
		if err := os.WriteFile(filepath.Join(ws, filepath.FromSlash(PackageManifestPath(name))), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		hash, pkg, owned, err := InstalledAsset(ws, "lookups/shared.csv")
		if err != nil || !owned || pkg != "a_pkg" || hash != "hash-a_pkg" {
			t.Fatalf("InstalledAsset = %q, %q, %v, %v; want a_pkg's", hash, pkg, owned, err)
		}
		files, err := InstalledFiles(os.DirFS(ws))
		if err != nil {
			t.Fatal(err)
		}
		if f := files["lookups/shared.csv"]; f.Package != "a_pkg" {
			t.Fatalf("InstalledFiles gives %q", f.Package)
		}
	}
}

// The install reads only the packages the workspace names: a malformed
// package beside them does not fail it. A symbolic link in the packages
// directory refuses it, naming the link, and two copies of a named package
// refuse, naming both.
func TestOnlyTheNamedPackagesAreRead(t *testing.T) {
	dir := packagesDir(t, "1.0.0")
	bad := examplePackageFiles("0.1.0")
	bad["jet_rules/untokened.jr"] = "rule r {}\n"
	writePackage(t, filepath.Join(dir, "other"), "other_pkg", "0.1.0", bad)
	if err := os.MkdirAll(filepath.Join(dir, "broken"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken", PackageDescriptorName), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	ws := newWorkspace(t)
	nameInControl(t, ws, examplePkg)
	if _, err := Install(ws, Options{PackagesDir: dir}); err != nil {
		t.Fatalf("a malformed package the workspace does not take failed its install: %v", err)
	}
	if _, err := LoadPackages(dir); err == nil {
		t.Error("LoadPackages, which reads every package, accepted the malformed one")
	}

	nameInControl(t, ws, PackageRef{Name: "example_pkg", Version: "9.0.0"})
	_, err := Install(ws, Options{PackagesDir: dir})
	if err == nil || !strings.Contains(err.Error(), "could not be read") ||
		!strings.Contains(err.Error(), filepath.Join(dir, "broken")) {
		t.Errorf("a missing package does not name the unreadable descriptor: %v", err)
	}

	nameInControl(t, ws, examplePkg)
	writePackage(t, filepath.Join(dir, "copy"), "example_pkg", "1.0.0", examplePackageFiles("1.0.0"))
	if _, err := Install(ws, Options{PackagesDir: dir}); err == nil || !strings.Contains(err.Error(), "provided twice") {
		t.Errorf("two copies of the named package: %v", err)
	}

	linked := packagesDir(t, "1.0.0")
	target := packagesDir(t, "2.0.0")
	link := filepath.Join(linked, "linked")
	if err := os.Symlink(filepath.Join(target, "example_pkg-2.0.0"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ws, Options{PackagesDir: linked}); err == nil || !strings.Contains(err.Error(), link) {
		t.Errorf("a linked package directory: %v", err)
	}
}
