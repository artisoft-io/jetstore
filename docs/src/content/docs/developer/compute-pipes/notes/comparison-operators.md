---
title: "Comparing values of two types: <, <=, >, >=, == and !="
description: "What an expression's comparison does when its two sides hold different Go types (a text, an int, a double, a date), which pairs are refused, and the text-against-double defect fixed on 2026-12-20, with what it changed."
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

A text compared with a number is read as that number; a text compared with a date is read as a date.
`opGT` and `opGE` are `opLT` and `opLE` with their sides swapped, so `a > b` accepts the pairs `b < a`
does.

| Left side (of `<`, `<=`, `==`) | Right sides accepted |
|---|---|
| text | text, `int`, `uint`, `int64`, `uint64`, `float64`, and for `<` and `<=` a date |
| `int`, `int64` | text, `int`, `uint`, `int64`, `uint64`, `float64` |
| `float64` | text, `int`, `int64`, `float64` |
| date | text, date |

Any other pair is an error, which the node's `default` replaces when it has one. A null on either side
is false. Two texts compare as texts, so `'10' < '9'`. A text that does not read as the number or date
it is compared with is an error.

`TestCompareOperatorsEveryNumericPair` (`eval_operators_compare_test.go`) checks every pair of the six
numeric kinds against the numbers the two sides stand for.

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
