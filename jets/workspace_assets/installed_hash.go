package workspace_assets

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// InstalledHash reports the hash the last install recorded for the workspace
// file fileName, a workspace-relative path such as `user_flows/flow.uf.json`,
// in the workspace at workspaceDir. owned is true when the file is directly in
// one of AssetGroups' directories and that directory's manifest
// (ManifestName) has an entry for it: the file is a JetStore-owned asset, and
// hash is the SHA-256, in hex, of the version JetStore installed there. It is
// true too, since 2026-12-03, when an asset package's manifest
// (PackageManifestPath) records the path, nested or not: the file is that
// package's, and hash is the version the package installed.
//
// **The manifest is the evidence, not the embed.** A workspace JetStore never
// installed into has no manifest, and a JetStore fix cannot reach it through an
// install, so nothing an override of one of its files masks is JetStore's to
// report. And the manifest says what *this* workspace holds, which is what an
// override replaces at a start, whichever release wrote it.
//
// It is what tells a stale override from a current one: an override
// of an owned asset records hash when it is saved, and a later hash that
// differs means JetStore has changed the asset under it since
// (wsfile.CheckOverrideBases). It reads the manifest only; an unreadable
// manifest is treated as absent, as Install treats it.
func InstalledHash(workspaceDir, fileName string) (hash string, owned bool, err error) {
	hash, _, owned, err = InstalledAsset(workspaceDir, fileName)
	return hash, owned, err
}

// InstalledAsset is InstalledHash, and says whose asset the file is: pkg is
// the asset package whose manifest records it, "" for JetStore's own. A
// message about the file names its owner by it (wsfile.LogOverrideBases).
//
// **Packages are read in name order**, so that when two manifests record one
// path the answer does not depend on map order. The install refuses that
// state (ClaimError, any installed manifest being an owner), so it arises
// only from manifests edited by hand or written before that check.
func InstalledAsset(workspaceDir, fileName string) (hash, pkg string, owned bool, err error) {
	cleaned := path.Clean(strings.ReplaceAll(fileName, "\\", "/"))
	dir, name := path.Split(cleaned)
	dir = strings.TrimSuffix(dir, "/")
	if name == "" || name == ManifestName {
		return "", "", false, nil
	}
	for _, g := range AssetGroups {
		if g.Dir != dir {
			continue
		}
		m, err := readManifest(filepath.Join(workspaceDir, g.Dir))
		if err != nil {
			return "", "", false, err
		}
		if hash = m.Assets[name]; hash != "" {
			return hash, "", true, nil
		}
		// A file beside JetStore's in its group directory may be an asset
		// package's (2026-12-03).
		break
	}
	// An asset package's file, by its package's manifest (package.go). Its
	// override is an override of an owned file exactly as one of JetStore's
	// is: Commit Workspace leaves it out, and a new release of the package
	// under it is reported as a JetStore release is.
	pkgs, err := installedPackageManifests(os.DirFS(workspaceDir))
	if err != nil {
		return "", "", false, err
	}
	for _, name := range sortedNames(pkgs) {
		if hash = pkgs[name].Assets[cleaned]; hash != "" {
			return hash, name, true, nil
		}
	}
	return "", "", false, nil
}

// sortedNames are the package names of manifests, sorted.
func sortedNames(manifests map[string]packageManifest) []string {
	names := make([]string, 0, len(manifests))
	for name := range manifests {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// InstalledFile is a workspace file the next install writes: an asset the
// last install recorded, or a group's manifest.
type InstalledFile struct {
	// Group is the asset group whose directory holds the file. For an asset
	// package's file it is the top-level directory of its path, with no Doc.
	Group AssetGroup
	// Manifest is true for the group's ManifestName, which every install
	// writes, recorded or not, and for a package's manifest.
	Manifest bool
	// Package and Version name the asset package the file is recorded by,
	// as its manifest records them; "" for JetStore's own assets.
	Package string
	Version string
}

// InstalledFiles returns the files of the workspace whose root is workspace
// that the next install of JetStore's assets writes over, by
// workspace-relative path (`user_flows/flow.uf.json`): every name a group's
// manifest records, as InstalledHash reads it, and every group's manifest.
// The workspace IDE marks them as installed by JetStore (since 2026-11-27,
// wsfile.markInstalledAssets). They stay editable: a save is a local override,
// as for any other file.
//
// **The manifest is the evidence, as for InstalledHash**, and not the embed:
// a manifest records what the install wrote into this workspace, and the next
// install replaces each name it records with the version it ships, or deletes
// it when JetStore has retired it. A file of the workspace's own beside the
// assets is in no manifest. A recorded file the workspace's repository has
// changed is not written over: the install refuses it and the build stops.
//
// A workspace JetStore never installed into has no manifest, and nothing in
// it is returned but the manifests' own paths.
func InstalledFiles(workspace fs.FS) (map[string]InstalledFile, error) {
	files := map[string]InstalledFile{}
	for _, g := range AssetGroups {
		files[g.Dir+"/"+ManifestName] = InstalledFile{Group: g, Manifest: true}
		m, err := readManifestFS(workspace, g.Dir)
		if err != nil {
			return nil, err
		}
		for name, hash := range m.Assets {
			if hash == "" || name == ManifestName || name == "." || name == ".." || name != path.Base(name) {
				continue
			}
			files[g.Dir+"/"+name] = InstalledFile{Group: g}
		}
	}
	// The asset packages' files, by each package's manifest (package.go). A
	// path JetStore records stays JetStore's: the install refuses a package
	// claiming it, so the two cannot both be current.
	pkgs, err := installedPackageManifests(workspace)
	if err != nil {
		return nil, err
	}
	// In name order, the first package recording a path keeping it, as
	// InstalledAsset reads it.
	for _, name := range sortedNames(pkgs) {
		m := pkgs[name]
		files[PackageManifestPath(name)] = InstalledFile{
			Group: AssetGroup{Dir: PackageManifestDir}, Manifest: true, Package: name, Version: m.Version}
		for rel := range m.Assets {
			if _, taken := files[rel]; taken {
				continue
			}
			top, _, _ := strings.Cut(rel, "/")
			files[rel] = InstalledFile{Group: AssetGroup{Dir: top}, Package: name, Version: m.Version}
		}
	}
	return files, nil
}

// readManifestFS is readManifest for the group directory dir of the workspace
// workspace.
func readManifestFS(workspace fs.FS, dir string) (manifest, error) {
	data, err := fs.ReadFile(workspace, path.Join(dir, ManifestName))
	return decodeManifest(data, err)
}
