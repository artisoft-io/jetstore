---
title: "Key pre-processing functions: format_date and remove_mi"
description: "The functions a key expression may wrap a column in, the two evaluators that apply them (the hash operator's keys and map_reduce's alternate_map_on), and why a value format_date cannot read as a date writes an empty part of the key rather than an error."
kind: explanation
sidebar:
  order: 18
---

**Recorded 2026-11-28 (JM-432).**

A key expression may name a column bare (`dob`) or wrapped in a pre-processing function
(`format_date(dob)`, `remove_mi(name)`). One parser reads them, `ParsePreprocessingExpressions`
(`jets/compute_pipes/pipes_preprocessing_fnc.go`), and two column evaluators call it:

| Caller | The keys it parses |
|---|---|
| the `hash` column evaluator (`NewHashEvaluator`, `jets/compute_pipes/column_evaluators_hash.go`) | `hash_expr.composite_expr` and `hash_expr.alternate_composite_expr`; and, when `hash_expr.domain_key` names an object type, the columns of that object type's domain key from the source's domain keys, which `compute_domain_key` then hashes as a domain key |
| the `map_reduce` column evaluator (`BuildMapReduceTCEvaluator`, `jets/compute_pipes/column_evaluators_map_reduce.go`) | `map_reduce.alternate_map_on` |

So a function in a domain key definition (`source_config.domain_keys_json`) is applied where a
`hash` column computes that domain key, and a function in a `hash` or `map_reduce` key is applied the
same way. An unknown function name refuses the step when it is built.

| Function | What it writes |
|---|---|
| none | the value, upper-cased, except in a one-column domain key computed with `compute_domain_key` when the domain keys' `jets:hashing_override` is `none` |
| `format_date(col)` | the date as `YYYYMMDD`. A string is read as a date as the rule engine reads one (`rdf.ParseDateComponents`, see [Values and operators](/docs/developer/engine/rule-engine/values-and-operators/)); a date-time value gives its date |
| `remove_mi(col)` | the value without a trailing middle initial: the last two characters are dropped when the second to last is a space (`"martin f"` gives `"martin"`) |

**A value that `format_date` cannot read as a date writes nothing, and is not an error.** The key is
still made from its other parts, so a record whose date is unreadable gets the key of its other
columns with an empty date part, rather than stopping the step. Since 2026-11-28 the date parser
refuses an impossible day (`2025-02-30`) and a year below 1400 (`03/07/25`), so those values now
write an empty part too, where before 2026-11-28 they wrote the wrong date. An empty or null value
also writes nothing.

**This is now the only `format_date`.** Until 2026-11-28 `jets/schema` had a second implementation,
in `ComputeGroupingKey` and `ComputeGroupingKeyI`, that refused an unparsable date with an error.
Nothing called it outside its own package, so it was deleted rather than aligned. `jets/schema` still
recognises the function names in a domain key definition, so that the column a function wraps is
found among a table's columns; it no longer applies them.

**Two things this note does not change.** A `sort` or a `group_by` that names a `domain_key` takes
the domain key's expressions as column names, so a domain key wrapping a column in a function names
a column that does not exist there. And an alternate key (`alternate_composite_expr`,
`alternate_map_on`) is used only when the main key is null, which for a composite key means that
every part wrote nothing; a key with only its date part empty is not, so the alternate key is not
used for it.
