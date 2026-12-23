---
title: "The main input's columns: input_columns, parquet selection, and merge channels"
description: "Where the sharding start takes the main input's columns from, the input channel's input_columns and the formats it applies to, how a parquet read and a csv or xlsx read select columns by name, and why a merge channel is read as csv only."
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
5. **none**: the sharding start reads them from the first file's header (csv, xlsx), and for parquet
   the start reads the first file's columns from its footer and every node takes them (since 2026-12-14).

The sharding start then makes the names unique (a repeated `a` becomes `a_2`, the originals kept) and
appends the partfile key components and the input channel's added columns.

**A parquet main input's declared columns must be unique**, and the start refuses one that names a column
twice. The parquet read resolves the columns again on the first node, where they are already unique, and
records them without their original names, so a later step with `use_original_headers` would write `a_2`
where the original was `a` (refused since 2026-12-14). A header read from a file, and a declared list for any
other format (a headerless csv that declares `Filler` several times, say), keep their repeated names.

## `input_columns`

`input_columns` is a list of strings on the input channel, read only on the **main input channel**: the
input channel, of type `input`, of the first pipe of the first step (`reducing_pipes_config[0]` or
`conditional_pipes_config[0]`). The start and the `.pc.json` save refuse it on any other channel, and
refuse an empty name or a name listed twice (`validateInputColumns`, code
`cpipes_config_input_columns`).

Each element accepts env vars, substituted at the start with the run's env (`utils.ReplaceEnvVars`),
and the substituted names are checked again. A name the file does not have fails the read with the
error `input_columns_json` gives: `column <name> is not found in the parquet schema`.

**It applies to `parquet`, `parquet_select`, `csv` and `xlsx`**, and the start refuses it, naming the
format, for any other. What it means follows what `input_columns_json` already means in each format:

| Format | How the reader takes the declared columns | `input_columns` |
|---|---|---|
| `parquet`, `parquet_select` | by name: each column is selected from the file's schema, in the order given, so a subset is a selection | accepted: the reader selects each name |
| `csv`, `xlsx` | by position: the first declared name is the file's first field, whatever its header says | accepted since 2026-12-13: the start resolves each name to its position in the file (below) |
| `headerless_csv`, `headerless_xlsx` | by position, with no header | refused |
| `fixed_width` | the whole layout, by its positions | refused |

Read by position, a list of columns to retain would be read as the file's first columns, each under
another column's name: nothing would fail and the values would be wrong. So for `csv` and `xlsx` the
start does not hand the list to the reader as the file's columns. It resolves it.

### Selecting `csv` and `xlsx` columns by name

**`input_columns` selects by name from the columns the main input would have without it**: sources 3
to 5 above, `input_columns_json`, else the schema provider's columns, else the first file's header
(read at the start as it is without `input_columns`), made unique as the run makes them. The start
resolves each name to its position among those columns and then to its position in the file, through
the schema provider's `reorder_columns_on_read` when one is set, and gives the positions to the reader
as the main input's `reorder_columns_on_read` (`selectInputColumnsByName`, `filePositions`), on the
schema provider the nodes read and on the input channel. The reader then takes each listed column's
field and nothing else, and the main input's columns are the listed names.

**The guarantee: a column `input_columns` retains holds the values the same run without
`input_columns` gives that name**, row for row, and the tests read both ways and compare. Each setting
keeps its meaning:

