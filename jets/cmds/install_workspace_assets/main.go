// install_workspace_assets copies the JetStore-owned workspace assets into a
// client workspace, and fails rather than overwrite a local change. Every
// directory in workspace_assets.AssetGroups is installed (data_model/,
// pipes_config/, user_flows/ and table_configs/), and a conflict in any one
// refuses them all.
//
// It runs in Dockerfile.compile_ws, immediately before /app/compile_workspace,
// against the workspace the image was built from:
//
//	install_workspace_assets -w=$WORKSPACE     # WORKSPACES_HOME names the root
//	install_workspace_assets -d /path/to/ws    # or the directory, for local use
//
// Deliberately not part of compile_workspace. The compile is reached from the
// apiserver and from the workspace IDE (checkWorkspaceVersion in
// jets/apiserver/server.go, compileWorkspaceAction in
// jets/datatable/workspace_helper_functions.go) in the client's own account,
// where a knowledge engineer's working copy is not something a compile should
// silently rewrite. The install belongs to the image build, which is where
// JetStore's version of a JetStore-owned file is the authority.
//
// It links no database driver and no CGO: the assets are embedded in the binary,
// and the workspace is the only input.
//
// # Asset packages
//
// Since 2026-12-03 it also installs the asset packages the workspace names in
// workspace_control.json ("asset_packages"), read from the directory -packages
// names, or $JETS_ASSET_PACKAGES_DIR when the flag is not given:
//
//	install_workspace_assets -w=$WORKSPACE -packages=/path/to/packages
//
// The directory holds one package, or one package per subdirectory, each with
// a jets_asset_package.json at its root naming it and its version. A workspace
// naming no package reads no directory. See jets/workspace_assets/package.go.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/artisoft-io/jetstore/jets/utils"
	workspace_assets "github.com/artisoft-io/jetstore/jets/workspace_assets"
)

var (
	ws          = flag.String("w", "", "workspace prefix (eg: my_ws); resolved under $WORKSPACES_HOME")
	wsDir       = flag.String("d", "", "workspace directory, as an alternative to -w")
	dryRun      = flag.Bool("dry_run", false, "report what would change and write nothing")
	packagesDir = flag.String("packages", "",
		"directory of the asset packages the build provides (default $"+workspace_assets.PackagesDirEnv+
			"); read only when the workspace names a package")
	force = flag.Bool("force", false,
		"adopt the JetStore version over a conflicting file — for a one-time adoption of a "+
			"workspace whose copies predate this mechanism, never for a build")
)

func main() {
	utils.UseJetStoreLogger()
	flag.Parse()
	dir, err := workspaceDir()
	if err != nil {
		log.Fatalf("install_workspace_assets: %v", err)
	}
	pkgDir := *packagesDir
	if pkgDir == "" {
		pkgDir = os.Getenv(workspace_assets.PackagesDirEnv)
	}
	results, err := workspace_assets.Install(dir, workspace_assets.Options{
		DryRun: *dryRun, Force: *force, PackagesDir: pkgDir,
	})
	if err != nil {
		// The conflict message is the point of the exercise; print it whole,
		// and print nothing else — the per-asset listing describes what the
		// install *would* have done, and a refused install did none of it.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Grouped by directory, in install order, so the output reads as the
	// directory listing it produces rather than as one flat set.
	for _, g := range workspace_assets.AssetGroups {
		fmt.Printf("%s:\n", filepath.Join(dir, g.Dir))
		for _, r := range results {
			if r.Package != "" || r.Dir != g.Dir {
				continue
			}
			fmt.Printf("  %-28s %s\n", r.Name, r.Action)
		}
	}
	// An asset package's files, by package, by workspace-relative path.
	for _, line := range packageLines(results) {
		fmt.Println(line)
	}
	fmt.Println(summary(dir, results))
}

// packageLines lists the asset packages' results, a heading per package and
// a line per file, in the order Install returned them.
func packageLines(results []workspace_assets.Result) []string {
	var lines []string
	current := ""
	for _, r := range results {
		if r.Package == "" {
			continue
		}
		if r.Package != current {
			current = r.Package
			lines = append(lines, fmt.Sprintf("asset package %s:", r.Package))
		}
		lines = append(lines, fmt.Sprintf("  %-40s %s", path.Join(r.Dir, r.Name), r.Action))
	}
	return lines
}

// summary is the closing line. A removed file is a retired asset deleted from
// the workspace, not an asset it holds, so it is counted apart.
func summary(dir string, results []workspace_assets.Result) string {
	assets := make(map[string]int, len(workspace_assets.AssetGroups))
	removed := make(map[string]int)
	// An asset package's counts are keyed by its name, apart from the groups'.
	pkgFiles, pkgRemoved := make(map[string]int), make(map[string]int)
	var pkgOrder []string
	var nAssets, nRemoved int
	for _, r := range results {
		if r.Package != "" {
			if len(pkgOrder) == 0 || pkgOrder[len(pkgOrder)-1] != r.Package {
				pkgOrder = append(pkgOrder, r.Package)
			}
			if r.Action == workspace_assets.Removed {
				pkgRemoved[r.Package]++
				nRemoved++
			} else {
				pkgFiles[r.Package]++
			}
			continue
		}
		if r.Action == workspace_assets.Removed {
			removed[r.Dir]++
			nRemoved++
		} else {
			assets[r.Dir]++
			nAssets++
		}
	}
	var parts, removedParts []string
	for _, g := range workspace_assets.AssetGroups {
		parts = append(parts, fmt.Sprintf("%d in %s", assets[g.Dir], g.Dir))
		if removed[g.Dir] > 0 {
			removedParts = append(removedParts, fmt.Sprintf("%d in %s", removed[g.Dir], g.Dir))
		}
	}
	for _, p := range pkgOrder {
		parts = append(parts, fmt.Sprintf("%d of asset package %s", pkgFiles[p], p))
		nAssets += pkgFiles[p]
		if pkgRemoved[p] > 0 {
			removedParts = append(removedParts, fmt.Sprintf("%d of asset package %s", pkgRemoved[p], p))
		}
	}
	line := fmt.Sprintf("install_workspace_assets: %d asset(s) in %s (%s); %d retired file(s) removed",
		nAssets, dir, strings.Join(parts, ", "), nRemoved)
	if nRemoved > 0 {
		line += fmt.Sprintf(" (%s)", strings.Join(removedParts, ", "))
	}
	return line
}

func workspaceDir() (string, error) {
	switch {
	case *wsDir != "" && *ws != "":
		return "", fmt.Errorf("give -w or -d, not both")
	case *wsDir != "":
		return *wsDir, nil
	case *ws == "":
		return "", fmt.Errorf("must provide -w workspace (or -d workspace directory)")
	}
	home := os.Getenv("WORKSPACES_HOME")
	if home == "" {
		return "", fmt.Errorf("-w %s needs WORKSPACES_HOME set", *ws)
	}
	return filepath.Join(home, *ws), nil
}
