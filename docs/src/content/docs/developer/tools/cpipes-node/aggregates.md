---
title: Aggregates in the Python node
description: The two aggregate columns the Python node evaluates, count and sum, and what each does with a value it cannot add and a where it cannot evaluate, as Go does.
kind: reference
sidebar:
  order: 6
---

**Added 2026-12-20.** The Python node evaluates two aggregate column types, `count` and `sum`
(`CountColumn` and `SumColumn` in `cpipes_node/columns.py`). `min`, `max`, `avrg` and
`distinct_count` are refused by name when the graph is built.

## Invalid input never fails the step

**An aggregate ignores what it cannot use, and logs it**, as Go's aggregates do since 2026-12-20
(`aggregateRejects` and `whereMatches` in `jets/compute_pipes/column_evaluators_aggregate.go`).
Until then both engines failed the step on the record.

| What | The aggregate | The log line |
|---|---|---|
| a value `sum` cannot add (a text that is not a number, a pair of types `add` lists no case for) | ignores the value and keeps the sum of the others | `sum aggregate on column 'n': value ignored: x (string): strconv.Atoi: parsing "x": invalid syntax` |
| a row whose `where` cannot be evaluated (a text compared with a number, say) | skips the row, as a row the `where` does not match | `count aggregate on column 'n': row skipped, its where cannot be evaluated: opLT string and double, string not a double: …` |

Each column logs its first ten, then one line saying it stops
(`more than 10 values ignored, stop reporting them`, or `rows skipped for their where`), and then
nothing. The count is per column and per run, as Go keeps it on the evaluator.

**A value ignored is not a record error**: `map_record`'s `on_error` does not see it, under any of
its three values, and nothing reaches the error channel.

## What still stops the run

- **A `where` that evaluates to something other than an int**, such as a text. Go's `whereMatches`
  asserts an int and panics; the node raises an error naming the value and its type.
- **A `where` the node cannot answer**, such as `COUNT_MATCHING_REGEX` with a Unicode class. Go
  would have answered, so the row may not be skipped in its place.

## A `sum` over text

`add` has no case for a text on the left. A `sum` whose running total is null takes its first value
as it is, so **a `sum` over a column of numeric text holds its first value and ignores every later
one**, in either engine, logging each. Every cell read from a CSV file is a text, so a `sum` over a
stage file's column needs `as_rdf_type` to make the running total a number, and the node refuses
`as_rdf_type`.

## An int `sum` wraps at 64 bits

Go's `add` sums two ints as Go's `int` and `int64` do, wrapping on overflow: one past the largest
int64 is the smallest. **The node's `sum` wraps the same way since 2026-12-20**
(`expressions._wrap_int64`, as the `+`, `-` and `*` operators do); until then it used Python's
unbounded int and answered a larger number where Go answered a negative one. A `sum` with a double
in it is a double, in both engines, and does not wrap.
