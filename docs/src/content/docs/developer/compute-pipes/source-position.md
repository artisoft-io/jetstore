---
title: "A record's position in its source file"
description: "The jets:source_position input column: the byte offset of each record of a pipeline's main input in its source file, for lineage, and how to read the record back from it."
kind: reference
sidebar:
  order: 5
---

Added 2026-12-03.

A pipeline can have each record of its main input carry **where it is in its source file**, so that a
value derived from the record, however many steps later, can cite the exact source row it came from.
The file key is the run's (`$FILE_KEY`, or a `partfile_key_component` column for a folder of part
files); the position is the record's own. `jets:key` is not a position: it is a hash of the record's
content (`ComputeRowHash`), and a reader's row count is counted per shard.

## Asking for it

Name the column `jets:source_position` among the columns the `input_row` channel spec adds to the main
input:

```json
"channels": [
  { "name": "input_row", "columns": ["jets:source_position"] }
]
```

Every record of the main input then has a `jets:source_position` column, after the file's own columns
and any `partfile_key_component` columns, at its place among the added columns. It is filled by the
sharding step, where the file is read, and from then on it is data like any other `input_row` column:
a stage file carries it to the reducing steps.

Map it as any input column. In a `map_record` step's columns:

```json
{ "name": "source_position", "type": "map", "expr": "jets:source_position", "map_expr": { "rdf_type": "long" } }
```

or, in a `process_mapping` row of the step's `file_mapping_table_name`, with `jets:source_position` as
the row's `input_column` and a data property of type `long` (or `text`). The value is a decimal string,
as every column read from a text file is.

A pipeline that does not name the column reads its input exactly as before: no column is added, and
`jets:key` is unchanged.

## What the value is

**The byte offset of the record's first byte in the file**, counted from 0. It is a position, not a row
number: the first data row of a csv file with a header is at the header's length, not at 1.

| Main input | The offset counts |
|---|---|
| `csv`, `headerless_csv`, `fixed_width`, uncompressed | the file's bytes as stored, whether the file is read whole or cut into byte ranges (shards) |
| the same formats, compressed (`snappy`, `gzip`, `zip`) | the bytes of the decompressed content: a compressed file is read whole, by one node |
| encoding `UTF-8`, `ISO-8859-1`, `ISO-8859-2` | the bytes as stored, before decoding: a character stored as one byte and read as two moves no position, nor does an invalid UTF-8 byte read as the replacement character |

So the value is the same whatever the shard size, on every node layout, and on every run of the same
file. A record is where its first line starts, past any empty lines before it; a csv record holding a
quoted line break starts on its first line.

**A true row number is not given**, because it is not exact under sharding: a node reading the third
byte range of a file does not know how many rows the first two hold. The byte offset is what every node
knows exactly.

## Reading the record back

Read the file (decompressed, for a compressed file) from the offset: the first record there is the
record. For example, for an uncompressed file:

```bash
tail -c +$((offset + 1)) data.csv | head -n 1    # a record on one line
```

and for a gzip file, `gzip -dc data.csv.gz | tail -c +$((offset + 1)) | head -n 1`. For a csv record
that may hold a quoted line break, parse one csv record from that point rather than one line. Read the
bytes, then decode them in the file's encoding.

## Where it is refused

| What | Refused at |
|---|---|
| the column named twice in the `input_row` channel spec | the save, and the start |
| a main input in `parquet` or `xlsx` | the save, where the sharding step's input channel names the format, and the start |
| a main input in a `UTF-16` encoding, whose lines are not byte-oriented | the save, where the input channel names the encoding, and the start |

The start checks the format and the encoding it resolved, from the source configuration or the file
(`checkSourcePositionInput`), so a format supplied by the schema event is checked too. The refusal names
`jets:source_position` and what was read.

## In the code

- `SourcePositionColumn`, `validateSourcePosition` and `checkSourcePositionInput` in
  `source_position.go`; `newSourcePositionReader`, which decodes a file one line at a time and keeps
  where each line starts in the bytes as stored.
- `ReadCsvFile` and `ReadFixedWidthFile` fill the column; `Reader.RecordOffset` in `jets/csv` is where
  a csv record starts in what the reader read.
- A byte range starts at `start` in the file, and the reader is positioned after the last line end in
  its first `shard_offset` bytes; the position is the range's start, plus where the read is positioned,
  plus the record's offset in what was read.
