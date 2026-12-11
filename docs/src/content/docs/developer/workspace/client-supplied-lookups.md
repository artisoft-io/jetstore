---
title: "Client-supplied lookups"
description: "A lookup a workspace declares and does not ship: the $client_supplied declaration, the lookup overlay manifest the client's workspace pins its files in, what the compile checks, and what lookup.db records."
kind: reference
sidebar:
  order: 5
---

*2026-12-03.* A workspace may declare a lookup whose file it does not ship. The typical case is a
reference workspace installed into several client workspaces as an
[asset package](/docs/developer/workspace/assets/asset-packages/): the reference declares the table,
its key and its columns, and each client's own workspace holds the file, because the file is the
client's to hold (a licensed table, say). From `jets/workspace` (`lookup_overlay_manifest.go`) and
the rule compiler (`$client_supplied` in `JetRule.g4`).

## The declaration

`$client_supplied` follows `$csv_file` and names the file's entry in the overlay manifest:

```
lookup_table example:CodeLookup {
  $csv_file = "lookups/example_codes/codes.csv",
  $client_supplied = "example_codes",
  $key = ["CODE"],
  $columns = ["DESCRIPTION" as text]
};
```

- **The entry id** is a lowercase letter followed by lowercase letters, digits and underscores.
- **The file sits under `lookups/`** in the client's workspace, at `$csv_file`, relative to the
  workspace root, beside the manifest that pins it. A reference package does not ship it, and does not
  ship `lookups/manifest.yaml` either: both are the client's.
- **A client-supplied lookup may keep its rows in the
  [reference database](/docs/developer/workspace/reference-database/)** rather than in `lookup.db`,
  with `$database = "reference"` after `$client_supplied`; its file is then checked by the image
  build that makes that database, in the same way.
- **A lookup without `$client_supplied` is unchanged**, and a workspace that declares none never reads
  the manifest: its `lookup.db` is built exactly as before, byte for byte.

## The lookup overlay manifest

`lookups/manifest.yaml` in the client's workspace pins every file it supplies:

```yaml
overlay_version: 1                # optional; the only version is 1
description: The client's tables  # optional
tables:
  - id: example_codes
    standin: false                # required, no default
    version: "2027.1"             # a string: quote a version that looks like a number
    retrieved: 2027-01-04         # YYYY-MM-DD
    sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
    row_count: 11482              # CSV records after the header
    source_url: https://example.org/codes   # optional, https
```

An entry carries those keys and no others. It **pins** a table: it says which release the workspace
supplied and what it hashes to. It never redefines one, so a key such as `licence` or `relative_path`
is refused by name. An id pinned twice, a key written twice and a value of the wrong form are refused
too.

**`standin` is required in every entry and has no default.** `true` says the file is a fabricated
stand-in, for a workspace that does not hold the real table (ArtiSoft's test workspaces, a demo);
`false` says it is the real table. A permissive default would be the silent failure: a fabricated table
recorded as the real release. **JetStore records `standin` and does not check the rows against it.**
Whatever marks a stand-in's rows (a reserved code range, a description prefix) is the reference
workspace's convention, tested by the reference workspace's own tests.

**An entry no lookup names is not refused**, so one manifest can serve several tools that read the same
files. The compile log lists those entries, as neither checked nor recorded. Each one must still have
the form above.

## What the compile checks

Before `lookup.db` is built or its fingerprint taken (`checkClientSuppliedLookups`, called by
`EnsureLookupDb` and `PackageLookupTablesToSqlite`), for every client-supplied lookup:

1. the file is present at `$csv_file`;
2. `lookups/manifest.yaml` exists and has an entry with the declared id;
3. the entry pins the file: `version`, `retrieved`, `sha256` and `row_count` are all present and not
   null;
4. the file's SHA-256 is the entry's `sha256`, and its record count after the header, read as the
   packager reads it, is the entry's `row_count`.

**Every problem is reported in one refusal**, with the lookup, the entry, the path looked in and, where
an entry is owed, the entry expected, filled in with the digest and row count the compile measured
when the file is there:

```
client-supplied lookups refused, 2 problem(s); lookup overlay manifest lookups/manifest.yaml, looked for at /workspaces/ws/lookups/manifest.yaml:
  - lookup example:CodeLookup, manifest entry "example_codes": the file is absent: lookups/example_codes/codes.csv, looked for at /workspaces/ws/lookups/example_codes/codes.csv; the client's workspace supplies it
    expected in lookups/manifest.yaml:
      - id: example_codes
        standin: <true for a fabricated stand-in, false for the real table>
        version: "<the release supplied>"
        retrieved: <YYYY-MM-DD>
        sha256: <SHA-256 of the file>
        row_count: <records after the header>
  - lookup example:RateLookup, manifest entry "example_rates": the file is absent: ...
A client-supplied lookup is never skipped or replaced by a stand-in: ...
```

Before this, an absent lookup file stopped the compile at the first one, with an `os.Open` error, so a
workspace missing three files learned of them one build at a time. An ordinary lookup whose file is
absent still fails that way.

**A client-supplied lookup is never skipped, and JetStore never substitutes a stand-in or anything else
for an absent file.** A stand-in is only ever the workspace's explicit choice, in its own manifest.

## What `lookup.db` records

The entries of the lookups it was built from, one row per client-supplied lookup, in
`__jets_client_lookups__`, so that a run can say which version of a table answered:

| Column | |
|---|---|
| `lookup_name` | the lookup, as declared (`example:CodeLookup`); primary key |
| `manifest_id` | the entry id |
| `csv_file` | the file, relative to the workspace |
| `standin` | 1 for a stand-in, 0 for the real table |
| `version`, `retrieved`, `sha256`, `row_count` | as pinned, and as checked |
| `source_url` | as pinned, or NULL |

```sql
SELECT lookup_name, version, retrieved, standin FROM "__jets_client_lookups__";
```

The table exists only when the workspace declares a client-supplied lookup. The recorded entries are
part of `lookup.db`'s [fingerprint](/docs/developer/workspace/compiling/), so a changed entry rebuilds
it even when no file changed; a comment in the manifest does not.
