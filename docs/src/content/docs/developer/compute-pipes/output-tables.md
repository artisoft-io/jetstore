---
title: "Output tables"
description: "How a pipeline creates and extends the database tables it writes: the closed list of column types, the two fixed columns, arrays, and check_schema_changed."
kind: reference
sidebar:
  order: 4
---

A pipeline configuration declares the database tables it writes in `output_tables`, at the top level
beside `channels` and `lookup_tables`. Each entry names the table (`name`, `schema.table` or a table
in `public`), the channel whose rows it receives (`channel_spec_name`), and optionally its `columns`.
Every field is in the generated
[pipeline configuration reference](/docs/developer/reference/generated/pipeline-configuration/).

A step writes a table through an `output_channel` of type `sql` naming the table's `key` in
`output_table_key`. The rows travel on a channel named by that key, and the table's writer reads that
channel (`outputTableChannel`, `output_table_channel.go`); `channel_spec_name` gives the rows' columns,
not the channel's name, so the key and the spec name may differ, and two tables may share one channel
spec. Until December 2026 the writer read the channel named by `channel_spec_name`, so a table whose key
differed from it passed validation and then hung the run: the step blocked on a send nothing read.

The step's further channels write a table the same way: a jetrules step's
`jetrules_config.output_channels`, which replace its `output_channel`, an `anonymize` step's
`keys_output_channel` and a `clustering` step's `correlation_output_channel`, each when it is of type
`sql`, and a site operator's declared channel of type `sql`. Each is named after its
`output_table_key` at the step's start (`validateOutputChConfig`, and for a site operator's
`validateSiteOperator`, `output_channel_binding.go`), so it needs no `name` of its own, and one it
carries is replaced. Until December 2026 a jetrules entry was refused without a name, which was then replaced,
and a site operator's channel was not renamed at all, so its `name` had to be its key or the
table's writer failed, naming the key. The step's start keeps the tables those channels
name with the ones its `output_channel`s name (`SelectActiveOutputTable`, `actions_start_common.go`).
Until December 2026 it kept only the latter, so a table only a further channel named had no writer,
and the channel was written with nothing to drain it.

The sharding step prepares each table before any node runs (`PrepareOutoutTable`,
`write_table.go`): it creates a table that does not exist, and adds missing columns to one that does
when `check_schema_changed` is set. The rows are then copied in by each node.

## Column types

`columns[].rdf_type` is written into the table's `CREATE TABLE` or `ALTER TABLE`, so **it must be one
of a closed list**, the names `schema.ToPgType` maps (`jets/schema/schema.go`):

| `rdf_type` | PostgreSQL type |
|---|---|
| `int`, `int32`, `bool`, `integer` | `integer` |
| `long`, `int64`, `uint`, `uint32`, `ulong`, `uint64`, `bigint` | `bigint` |
| `double`, `double precision` | `double precision` |
| `text`, `string`, `resource`, `volatile_resource` | `text` |
| `date` | `date` |
| `datetime`, `timestamp without time zone` | `timestamp without time zone` |
| `jsonb`, `timestamptz`, `bytea`, `boolean` | the same |

Any other value is refused when the pipeline starts, naming the table key and the column, before any
statement reaches the database (`validateOutputTableColumnTypes`, run by `ValidatePipeSpecConfig`), and
again where the table is created or extended. The `rdf_type` of `jets:key` and `session_id` is not
checked, since nothing reads it (below); until November 2026 the start refused a value outside the list
on either, for a type it was about to ignore. The Workspace IDE
refuses to save a `.pc.json` that names such a value, with the column's JSON Pointer
(`ValidateConfigDocument`, `jets/compute_pipes/config_document_validator.go`), so the mistake is met
at the save rather than at the next run. Until November 2026 an unknown value was passed through as
written. The same list is enforced by the compute pipes contract
(`tools/cpipes_contract`), in its model and its emitted JSON Schema, which still apply it to
`jets:key` and `session_id` too. It applies to output tables only:
a lookup table's columns are never created from their `rdf_type`.

A column with no `rdf_type` is accepted at the start, because a table that exists and is not checked
for schema changes never reads it; creating the table, or adding that column, needs one and fails
without it. The IDE saves such a configuration with a warning naming the column.

## The two fixed columns, and arrays

- **`jets:key`** is always `TEXT DEFAULT gen_random_uuid()::text NOT NULL`, and **`session_id`**
  always `TEXT DEFAULT '' NOT NULL` with an index on it, whether the table is created or the column
  added, and never an array; their `rdf_type` and `as_array` are not used, and neither is checked
  (`hasFixedColumnType`, `write_table.go`).
- **`as_array: true`** makes the column an array of its type (`text` with `as_array` is `text[]`).
  An array is never written as a type name: `text[]` is not in the list.

## When the table exists

With `check_schema_changed` unset, an existing table is used as it is. With it set, every column of
`columns` the table lacks is added, with the type above; more than 20 at once is refused as a likely
misconfiguration, and no column is dropped or retyped. Until November 2026 this step re-sent the
table's existing indexes in a form PostgreSQL rejects and ignored the error, so on a table with an
index, which every table with a `session_id` column has, no column was ever added.

A staging table, declared with no `columns`, takes the columns of its channel (or of the input file,
with `same_columns_as_input`), each as `text`.
