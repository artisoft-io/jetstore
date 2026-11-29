---
title: "Key pre-processing functions: format_date and remove_mi"
description: "The functions a key expression may wrap a column in, where they are applied (the hash operator's keys, map_reduce's alternate_map_on, and a sort or group_by on a domain key), why a value format_date cannot read as a date writes an empty part of the key rather than an error, how a record too short for a key column is read and reported, when an alternate key is used, how the hash operator's expr computes a domain key, what value a sort or group_by on a domain key compares, how the merge keys its sources, what it compares, and the one order sort_by, group_by_name and the merge share."
kind: explanation
sidebar:
  order: 18
---

**Recorded 2026-11-28.**

A key expression may name a column bare (`dob`) or wrapped in a pre-processing function
(`format_date(dob)`, `remove_mi(name)`). One parser reads them, `ParsePreprocessingExpressions`
(`jets/compute_pipes/pipes_preprocessing_fnc.go`), and two column evaluators and three operators
call it:

| Caller | The keys it parses |
|---|---|
| the `hash` column evaluator (`NewHashEvaluator`, `jets/compute_pipes/column_evaluators_hash.go`) | `hash_expr.composite_expr` and `hash_expr.alternate_composite_expr`; and, when `hash_expr.domain_key` names an object type, the columns of that object type's domain key from the source's domain keys, which `compute_domain_key` then hashes as a domain key; and `hash_expr.expr` with `compute_domain_key`, read as a one-column key (see *The expr as a domain key*) |
| the `map_reduce` column evaluator (`BuildMapReduceTCEvaluator`, `jets/compute_pipes/column_evaluators_map_reduce.go`) | `map_reduce.alternate_map_on` |
| the `sort` and `group_by` operators (`NewSortTransformationPipe`, `NewGroupByTransformationPipe`, through `newDomainKeyValue`), since 2026-11-28 | the domain key that `sort_config.domain_key` or `group_by_config.domain_key` names, whatever its expressions (see below) |
| the `merge` operator (`MakeMergeTransformationPipe`, `jets/compute_pipes/pipe_transformation_merge.go`) | `main_group_by` and each `merge_group_by`: its `group_by_name` entries, the columns at its `group_by_pos` positions, or the domain key its `domain_key` names (see the last section) |

**An expression that names a column of the input is that column, even when its name has parentheses
in it** (`amount (usd)`); any other expression is read as `function(column)`. Every caller above
follows this one rule, since 2026-11-28. Until then the parser looked the column up only when the
expression did not read as a function, so a `hash` key or a `compute_domain_key` on a domain key
naming such a column refused the step (*column usd not found, taken from amount (usd)*), while a
`sort` or a `group_by` on the same domain key, which looked the column up first, accepted it.

So a function in a domain key definition (`source_config.domain_keys_json`, or a class's entry in
`domain_keys_registry`) is applied wherever that domain key is computed or used, and a function in a
`hash` or `map_reduce` key is applied the same way. An unknown function name, or a function on a
column the input does not have, refuses the step when it is built.

