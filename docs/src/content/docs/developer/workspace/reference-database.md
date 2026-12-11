---
title: "Reference database"
description: "Lookup tables too large for lookup.db: the $database declaration, the reference database the image build makes from the workspace's files, how a missing file refuses the build, where the file lives, and how a rule and a pipeline's sqlite_lookup read it in place."
kind: reference
sidebar:
  order: 6
---

*2026-12-08.* A lookup table may keep its rows in the **reference database** rather than in
`lookup.db`. It is for large licensed or public code sets (a table of procedure-pair edits, a
provider registry) that would make `lookup.db` heavy to rebuild, upload and fetch, and that a pipeline
would otherwise load whole into every node's memory. From `jets/workspace` (`reference_db.go`),
`jets/referencedb`, the rule compiler (`$database` in `JetRule.g4`), the rule engine
(`LookupSqlHelper`, `jets/rete/lookup_sql_helper.h`) and the pipelines' `sqlite_lookup`
(`lookup_table_sqlite.go`, `jets/compute_pipes`).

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

**The image build** runs `compile_workspace -reference_db=/jets_reference/reference.db
-reference_sources=/jets_build/reference_sources.txt` (`dockerfiles/Dockerfile.compile_ws`). Before it writes anything, it checks every reference table's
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

**The tables' own files are left out of the compute-pipes images** (since 2026-12-10). The image
build's compile also lists, in `/jets_build/reference_sources.txt`, the files whose rows only the
reference database holds (`compile_workspace -reference_sources`): one workspace-relative path a line,
each built table's file once, never a file an ordinary lookup also reads, empty when the workspace
declares no reference table. `Dockerfile.cpipes_ws` and `Dockerfile.cpipes_native_lambda_ws` delete
those files before they copy the workspace, since a compute-pipes node never compiles and so never
reads them; a large licensed table is no longer carried twice there. A workspace with no reference
table builds the same images as before, layer for layer. **`Dockerfile.ui_service_ws` keeps them**:
its workspace is the IDE's git checkout, which commits with `git add -A`, so a tracked file missing
from it would be committed as a deletion. Its compile at run time does not read them either, so
keeping a large table out of that image too means not committing it to the workspace's repository.

Measured 2026-12-10 with a test workspace's eight reference tables: 98.3 MB of files (8.6 MB at
`gzip -6`) left out of each compute-pipes image, 667 to 569 MB for the server image and 589 to 491 MB
for the native Lambda's, uncompressed, and no other file changed.

`JETS_REFERENCE_DB` overrides the path, for a workstation or a test; a deployed image sets nothing.
Every reader opens the file **read-only and immutable** (`referencedb.URI`), so SQLite takes no lock
and looks for no journal, which is what a read-only image layer needs.

**Each table has `lookup.db`'s layout**: `__key__`, `"jets:key"` (the key columns' values joined with
nothing between them), then the declared columns with the same SQLite types, the same two indexes, and
each cell converted as `lookup.db`'s packager converts it (a number or bool that is empty or reads
`NULL` in any case is NULL, a text reading `NULL` is NULL, a value that is not a number stops the
build, naming the row and column).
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

## Reading a reference table

**From a rule, nothing changes**: `lookup`, `multi_lookup` and the other lookup operators name the
table as they name any lookup table, and return the same rows. The rule engine reads `workspace.db`'s
`lookup_tables.db_name` and opens the reference database for the tables whose `db_name` is
`reference`, read-only and immutable, at the path `JETS_REFERENCE_DB` names or
`/jets_reference/reference.db`; every other table stays on `lookup.db`.

**The reference database is opened per rule set** (since 2026-12-08). The engine loads every main
rule file of the workspace, and opens the file for the reference tables a rule set's lookups name
(`lookup`, `multi_lookup`, `lookup_rand`, `multi_lookup_rand`, whose first argument is the table). A
lookup naming its table by a variable may read any table, so its rule set needs every reference
table. A rule set whose lookups name no reference table never opens the file, even when it imports
a file declaring one, and runs without it; a workspace with no reference table never looks for it.

**A rule set that needs the file when it cannot be opened does not load, and the others do.** The
engine's log names the path, the variable, the tables, the rule set and
`compile_workspace -reference_db`, and the engine never creates the file. A pipeline or a rules unit
test running that rule set, alone or in a rule sequence, fails when its engine loads:

```
rule set jet_rules/example_main.jr did not load: engine return code 14; it reads a table of the
reference database, which could not be opened, and the engine log names the path and the tables
```

Until 2026-12-08 the file was opened for every rule set as soon as the workspace declared one
reference table, so its absence failed every rule set of the workspace. A `workspace.db` written
before the column existed reads as having no reference table.

**A rules unit test may name its own reference database**, with `reference_db` in its `.tst.json`
(see the [rules unit test reference](/docs/developer/testing/rules-unit-tests/reference/#the-test-definition)).

**From a pipeline, a `sqlite_lookup`** reads a reference table key by key. It loads nothing: the step
checks the table is in the file and prepares one statement when it loads its lookups, and each lookup
is one indexed read of the file. See
[lookup tables](/docs/developer/compute-pipes/lookup-tables/#a-sqlite_lookup-reads-the-reference-database):

```json
{"key": "pair_edits", "type": "sqlite_lookup", "table": "example:PairEditLookup",
 "lookup_values": ["INDICATOR", "EFFECTIVE_DATE"]}
```

Both readers return, for a key with several rows, its first row in the file's order (`multi_lookup`
returns them all).

## Measured

On a workstation, with synthetic data of the real shape (2026-12-02): 4.5 million pair rows and
8 million provider rows make a 655 MB file (about 238 MB at `gzip -1`), built in 53 s, with about
7 µs a warm indexed lookup (read with Python's `sqlite3`). How long the first lookups take after a
Lambda's cold start, when the image's pages are loaded lazily, is measured on a deployed stack.

**Measuring the cold start.** A Lambda image is fetched lazily: the file is in the image, but its
pages are read from the image store the first time they are touched, so the first lookups of a new
execution environment pay for the pages their keys land on. To measure it on a deployed stack:

1. Force cold starts: update the function's configuration (an environment variable such as a
   timestamp) before each run, or run more concurrent invocations than there are warm environments.
2. Run a step that reads a reference table, once cold and then again warm on the same input.
3. Read the node's log, per invocation:
   - the `REPORT` line's `Init Duration` (present only on a cold start) and `Duration`;
   - for a rule, `LookupSqlHelper: reference database '/jets_reference/reference.db' opened read-only,
     immutable, for lookup table(s) ... of rule set ...` (one per rule set that reads a reference
     table) and the `LookupTable '...' initialized` lines after it, whose timestamps bound the open; the first rule session's time is the first lookups';
   - for a pipeline, the step's time to load its lookups (`PrepareLookupTables`) and its run time.
4. Compare cold against warm on the same input: the difference, over the number of distinct keys the
   step reads, is the cost of the first touch. Record the image size and the file's size beside it.
