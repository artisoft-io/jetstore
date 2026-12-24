---
title: "Comparing values of two types: <, <=, >, >=, == and !="
description: "What an expression's comparison does when its two sides hold different Go types (a text, an int, a uint, a double, a date), which pairs are refused and in what words, and the defects fixed on 2026-12-20 (text against double, signed against unsigned, pairs accepted one way round only, error texts), with what they changed."
kind: reference
sidebar:
  order: 24
---

**Recorded 2026-12-20.**

An expression node (`ExpressionNode`, read by `BuildExprNodeEvaluator` in `eval_expression.go`) compares
with `opLT`, `opLE`, `opGT`, `opGE`, `opEqual` and `opNotEqual` (`eval_operators.go`). It is the same
evaluator wherever an expression appears: a `filter`'s `when`, a `case`'s `when`, an `eval` column, an
aggregate's `where`, a conditional step's `when` and `use_ecs_tasks_when`, and a rules unit test's
assertions.

## What each side holds

The two sides are not typed by the configuration. Each holds whatever Go value it evaluates to:

- **A `value` leaf** is parsed by `parseValue`: `'quoted'` is a text, a number with a `.` is a
  `float64`, `NaN` is a `float64`, any other number is an `int64`, and `NULL` is null. A value naming
  an environment variable holds the variable's value, a text or a number. `as_rdf_type` casts it.
- **A `select` leaf** holds the column's value as it is at that point: a **text** for a column read
  from a CSV or fixed-width file or a stage and not cast; the `rdf_type` of a `map` column; a
  `float64` for a lookup column typed `double`; the analyze operator's counts (`int`) and percentages
  (`float64`). `as_rdf_type` on the select casts it.
- **An arithmetic node** holds a number, except `+` of two texts, which concatenates them.

## Which pairs compare, and how

`opEqual`, `opLT` and `opLE` read their two sides in one place, `readCmpSides`
(`eval_operators_compare.go`), so **a pair accepted one way round is accepted the other way round, and
answered as its mirror is**. `opNotEqual` is the negation of `opEqual`, and `opGT` and `opGE` are `opLT`
and `opLE` with their sides swapped.

| Sides | Compared as |
|---|---|
| two texts | texts, so `'10' < '9'` |
| two numbers (`int`, `int64`, `uint`, `uint64`, `float64`) | numbers, below |
| a text and a number | the text read as the number's type, below |
| two dates, or a date and a text | dates, the text read by `rdf.ParseDate` |

Any other pair is an error, which the node's `default` replaces when it has one. A null on either side
is false. A text that does not read as the number or date it is compared with is an error.

**Two numbers.** When either is a `float64`, both are compared as doubles: `==` with
`rdf.NearlyEqual`, `<` and `<=` with Go's `<` and `<=`, so a NaN on either side is false and two
doubles that are only nearly equal are equal to `==` and not to `<=`. Otherwise they are compared
exactly, **by sign first**: a negative `int` or `int64` is less than every `uint` and `uint64`, and
equal to none.

**A text against a number** is read with `strconv.ParseFloat` against a `float64`, with
`utils.String2Int` against an `int` or `int64` (so `'1.9'` is 1), and against a `uint` or `uint64`
with `strconv.ParseUint`, else `utils.String2Int`, so that `'-1'` is the negative number it says.

`TestCompareOperatorsEveryNumericPair` (`eval_operators_compare_test.go`) checks every pair of the six
numeric kinds against the numbers the two sides stand for, and
`TestCompareOperatorsEveryPairBothWays` checks that every pair of a pool of values of every type is
accepted, refused and answered the same either way round.

## The errors

Each error names the two sides in the order they were given, and a text that does not read as the
other side's type carries the parse error:

| Sides | The error |
|---|---|
| a text that is not a number | `opLT string and int, string not an int: error parsing abc as int value: …` |
| | `opLE int64 and string, string not an int64: …`, `opEqual string and uint, string not a uint: …`, `opLT double and string, string not a double: strconv.ParseFloat: …` |
| a text that is not a date | `opEqual string and datetime, string not a datetime: ParseDate: …` |
| a text against another type | `opLT string and bool, rejected` |
| a number against another type | `opLT int64 and bool, rejected` (the Go type, `%T`) |
| a date against another type | `opLE datetime and float64, rejected` |
| any other pair | `opLT incompatible types: bool and string, rejected` |