| Function | What it writes |
|---|---|
| none | the value, upper-cased, except in a one-column domain key computed as a domain key (`compute_domain_key`, the `hash` operator's `expr` included, a `sort` or `group_by` on the domain key, or a `merge` keyed on it) when the domain keys' `jets:hashing_override` is `none`, where it is the value as it is |
| `format_date(col)` | the date as `YYYYMMDD`. A string is read as a date as the rule engine reads one (`rdf.ParseDateComponents`, see [Values and operators](/docs/developer/engine/rule-engine/values-and-operators/)); a date-time value gives its date |
| `remove_mi(col)` | the value without a trailing middle initial: the last two characters are dropped when the second to last is a space (`"martin f"` gives `"martin"`) |

**A value that `format_date` cannot read as a date writes nothing, and is not an error.** The key is
still made from its other parts, so a record whose date is unreadable gets the key of its other
columns with an empty date part, rather than stopping the step. Since 2026-11-28 the date parser
refuses an impossible day (`2025-02-30`) and a year below 1400 (`03/07/25`), so those values now
write an empty part too, where before 2026-11-28 they wrote the wrong date. An empty or null value
also writes nothing.

**A column past the end of a record reads as a null**, in every function and with no function, so a
record too short to have a key column writes what a null in that column writes: nothing, an empty
part. That holds for a `sort` or a `group_by` on a domain key, the `hash` operator's keys, a `merge`
key entry with a function, and `map_reduce`'s `alternate_map_on`, since 2026-11-29. Until then such a
record stopped the step (index out of range). A `sort_by`, and a `group_by` or a `merge` on plain
columns, read it so since earlier on 2026-11-29 (*What sort_by orders*).

**The `hash` operator's `expr` and `map_reduce`'s `map_on` read such a column as a null too**, later
on 2026-11-29, so every key path of the two column evaluators agrees. A `hash` on an `expr` the record
is too short for gives the hash of a null (or, with an `alternate_composite_expr`, the hash of the
alternate key), and with `compute_domain_key` an empty domain key value (or, when the domain key is
hashed, the hash of an empty value), as a null part of a composite key does. A `map_reduce` maps the record on its `alternate_map_on`, or, with none, does not map it, as
it does a record whose `map_on` is null. Until then the `expr` stopped the step with an error, and the
`map_on` panicked (index out of range).

**Such a record is a row issue.** The record goes on, with the null, and when the operator has an
error channel, the issue is written to it as an error row naming the column and the record's length
(*hash: no key column dob (position 3) in a record of length 2; read as null*), with the column in
`input_column`. That holds for every key path above, of a `hash` or a `map_reduce` column, and of one
inside a `case` column. A `map_record` writes it, prefixed `map_record: `, under its
`max_error_count`, and does not apply its `on_error` to it: the record was not refused, so it is not
dropped, and the step does not fail. In an operator with no error channel (`aggregate`,
`partition_writer`, the splitter's `shard_on`), the record goes on with the null and nothing is
written.

**This is now the only `format_date`.** Until 2026-11-28 `jets/schema` had a second implementation,
in `ComputeGroupingKey` and `ComputeGroupingKeyI`, that refused an unparsable date with an error.
Nothing called it outside its own package, so it was deleted rather than aligned. `jets/schema` still
recognises the function names in a domain key definition, so that the column a function wraps is
found among a table's columns; it no longer applies them.

## The expr as a domain key

**Since 2026-11-29 the `hash` operator's `expr` with `compute_domain_key` is a domain key of one
column, computed as the `composite_expr` and `domain_key` paths compute theirs.** The algorithm is the
domain keys' `jets:hashing_override`, then `JETS_DOMAIN_KEY_HASH_ALGO`, then `none` when neither is
set, and the value is upper-cased as a one-part domain key is: always, except when the hashing
override is `none`, where it is the value as it is. So it is the domain key a one-column
`composite_expr` or a one-part `domain_key` gives for the same column, hashed or not; under
`JETS_DOMAIN_KEY_HASH_ALGO` `none` with no override it is the value upper-cased, not hashed. A null in the column is an empty value, as a null part of a composite key is (an empty domain
key, or the hash of an empty value), and it is not a row issue, the column being in the record; a
value that is not a string is its text (a date-time its Unix seconds), as in the other paths. An
`expr` that is not a column of the input (`format_date(dob)`) is read as a one-column
`composite_expr`, as before.

Until 2026-11-29 an `expr` naming a column was never hashed nor upper-cased with
`compute_domain_key`: it was the value as it is, whatever the override or `JETS_DOMAIN_KEY_HASH_ALGO` said, and a null or any value
that was not a string stopped the step (*ComputeDomainKey expected string value*). And with neither
an override nor `JETS_DOMAIN_KEY_HASH_ALGO`, a `hash` computing a domain key from a `composite_expr`
or a `domain_key`, the rules operator's grouping key, and a splitter's `shard_on` computing a domain
key refused the step (*unknown hashing algo ''*), where the installation reference says domain keys
are then not hashed; they are now computed with `none`. Without `compute_domain_key`, an `expr` is
hashed for partitioning as before.

## Sort and group_by on a domain key

**Until 2026-11-28 a `sort` or a `group_by` that named a `domain_key` took the domain key's
expressions as column names**, so a domain key wrapping a column in a function named a column that
does not exist and refused the step (*sort key 'format_date(dob)' is not an input column*).

Call the **domain key value** the string the `hash` operator computes a domain key from for
`compute_domain_key`: every part through its function, upper-cased (except a one-part key when the
domain keys' `jets:hashing_override` is `none`, which is the value as it is), joined by
`JETS_DOMAIN_KEY_SEPARATOR`. With `jets:hashing_override` `none` it is the domain key; otherwise the
domain key is its hash. Two records have the same domain key exactly when they have the same domain
key value.

**`group_by` on a domain key groups on the domain key value, whatever the domain key's
expressions.** Consecutive records with the same value are one bundle, so records group together
exactly when they have the same domain key, which is when they partition together. The value is
computed once per record. It compares the whole value, not the parts one by one, because the domain
key is made from the whole value: with no separator, two records whose parts differ but run together
the same (`ab`,`c` and `a`,`bc`) have one domain key, and are one entity to the rules.

**Until 2026-11-28 a domain key whose expressions are all columns was grouped as `group_by_name`
groups**, on the raw values, not upper-cased and, for several columns, written one after the other
with no separator. That split records that share a domain key and differ in case (`smith`, `Smith`),
and, with a separator configured, merged records whose parts run together the same, so the bundles
did not agree with the domain key the records are partitioned on. A one-part domain key under
`jets:hashing_override` `none` groups as before, on the column as it is, except that a null value
now groups with an empty one: both write an empty domain key value, as they give the same domain key.

**`sort` on a domain key sorts on the domain key value as a string, whatever the domain key's
expressions**, keeping the arrival order of records with the same value. A `format_date` part
therefore sorts as its `YYYYMMDD` date, and records whose dates are written differently but are the
same date are together. It sorts by the whole value rather than part by part because that is the
order the `merge` operator walks a domain key in (it compares the same value, unhashed, as text), and
a sort that feeds a `merge` or a `group_by` has to agree with it: part by part, a short part followed
by the separator can sort on the other side of a longer part that starts the same way.

**Until 2026-11-28 a domain key whose expressions are all columns was sorted as `sort_by` sorts**,
column by column, each in its own type, case kept, and with a null equal to any value. Where the
domain key value is upper-cased (a domain key that is hashed, or of several columns) records of one
domain key that differ in case (`smith`, `Smith`) could be apart, so a `group_by` on the domain key
after the sort split them; and the order could disagree with the `merge` operator's text order. A
one-column domain key under `jets:hashing_override` `none` whose values are strings sorts in the same
order as before, except that records with the same value now keep their arrival order (the column
sort was not stable), a null value sorts first, as an empty one does, and a value that is not a
string (a number, a date) sorts as its text, as the `merge` operator compares it.

In a `sort` or a `group_by` on a domain key, as everywhere else, an expression that is a column of
the input is that column, even when its name has parentheses in it. A domain key with no expressions
refuses the step when it is built, as the `hash` operator refuses it.

`sort_config.sort_by` and `group_by_config.group_by_name` still name columns only: a function
there is refused at build as a column that does not exist. A key with functions in it is written
as a domain key.

## What sort_by orders

**`sort_config.sort_by` sorts the records column by column in one total order on every value a
record can hold**, the order the `merge` operator compares a key of columns in (below), since
2026-11-28 (`cmpKeyValue`, `jets/compute_pipes/key_value_order.go`):

1. a null comes before any other value, and equals only a null; a record too short to have the
   column reads as a null there;
2. then the numbers, of any Go integer or floating-point type, compared as numbers, exactly: an
   `int32` 2 equals a `float64` 2, and 2 comes before 2.5; a `NaN` comes before every other number;
3. then the strings and the byte strings, byte by byte, case kept (`B` before `a`); a byte string
   equals the string of the same bytes;
4. then the date-times, by their instant;
5. then any other value (a boolean, a list), by the name of its type and then by its text.

Values of different kinds are never equal: the string `10` is not the number 10, and comes after
every number.

**Records with equal keys keep the order they arrived in**, since 2026-11-29: the sort is stable, as
the sort on a domain key is. Until then it was not, so records with equal keys came out in an order
of the sort's own making, and a `merge` or a `group_by` after it put them in its bundles in that
order. Which records share a key, and so which records a bundle holds, is unchanged; only their
order within the run of equal keys is.

**Until 2026-11-28 `sort_by` compared with `CmpRecord`, which was not an order.** (No expression
operator used it, and with nothing else calling it, it was removed on 2026-11-29.) It then called a null equal to any value, every value of a type it did not handle (a byte string, a
boolean, an `int32`, a `float32`) equal to any other, a record too short to have the column equal to
any record, a string and a number by text one way and as numbers the other way, and an integer and a
float by truncating the float. With such values in a sort column the records
came out in an order neither sorted nor grouped, so a `merge` or a `group_by` after the sort missed
matches or split keys. **Where it was an order the output is the same, record for record**: a column
of strings, of `int` and `int64` values (together or apart), of `float64` values (no `NaN`), or of
date-times. What changes for a pipeline is where a sort column has empty values: records read from
a CSV or a parquet file hold a string or, for an empty field, a null, so those records now sort
first, together, where before they were scattered among the others and could leave them out of
order.

## What group_by_name and group_by_pos compare

**A `group_by` on `group_by_name` or `group_by_pos` compares the columns' values part by part**,
case kept, and calls two values equal exactly when `sort_by` and the `merge` on columns do (*What
sort_by orders*): numbers are equal when they are the same number, whatever their type (an `int32`
1 and an `int64` 1), a byte string equals the string of the same bytes, a date-time compares by its
instant, and the string `10` is not the number 10. So a `group_by_name` after a `sort_by` on the same
columns makes one bundle of each run of equal keys the sort put together. Until 2026-11-29 two
values were equal only when they had the same type, so an `int32` 1 and an `int64` 1, or a byte
string and the same string, were two groups though the sort had put them together. Since
2026-11-28:

- **The parts are not run together.** Until then several columns were written one after the other
  as text and the text compared, so `ab`,`c` and `a`,`bc` were one group, and a null part was the
  same as an empty one. They are now two groups each.
- **A null value is a value.** Records whose value is null are a bundle of their own, consecutive
  nulls together as equal values are. Until then a record whose one-column value was null was taken
  as the start of the next bundle, so it joined the records that followed it.
- **A byte string value no longer stops the step.** Until then two byte string values in one
  column were compared with `==`, which panics in Go.

**A group column past the end of a record reads as a null**, as it does to `sort_by`, so the record
groups with the records whose value is null; since 2026-11-29. Until then such a record stopped the
step. The same holds for a key column of a `merge` on columns, whether the entry names the column or
wraps it in a function.

## The merge and the hashing override

**The `merge` operator compares every source's key unhashed, the main one included.** A source keyed
on a `domain_key` is compared on its domain key value (see *Sort and group_by on a domain key*), made
by the source's own domain keys spec, so upper-cased exactly when a `sort` on that domain key
upper-cases it: every part, except a one-part key under `jets:hashing_override` `none`. A source keyed
on columns in a merge keyed on a `domain_key` is read through the merge's own copy of its domain keys
spec, with `jets:hashing_override` set to `none`.

**Until 2026-11-29 a source keyed on a `domain_key` was read through that copy too**, so a one-part
domain key whose own spec hashes (`sha1`, `md5`, or no override with `JETS_DOMAIN_KEY_HASH_ALGO`) was
compared as it is, while a `sort` on it orders it upper-cased: `b`, `A`, `a`, `B` sort as `A`, `a`,
`b`, `B`, and the merge, comparing them case kept, passed over `B`. Such a merge now finds `A` and `a`
together, and `b` and `B`. A one-part domain key under `none`, and a domain key of several parts,
compare as before.

Until 2026-11-28 the main source was keyed unhashed only when `main_group_by` named a `domain_key`: with
`group_by_name` or `group_by_pos` of several columns (or one with a function) the main source's key
was hashed when its spec or `JETS_DOMAIN_KEY_HASH_ALGO` said so, and never matched the merge sources'
unhashed text, and with neither set the step refused to build on the empty algorithm.

**A `group_by_pos` entry is the column at that position in the source's column list.** A position
past the end, or one whose column name is listed again later in the list (so that the name means the
later position), refuses the step. Until 2026-11-28 the merge wrote the names it resolved into the
configuration's `group_by_name`, so a second build from the same configuration was refused (both
set), and it resolved a position by walking the column map, so where two names shared a position the
one taken was arbitrary.

**`merge_group_by` is either empty, every source then keyed on `main_group_by`, or one entry per merge
source.** A list of any other length refuses the step, naming the number of entries and of merge
sources, since 2026-11-29; until then it was ignored without a word and every source keyed on
`main_group_by`. **A `merge_group_by` entry that is `null` refuses the step**, naming the entry and its
merge source. Until 2026-11-29 such an entry made the build panic.

**The copy is the merge's own: the spec itself is not changed.** Until 2026-11-28 the merge set the
override on the spec itself, which every channel of the same channel spec holds, so an
operator built after the merge on one of them (a `hash` computing the domain key, the rules
operator's grouping key, a `sort` or a `group_by` on the domain key) read the override as `none`
whatever the spec said.

## What the merge compares

**The `merge` walks its sources side by side, so each source must arrive ordered as the merge
compares its key.** Since 2026-11-28 the key is one of two:

- **With `group_by_name` or `group_by_pos` on every source** (`main_group_by`, and each
  `merge_group_by` entry when there is one per merge source), the key is the columns' values,
  compared part by part, each in its own type, case kept, in the order `sort_config.sort_by` sorts
  them (see *What sort_by orders*): a `sort_by` on the same columns, in the same order, orders a
  source for the merge. A null part comes before any value and equals only a null. An entry with a
  function (`remove_mi(name)`) is its text, case kept.
- **With a `domain_key` on any source**, the key is the domain key value as text, unhashed, the order
  a `sort` on that domain key sorts in. A source keyed on columns in such a merge is compared as its
  one column's text, case kept, the order a `sort_by` on that column puts it in. That column is read
  as a one-part domain key under `jets:hashing_override` `none` reads its column: a string as it is, a
  null as empty, a date-time as its Unix seconds, any other value as its text. Until 2026-11-29 a
  value that was not a string stopped the step.

**A merge keyed on a `domain_key` on some sources and on columns on others refuses the step at
build, naming the source and the merge, unless both sides compare the same text in the same order**,
since 2026-11-29. That is the case only for one column, named as it is, against a one-part domain key
under `jets:hashing_override` `none` whose one part is a column, so that its value is that column as
it is. It refuses:

- a source keyed on **several columns** (`group_by_name` or `group_by_pos`): they would be compared
  upper-cased and joined by `JETS_DOMAIN_KEY_SEPARATOR`, an order no `sort_by` makes;
- a source keyed on a **domain key of several parts**, or of one part that its own spec upper-cases
  (any `jets:hashing_override` but `none`): its value is not the column as it is;
- a source keyed on a **domain key whose one part wraps its column in a function** (`format_date`,
  `remove_mi`): its value is the function's output, not the column. This one since later on
  2026-11-29;
- a source keyed on **one `group_by_name` entry that wraps its column in a function**
  (`remove_mi(k)`), the mirror of the last: its key is the function's output, while the domain key
  side is its column as it is. This one since later still on 2026-11-29.

To merge such sources, declare a domain key on the columns of the source keyed on columns, key that
source on it with `domain_key`, and sort it on that domain key. Until 2026-11-29 such a merge was
built and missed matches wherever the two orders differed.

**Until 2026-11-28 a key of several columns was always their upper-cased text, joined by
`JETS_DOMAIN_KEY_SEPARATOR`, and compared as text**, while `sort_by` orders column by column, case
kept. So a merge after a `sort_by` on its columns could miss matches: a key whose case put it in
another order than its upper-cased text (`Bob` before `ann`) was passed over in the merge source,
and the keys of two records whose parts run together the same (`ab`,`c` and `a`,`bc`) were one key.
The parts are now compared as `group_by_name` compares them in a `group_by`, which has done so since
2026-11-28, and as `sort_by` orders them; `ann` and `ANN` are now two keys, as they are to `sort_by`
and to `group_by_name`. A key of one column compares as before when its values are strings (case
kept); a value that is not a string, or a null, which stopped the step, is now compared in its own
type.

**Later the same day the merge and `sort_by` were given one comparison** (*What sort_by orders*).
Until then the merge compared a part with `CmpRecord` (removed on 2026-11-29) where that ordered
values and as text otherwise, so an `int32` or a `float32` part compared as text (`10` before `9`), and a string part
equalled a number with the same text (`10` and 10). A number now comes before every string, so a
merge whose sources hold the same key as a string in one and as a number in the other no longer
matches them; a byte string now equals the string of the same bytes.

**When the alternate key is used.** An alternate key (`alternate_composite_expr`,
`alternate_map_on`) is used only when the main key is null, which for a composite key means that
every part wrote nothing; a key with only its date part empty is not, so the alternate key is not
used for it. Behind a `composite_expr` the alternate key is used so since 2026-11-29. Until then it
was never used there: a composite key every part of which wrote nothing was kept as an empty value,
which is not null, so every such record hashed as the empty key. With no alternate key, an empty
composite key is still hashed as the empty key; an `expr` behind an alternate key is unchanged.
