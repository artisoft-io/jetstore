---
title: "The main input's columns: input_columns, parquet selection, and merge channels"
description: "Where the sharding start takes the main input's columns from, the input channel's input_columns and the formats it applies to, how a parquet read selects columns by name, and why a merge channel is read as csv only."
kind: explanation
sidebar:
  order: 20
---

**Recorded 2026-12-13.**

## Where the main input's columns come from

The sharding start sets the main input's columns (`CpipesStartup.InputColumns`) from the first of
these that has them (`mainInputColumns`, `jets/compute_pipes/input_columns.go`), and logs which one
it used, with the format and the count:

1. **fixed_width**: the column positions (`source_config.input_columns_positions_csv`, or the schema
   provider's columns), the whole layout;
2. **the main input channel's `input_columns`**: the columns the pipeline retains, by name;
3. **`source_config.input_columns_json`**;
4. **the schema provider's columns**;
5. **none**: the sharding start reads them from the first file's header (csv, xlsx), and the parquet
   read takes them from the first file's schema.

The sharding start then makes the names unique (a repeated `a` becomes `a_2`, the originals kept) and
appends the partfile key components and the input channel's added columns.

## `input_columns`

`input_columns` is a list of strings on the input channel, read only on the **main input channel**: the
input channel, of type `input`, of the first pipe of the first step (`reducing_pipes_config[0]` or
`conditional_pipes_config[0]`). The start and the `.pc.json` save refuse it on any other channel, and
refuse an empty name or a name listed twice (`validateInputColumns`, code
`cpipes_config_input_columns`).

Each element accepts env vars, substituted at the start with the run's env (`utils.ReplaceEnvVars`),
and the substituted names are checked again. A name the file does not have fails the read with the
error `input_columns_json` gives: `column <name> is not found in the parquet schema`.

**It applies to `parquet` and `parquet_select` only**, and the start refuses it, naming the format, for
any other. The reason is what `input_columns_json` already means in each format:

| Format | How the reader takes the declared columns | `input_columns` |
|---|---|---|
| `parquet`, `parquet_select` | by name: each column is selected from the file's schema, in the order given, so a subset is a selection | accepted |
| `csv`, `headerless_csv` | by position: the first declared name is the file's first field, whatever its header says; `drop_excedent_headers` cuts the rest | refused |
| `xlsx`, `headerless_xlsx` | by position, the excess always dropped | refused |
| `fixed_width` | the whole layout, by its positions | refused |

A list of columns to retain, read by position, would be read as the file's first columns, each under
another column's name. Nothing would fail; the values would be wrong. So the field is refused where no
read by name exists rather than given that meaning. A selection by name for the text formats would be
a reader change (map the header to the declared names, as `reorder_columns_on_read` maps positions),
not a configuration one.

### How it fits the rest of the main input

- **The schema provider** still supplies the format, the compression and the other read settings;
  `input_columns` replaces only the column list, as `input_columns_json` does.
- **The domain class cast** is built from the main input's columns by name, whatever their source
  (`BuildCastToRdfTxtFunctions`, `jets/compute_pipes/actions_load_main_input.go`), so a column
  `input_columns` retains is cast as one `input_columns_json` names would be.
- **`drop_excedent_headers`** and **`reorder_columns_on_read`** are settings of the positional readers
  (csv, xlsx) and are not read by the parquet reader, so they meet `input_columns` nowhere.
- **The precedence** puts the pipeline's choice before `source_config`'s: a pipeline that needs a
  column says so once, rather than in every client's `source_config` row. A row's
  `input_columns_json` is then ignored, which the start's log line says.

## Selecting parquet columns by name

`ReadParquetFileV2` selects the declared columns from the file's schema by name, and the record reader
takes **leaf** column indices (`pqarrow.FileReader.GetRecordReader`). A nested column (a struct, a
list) has one leaf per member, so a file's field index and its leaf index differ for every column after
a nested one. Since 2026-12-13 each selected field is mapped to its leaves through the parquet schema
(`leafColumnsByField`, `jets/compute_pipes/parquet_read_file.go`), so a column after a nested one is
read as itself, and a selected nested column is read whole, as a read of the whole file reads it.
Before, the field index was passed as a leaf index: a column after a nested one read another column's
values.

`pqarrow`'s manifest is not a substitute: on arrow v17 its `ColIndex` for a nested field's children was
measured as `0`, not their leaves.

**A parquet read naming a column twice is refused** before any row, naming the column and its two
positions (`refuseColumnReadTwice`). The record reader drops the repeated index, so every column after
the second would have been read one place to the left. The csv readers are positional and keep each
value in place under a repeated name; a stage channel's column map resolves a name to its last
position. Neither is refused.

**A file whose schema repeats a field name** is read under the main input's unique names: the run's
columns are made unique (a second `a` is `a_2`), and each file's field is found by its own name or,
failing that, by the name it is given when the file's names are made unique the same way
(`parquetFieldOf`). So `a_2` reads the second field named `a` in every file of the run, and a file with
only one `a` fails the read naming `a_2`. A field whose own name is `a_2` is still read as itself.
Until 2026-12-13 only the file's own names were looked up: a run whose first file repeated a name
failed at its second file with `column a_2 is not found`.

**A parquet main input with no columns declared** is read whole: its columns are the first file's,
then the partfile key components, then the added columns (`parquetInputColumns`). Until 2026-12-13 a
read with no declared columns and an added column computed a negative column count and panicked.

**On a node, the read resolves the columns once, before it reads a row.** The main input read and
`StartComputePipes` run on two goroutines. The read takes the schema of the node's first file, sets the
main input's columns from it when none are declared, makes them unique, and only then hands the schema
to `StartComputePipes`, which reads the columns and writes nothing (`resolveParquetMainInput`,
`jets/compute_pipes/parquet_main_input.go`). Until 2026-12-13 `StartComputePipes` wrote the columns
from the schema while the read went on to the node's next file and read them there: a data race, which
`go test -race` reported.

**The domain class casts are built once the columns are known.** With a domain class, the read builds
the casts from the main input's columns by name; with none declared, it builds them after resolving the
columns from the first file, before reading that file's rows. Until 2026-12-13 they were built before
the first file was read, from no columns, and the read indexed the empty list on its first value: a
panic.

## A merge channel is read as csv only

A node reads a merge channel's files with the csv reader (`loadMergeInput`), and a merge channel
defaults to `headerless_csv`, snappy. A stage step written as parquet could be named by one, and
nothing stopped it. Measured 2026-12-13:

- a merge channel with format `parquet`, its own or its schema provider's, failed at its first file
  with `unsupported file format`;
- one with the default format reading parquet bytes failed with `snappy: corrupt input`;
- uncompressed, it sent a row of binary before failing on the field count.

All three only once the files had been listed and downloaded. The start and the save now refuse
(`validateMergeChannelFormats`, `jets/compute_pipes/merge_channel_format.go`, code
`cpipes_config_merge_channel_format`) a merge channel whose format is not `csv` or `headerless_csv`,
and one reading by `read_step_id` a step this document writes as parquet (an output channel's format,
its schema provider's, or a `parquet_writer`, an override included). A stage read through `file_key` or
`read_session_id` is written by another run and is left to the read. The parquet and fixed-width
readers' merge channel branches, which nothing reached, were removed; both refuse a merge channel's
file.

**What the document does not show is refused by the read.** A stage whose parquet format comes only from
a schema provider supplied at run time (a schema event), or one written by another run, reaches the
node. Since 2026-12-13 the merge read refuses, naming the channel and the format, a merge channel whose
format as resolved for the run is not `csv` or `headerless_csv`, before it reads any file; and a file
that is parquet, before it parses a row of it (`refuseParquetMergeFile`). A file is taken as parquet
when it opens and closes with the parquet magic bytes `PAR1` and the footer length before the closing
magic fits the file, so a csv file whose first value starts with `PAR1` is still read; a compressed
csv file opens with its compression's header. The file has been downloaded by then: a node downloads a
channel's files as it reads them, so the first parquet file is downloaded before the node stops.
