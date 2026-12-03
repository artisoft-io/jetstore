---
title: "Asset packages"
description: "A second package of workspace assets, read from a directory the build provides and installed only into a workspace that names it, under the same guard as JetStore's own assets."
kind: reference
sidebar:
  order: 8
---

JetStore installs its own assets into every workspace. An **asset package** is a second set of
files installed the same way: the content of a reference workspace (a data model, rules, pipeline
configurations, public lookups, flows, table documents, registry rows, reports) that several client
workspaces take, each at the version it chooses. The install is `install_workspace_assets`
(`jets/workspace_assets/package.go`), in the same step and under the same guard as JetStore's own.

## What is the same as JetStore's assets

- **The guard.** An existing file is identical (nothing to do), stale (it matches the hash the last
  install recorded, and the new version replaces it), or edited (the install fails, naming every
  such file, and the build stops).
- **Retirement.** A file the last install recorded and the new version no longer ships is deleted
  when unedited, and refused by name when edited.
- **All or nothing.** A conflict anywhere, in JetStore's assets or in a package, refuses the whole
  install and writes nothing.
- **`-force`** adopts the package's version over a conflicting file, as it does for JetStore's.
- **The IDE treats the files as owned.** They are marked as installed, with a note naming the
  package and its version; a save of one is a local override, applied over the installed file at
  every start; Commit Workspace leaves the override out; and Workspace Changes marks it when a new
  release of the package changes the file under it. See [Overrides](/docs/developer/workspace/overrides/).

## What differs

| | JetStore's assets | An asset package |
|---|---|---|
| Source | embedded in the installer binary | a directory the build provides |
| Installed into | every workspace | only a workspace that names it, at the version it names |
| Paths | directly in `data_model/`, `pipes_config/`, `user_flows/`, `table_configs/` | anywhere under the directories listed below, nested paths included |
| Record | `<group>/jets_assets_manifest.json`, one per group | `asset_packages/<name>.manifest.json`, one per package |
| Ownership token | `jetstore-owned-asset` | `jets-package-asset` |

## Naming a package in a workspace

A workspace takes a package by naming it, and the version it takes, in its `workspace_control.json`:

```json
{
  "workspace_name": "a_client_ws",
  "rule_sets": ["jet_rules/a_client_main.jr"],
  "rule_sequences": [],
  "asset_packages": [
    {"name": "example_pkg", "version": "1.2.0"}
  ]
}
```

A name is lower-case letters, digits, `_` and `-`; a version is letters, digits and `.`, `_`, `+`,
`-`. A workspace may name several packages, each once. **A workspace that names none receives
nothing** and the install reads no packages directory. **A workspace that names a package or a
version the build does not provide fails the build**, naming both, and listing what the build does
provide.

## The package

A package is a directory with a descriptor at its root, `jets_asset_package.json`:

```json
{"name": "example_pkg", "version": "1.2.0"}
```

Its tree mirrors the workspace: `jet_rules/pricing/main.jr` in the package is installed as
`jet_rules/pricing/main.jr` in the workspace. Only these directories are installed:

`data_model/`, `jet_rules/`, `pipes_config/`, `lookups/`, `user_flows/`, `table_configs/`,
`process_config/`, `reports/`

Anything else at the package's root (the descriptor, a README, any other directory) is not
installed, and neither is a hidden file or directory. A symbolic link refuses the package.

- **`.jr` and `.sql` files carry the token** `jets-package-asset` in a comment (`# jets-package-asset`
  in a rule file, `-- jets-package-asset` in SQL), and a package whose `.jr` or `.sql` file lacks it is
  refused. A workspace copy at such a path without the token is diagnosed as a file the package never
  installed.
- **Every other file (`.json`, `.csv`) carries nothing**, as JetStore's `.pc.json` and user flows
  carry nothing: the package's manifest is the whole evidence.
- **`lookups/` is for public lookup files.** A lookup the client supplies under its own licence is not
  in the package.
- **`process_config/` is loaded by `update_db -initWorkspaceDb`**, which runs every file in the
  directory but `base__workspace_init_db.sql`. Name a package's file there so that it collides with
  none of a client's, for example `example_pkg_workspace_init_db.sql`; it is then also loadable on
  its own with `update_db -clients example_pkg`.
- **`reports/config.json` is the workspace's.** A package ships report SQL under names of its own.

## One path, one owner

Two packages claiming one path refuse the install, naming the path and both packages. JetStore is
one of the packages: it claims every path it ships, every path it has retired, and its manifests. A
package claims every path it ships and every path its last install in the workspace recorded.

## How the build provides the packages

JetStore reads a directory; how a release reaches it is the deployment's build. The recommended
model is a tagged release archive of the package, pinned by the version the client's workspace
names, fetched by the build with a credential issued to that client.

The directory holds one package, or one package per subdirectory:

```
.asset_packages/
  example_pkg-1.2.0/
    jets_asset_package.json
    data_model/ ...
    jet_rules/ ...
```

The command takes it as `-packages`, or from `JETS_ASSET_PACKAGES_DIR`:

```bash
install_workspace_assets -d /path/to/workspace -packages /path/to/.asset_packages
```

In the image build, extract the archive into a directory of the workspace's build context and pass
its path, relative to the workspace, to `Dockerfile.compile_ws`:

```bash
docker build --build-arg WORKSPACE=a_client_ws --build-arg JETS_VERSION=... \
  --build-arg ASSET_PACKAGES_DIR=.asset_packages -f Dockerfile.compile_ws .
```

The install step reads it, and deletes it once installed, so neither the compile nor the workspace
archive sees it. It must be a subdirectory of the workspace. Keep it out of the workspace's
repository (`.gitignore`), and out of any `.dockerignore`.

## Removing a package from a workspace

A workspace that stops naming a package is no longer installed into, and its files and manifest stay
where they are, still owned by the package. To remove them, delete the files and
`asset_packages/<name>.manifest.json` in one commit.
