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
  when unedited, and refused by name when edited. The package's manifest records every path it has
  retired (`retired`), until a later version ships the path again, so that an override of the file
  saved in the IDE is not written back at a start, as for JetStore's retired files.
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
- **`process_config/` is loaded by the base init**, `update_db -initBaseWorkspaceDb`, which a
  compile and a new release run: after `base__workspace_init_db.sql`, it runs every `.sql` file under
  `process_config/` that an installed package's manifest records, ordered by package name and then by
  path. So the registry rows a package's object types need are current at every compile, and a new
  release of the package changes them at the next one. A workspace with no package loads what it
  always did.
- **`update_db -initWorkspaceDb` loads it too**: it walks the directory, subdirectories included, and
  runs every file it finds as SQL, except `base__workspace_init_db.sql` and a package's file the base
  init has run in the same invocation. So a package's `process_config/` holds **only `.sql` files, at
  its top level**: a README or a JSON file there would be run as SQL. Name each file so that it
  collides with none of a client's, for example `example_pkg_workspace_init_db.sql`; it is then also
  loadable on its own with `update_db -clients example_pkg`. To load a client workspace's registry by
  hand, run `update_db -initBaseWorkspaceDb -clients <client>`: the base init brings the packages'
  rows, and `-clients` the client's own.
- **`reports/config.json` is the workspace's.** A package ships report SQL under names of its own.
- **`lookups/manifest.yaml` is the workspace's, and a package that ships one is refused.** It is the workspace's record of the lookup files it supplies under its own licence, which the compile checks each supplied file against; a package declares such a lookup and never supplies the file or its entry.

## One path, one owner

Two packages claiming one path refuse the install, naming the path and both packages, and `-force`
does not change that. JetStore is one of the packages: it claims every path it ships, every path it
has retired, and its manifests. A package claims every path it ships and every path its last install
in the workspace recorded. **A package installed earlier and no longer named still claims what its
manifest records**, so a workspace that drops or renames a package and takes another shipping one of
the same paths is refused, naming both, until the earlier package's manifest and the files it
records are deleted, in one commit.

## How the build provides the packages

JetStore reads a directory; how a release reaches it is the deployment's build. The recommended
model is a tagged release archive of the package, pinned by the version the client's workspace
names, fetched by the build with a credential issued to that client.

The directory holds one package, or one package per subdirectory. The install reads only the
packages the workspace names, so another package in the directory, even a malformed one, does not
fail it; two copies of a named package do, and so does a symbolic link in the directory.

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

In the image build, extract the archive into a hidden directory at the root of the workspace's build
context and pass its name to `Dockerfile.compile_ws`:

```bash
docker build --build-arg WORKSPACE=a_client_ws --build-arg JETS_VERSION=... \
  --build-arg ASSET_PACKAGES_DIR=.asset_packages -f Dockerfile.compile_ws .
```

The install step reads it, and deletes it once installed, so neither the compile nor the workspace
archive sees it. Because it deletes it, the step first checks it, and fails the build naming the
argument otherwise: it must be one hidden name at the workspace root (`.asset_packages`, not `.git`),
so it can never name one of the workspace's own directories, and it must be a directory, not a link,
holding `jets_asset_package.json` at its root or in a direct subdirectory. Keep it out of the
workspace's repository (`.gitignore`), and out of any `.dockerignore`.

**A limitation: the image's history keeps the package.** The directory arrives with the workspace's
`COPY .`, so that layer of the `compile_ws` image holds the package's files even though the next step
deletes them. They are the files installed into the workspace, so this exposes nothing the image does
not already carry, but the release archive as fetched (its descriptor, and anything at its root that
is not installed) is in that layer too.

## Removing a package from a workspace

A workspace that stops naming a package is no longer installed into, and its files and manifest stay
where they are, still owned by the package. To remove them, delete the files and
`asset_packages/<name>.manifest.json` in one commit.
