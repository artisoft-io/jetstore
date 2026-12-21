---
title: "Counting array elements in an expression"
description: "The COUNT_ELEMENTS and COUNT_MATCHING_REGEX expression operators, and LENGTH of an array: counting, per row, the elements of a multi-valued column, and those matching a regular expression, so an aggregate can count per element."
kind: reference
sidebar:
  order: 7
---

**Added 2026-12-20.** Two expression operators count the elements of a value, so a pipeline can count
per array element what a report counts with PostgreSQL's `unnest`: how many codes a column holds, and
how many of them have the shape a check gives. They are in `eval_operators_elements.go`, registered in
`BuildEvalOperator` (`eval_operators.go`).

| `op` | Form | Gives |
|---|---|---|
| `COUNT_ELEMENTS` | unary: `{"op": "COUNT_ELEMENTS", "arg": …}` | the number of elements of `arg` that are present, an integer |
| `COUNT_MATCHING_REGEX` | binary: `{"lhs": …, "op": "COUNT_MATCHING_REGEX", "rhs": …}` | the number of elements of `lhs` that are present and match the regular expression `rhs`, an integer |

Operator names are not case-sensitive.

## What an element is

A multi-valued column holds a list once its value is cast (`CastToRdfType`, `jetrules_rdf.go`), and
a column with one value holds that value alone. Both operators take either: a list is counted element
by element, and a single value is one element. A null value has no element, and counts 0.

**An element is present when it is not null and is not a text that is empty once trimmed**, which is
how a cast reads a blank cell. So `["A1", null, "", "B2"]` has 2 elements.

## The regular expression

`rhs` is a text in Go's RE2 syntax, compiled once per pattern and cached (`GetCompiledRegex`,
`eval_operators_other.go`), as `APPLY_REGEX` compiles its own; the cache keeps at most 1,024
patterns, so a pattern from a column may be compiled again, and a constant one is kept. An element is matched as its text: a
text as it is, any other value as it is written to a csv file (`encodeRdfTypeToTxt`), so a date
`2024-11-06` and a number `123` are matched as those texts. **The match is a search**: anchor the
pattern with `^` and `$` to test the whole element.

- **The pattern is read on every row**, so it may come from a column, a lookup or an env var, and may
  differ from row to row. `APPLY_REGEX` reads its pattern the same way since 2026-12-20; before, it
  kept the first pattern it compiled, so a pattern from a column was read from the first row only.
- **A null pattern gives null, not 0**: with no pattern, nothing was checked.
- **A pattern that is not a text, or does not compile, is an error**, so the expression's `default`
  applies when it has one.
- **RE2 has no lookahead, lookbehind or backreference.** A pattern written for PostgreSQL with
  `(?!…)` does not compile. Write it without: `^(?!ZZ)[A-Z][0-9A-Z]*$` is
  `^([A-Y][0-9A-Z]*|Z([0-9A-Y][0-9A-Z]*)?)$`, which both PostgreSQL and RE2 read the same way.
- **Counted repeats may not nest past 1000.** A count is at most 1000, and so is the product of
  nested counts (`repeatIsValid` in Go's `regexp/syntax`): `(a{40}){25}` compiles, and
  `(a{40}){30}` does not, `invalid repeat count`, so the expression's `default` applies. `*`, `+` and
  `?` are not counts. Spell a long fixed run with a class and a count, `[A-Z0-9]{12}`, not as nested
  groups.

## Counting the elements that fail a check

Count the elements, less those that match, in an `eval_expr`, then add the per-row counts with a
`sum` in the aggregate that follows:

```json
{
  "name": "codes_failed",
  "type": "eval",
  "eval_expr": {
    "lhs": {"op": "COUNT_ELEMENTS", "arg": {"type": "select", "expr": "procedure_codes"}},
    "op": "-",
    "rhs": {
      "lhs": {"type": "select", "expr": "procedure_codes"},
      "op": "COUNT_MATCHING_REGEX",
      "rhs": {"type": "value", "expr": "'^[A-Z][0-9A-Z]{4}$'"}
    }
  }
}
```

The pattern is a quoted text: see
[Pipeline configuration traps](/docs/developer/compute-pipes/configuration-traps/#1-an-unquoted-value-without--is-a-number)
for how an unquoted value is read.

## The length of an array

`LENGTH` (`opLength`, `eval_operators_other.go`) gives the length of a text, in bytes, and since
2026-12-20 **the number of elements of an array**: every element, null and blank ones included. Before,
it refused an array, so the expression's `default` applied when it had one, and it was an error otherwise.

| `arg` | `LENGTH` | `COUNT_ELEMENTS` |
|---|---|---|
| `"A1B2"` | 4 | 1 |
| `["A1", null, "", "B2"]` | 4 | 2 |
| `[]` | 0 | 0 |
| null | 0 | 0 |

So `LENGTH` counts the elements a list holds, and `COUNT_ELEMENTS` counts those present. Any other
type, a number or a date, is still refused.

## Before 2026-12-20

Neither counting operator existed before 2026-12-20, and an unknown operator name is refused when the
expression is built, so no existing expression changes meaning.

## In the Python compute node

The Python compute node (`tools/cpipes_node`) evaluates `COUNT_ELEMENTS`, `COUNT_MATCHING_REGEX`
and `LENGTH` with the semantics above, since 2026-12-20. It reads the regular expression as RE2 and
not as Python's `re`, and refuses by name the few patterns RE2 accepts and it cannot answer exactly:
see [Regular expressions in the Python node](/docs/developer/tools/cpipes-node/regular-expressions/).
Since 2026-12-20 it also evaluates `-`, so the subtraction above runs on it too.
