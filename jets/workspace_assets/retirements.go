package workspace_assets

import (
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Retirements are the workspace paths whose override from the workspace IDE
// is not written back at a start (workspace.SyncWorkspaceFiles): JetStore's
// RetiredAssets, and since 2026-12-03 the paths the asset packages installed
// in the workspace have retired.
//
// **A package's retirements exist only in its manifest.** JetStore's are a
// static list in this binary; a package's are what an install found recorded
// by the last install and not shipped by the new version, and the install
// records them in the package's manifest (packageManifest.Retired). Until then
// they were a difference seen once, at install time, and lost: the install
// deleted the file, and an override of it was written back at every start,
// bringing it back.
//
// A path a package has retired is not retired while any manifest of the
// workspace records it as an asset, a package's or JetStore's: it has been
// taken, and the override is an override of the file that is there now.
//
// The zero value, and a nil *Retirements, know JetStore's retirements only.
type Retirements struct {
	// byPackage maps a package-retired path to the package that retired it.
	byPackage map[string]string
}

// ReadRetirements reads the retirements recorded by the asset packages
// installed in the workspace whose root is workspace. A workspace with no
// package manifest has JetStore's only.
func ReadRetirements(workspace fs.FS) (*Retirements, error) {
	manifests, err := installedPackageManifests(workspace)
	if err != nil {
		return nil, err
	}
	r := &Retirements{}
	if len(manifests) == 0 {
		return r, nil
	}
	installed, err := InstalledFiles(workspace)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(manifests))
	for name := range manifests {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, rel := range manifests[name].Retired {
			if f, ok := installed[rel]; ok && !f.Manifest {
				continue
			}
			if _, ok := r.byPackage[rel]; ok {
				continue
			}
			if r.byPackage == nil {
				r.byPackage = map[string]string{}
			}
			r.byPackage[rel] = name
		}
	}
	return r, nil
}

// RetiredBy reports whether the workspace-relative fileName is retired, and
// by whom: "JetStore" for one of RetiredAssets (as IsRetired reports it), or
// "asset package <name>".
func (r *Retirements) RetiredBy(fileName string) (owner string, retired bool) {
	if IsRetired(fileName) {
		return jetstoreOwner, true
	}
	if r == nil {
		return "", false
	}
	cleaned := path.Clean(strings.ReplaceAll(fileName, "\\", "/"))
	if name, ok := r.byPackage[cleaned]; ok {
		return "asset package " + name, true
	}
	return "", false
}
