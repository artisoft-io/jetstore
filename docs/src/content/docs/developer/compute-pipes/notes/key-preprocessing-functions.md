---
title: "Key pre-processing functions: format_date and remove_mi"
description: "The functions a key expression may wrap a column in, where they are applied (the hash operator's keys, map_reduce's alternate_map_on, and a sort or group_by on a domain key), and why a value format_date cannot read as a date writes an empty part of the key rather than an error."
kind: explanation
sidebar:
  order: 18
---

**Recorded 2026-11-28.**

A key expression may name a column bare (`dob`) or wrapped in a pre-processing function
(`format_date(dob)`, `remove_mi(name)`). One parser reads them, `ParsePreprocessingExpressions`
(`jets/compute_pipes/pipes_preprocessing_fnc.go`), and two column evaluators and two operators
call it:

| Caller | The keys it parses |
|---|---|
| the `hash` column evaluator (`NewHashEvaluator`, `jets/compute_pipes/column_evaluators_hash.go`) | `hash_expr.composite_expr` and `hash_expr.alternate_composite_expr`; and, when `hash_expr.domain_key` names an object type, the columns of that object type's domain key from the source's domain keys, which `compute_domain_key` then hashes as a domain key |
| the `map_reduce` column evaluator (`BuildMapReduceTCEvaluator`, `jets/compute_pipes/column_evaluators_map_reduce.go`) | `map_reduce.alternate_map_on` |
| the `sort` and `group_by` operators (`NewSortTransformationPipe`, `NewGroupByTransformationPipe`, through `newDomainKeyValue`), since 2026-11-28 | the domain key that `sort_config.domain_key` or `group_by_config.domain_key` names, when its expressions wrap a column in a function (see below) |

So a function in a domain key definition (`source_config.domain_keys_json`, or a class's entry in
`domain_keys_registry`) is applied wherever that domain key is computed or used, and a function in a
`hash` or `map_reduce` key is applied the same way. An unknown function name, or a function on a
column the input does not have, refuses the step when it is built.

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

## Sort and group_by on a domain key

**Until 2026-11-28 a `sort` or a `group_by` that named a `domain_key` took the domain key's
expressions as column names**, so a domain key wrapping a column in a function named a column that
does not exist and refused the step (*sort key 'format_date(dob)' is not an input column*). They now
read the domain key two ways:

- **A domain key whose expressions are all columns of the input** is read as it always was: the
  sort compares those columns in order, each in its own type, and the group compares their values
  (one column as it is; several written one after the other). The same positions, the same order,
  the same groups. A column whose name has parentheses in it is still a column.
- **A domain key with a function in it** is evaluated as the `hash` operator evaluates it for
  `compute_domain_key`: every part through its function, upper-cased (except a one-part key when the
  domain keys' `jets:hashing_override` is `none`), joined by `JETS_DOMAIN_KEY_SEPARATOR`. Call that
  string the domain key value: with `jets:hashing_override` `none` it is the domain key, otherwise
  the domain key is its hash. The value is computed once per record.
  - `group_by` puts consecutive records with the same value in one bundle, so records group
    together exactly when they have the same domain key. It compares the whole value, not the
    parts one by one, because the domain key is made from the whole value: with no separator, two
    records whose parts differ but run together the same (`ab`,`c` and `a`,`bc`) have one domain
    key, and are one entity to the rules.
  - `sort` orders records by the value as a string, and keeps the arrival order of records with the
    same value. A `format_date` part therefore sorts as its `YYYYMMDD` date, and records whose
    dates are written differently but are the same date are together. It sorts by the whole value
    rather than part by part because that is the order the `merge` operator walks a domain key in
    (it compares the same value, unhashed, as text), and a sort that feeds a `merge` or a `group_by`
    has to agree with it: part by part, a short part followed by the separator can sort on the
    other side of a longer part that starts the same way.

`sort_config.sort_by` and `group_by_config.group_by_name` still name columns only: a function
there is refused at build as a column that does not exist. A key with functions in it is written
as a domain key.

**One thing this note does not change.** An alternate key (`alternate_composite_expr`,
`alternate_map_on`) is used only when the main key is null, which for a composite key means that
every part wrote nothing; a key with only its date part empty is not, so the alternate key is not
used for it.