| Setting or case | With `input_columns` |
|---|---|
| `discard_file_headers` | no effect: no reader reads it (see below); names resolve against the declared columns when there are any, which is what the run's columns are |
| `reorder_columns_on_read` | applied first: a name's position in the file is the reorder's position for it; a reorder whose length is not the number of columns is refused |
| `drop_excedent_headers` | no effect on what is read: the record is the selection, the rest dropped |
| `variable_fields_per_record` | a short row gives an empty value to a retained column it lacks, as without `input_columns` |
| `enforce_row_min_length`, `enforce_row_max_length` | **refused** with `input_columns`: they compare a row's length to the number of columns the read keeps, which `input_columns` changes |
| a repeated header name | the names made unique: `a_2` is the second `a`; a name that two columns carry once made unique (a header `a, a, a_2`) is refused as ambiguous |
| case and surrounding spaces | names match exactly; a name not found is refused, the refusal naming a column that differs only in case or spaces |
| a byte order mark before the first header name | not part of the name |
| sharding (the header is on a file's first byte range only) | positions are resolved once, at the start, and every range is read at them |
| several files | every file is read at the positions of the first file's header, as without `input_columns`, which takes every file's columns from the first; since 2026-12-14 a later file whose columns are in another order is refused (see *A main input of several files* below) |
| the domain class cast | by name, from the main input's columns, which are the listed names |

A name the columns lack is refused at the start, naming it and where the columns came from.

### How it fits the rest of the main input

- **The schema provider** still supplies the format, the compression and the other read settings;
  `input_columns` replaces only the column list.
- **The domain class cast** is built from the main input's columns by name, whatever their source
  (`BuildCastToRdfTxtFunctions`, `jets/compute_pipes/actions_load_main_input.go`), so a column
  `input_columns` retains is cast as one `input_columns_json` names would be.
- **`drop_excedent_headers`** and **`reorder_columns_on_read`** are settings of the positional readers
  (csv, xlsx) and are not read by the parquet reader, so on parquet they meet `input_columns` nowhere.
- **The precedence** puts the pipeline's choice before `source_config`'s: a pipeline that needs a
  column says so once, rather than in every `source_config` row. On parquet a row's
  `input_columns_json` is then ignored, which the start's log line says; on csv and xlsx it is what
  `input_columns` selects from.
- **A run that does not set `input_columns` reads as before**: the start reads no other header, and
  sets no reorder.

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
Every node takes the run's first file's columns, which the sharding start reads; see *A main input of
several files* for what is checked of each node's files.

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

## A main input of several files

**Since 2026-12-14 a main input file whose columns are not the run's first file's is refused, where
the run's columns come from that first file** (`jets/compute_pipes/main_input_file_columns.go`).

**csv and xlsx, no columns declared** (or `input_columns` selecting from the first file's header). The
sharding start reads the first file's header and hands it to the nodes with its key
(`InputSourceSpec.FileHeader`, `FileHeaderKey`). Each node compares the header of every other file with
it as it skips it (`checkMainInputFileHeader`), as the start reads a header (a byte order mark is not
part of the first name, an empty name is `FILLER`):

- **a name found at another position** in the other header (columns swapped, or one inserted or
  removed before the end) **fails the read**, naming the file, the position and both names: every
  value after it would be read under another column's name. Until 2026-12-14 the file was read so;
- **a name changed in place**, or columns added or missing at the end, is logged and read as before:
  each position still holds the same column.

The first file itself is not compared with its own header, which the start and the node read with
their own csv settings. A main input with declared columns (`input_columns_json`, the schema
provider's columns, a fixed-width layout) is not checked: its columns are the configuration's, and a
headerless format has no header.

**parquet, no columns declared.** The sharding start reads the columns of the run's first file from
its footer alone (two ranged reads, `fetchParquetFirstFileColumns`,
`jets/compute_pipes/parquet_first_file_columns.go`) and hands them to the nodes as it hands a csv header
(`FileHeader`, `FileHeaderKey`). **Every node takes those columns, in their order**, reads every column
by name, and **fails the read of any file whose columns are not those**, in any order, naming the
columns that differ and the run's first file (`checkParquetFileColumns`); a node's own first file is
checked too. A node whose first file holds the same columns in another order reads them into the run's
order, and the schema it hands to `StartComputePipes` is in that order.

Until 2026-12-14 each node took its own first file's columns. From then until the start read the run's
first file (the same day), a node already refused a file whose columns were not its own first file's;
before that, a later file with an extra column was read without it. **Two nodes whose files differed
wholly, or held the same columns in another order, each read their own columns**, and node 0's were
the ones recorded for the later steps. Declaring the main input's columns still gives every node the
same columns, and then the first file's are not read.

**A parquet file damaged inside fails the read.** The rows read to the end of a file are compared with
its footer's count, and a difference fails the run, naming the file and the two counts
(`checkParquetReadWhole`, `jets/compute_pipes/parquet_read_file.go`). The parquet library does not report
every damaged file: a page header it cannot read ends that row group, and the read goes on with the next
one and ends as a whole file's does. Until 2026-12-23 those rows were lost without an error. A read that
stops before the end of the file, a sample that is complete or a shard other than the last, does not
compare. `merge_files` compares each part the same way, and reports a page that does not decode, which
the library panics on, as the merge's error.

**`discard_file_headers` has no effect.** No reader reads it: it is merged between the input channel
and the schema provider and nothing after. Whenever the main input's columns are declared, the declared
names stand and the file's header is skipped, with or without it. It is kept so that the documents and
registrations that set it still decode.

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
