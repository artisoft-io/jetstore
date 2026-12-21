---
title: Expressions in the Python node
description: The expression operators the Python node evaluates, arithmetic and comparisons as Go evaluates them, the one pair it refuses, how a text is read as a number, and what map_record's on_error does with an operator's error on a record.
kind: reference
sidebar:
  order: 5
---

**Added 2026-12-20.** The Python node evaluates an expression (a `when`, a column's `eval_expr`, a
`case` leg, an aggregate's `where`) with one operator table, `SUPPORTED_OPERATORS` in
`cpipes_node/expressions.py`. An operator outside it is refused by name when the graph is built.

## The operators

| Operators | Notes |
|---|---|
| `==`, `!=`, `<`, `<=`, `>`, `>=` | a text compared with a number is read as that number, as in Go |
| `AND`, `OR`, `NOT`, `IS`, `IS NOT`, `IN`, `IN_NO_CASE` | `IN` over a `static_list` |
| `LENGTH`, `COUNT_ELEMENTS`, `COUNT_MATCHING_REGEX` | see [Counting array elements in an expression](/docs/developer/compute-pipes/element-operators/) |
| `+`, `-`, `*`, `/` | since 2026-12-20, below |

`ABS`, `CONTAINS`, `CONTAINS_NO_CASE`, `NEW_UUID`, `DISTANCE_MONTHS`, `APPLY_FORMAT`,
`APPLY_REGEX`, `FIND_AND_REPLACE`, `TO_ARRAY`, `TO_DATE`, and the `expr_proxy` and `function`
leaves are refused.

## A text read as a number

**Every place Go reads a text as a number with `strconv`, the node reads it as `strconv` does**, not
as Python's `int` and `float` do (since 2026-12-20; until then the comparisons, `to_bool`, literals,
`nbr_rows` and `sum` read it through Python):

| Where | Go reads it with | So |
|---|---|---|
| a comparison with an int, `nbr_rows`, `+ - *` beside an int | `utils.String2Int`: `strconv.Atoi`, else `strconv.ParseFloat` truncated | `'1.9'` is 1, `'1_000'` is 1000 |
| a comparison with a double, `/`, `+ - *` beside a double | `strconv.ParseFloat` | `'0x1p-2'` is 0.25 |
| a text as a decision (`filter`, a `case` leg, `AND`, `OR`, `NOT`) | `utils.String2Double`, whose error is dropped | a text that is not a number is false |
| a literal `value` | `strconv.ParseFloat` when it holds a `.`, else `strconv.ParseInt` | `1_0` is an error, `1_0.5` is 10.5 |
| `sum` beside an int, beside a double | `strconv.Atoi`, `strconv.ParseFloat` | `'1.0'` is not an int to add |

So `' 5'`, `'5 '`, `'1__0'`, `'-nan'`, `'١'` and `'1e400'` are not numbers anywhere, where Python
reads all six. An error carries Go's text: `error parsing  5 as int value: strconv.Atoi: parsing " 5":
invalid syntax, also error parsing as float: strconv.ParseFloat: parsing " 5": invalid syntax`.

**A NaN holds no ordering**: `<`, `<=`, `>` and `>=` are false with a NaN on either side, and `==`
is false, as in Go. Until 2026-12-20 the node answered `1.5 > 'nan'` true.

Compared with Go on 2026-12-20 (`String2Int`, `ToBool`, `strconv.Atoi`, `strconv.ParseFloat`, a
literal's `parseValue`, and the six comparisons and `AND`, `OR`, `NOT` of `BuildEvalOperator`), over
82 texts and 4,592 cases: the same answer and the same error text everywhere but one Go arm, which
the node does not copy. **Go's `opLT` and `opLE` with a double on the left and a text on the right
compare them the wrong way round**: `1.5 < '5'` is 0, and so `'5' > 1.5` is 0, because `opGT` and
`opGE` swap their sides. The node answers 1. That is a defect of the Go operator, reported for repair
in Go rather than reproduced here.

## Arithmetic

The four operators answer as `opADD`, `opSUB`, `opMUL` and `opDIV` (`eval_operators.go`) answer, for
the pairs of types those list, and any other pair is an error naming both types:

| | `+` | `-` | `*` | `/` |
|---|---|---|---|---|
| two numbers | the sum; an int if both are ints | the difference | the product | always a float |
| a text and a number | the text read as the number's type: `'1.5' + 2` is 3 | same | same | the text read as a float |
| two texts | concatenated: `'5' + '2'` is `'52'` | an error | an error | both read as floats |
| a time and days | the time moved by whole days | moved back | an error | an error |
| two times | an error | the days between them, truncated | an error | an error |
| a null on either side | null | null | null | null |

- **A divisor within 1e-10 of zero gives NaN**, not an error.
- **Ints are 64 bits and wrap** on overflow, as Go's `int` does.
- **A text is parsed as Go's `strconv` parses it**, not as Python's: `' 1'` and `'-nan'` are errors,
  `'1_000'` is 1000, and `'1e400'` is out of range. A text read as an int is read as an int, else as a
  float truncated: `'1.9'` is 1.
- **Two times more than about 292 years apart are 106,751 days apart**, the largest
  `time.Duration`, as Go saturates.

**One pair is refused as not evaluated by this node**: a time on the left of `+` or `-` and an
integer on the right. Go answers a time when the integer is a Go `int`, such as an env var or a
count, and refuses it when it is an `int64`, as a literal like `30` is, so `date + 30` is an error in
Go. Python has one integer type and cannot tell the two apart. Write `30 + date`, or `date + '30'`,
which both engines answer. Adding more days than a `time.Duration` holds (106,751) is refused the
same way, because Go's duration wraps.

The four operators were compared with Go's on 2026-12-20 over every pair from a pool of 83 values
(nulls, bools, ints, floats, texts and times), 27,556 cases: no difference, and 320 refused as above.

## An operator's error on a record

An operator can fail on one record: a pattern that does not compile, `LENGTH` of a number, a text
that is not a number. In Go the column's evaluator returns the error and `map_record` applies its
`on_error` policy to it, and **since 2026-12-20 the Python node does the same**. Before, such an
error ended the run whatever the policy said. The message written is the error's own text after
`map_record: `, as Go's `mapRecordErrorMessage` writes it.

| `on_error` | The record | The error |
|---|---|---|
| `pass_through` (the default) | sent, the failed column keeping its value | counted, and written to the error channel up to `max_error_count` |
| `drop` | not sent | counted and written |
| `fail` | not sent | ends the run |

**A refusal is not an error of the record**: a pattern the node cannot answer, or the time and integer
pair above, ends the run whatever the policy, because Go would have answered and no policy may stand
in for its answer. `filter` and `partition_writer` apply no policy, in Go or here: an operator's
error fails the step.
