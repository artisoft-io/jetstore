---
title: "Reading a file whose columns are in another order: reorder_columns_on_read"
description: "reorder_columns_on_read gives each of the main input's file columns its position in the file; the csv and xlsx readers take the file's fields in that order before they cut and cast them, and the parquet and fixed-width readers do not apply it."
kind: explanation
sidebar:
  order: 19
---

**Recorded 2026-12-11.**

**What the setting says.** `reorder_columns_on_read` is a schema provider setting, read by the
sharding step only (`loadMainInput`, `jets/compute_pipes/actions_load_main_input.go`). It is a list of
positions, one for each of the main input's **file columns**: the channel's columns less the partfile
key components and the added input columns. Channel column `i` is the file's column at position
`reorder_columns_on_read[i]`.

A registration sends it in two cases:

- **alone**, when a file has the layout's columns in another order, and the same number of them;
- **with `drop_excedent_headers`** (and `discard_file_headers`, which no reader reads), when the file has more columns than
  the layout and the layout's columns are in another order. A position can then be past the layout's
  column count: the file's extra columns are the ones no position names.

## What the csv and xlsx readers do with it

`ReadCsvFile` and `ReadXlsxFile` read a file's columns by position, and since 2026-12-11 they build a
record in this order:

1. the file's fields in the channel's order: column `i` takes the field at its position, or null when
   the row has no field there (a short row);
2. the cut or the padding to the channel's file columns, as without a reorder
   (`drop_excedent_headers`, a short row);
3. the cast of each value by **its channel column**, for a column whose type is not text;
4. the partfile key components, then the added input columns.

A bad row's raw record, sent to the bad rows channel, is the file's line as read, not reordered.

**`enforce_row_min_length` and `enforce_row_max_length` compare that line, before the reorder**: with a
reorder, a row must reach the highest position it reads, and with `drop_excedent_headers` a row longer
than the channel's file columns is not refused, since that is what the setting accepts. Until
2026-12-14 both compared the line with the channel's file columns, so a file with more columns than
the layout, read with a reorder and `drop_excedent_headers` as a registration sends them, had every row
refused as too long, and a row that stopped short of a position read was let through with a null.

**A reorder that does not give one position to each file column, or that gives a negative one, is
refused** before any row is read (`checkReorderColumnsOnRead`,
`jets/compute_pipes/reorder_columns_on_read.go`), with an error naming `reorder_columns_on_read`
and both counts.

**Until 2026-12-11 the reorder was applied last**, to the finished record. Three things followed, each
reproduced by a test in `reorder_columns_on_read_test.go`:

- with `drop_excedent_headers`, the record had been cut to the layout's columns before the reorder
  read a position past them: the read panicked (index out of range), or, with a partfile key
  component, the column took the partfile key's value;
- the casts were applied by file position, so a typed column got the cast of the column at its file
  position: a wrong value (an int where text was expected, text where an int was), or a cast error
  that failed the read;
- a reorder shorter than the file columns reordered only the first columns, and the rest kept their
  file position.

## The parquet and fixed-width readers

They do not apply it, and log that they did not when one is given. A parquet file's columns are read
**by name**, in the channel's order (`ReadParquetFileV2`), and a fixed-width file's columns are its
encoding's, which are the channel's columns in the same order (`readFixedWidthFile`). Both records are
in the channel's order as read. Until 2026-12-11 both readers reordered them anyway, which could only
scramble them.

## Without a reorder

Nothing changed: the record is the row's fields, cut to the layout's columns with
`drop_excedent_headers` or padded with null when short, each cast by its position.
