package workspace_assets

// A package's retirements are recorded in its manifest and read by
// Retirements (2026-12-03), so that the start does not write back an IDE
// override of a file the package has retired.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	keptFlow    = "user_flows/example/kept.uf.json"
	droppedFlow = "user_flows/example/dropped.uf.json"
)

// installVersion installs example_pkg at version, shipping files, into ws.
func installVersion(t *testing.T, ws, version string, files ...string) {
	t.Helper()
	pkgs := t.TempDir()
	content := map[string]string{}
	for _, f := range files {
		content[f] = `{"version": "` + version + `"}`
	}
	writePackage(t, filepath.Join(pkgs, "example_pkg-"+version), "example_pkg", version, content)
	nameInControl(t, ws, PackageRef{Name: "example_pkg", Version: version})
	if _, err := Install(ws, Options{PackagesDir: pkgs}); err != nil {
		t.Fatalf("installing example_pkg %s: %v", version, err)
	}
}

func retiredBy(t *testing.T, ws, fileName string) (string, bool) {
	t.Helper()
	r, err := ReadRetirements(os.DirFS(ws))
	if err != nil {
		t.Fatal(err)
	}
	return r.RetiredBy(fileName)
}

func TestAPackagesRetirementIsRecordedAndRead(t *testing.T) {
	ws := newWorkspace(t)
	installVersion(t, ws, "1.0.0", keptFlow, droppedFlow)
	if m := readPkgManifest(t, ws, "example_pkg"); len(m.Retired) != 0 {
		t.Errorf("a first install retired %v", m.Retired)
	}
	if _, retired := retiredBy(t, ws, droppedFlow); retired {
		t.Errorf("%s is retired while the package ships it", droppedFlow)
	}

	installVersion(t, ws, "2.0.0", keptFlow)
	if m := readPkgManifest(t, ws, "example_pkg"); !reflect.DeepEqual(m.Retired, []string{droppedFlow}) {
		t.Errorf("manifest retired = %v, want [%s]", m.Retired, droppedFlow)
	}
	if exists(t, filepath.Join(ws, filepath.FromSlash(droppedFlow))) {
		t.Errorf("%s was not deleted", droppedFlow)
	}
	for name, want := range map[string]bool{
		droppedFlow:         true,
		"./" + droppedFlow:  true,
		keptFlow:            false,
		"user_flows/x.json": false,
	} {
		owner, got := retiredBy(t, ws, name)
		if got != want {
			t.Errorf("RetiredBy(%q) = %v, want %v", name, got, want)
		}
		if got && owner != "asset package example_pkg" {
			t.Errorf("RetiredBy(%q) names %q", name, owner)
		}
	}

	// A later version that does not ship it either keeps the retirement.
	installVersion(t, ws, "2.1.0", keptFlow)
	if _, retired := retiredBy(t, ws, droppedFlow); !retired {
		t.Errorf("%s stopped being retired at a version that does not ship it", droppedFlow)
	}

	// A version that ships it again un-retires it.
	installVersion(t, ws, "3.0.0", keptFlow, droppedFlow)
	if m := readPkgManifest(t, ws, "example_pkg"); len(m.Retired) != 0 {
		t.Errorf("manifest retired = %v after the path is shipped again", m.Retired)
	}
	if _, retired := retiredBy(t, ws, droppedFlow); retired {
		t.Errorf("%s is retired while the package ships it again", droppedFlow)
	}
}

// A package that has retired nothing writes the manifest it always wrote.
func TestAManifestWithNoRetirementHasNoRetiredKey(t *testing.T) {
	ws := newWorkspace(t)
	installVersion(t, ws, "1.0.0", keptFlow)
	data, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(PackageManifestPath("example_pkg"))))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"retired"`) {
		t.Errorf("manifest carries a retired key:\n%s", data)
	}
}

// JetStore's retired paths are retired, by JetStore, with or without a
// package, and with a nil *Retirements (the sync's fallback).
func TestJetStoresRetirementsAreUnchanged(t *testing.T) {
	r := aRetiredAsset(t)
	name := r.Dir + "/" + r.Name
	for label, ret := range map[string]*Retirements{"nil": nil, "zero": {}} {
		if owner, retired := ret.RetiredBy(name); !retired || owner != jetstoreOwner {
			t.Errorf("%s: RetiredBy(%q) = %q, %v", label, name, owner, retired)
		}
		if _, retired := ret.RetiredBy("table_configs/kept.tc.json"); retired {
			t.Errorf("%s: a path nobody retired is retired", label)
		}
	}
	ws := newWorkspace(t)
	if owner, retired := retiredBy(t, ws, name); !retired || owner != jetstoreOwner {
		t.Errorf("a workspace with no package: RetiredBy(%q) = %q, %v", name, owner, retired)
	}
	installVersion(t, ws, "1.0.0", keptFlow, droppedFlow)
	installVersion(t, ws, "2.0.0", keptFlow)
	if owner, retired := retiredBy(t, ws, name); !retired || owner != jetstoreOwner {
		t.Errorf("with a package: RetiredBy(%q) = %q, %v", name, owner, retired)
	}
}

// A retired path another manifest records as an asset has been taken, and is
// not retired.
func TestARetiredPathAnotherPackageRecordsIsNotRetired(t *testing.T) {
	ws := newWorkspace(t)
	installVersion(t, ws, "1.0.0", keptFlow, droppedFlow)
	installVersion(t, ws, "2.0.0", keptFlow)
	other := `{"package": "other_pkg", "version": "1.0.0", "assets": {"` + droppedFlow + `": "0123abcd"}}`
	p := filepath.Join(ws, filepath.FromSlash(PackageManifestPath("other_pkg")))
	if err := os.WriteFile(p, []byte(other), 0644); err != nil {
		t.Fatal(err)
	}
	if owner, retired := retiredBy(t, ws, droppedFlow); retired {
		t.Errorf("RetiredBy(%q) = %q, true; other_pkg records it", droppedFlow, owner)
	}
}

// A recorded retirement that is not a package path is dropped on reading, as
// a recorded asset is.
func TestAMalformedRetirementIsDropped(t *testing.T) {
	m, err := decodePackageManifest([]byte(`{"package": "example_pkg", "version": "1",
		"assets": {"jet_rules/a.jr": "h"},
		"retired": ["../escape.json", "/abs/x.json", "not_a_package_dir/x.json", "jet_rules/a.jr",
			"jet_rules/b.jr", "jet_rules/b.jr", "jet_rules"]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.Retired, []string{"jet_rules/b.jr"}) {
		t.Errorf("retired = %v, want [jet_rules/b.jr]", m.Retired)
	}
}
