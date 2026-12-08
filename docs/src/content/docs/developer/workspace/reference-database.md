---
title: "Reference database"
description: "Lookup tables too large for lookup.db: the $database declaration, the reference database the image build makes from the workspace's files, how a missing file refuses the build, and where the file lives."
kind: reference
sidebar:
  order: 6
---

*2026-12-08.* A lookup table may keep its rows in the **reference database** rather than in
`lookup.db`. It is for large licensed or public code sets (a table of procedure-pair edits, a
provider registry) that would make `lookup.db` heavy to rebuild, upload and fetch, and that a pipeline
would otherwise load whole into every node's memory. From `jets/workspace` (`reference_db.go`),
`jets/referencedb` and the rule compiler (`$database` in `JetRule.g4`).

## The declaration

`$database` follows `$client_supplied`, or `$csv_file` when there is none, and names the reference
database, the only database a lookup can name:

```
lookup_table example:PairEditLookup {
  $csv_file = "lookups/pair_edits/pairs.csv",
  $client_supplied = "pair_edits",
  $database = "reference",
  $key = ["CODE1", "CODE2"],
  $columns = ["INDICATOR" as int, "EFFECTIVE_DATE" as date]
};
```

- **The rest of the declaration is a lookup's**: `$csv_file`, `$key` and `$columns` mean what they
  mean for `lookup.db`.
- **`$client_supplied` is optional.** With it, the file is the client's, pinned in
  `lookups/manifest.yaml` and checked exactly as a
  [client-supplied lookup](/docs/developer/workspace/client-supplied-lookups/) is. Without it, the file
  is the workspace's own.
- **Any other value of `$database` fails the compile**, naming the table. A lookup without
  `$database` is unchanged, and its `lookup.db` is built exactly as before, byte for byte.

## What a compile does with a reference table

| | Every compile | The image build's compile |
|---|---|---|
| `workspace.db` | records the table and its columns, as for any lookup, with `lookup_tables.db_name = 'reference'` | the same |
| `lookup.db` | holds no row of it; its file is not read or fingerprinted | the same |
| the reference database | not built; the compile log names the tables it did not build | built from the tables' files |

So a compile at run time (the apiserver's, `run_reports`') never reads a reference table's file, and
needs none to be present.

**The image build** runs `compile_workspace -reference_db=/jets_reference/reference.db`
(`dockerfiles/Dockerfile.compile_ws`). Before it writes anything, it checks every reference table's
file, and **refuses the build naming every problem at once**: a client-supplied table's absent,
unpinned or mismatched file, with the manifest entry it is owed, as for `lookup.db`; another table's
absent file, with the path it was looked for at:

```
reference database refused, 2 problem(s):
  - reference table example:ProviderLookup: the file is absent: lookups/providers/providers.csv, looked for at /workspaces/ws/lookups/providers/providers.csv
client-supplied lookups refused, 1 problem(s); lookup overlay manifest lookups/manifest.yaml, ...
  - lookup example:PairEditLookup, manifest entry "pair_edits": the file is absent: ...
    expected in lookups/manifest.yaml:
      - id: pair_edits
        ...
A reference table is never skipped: the workspace supplies every file it declares.
```

A workspace declaring no reference table writes no file. The build writes a new file beside the
target and renames it into place, so a refused or failed build leaves no file a reader could open.

## The file

**`/jets_reference/reference.db`, outside the workspace tree.** `Dockerfile.compile_ws` creates the
directory for every workspace, and `Dockerfile.cpipes_ws`, `Dockerfile.cpipes_native_lambda_ws` and
`Dockerfile.ui_service_ws` copy it into the runtime images. It is never copied to a node's working
directory, never archived into `workspace.tgz`, never uploaded to the database, and does not depend
on the workspace version: it is the image's. Refreshing a table is an image build.

`JETS_REFERENCE_DB` overrides the path, for a workstation or a test; a deployed image sets nothing.
Every reader opens the file **read-only and immutable** (`referencedb.URI`), so SQLite takes no lock
and looks for no journal, which is what a read-only image layer needs.

**Each table has `lookup.db`'s layout**: `__key__`, `"jets:key"` (the key columns' values joined with
nothing between them), then the declared columns with the same SQLite types, the same two indexes, and
each cell converted as `lookup.db`'s packager converts it (an empty number or bool is NULL, a text
reading `NULL` is NULL, a value that is not a number stops the build, naming the row and column).
`__key__` numbers each distinct key by its first row, as `lookup.db` does. Rows are streamed from the
file, so the build holds neither the file nor its keys in memory.

It also holds three tables of its own:

| Table | |
|---|---|
| `__jets_reference_tables__` | one row per reference table: `lookup_name`, `csv_file`, `sha256` of the file, `row_count`, `distinct_keys` |
| `__jets_client_lookups__` | the manifest entries of the client-supplied ones, as `lookup.db` records them |
| `__jets_reference_db_meta__` | `format_version` and `sqlite_version` |

```sql
SELECT lookup_name, row_count, distinct_keys, sha256 FROM "__jets_reference_tables__";
```

The build's log names each table, its rows, its distinct keys and its digest, and the file's size and
the time it took (`Reference database built at /jets_reference/reference.db in ...`).

## Measured

On a workstation, with synthetic data of the real shape (2026-12-02): 4.5 million pair rows and
8 million provider rows make a 655 MB file (about 238 MB at `gzip -1`), built in 53 s, with about
7 µs a warm indexed lookup (read with Python's `sqlite3`). How long the first lookups take after a
Lambda's cold start, when the image's pages are loaded lazily, is measured on a deployed stack.