`opGT`, `opGE` and `opNotEqual` wrap the error of the operator they call, which names the sides as
that operator was given them: `2 > 'abc'` fails with `opGT Eval using opLT: opLT string and int, …`.

## The text-against-double defect, fixed 2026-12-20

**Until 2026-12-20, `opLT`'s and `opLE`'s arm for a `float64` on the left and a text on the right
compared the right side to the left**: it computed `text < double` where `double < text` was asked.
Through the swap in `opGT` and `opGE`, that arm is the one a text on the *left* of `>` or `>=` reaches,
so:

| Asked | Answered before the fix |
|---|---|
| `textcol > 1.5` | `textcol < 1.5` |
| `textcol >= 1.5` | `textcol <= 1.5` |
| `1.5 < textcol` | `textcol < 1.5` |
| `1.5 <= textcol` | `textcol <= 1.5` |

Two equal values were answered correctly; only unequal ones were inverted. Every other arm of
the six operators was read for the same inversion on that date, the `int` and `int64` arms included,
and none had it.

**What the fix changes.** A comparison changes its answer only when a text meets a `float64` in one of
the four shapes above: a text column that was not cast, on the left of `>` or `>=` against a double
(a literal with a `.`, a double column, an arithmetic result), or on the right of `<` or `<=` against
one. A row such a `filter` used to keep is now dropped and the reverse; a `case` branch, an aggregate's
`where` and a conditional step's `when` change the same way. A configuration that casts the column
(`as_rdf_type`, or a `map` with `rdf_type`), compares against an `int` literal (`1` rather than `1.0`),
or compares two doubles is unchanged.

**Measured on 2026-12-20 over six workspaces' pipeline configurations, their QC report generator and
their rules unit tests**: 1,774 comparisons with `<`, `<=`, `>` or `>=`, of which 256 have a double on
the side the inverted arm needs. None of the 256 has a text on the other side: they compare a `map`
column cast to `double`, a `double` lookup column, an analyze percentage or count, a cast or an
arithmetic result of casts, or a run variable the start sets as a number (`${TOTAL_FILE_SIZE_GB}`). An
expression supplied at run time (`expr_proxy`) is not in a configuration and was not measured.

## Signed against unsigned, pairs one way round, and the error texts, fixed 2026-12-20

Three defects of the same operators were fixed together, after the one above.

- **A signed number against an unsigned one held only above zero.** `opLT`, `opLE` and `opEqual`
  guarded an `int` or `int64` against a `uint` or `uint64` with `lhsv > 0 && …`, so `0 < uint(5)`,
  `-1 < uint(5)` and `0 == uint(0)` were false; and a text against a `uint` was read as a signed number
  and then converted, so `'-1'` was a very large `uint`. They now compare by sign first.
- **Some pairs were accepted one way round only.** A `float64` against a `uint` or `uint64`, a `uint`
  or `uint64` on the left of anything, and a text on the left of a date for `==` and `!=` were refused,
  where the mirror was answered. They are now answered as the mirror is.
- **Some error texts named the sides the wrong way round or left out the parse error.** `opLT` and
  `opLE` said `string and int64` for an `int64` on the left of a text, `opLT` gave no parse error for a
  text on the left of an `int`, several said `a int`, and `opLT` and `opLE` said only `incompatible
  types, rejected` for a pair they refused. The texts are now the table above.

**What the fix changes.** A comparison changes its answer only where a `uint` or `uint64` meets an
`int`, an `int64` or a text that is zero or negative. A comparison that was an error and is now
answered is one of the one-way pairs above. A `uint` reaches an expression only from an `rdf_type` or
`as_rdf_type` of `uint`, `uint64` or `ulong`, or a rule's unsigned literal. The error texts change for
the pairs in the table, and appear where a comparison's error is written: a `map_record` error row in
`jetsapi.process_errors`, an aggregate's logged `where`, and the error of a `filter` or a conditional
step that fails the run. Nothing in the platform reads them back.

**Measured on 2026-12-20 over the same six workspaces' JSON** (1,130 files, 5,221 comparisons): no
`uint`, `uint64` or `ulong` type anywhere, so no comparison meets an unsigned number; and 19 `==`
comparisons with a date on one side, none with a text on the left of a date (each compares a date
with a date, or a date on the left with a text). No comparison in a configuration changes its answer
or stops failing. An expression supplied at run time (`expr_proxy`) is not in a configuration and was
not measured.
