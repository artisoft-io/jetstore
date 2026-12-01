---
title: "The pipeline configurations JetStore installs"
description: "The compute pipes configurations JetStore owns and installs into every workspace, what consolidating them cost, and how their guard differs from the data model's."
kind: explanation
sidebar:
  order: 2
---

`jets/workspace_assets/pipes_config/` is the single home for Compute Pipes configurations that
JetStore owns and installs into client workspaces at image-build time (`Dockerfile.compile_ws` runs
`install_workspace_assets` into `$WORKSPACES_REPO/$WORKSPACE/pipes_config/` before
`compile_workspace`). It is the sibling of `jets/workspace_assets/data_model/`, installed by the same
step under the same guard; [The data model JetStore installs](/docs/developer/workspace/assets/data-model/)
carries the parts of the mechanism common to both, and this page carries only what differs.

## What is installed, and how

Every `.json` in this directory — so every `.pc.json` — is installed into every client workspace:
the set is the directory's contents, embedded into the installer binary by
`jets/workspace_assets/install.go` (the directory's `README.md` is excluded).

| Asset | What it is | Registered as |
|---|---|---|
| `jets_loader.pc.json` | The platform loader: reads a client's input file and copies it into the staging table. | `Jets_Loader`, in `jets/jets_init_db.sql` |
| `embed_input_parts.pc.json` | The embeddings pipeline: reads a csv of parts, calls the infer server once per row, writes the vector back onto the row. | `Embed_Input_Parts`, same file |

**The loader's `session_id` requires `$ORIGIN_SESSIONID`, since release 4.1.27.** The column is a
`value` whose expression is that variable, and a `value` column replaces the variables it finds and
keeps whatever is left, so a run whose environment lacked it wrote the text `$ORIGIN_SESSIONID` as
every row's session id. Under a linguistic collation that text sorts after every numeric id, so a
report that took the latest load with `MAX(session_id)` read those rows as the newest load. The
column now sets `"max_env_var_substitution": 1`, which reads the expression as exactly one variable
and fails the run at its start, naming the variable, when it is missing. A test
(`loader_origin_session_test.go`) reads the shipped file and checks the setting is there. Selecting the
latest load is still safer done numerically.

**A `.pc.json` here is inert until a `process_config` row names it.** That row is JetStore's too and
lives in `jets/jets_init_db.sql`, which the apiserver loads at deployment — so a configuration added
here needs a row added there in the same change, and neither half does anything alone. Every field a
`.pc.json` may carry is listed in the generated
[Compute pipes configuration](/docs/developer/reference/generated/pipeline-configuration/) page.

`jets_loader.pc.json` — the platform loader — used to exist as one committed copy per workspace, and
**two of the four had diverged**. This page's source first said they had not; that was measured
against working trees which had already been normalised by hand, rather than against what the
workspaces commit, and it was wrong. Corrected 2026-08-22:

| Workspace | Committed parquet sharding tier | Adopting it changed |
|---|---|---|
| client workspace C | 100 / 100 / 110 | nothing |
| client workspace A | 100 / 100 / 110 | nothing |
| `jets_ws` | 100 / 100 / **120** | `shard_max_size_mb`, set by "adjusted sharding" |
| client workspace B | **50 / 50 / 55** | the whole tier, set by "Adjust parquet shard sizing" |

(`when_total_size_ge_mb` / `shard_size_mb` / `shard_max_size_mb`.)

**Both divergences were deliberate commits**, so adopting the JetStore version reverses two pieces
of tuning. **Neither turned out to be load-bearing** — workspace B's 50 MB tier was for testing,
confirmed 2026-08-22, and the JetStore version is the one to keep — but that was a question someone
had to answer, and it could as easily have gone the other way.

That is the cost of consolidating a file already in use, and it is what the guard below exists to
make visible: had the install run before those two workspaces were normalised by hand, it would have
refused them by name rather than overwriting them.

**The lesson is not "consolidate early while it is free".** A file that four teams can edit will
have been edited; the question is only whether you find out from a build failure or from a diff.
Check what the workspaces *commit* — `git show HEAD:<path>` — because a working tree can already
have been changed by the very consolidation you are trying to assess.

## The guard, and the one way it differs from `data_model`

The three states an existing file can be in — identical, stale, or edited — are the data model's,
unchanged. What differs is the **evidence** the install has to tell them apart.

A `.jr` file carries a `jetstore-owned-asset` header, so a file at a reserved path with no header is
known never to have been installed by JetStore. **A `.pc.json` carries no such header,
deliberately**: it is machine-read configuration, read by the pipeline builder and by the Workspace
IDE and written by config authors and by generators, and a token planted in it would be one more
field to reproduce or lose. So in this directory `pipes_config/jets_assets_manifest.json` is the
*whole* of the evidence, and the install says so rather than claiming a file is not JetStore's on
the strength of a header JetStore never writes.

The practical consequence is one lost distinction: a workspace whose `jets_loader.pc.json` differs
and has no manifest entry gets

> a JetStore-owned file differs from the one being installed, and no
> `jets_assets_manifest.json` entry says what the last install left here

which is true whether the file was edited or predates the mechanism. Adopting it, and running a
variant of a JetStore-owned configuration, are in
[Change or extend an installed asset](/docs/developer/workspace/assets/change-an-installed-asset/).
