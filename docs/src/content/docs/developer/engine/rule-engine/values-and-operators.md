---
title: "Values and operators"
description: "What the rule engine computes for dates read from text, ages, date casts, sums, doubles, text and its characters, substrings, regular expressions, arithmetic, exp, ln and pow, comparisons, ties, lookups and text read as a bool."
kind: reference
sidebar:
  order: 2
---

What the rule engine computes for values, operators, lookups and text read as a bool. Most of it was
settled on 2026-10-22, when the C++ and Go engines were compared value by value and each difference
decided (see [The retired Go engine](/docs/developer/engine/rule-engine/go-engine/)); what the Go engine did is kept as history, and a Go file
it names is at the tag `go-engine-final`. The list of operators is the generated
[JetRules operators](/docs/developer/reference/generated/jetrules-operators/) page.

## `age_in_months_as_of` counts whole months — 2026-12-20

**`(?dob age_in_months_as_of ?asOf)` is the number of whole months from the birth date to the
as-of date**: the number of months from the birth month to the as-of month, less one when the as-of
date's day comes before the birth date's, so the age goes up by one each month on the day of the
month the person was born on. Until then
it compared the day of the year (`AgeInMonthsAsOfVisitor`, `jets/rete/expr_op_others.h`). When the
as-of date's day of the year was at most the birth date's it gave the whole years less one, times
12, plus the as-of month, which left out the months from the birth month to the end of the year;
otherwise it gave the months from the birth month to the as-of month and ignored the day. So it was up to 11
months too young, or a month too old:

| Born | As of | Was | Is |
|---|---|---|---|
| 2000-07-27 | 2020-04-27 | 232 | 237 (19 years and 9 months) |
| 1960-06-15 | 2025-06-15, the birthday | 774 | 780 (65 years) |
| 1960-06-15 | 2025-06-14 | 774 | 779 |
| 2000-07-27 | 2020-08-26 | 241 | 240, a day before the month |
| 1990-12-20 | 2025-12-19 | 420 (35 years) | 419 (34 years and 11 months) |
| 2025-05-05 | 2025-05-05, the day of birth | -7 | 0 |

- **A day the as-of month does not have is not reached in it.** Born on the 31st, a month counts
  on the 31st, and in a shorter month on the 1st of the next: born 2025-01-31, the age is 0 on
  28 February, 1 on 1 March, 2 on 30 April and 3 on 1 May. That is the rule `age_as_of` follows for
  someone born on 29 February, who is a year older on 1 March in a year that has no 29 February,
  and it is what PostgreSQL's `age()` gives: its years times 12 plus its months equal this operator
  on every pair of dates from a birth in 1996 to 2001 and an as-of date in 2024 or 2025, 1,602,352
  pairs, measured 2026-12-20 against PostgreSQL 15.
- **The age in months divided by 12, rounded down, is `age_as_of`**, for every pair of dates. A
  rule that divides it by 12 for an age in years gets the age `age_as_of` gives.
- **Before the birth date it is negative**, -1 on the day before birth and from a month before,
  as `age_as_of` is -1 on the day before birth. PostgreSQL's `age()` gives 0 months there.
- **Two dates, or null**, as before: the birth date may be text that reads as a date, and text that
  does not, a date that is not a date, and anything but a date give null.
- **What changes, measured over every birth date from 1940 to 2025 and every as-of date of 2024
  and 2025 on or after it** (22,695,357 pairs, 2026-12-20): 64.4% of the results change, 26.3% by one
  month down and 38.2% by one to eleven months up. The age in years, the months divided by 12,
  changes for 0.55% of the pairs, on a few days a year for a given birth date. It goes a year up,
  where it was a year too young: on the birthday itself, for a birth in any month but December,
  unless the as-of year is a leap year, the birth year is not, and the birthday is after February;
  on the day after the birthday too, when the birth year is a leap year, the as-of year is not, and
  the birthday is after February; and on 1 March for someone born on 29 February, in a year with no
  29 February. It goes a year down, where it was a year too old, on the days of December before a
  December birthday.
- The rows are `ExprOpTest.AgeInMonthsAsOfCountsWholeMonths` and
  `ExprOpTest.AgeInMonthsAsOfIsAgeAsOfInYears` in `jets/rete/expr_op_test.cc`, and
  `ExprOpTest.AgeVisistorTest4`, which asserted 232, now asserts 237.

**A property may be named like an operator.** Operator names are identifiers in the grammar, not
keywords (`binaryOp` and `unaryOp` in `jets/compilerv2/compiler/JetRule.g4`), so a lookup column or
a resource named `age_as_of` compiles, and is the property where a triple's predicate is and the
operator where an expression's is: `TestOperators_APropertyNamedLikeAnOperatorCompiles` in
`jets/compilerv2/compiler/jet_rule_listener_operators_test.go`.

## `age_as_of` compares the month and day — 2026-12-20

**`(?dob age_as_of ?asOf)` is the difference of the two years, less one when the as-of date's
month and day come before the birth date's**, so the age goes up by one on the birthday itself.
Until then it compared the day of the year (`AgeAsOfVisitor`, `jets/rete/expr_op_others.h`), which
counts 29 February in a leap year, so when one of the two years was a leap year and the other was
not, a birthday after February was a day off:

| Born | As of | Was | Is |
|---|---|---|---|
| 2000-12-31 (a leap year) | 2025-12-31 | 24 | 25 |
| 2000-03-01 (a leap year) | 2025-03-01 | 24 | 25 |
| 2001-03-02 | 2024-03-01 (a leap year) | 23, a day early | 22 |
| 2001-03-01 | 2024-02-29 | 23, a day early | 22 |
| 2001-12-31 | 2024-12-30 (a leap year) | 23, a day early | 22 |

- **Someone born on 29 February is a year older on 1 March in a year with no 29 February**, not
  on 28 February: 1 March is the first month and day that does not come before 29 February. That
  is what PostgreSQL's `age()` gives, and what the operator gave before, so no age of someone born
  on 29 February changes. On 29 February of a leap year they are a year older, as before.
- **Every other pair of dates gives what it gave before**: a birth and an as-of date in years that
  are both leap years or both not, any date in January or February before the 29th, and every day
  that is neither the birthday nor the day before it. The ages that change are on one day a year
  for a given birth date: the birthday, one year too young before, when the birth year is a leap
  year and the as-of year is not; or the day before the birthday, one year too old before, when
  the as-of year is a leap year and the birth year is not. A threshold such as `[?age >= 65]` is
  reached on the birthday in both cases, where it was reached a day late or a day early.
- **Two dates, or null**, as before: a date that is not a date, and anything but two dates, give
  null (*Undefined behaviour and the last throwing catch-alls give null*, below).
- ~~**`age_in_months_as_of` is not changed** and still compares the day of the year.~~ It counts
  whole months since the same day (*`age_in_months_as_of` counts whole months*, above).
- The rows are `ExprOpTest.AgeAsOfComparesTheMonthAndDay` in `jets/rete/expr_op_test.cc`.

## `sorted_head` checks its configuration before its subject — 2026-12-13

**`sorted_head` reads and checks its configuration first, so a broken configuration throws its
configuration error whatever the subject.** Until then a subject the session does not hold made it
null before the configuration was read (see *An aggregate over a resource the session does not
hold*, below), so a configuration with no `jets:operator`, say, went unreported for such a subject.

- **With a valid configuration nothing changes**: a subject the session does not hold is null, and
  one it holds is aggregated as before. Only a broken configuration with such a subject changes,
  from null to the configuration error, which fails the session's `ExecuteRules`.
- **Measured before the change against every rule file of the workspaces on 2026-12-13**: six
  `sorted_head` expressions, counted once per rule. Every subject is a variable bound by an
  antecedent, so a node of a triple the session holds; every configuration is a constant whose
  `jets:operator` (`"<"`), `jets:entity_property` and `jets:value_property` (resources) are triples
  of the rule set itself, and no rule writes a triple on it. No completing run can reach a broken
  configuration with a subject the session does not hold, so no result changes.
- The order is in `SortedHeadVisitor::aggregate` (`expr_op_arithmetics.h`). The rows are
  `ExprOpSpecialtyTest.AggregateOfAnUnknownResource` in `expr_op_specialty_test.cc`: with a
  subject the session does not hold, `sorted_head` is null for a valid configuration and throws
  for the others.

## One truth function for a filter, `and`, `or` and `not` — 2026-12-13

**A filter, `and`, `or` and `not` read a value's truth with one function, `TruthOf`
(`truth_value`, `jets/rete/expr.h`)**, and each derives its result from what it reads:

| `TruthOf` reads | for | A filter | `and`, `or` | `not` |
|---|---|---|---|---|
| True | a number not zero (a NaN included), a spelling of true, a resource, a blank node, a date, a datetime | passes | true | 0 |
| False | zero, a spelling of false | does not pass | not true | 1 |
| Null | null, empty or blank text | does not pass | not true | null |
| Error | any other text, its `jets:exception` raised | does not pass | the expression is null | null |

- **No result changes.** Until then a filter (`truth_of`, in `rete_session.cc`) and `and` and `or`
  (`LogicalTruthOf`, in `expr_op_logics.h`) each carried a copy of one table, and `not`
  (`NotVisitor`) an overload per type; the three gave these results already (see the sections
  below). With one function, a change to how a rule reads a value changes all four together, so
  joining filters with `and` cannot change what one of them means again.
- `truth_of` is now inline in `expr.h` beside `TruthOf`, which the rete layer's expression
  header can reach from `expr_op_logics.h` without a dependency cycle; `logical_result` maps a
  `Truth` to the result of `and` and `or`, and `NotVisitor` is one template over `TruthOf`.
- The rows are `TruthTest.OneTruthFunction` in `truth_test.cc` (`truth_value` and `truth_of` over
  every type, and what each reader makes of it), with `TruthTest.JoiningFiltersChangesNoneOfThem`,
  which pins the readers equal, and `TruthTest.EmptyTextReadsAsNull`.

## An aggregate over a resource the session does not hold — 2026-12-13

**`max_of`, `min_of`, `sorted_head`, `sum_values` and `join_values` read an operand the session
does not hold as a resource with no triple.** Such an operand is a name an expression built and
never asserted, `create_resource("x")` given straight to the aggregate, say, or a blank node the
session does not hold; a resource a rule names, and a variable, always name one it holds.

| Operand the session does not hold | Now | Until then, in a session's rule |
|---|---|---|
| a named subject | null, an aggregate over no values | threw `Invalid argument for <operator>, lhs and rhs must be existing resources` |
| a blank-node subject | null | null (since 2026-12-11) |
| the property, for `max_of`, `min_of`, `sum_values`, `join_values` | null, as for a property no triple holds | threw the same error |
| the configuration, for `sorted_head` | its configuration error, as for a configuration with none of `jets:operator`, `jets:entity_property` and `jets:value_property` | threw the same error |

- **A subject the session does not hold is null before the configuration is read**, as a blank
  node it does not hold was since 2026-12-11: so `sorted_head` of such a subject is null whatever
  the configuration. A subject it holds with a faulty configuration still throws the
  configuration error. *Changed later on 2026-12-13: `sorted_head` checks its configuration
  first, so a faulty one throws whatever the subject (see* `sorted_head` checks its configuration
  before its subject*, above).*
- **Why `sorted_head` keeps an error.** Its right operand must be a configuration, since it needs
  `jets:operator`; a resource the session holds and no triple holds already throws the
  configuration error, so one it does not hold throws the same. The other four read a right
  operand that carries no configuration as the property itself, which holds no value: null.
- The throw failed the session's `ExecuteRules`. A run that failed on one now completes, and the
  aggregate is null: a filter on it does not pass, and a consequent asserts the null.
- **Measured before the change against every rule file of the workspaces on 2026-12-13**: of the
  110 aggregate expressions (counted once per rule), every subject is a variable bound by an
  antecedent, so a node of a triple the session holds, and every right operand is a constant a
  rule names, which the rule base creates when it is loaded. None can be a resource the session
  does not hold, and a run that completed cannot have reached the throw, so no result changes.
- `get_aggregate_operands` (`expr_op_arithmetics.h`) gives each operand's node or none and no
  longer throws; each aggregate reads none as above. The rows are
  `ExprOpSpecialtyTest.AggregateOfAnUnknownResource` in `expr_op_specialty_test.cc` and
  `ExprOpTest.AggregatesOverABlankNodeSubject` in `expr_op_test.cc`.

## Empty text is null to a filter, `and`, `or` and `not` — 2026-12-13

**Empty or blank text is read as null by every truth reading**: a filter, `and`, `or` and `not`.
So `not ""` and `""` agree: both are null, and neither passes as a filter. Text is empty when
`rdf::parse_bool` finds nothing once it has trimmed spaces, tabs and line ends (`""`, `" "`,
`"\t"`), which is what its `Null` outcome means.

| Expression | Empty text gives | As null gives |
|---|---|---|
| a filter `[?t]` | does not pass | does not pass |
| `not ?t` | null | null |
| `?t and x`, `x and ?t` | 0 when `x` is true or not true; null when `x` is text that is not a bool | the same |
| `?t or x`, `x or ?t` | `x`'s truth, 1 or 0; null when `x` is text that is not a bool | the same |
| `not (?t and 1)` | 1 | 1 |

`and` and `or` read null as not true (since 2026-12-11, see *`and` and `or` read each operand as
`not` and a filter do*, below), so `"" or 0` is 0, as `null or 0` is, and not null.

- **No result changes: the readings already agreed.** Before this section a filter read empty
  text as not true, `and` and `or` as not true, and `not` gave null, which is what each gives for
  null: no expression gave a different value for empty text than for null. What is new is that
  this is the specification rather than a coincidence of four readings, pinned by a test.
- **The other text a rule tests for truth**: the spellings of true (`true`, `t`, `yes`, `y`, `1`)
  are true and those of false (`false`, `f`, `no`, `n`, `0`) are not, trimmed and in any case;
  any other text, `"maybe"`, `"2"`, `"on"`, `"-1"` or a quoted `"\"true\""`, raises a
  `jets:exception` naming it and the expression is null, so a filter on it does not pass.
- **Measured before the change against every rule file of the workspaces on 2026-12-13**: every
  filter, and every operand of each `and`, `or` and `not` in the compiled rules, classified by the
  value it can have at run time (a variable by the antecedent that binds it and the declared type
  of the property or lookup column). Of 1,670 filters (counted once per rule), 622 `and` and 482 `or` operands and 29
  `not`, no filter and no operand of `and` or `or` can be text; two `not` can, one of a text
  property compared with `!=`, one of a configuration value asserted as it is. Each gives null
  for empty text before and after. So no result in those workspaces changes.
- The rows are `TruthTest.EmptyTextReadsAsNull` in `truth_test.cc` (blank text of four kinds
  against ten other operands, both sides of `and` and `or`, under `not`, and nested), beside
  `TruthTest.JoiningFiltersChangesNoneOfThem`.

## A filter, `and`, `or` and `not` read every value alike — 2026-12-11

**`and` and `or` read a resource, a blank node, a date and a datetime as true, as a filter does,
and `not` of one is 0.** So a filter means the same alone and joined to another: the compiler joins
the filters it places on one antecedent with `and` (`jet_rule_listener_optimization.go`), and
`[?x]` on a resource passed alone and failed once joined. One table now reads every operand:

| Value | A filter, `and`, `or` | `not` |
|---|---|---|
| a number | true when it is not zero (a NaN included) | 0 or 1 |
| text, a spelling of true or of false | true or not true | 0 or 1 |
| empty or blank text | not true; *null since 2026-12-13, with the same results (see the section above)* | null |
| any other text | a `jets:exception` naming it; the expression is null | the same |
| a resource, a blank node, a date, a datetime | **true** | **0** |
| null | not true | null |

**What it was until then.** Earlier the same day (the section below) `and` and `or` read a
resource, a blank node, a date and a datetime as not true, while a filter read them as true
(`rdf::to_bool`, `truth_of` in `rete_session.cc`); and `not` of one threw `Invalid arguments for
not` in a session's rule, which failed the session's `ExecuteRules`, and was null with no row.
Before that day `and` and `or` gave 0 for any such pair too.

- **Measured before the change against every rule file of the workspaces on 2026-12-11**: every
  file compiled with the compiler, filters joined, and each operand of every `and`, `or` and `not`
  classified by the value it can have at run time, a variable by the antecedent that binds it and
  the declared type of the property. None of the 585 distinct `and` and `or` expressions nor of
  the 30 `not` has an operand that can be a resource, a blank node, a date or a datetime: the
  operands are comparisons, `exist`, `exist_not`, `starts_with`, `is_literal`, `not` and `and` or
  `or` of those, and one `not` of a configuration value declared as a bool. No joined filter is a
  bare variable. So no result in those workspaces changes.
- *Since 2026-12-13 one function, `TruthOf`, reads for all four (see* One truth function*, above).*
  `LogicalTruthOf` (`expr_op_logics.h`) reads every type but text with `rdf::to_bool_visitor`, the
  reading a filter uses, and text with `rdf::parse_bool`, as `truth_of` does; `NotVisitor` has an
  overload for every type and no catch-all, so no operand of `not` throws.
- The rows are `TruthTest.JoiningFiltersChangesNoneOfThem` in `truth_test.cc` (each value alone, and
  joined either side by `and` and by `or`, and `not` of it, through the session a filter is evaluated
  with), `LogicalOperators.AndAndOrFollowTheTruthSpecification` in `expr_op_test.cc`, and
  `OperatorFactoryTest.AndAndOrReadEachOperandsTruth`.

## The aggregates over a lookup row — 2026-12-11

**`max_of`, `min_of`, `sorted_head`, `sum_values` and `join_values` take a blank node as their
subject and aggregate its values as they do a named resource's.** A row that `multi_lookup` or
`multi_lookup_rand` serves is a blank node, and `exist`, `exist_not` and `size_of` read its values
since 2026-12-10 (see *`exist`, `exist_not` and `size_of` of a lookup row*, below); the aggregates
now do too, so `(?row max_of AMOUNT)` is the largest `AMOUNT` of the row.

- **A blank node with no value of the property, or one the session does not hold, is an aggregate
  over no values: null**, as for a named resource with no values. A property or configuration the
  session does not hold still throws, as for a named subject. *Since 2026-12-13 a named subject
  and a property the session does not hold are null too, and a configuration of `sorted_head` it
  does not hold throws its configuration error (see* An aggregate over a resource the session does not hold*, above).*
- **What it was until then.** Earlier the same day an aggregate over any blank-node subject was null
  (see *Null in, null out*, below), and before that it threw `Invalid arguments for max_of` (or
  its own name) in a session's rule, which failed the session's `ExecuteRules`.
- **Measured before the change against every rule file of the workspaces on 2026-12-11**: of the
  209 distinct aggregate expressions, none has a subject that can be a blank node. A variable can
  be one when it is bound as the object of `jets:lookup_multi_rows`, as the subject of a lookup
  column, `jets:row_id` or `jets:range_value`, or through a property a rule asserts from one of
  those, followed to a fixed point over each workspace; every aggregate's subject is bound
  otherwise. A run that completed cannot have reached such an aggregate, which threw before
  2026-12-11, so no result changes.
- Each visitor has an overload for a blank-node subject beside the named one, and both call one
  `aggregate` body; `get_aggregate_operands` (`expr_op_arithmetics.h`) gives the session's node for
  the blank node, or none, which is null. The rows are `ExprOpTest.AggregatesOverABlankNodeSubject`
  in `expr_op_test.cc` and, through `multi_lookup` and the operator factory,
  `LookupReferenceDbTest.ExistAndExistNotTakeAServedRow` in `lookup_reference_db_test.cc`.

## `exist`, `exist_not`, `size_of`, `range` and `create_uuid_resource` of null — 2026-12-11

**Each gives null for a null operand**, in a session's rule as with no row, as the operators in
*Null in, null out* (below) do since earlier the same day:

| Operator | Null now | Until then, in a session's rule |
|---|---|---|
| `exist`, `exist_not`, `size_of` | the subject null (a lookup that found no row), the property null, or both | threw `Invalid arguments for exist_not` (or its own name) |
| `range` | either operand null, or both | threw `Invalid arguments for range` |
| `create_uuid_resource` | the operand null | threw `Invalid arguments for create_uuid_resource` |

- The throw failed the session's `ExecuteRules`; with no row they were null already. A run that
  failed on one now completes, and the expression is null: a filter on it does not pass, so the
  rule does not fire for that row, and a consequent asserts the null.
- **Why `exist` of null is null and not false.** No triple should have a null subject, but the graph
  refuses only a missing node (`rdf_graph::insert`), and null is a node: a consequent whose subject
  evaluates to null, a variable bound to a lookup row's NULL cell say, asserts a triple with a null
  subject. So false, true and 0 would be answers the graph can contradict, and null in, null out is
  the one that does not depend on what other rules asserted.
- **An operand of another type still throws**: `exist` of text or a number, a property that is not
  a resource, `range` of anything but two `int`s, `create_uuid_resource` of a resource, a blank
  node, a date or a datetime.
- **Measured before the change against every rule file of the workspaces on 2026-12-11.** Of the 379
  distinct `exist`, `exist_not` and `size_of` expressions, none has a subject that can be null: none
  is a lookup expression, 327 have a constant subject or one bound as the subject of an antecedent, and the other 52
  are bound as the object of properties that rules assert only from an entity (`create_entity`) or
  from a variable bound as a subject, never from a lookup or a lookup column. `range` is used once,
  on two constants, and `create_uuid_resource` not at all. So no rule starts producing rows.
- The rows are `ExprOpTest.ExistExistNotAndSizeOfOfNull` (which inserts a triple with a null subject
  to show what makes null the answer) and `NullInNullOut.BinaryStringNotCreateAndAggregates` in
  `expr_op_test.cc`; the catch-alls test `any_null_v` (`expr.h`).

## Null in, null out for the operators that still threw on null — 2026-12-11

**The binary string operators, `not`, `create_entity`, `create_literal`, `create_resource` and
the aggregates give null for a null operand**, in a session's rule as with no row, as the unary
string operators have since 2026-12-10:

| Operators | Null now | Until 2026-12-11, in a session's rule |
|---|---|---|
| `literal_regex`, `contains`, `starts_with`, `ends_with`, `apply_format`, `substring_of`, `char_at`, `replace_char_of` | either operand null, or both | threw `Invalid arguments for contains` (or its own name; `literal_regex` said `REGEX`) |
| `not`, `create_entity`, `create_literal`, `create_resource` | the operand null | threw `Invalid arguments for not` (or its own name) |
| `max_of`, `min_of`, `sorted_head`, `sum_values`, `join_values` | either operand null, or the subject a blank node (until later the same day: see *The aggregates over a lookup row*, above) | threw `Invalid arguments for max_of` (or its own name) |

- The throw failed the session's `ExecuteRules`. With no row (at compile time, or an expression
  evaluated alone) these were null already.
- **An operand that is neither null nor of a type the operator takes still throws**: `contains`
  of a number, `create_literal` of a resource, `create_resource` of a double,
  an aggregate of a literal subject. `literal_regex`'s message now names it.
- **`create_entity` of null makes no entity.** `create_entity` of 0 or of empty text still makes
  one keyed by a new uuid.
- *Superseded later the same day: the aggregates read a blank node's values (see* The aggregates
  over a lookup row*, above).* **An aggregate over a blank-node subject is null**, as an aggregate
  over no values is (see *Null where a rule expects nothing*, below). A blank node is the subject of
  a row `multi_lookup` serves; `exist`, `exist_not` and `size_of` read such a row's values
  (2026-12-10), and the aggregates did not.
- The rows are `NullInNullOut.BinaryStringNotCreateAndAggregates` and `CharAt.TheEdges` in
  `expr_op_test.cc`; the catch-alls test `any_null_v` (`expr.h`) and, for the aggregates,
  `aggregate_is_null_v` (`expr_op_arithmetics.h`).

## `and` and `or` read each operand as `not` and a filter do — 2026-12-11

**`and` and `or` now read text as a bool**, with `rdf::parse_bool`, as `not` and a filter have
since 2026-10-11 (see *Text read as a bool*, below). Each operand is true or not by this table, and
the result is 1, 0 or null:

| Operand | Read as |
|---|---|
| a number | true when it is not zero (a NaN included) |
| text that is a spelling of true (`true`, `t`, `yes`, `y`, `1`, trimmed, in any case) | true |
| text that is a spelling of false (`false`, `f`, `no`, `n`, `0`), and empty or blank text | not true |
| any other text (`"x"`, `"maybe"`, `"2"`) | a `jets:exception` naming the text; the expression is null |
| null, a resource, a blank node, a date or a datetime | not true; *a resource, a blank node, a date and a datetime are true since later the same day (see the section above)* |

`and` is 1 when both operands are true and `or` when either is; otherwise 0, or null when an
operand it read raised an exception. So a filter on such an expression does not pass, and the
rule set carries on, as with `not "maybe"`.

**The left operand decides when it can, and the right one is then not evaluated**, nor read:

| Left operand | `and` | `or` |
|---|---|---|
| true | the right operand is evaluated, and decides | 1; the right operand is not evaluated |
| not true | 0; the right operand is not evaluated | the right operand is evaluated, and decides |
| text that is not a bool | null, its exception raised; the right operand is not evaluated | null, its exception raised; the right operand is not evaluated |

**What it was until 2026-12-11.** Two numbers were read by whether they were zero and two texts by
whether they were empty, and any other pair was 0. So `"false" and "false"` was 1, `"no" or ""`
was 1, `"yes" and 1` was 0, `1 or null` was 0, and `1 or "x"` was 0; text never raised an
exception. Each of these is now what the table above gives: 0, 0, 1, 1 and 1 (`"x"` is not
evaluated, the left operand having decided). Pairs of numbers give what they gave.

- **Measured before the change against every rule file of the workspaces on 2026-12-11**: each
  main rule file compiled, and every operand of each `and` and `or` in the compiled rules
  classified. All 585 distinct expressions (342 `and`, 243 `or`) join two comparisons,
  `exist`, `exist_not`, `starts_with`, `is_literal`, `not` of one of those, or another `and` or
  `or`, each of which gives 1 or 0. None has an operand that can be text, null or a value other
  than a number, so no result in those workspaces changes.
- *Superseded later on 2026-12-11 (see the section above), and kept as what it was:*
  **A filter on a bare value is not the same as `and`**: a filter reads a resource, a blank node, a
  date and a datetime as true (`rdf::to_bool`, `truth_of` in `rete_session.cc`), and `and` and `or`
  read them as not true, as they always did. `not` of one of them throws in a session's rule.
  **The compiler joins the filters it places on one antecedent with `and`**
  (`jet_rule_listener_optimization.go`), so a filter on a bare resource or date that shares an
  antecedent with another filter is read as not true. Text, which the two read alike since
  2026-12-11, no longer differs that way: until then a text filter joined to another read
  `"false"` as true.
- The rows are `LogicalOperators.AndAndOrFollowTheTruthSpecification` in `expr_op_test.cc`, which
  compares each expression and each visitor with the table over a grid of 31 by 31 operands,
  `TruthTest.AndAndOrReadTextAsABool` in `truth_test.cc` (the exceptions, through the session a
  filter is evaluated with), and `OperatorFactoryTest.AndAndOrReadEachOperandsTruth`. The reading
  is `LogicalTruthOf` (`TruthOf` since 2026-12-13), and the short circuit `left_decides` (`expr_op_logics.h`), which takes the
  session since 2026-12-11 so that a left operand can raise its exception (`ShortCircuits`,
  `expr.h`).

## Null where a rule expects nothing: lookups and aggregates — 2026-12-10

A consequent asserts the value its object evaluates to, null included: `(?x ex:p null)` is a triple
like any other. So where an operator gives null, a rule that reads the property finds a triple and
fires, and a rule that tests for its absence does not. Three places a rule author meets this
without warning, none of them new, with what to test instead. Measured on 2026-12-10 against the
engine, with a rule compiled and run in a session.

**A lookup that finds no row is null, and the consequent asserts it.** `lookup` and `multi_lookup`
give the row's subject, `jets:<T>:<key>`, when the table holds the key, and null when it does not
(`LookupTable::lookup_internal_c` in `jets/rete/lookup_sql_helper.cc`). So in

```
[FindCode]: (?c ex:code ?k) -> (?c ex:codeRow (ex:CodeLookup lookup ?k));
[UseCode]:  (?c ex:codeRow ?row) -> (?c ex:checked "yes");
```

`UseCode` fires for every `?c`, found or not: on a miss `?row` is null. To act on a row that was
found, test it, `(?c ex:codeRow ?row).[?row != null]`, or join one of its columns,
`(?c ex:codeRow ?row).(?row ex:DESCRIPTION ?d)`, which a null `?row` never matches; a found row
always carries `jets:row_id`. To act on a miss, match the null: `(?c ex:codeRow null)`. Asserting
nothing on a miss was considered and not done, because it would change what the rules that read a
miss this way compute.

**An aggregate over no values is null.** `max_of`, `min_of`, `sum_values`, `join_values` and
`sorted_head` over an entity with no values give null (see *Aggregate configurations*, below), and
a consequent asserts it. A rule that then passes the value to another operator gets what that
operator does with null, which differs by operator: most give null, and on 2026-12-10
`literal_regex` threw `Invalid arguments for REGEX: (null, …)`, which failed the session's
`ExecuteRules` (`RegexVisitor` in `jets/rete/expr_op_strings.h`); since 2026-12-11 it gives null
(see *Null in, null out*, above). Either way the rule sees no value, so test it first:

```
[Highest]: (?m ex:member ?x) -> (?x ex:highestCode (?x max_of ex:code));
[Prefix]:  (?x ex:highestCode ?c).[?c != null] -> (?x ex:prefix (?c literal_regex "^(\w{3})"));
```

**A NULL cell of a row that was found is a triple with a null object.** When a lookup finds a row,
it asserts every column on the row's subject, and a column whose cell is SQL `NULL` is asserted as
`(?row column null)`, not left out (`LookupTable::lookup_internal_c`). So the row *has* the
property: `(?row exist_not ex:MODIFIER)` is false, a negated antecedent `not(?row ex:MODIFIER null)`
does not fire, `is_literal` of the value is false, and `to_text` of it is not the empty text. Test
the value: `(?row ex:MODIFIER ?v).[?v == null]` for a row with no modifier, and
`[?v != null]` for one with a modifier. `==` and `!=` take null on either side, and null equals
only null (`EqVisitor` and `NeVisitor` in `jets/rete/expr_op_logics.h`).

## `exp`, `ln` and `pow` — 2026-12-10

**Three arithmetic operators for factors computed by a formula**, such as a rate raised to a
fractional power or a growth factor `e^(r·t)`:

| Form | Result |
|---|---|
| `(exp ?x)` | e to the power `?x` |
| `(ln ?x)` | the natural logarithm of `?x` |
| `(?x pow ?y)` | `?x` to the power `?y` |

```
[R01]:
  (?item ex:rate ?r).
  (?item ex:years ?t)
  ->
  (?item ex:growth_factor (((1.0 + ?r) pow ?t) - 1.0))
;
```

- **A number of any type is read as a double, and the result is a double**, two integers
  included: `(2 pow 3)` is the double 8; `to_int` makes an integer of it. A `long` or a `ulong`
  past 2^53 is read to the nearest double.
- **A result that is not a finite double is null**: `ln` of zero or of a negative number, a
  negative number to a power that is not an integer (`-8 pow 0.333…`), zero to a negative power,
  a result past a double's range (`exp 1000`), and a NaN or an infinity operand where the result
  is one. `exp` of minus infinity is 0. This differs from `/` on doubles, which follows IEEE
  (`+inf`, `-inf`, NaN): a factor is meant to be multiplied into a stored value, where an infinity
  or a NaN would pass unseen.
- **An operand that is not a number is null** (null, text, a resource, a blank node, a date), with
  a row or without, as a type mismatch is in `+ - * /`. Text is not read as a number: `to_double`
  does that.
- **There is no `log`.** It is the natural logarithm in C, Go and Python and the base-10 one in a
  spreadsheet, so `ln` names the one given. A base-10 logarithm is `((ln ?x) / (ln 10))`.
- The rows are `ArithmeticTypes.ExpLnAndPow` in `expr_op_test.cc` and
  `OperatorFactoryTest.ExpLnAndPow` in `expr_operator_factory_test.cc`; the visitors are
  `ExpVisitor`, `LnVisitor` and `PowVisitor` in `expr_op_arithmetics.h`.

## The string operators of null, and an `and` its left operand decides — 2026-12-10

**`to_upper`, `to_lower`, `trim`, `length_of`, `parse_usd_currency`, `uuid_md5` and `uuid_sha1`
of null are null**, in a session's rule as with no row: null in, null out.
- Until 2026-12-10 each threw `Invalid arguments for TRIM` (or its own name) in a session's rule,
  which failed the session.
- An argument that is neither text nor null (a number, a resource, a date) still throws.
- The messages name the operator: `to_lower` said `TOLOWER`, `parse_usd_currency` said `TRIM`,
  and `uuid_sha1` said `uuid_md5`.
- The binary string operators (`contains`, `starts_with`, `ends_with`, `literal_regex`,
  `apply_format`, `substring_of`, `char_at`, `replace_char_of`) were unchanged on 2026-12-10: a
  null operand still threw in a session's rule. Since 2026-12-11 it gives null (see *Null in, null
  out*, above).

*Superseded on 2026-12-11: `and` and `or` now read each operand as `not` and a filter do, and the
table and short circuit below are what they were from 2026-12-10 to 2026-12-11. See the section of
2026-12-11, above.*

**`and` and `or` do not evaluate their right operand when the left one decides the result.** The
two operators read their operands by a table: two numbers by whether they are zero, two texts by
whether they are empty, and any other pair is false. So the left operand decides `and` when it is
false or not a number or text, and decides `or` only when it is neither a number nor text:

| Left operand | `and` | `or` |
|---|---|---|
| a number other than zero (a NaN included), or text that is not empty | the right operand is evaluated | the right operand is evaluated |
| zero, or empty text | false; the right operand is not evaluated | the right operand is evaluated |
| null, a resource, a blank node, a date or a datetime | false; the right operand is not evaluated | false; the right operand is not evaluated |

- **No result changes**: each row gives what the table gave with both operands evaluated. What a
  right operand that is not evaluated no longer does is throw, record a `jets:exception` (a truth
  test of text that is not a bool, `not "maybe"`), or make a node.
- **A filter can now guard an operator that throws**, which it could not before, since both
  operands were evaluated:

  ```
  [(is_literal ?x) and ((trim ?x) == "")]
  ```

- **A true left operand does not decide `or`**: the table gives true for a right operand that is
  a number and false for one that is not (`1 or null` is false), so the right operand is still
  evaluated.
- The rows are `StringOperators.NullInNullOut` and `LogicalOperators.AndAndOrShortCircuit` in
  `expr_op_test.cc`; the second compares each expression with its operator's table over a grid of
  18 by 18 operands. The hook is `ShortCircuits` (`expr.h`) and the visitors' `left_decides`
  (`expr_op_logics.h`).

## `exist`, `exist_not` and `size_of` of a lookup row — 2026-12-10

**A row that `multi_lookup` or `multi_lookup_rand` serves is a blank node, and `exist`, `exist_not`
and `size_of` take a blank node as their subject.** A rule may ask whether a looked-up row carries
a column, or how many values it has:

```
[R01]:
  (?item ex:rows ?rows).
  (?rows jets:lookup_multi_rows ?row)
  [?row exist_not EFFECTIVE_DATE]
  ->
  (?item ex:undated_row ?row)
;
```

- A blank node the session does not hold is as a named resource it does not hold: `exist` is
  false, `exist_not` true and `size_of` 0.
- Until 2026-12-10 the three took a named resource only. A blank node fell to their catch-all,
  which threw `Invalid arguments for exist_not` in a session's rule and failed the session, so a
  rule could only test a served row's columns by matching them in its antecedent.
- Any other subject (text, a number) and a property that is not a resource still throw. *A null
  subject threw too until 2026-12-11; it is null since (see the section of that day, above).*
- So what *Null where a rule expects nothing* says of a found row's NULL cell, that
  `(?row exist_not ex:MODIFIER)` is false, holds for a row `multi_lookup` serves too; until
  2026-12-10 that test threw on such a row.
- The rows are `ExprOpTest.ExistExistNotAndSizeOfTakeABlankNodeSubject` in `expr_op_test.cc`
  and, through `multi_lookup` and the operator factory, `LookupReferenceDbTest.ExistAndExistNotTakeAServedRow`
  in `lookup_reference_db_test.cc`.

## Dates read from text — 2026-11-28

Both engines read a date or a datetime from text by one rule. The Go side is `rdf.ParseDate` and
`rdf.ParseDatetime` (`jets/jetrules/rdf/datetime_parser.go`): compute pipes use them for a session's
input values, the `validate_date` cleansing function, `format_date` and a typed file read. The C++
side is `rdf::parse_date` and `rdf::parse_datetime` (`jets/rdf/rdf_date_time.cc`): the rule engine
uses them for a rule's date literals, lookup values, the text of `age_in_months_as_of` and
`cast_to`. Text that is not a date is an error in Go and not-a-date in C++.

| Form | Example | Notes |
|---|---|---|
| `YYYY-MM-DD`, `YYYY/MM/DD`, `YYYYMMDD` | `2025-03-07`, `20250307` | an all-digit value is a date only with eight digits |
| `MM-DD-YYYY`, `MM/DD/YYYY` | `03/07/2025`, `3/7/2025` | the month first |
| `YYYY-MON-DD`, `YYYYMONDD` | `2025-MAR-07` | a month's three-letter name, in any case |
| `DD-MON-YYYY`, `DDMONYYYY` | `07-MAR-2025`, `7-Mar-2025`, `07MAR2025` | the day first when the month is named; since 2026-11-28 |

- **The year is 1400 to 9999 and the day is one its month has**, leap years included: February 29
  only in a leap year, April 31 never. There is no two-digit year: `03/07/25` is not a date.
- **The match is not anchored**, by design, so a date written in a datetime format reads as its
  date (`2025-03-07 23:30:00-05:00` is 2025-03-07, the day written, whatever the offset), and text
  around it is ignored (`D20020324-01` is 2002-03-24). Go's `rdf.ParseDateStrict` is the anchored
  form.
- **A datetime's time follows a `T` or a space**, optionally, after the date (`20170101T000000,150`,
  `2017-01-01T12:34`, `2012-07-27 23:37:18`), then an offset (`+01:23`, ` -01:23`, `-01`) that is
  subtracted to give UTC. Digits after the date with no `T` or space are not a time.
- **The time is one a day has**, as it is written, before the offset moves it: hour 0 to 23,
  minute and second 0 to 59, and an offset of at most 23 hours and 59 minutes. There is no leap
  second (`:60`) and no `24:00`. An offset may still move the time into another day
  (`2025-03-07 23:30:00-05:00` is 2025-03-08T04:30:00 UTC). Since 2026-11-28, see below.
- **A month's name first is not a form.** `MAR-07-2025` matches its digits only, `07-20-25`, whose
  year 25 is refused.

What changed on 2026-11-28, in Go and C++ together (`TestParseDateRules` and
`TestParseDatetimeRules` in `datetime_parser_test.go`, `RdfAstTest.DateRules` and
`RdfAstTest.DatetimeRules` in `jets/rdf/rdf_ast_test.cc`, with the same rows):

| Text | Was | Now |
|---|---|---|
| an impossible day: `2025-02-30`, `02/29/2025`, `2025-04-31` | Go: a day of the next month (2025-03-02, 2025-03-01, 2025-05-01), as `time.Date` normalises one; C++: not a date | not a date in either |
| a year below 1400: `03/07/25`, `0025-01-20`, `1-2025-03-07` | Go: the year 25 (0025-03-07, 0025-01-20, 0025-01-20); C++: not a date | not a date in either |
| `DD-MON-YYYY`: `07-MAR-2025`, `07MAR2025` | not a date in either: the first token was read as the month | the date |
| `MON-DD-YYYY`: `MAR-07-2025` | Go: 0025-07-20; C++: not a date | not a date in either |
| digits after a date with no `T` or space, read as a datetime: `20250301-20250331`, `D20020324-01`, `03/07/20251`, `2017-01-01-12.34.56` | a time from those digits: 20:25:03.31, 01:00, 01:00, 12:34:56 | midnight |
| a time a day does not have, read as a datetime: `2025-03-07 25:00`, `2025-03-07 10:75`, `2025-03-07 10:30:75`, `2025-03-07 23:59:60`, an offset `+01:75` | in both, the time normalised into the next hour or day: 2025-03-08T01:00, 11:15, 10:31:15, 2025-03-08T00:00, the offset as 2:15 | not a datetime in either |

**What a deployment sees.** Text that read as a wrong date in Go is now refused, as text that is
not a date always was: `validate_date` gives its default, `format_date` writes an empty part of its
key and is not an error (see [Key pre-processing functions](/docs/developer/compute-pipes/notes/key-preprocessing-functions/)),
a session's input value fails its cast, and a typed file read fails.
A `DD-MON-YYYY` value reads where it was refused. A value read as a datetime keeps only its date
when what followed the date was not a time. A value whose time a day does not have is refused as a
datetime, in both engines, where it read as a later time; as a date it still reads as its date.

## `cast_to` and `to_type_of`, and the operators that take a date — 2026-11-28

**`cast_to` and `to_type_of` are operators again**, in the compiler (`operators.txt`) and the engine
(`ToTypeOfVisitor`, `jets/rete/expr_op_others.h`). They were registered until 2022, when the binary
operators became visitors of values and their struct was not ported.

| Form | The type |
|---|---|
| `(?v cast_to "date")` | a type name: `date`, `datetime`, `text`, `int`, `uint`, `long`, `ulong`, `double`, `resource` (`bool` is `int`) |
| `(?v cast_to 9)` | a type's number, `rdf_literal_date_t` here |
| `(?v to_type_of ex:some_date)` | the type the workspace declares for a data property |

- A datetime becomes its date, text becomes a date or a datetime as the rule above reads it, a date
  becomes a datetime at midnight, numbers convert to one another, and a number, a date, a
  datetime or a resource converts to text.
- **What does not convert is null**, in a session's rule as with no row: text that is not a date or
  a number, a number out of the type's range, a conversion with no case (a number to a date), and a
  type that is not a type. The rows are `CastToADate.ToTypeOfVisitor` in `expr_op_test.cc`.
- **Text to `uint` or `ulong` is null when the number is negative** (`"-1"`), as a negative int is;
  `"-0"` is 0. Until 2026-11-28 `uint` read the text as a signed 32-bit number, so `"-1"` was a
  `uint` holding 4294967295 and a `uint` above 2147483647 was null, and `ulong` took `"-1"` as
  18446744073709551615. The rows are `CastToAnUnsigned.ToTypeOfVisitor`.
- **A lookup's integer column gives a literal of the type it is declared, and null for a value
  out of that type's range**, as a cast does: a `uint` column a `uint`, a negative value in a `uint`
  or `ulong` column null, and a value outside the 32-bit range of an `int`, `bool` or `uint` column null.
  Until 2026-11-28 a `uint` column gave an `int`, an `int`, `bool` or `uint` column kept the low 32
  bits of a larger value, and a negative value in a `ulong` column failed the lookup, and with it
  the session's rules. The retired Go engine had no `uint` or `ulong` lookup column: a row served
  from one failed on the unknown type (`lookup_table_sqlite3.go` at `go-engine-final`), so there
  was no Go behaviour for these columns to agree with.
  The rows are `LookupSqlHelperIntegerColumns` in `lookup_sql_helper_test.cc`.
- **`to_type_of` is null when the engine has no workspace metadata** to read the property's type
  from (its lookup helper did not initialise): it dereferenced a null pointer until 2026-11-28.
  The rows are `LookupSqlHelperNotInitialized.TypeOfIsNoType` in `lookup_sql_helper_test.cc`,
  which `jets_test` builds again since that day. It was left out of the build from 2023-06-09, so
  its test of `to_type_of` of a property, written with the operator, had never run, and its two
  lookup tests had failed unseen since every lookup row gained `jets:row_id` (2026-10-11).

**`to_timestamp`, `month_period_of`, `week_period_of` and `day_period_of` of anything but a date
are null**, in a session's rule as with no row, as `age_as_of` and `to_text` are since 2026-11-27.
They threw in a session's rule, which failed the session. A datetime is still not taken as its date:
`(?dt cast_to "date")` gives the date. The rows are in `DatePeriods.NotADateIsNull`.

**A number minus a date or a datetime is null.** An integer minus a datetime moved the datetime
back (`1 - dt` was `dt - 1`), while an integer minus a date and a double minus either were already
null. A date or a datetime minus a number, and a date minus a date, compute as they did. The rows
are `ArithmeticTypes.ANumberMinusADateIsNull`.

## Text positions and lengths count characters — 2026-11-14

`length_of`, `substring_of` and `char_at` count **characters**: Unicode code points, read from the
text's UTF-8. A character takes one to four bytes, and counts as one whatever its length.

| Text | Bytes | `length_of` | Character 1 (`char_at 1`) |
|---|---|---|---|
| `"abc"` | 3 | 3 | `"b"` |
| `"été"` | 5 | 3 | `"t"` |
| `"5€"` | 4 | 2 | `"€"` |
| `"a😀b"` | 6 | 3 | `"😀"` |
| `"e"` then a combining acute accent (U+0301) | 3 | 2 | the accent alone |
| `"a"`, the byte `0xFF`, `"b"` | 3 | 3 | the byte `0xFF` |

- **A byte that does not start a valid UTF-8 sequence counts as one character, kept as it is**: a
  stray continuation byte, a byte `0xC0`, `0xC1` or `0xF5` to `0xFF`, and each byte of a truncated
  sequence, of an overlong form or of an encoded surrogate. Text that is not valid UTF-8 therefore never fails a rule and never loses a
  byte; a cut copies such bytes unchanged.
- **There is no normalisation.** A letter followed by a combining accent is two characters, where
  the same letter precomposed (`é`, U+00E9) is one. Text from different sources can spell one
  visible letter both ways.
- **A cut never splits a character**, so valid UTF-8 in gives valid UTF-8 out.

**Before 2026-11-14 the three operators counted bytes.** On ASCII text a byte is a character, so
nothing changes there. On other text, `length_of` counted each byte of a multi-byte character, and a
`substring_of` cut or a `char_at` index could fall inside one and return part of it, which is not
valid UTF-8: `char_at 0` on `"été"` gave the byte `0xC3`, and a rule looking for a space before a
name's last letter missed it when that letter was not ASCII. The cleansing function `substring`
counts characters the same way (see
[Map column values](/docs/developer/compute-pipes/notes/map-column-values/)).

The unit is decided in one place, `TextUnits` in `jets/rete/expr_op_strings.h`. The rows are
`LengthOf.CountsCharacters`, `ExprOpTest.SubstringOfVisitorEdges`, `CharAt.TheEdges` and
`TextUnits.ANameSuffixAfterANonAsciiLetter` in `jets/rete/expr_op_test.cc`.

## `substring_of` at the edges — 2026-11-13

`(config substring_of ?text)` takes its cut from the configuration resource `config`: `jets:from`,
the characters skipped from the start, and `jets:length`, the characters kept or, when negative,
the characters dropped from the end. Both must be `int` values (32-bit); anything else inserts
`(jets:iState jets:exception "…")` and the expression is null.

| Case | Result | Example: text `"abcdef"` |
|---|---|---|
| the cut is within the text | the characters cut | from 1, length 3: `"bcd"`; from 1, length -2: `"bcd"` |
| `jets:from + jets:length` runs past the end | the characters that are there | from 4, length 10: `"ef"` |
| `jets:from` at the end of the text | `""` | from 6, length 2: `""` |
| `jets:from` past the end, or negative | `""` | from 9, length 2: `""`; from -1, length 2: `""` |
| a negative `jets:length` dropping as much as is left after `jets:from`, or more | `""` | from 2, length -4: `""`; from 0, length -9: `""` |

Positions and lengths count characters, above: from 0, length 1 on `"été"` is `"é"`, and from 1,
length -1 is `"t"`.

**Before 2026-11-13 the two edge cases did not give `""`.** A negative `jets:length` on text shorter
than the cut was computed in unsigned arithmetic and wrapped around, so from 0, length -3 on `"ab"`
gave the whole remainder, `"ab"`. A `jets:from` past the end, or negative, made `std::string::substr`
throw `std::out_of_range`, which failed the session's `ExecuteRules`. Both now give `""`, as the
retired Go engine did for the first two (`expr_operator_str_substring_of.go` at `go-engine-final`;
it gave null for a negative `jets:from`). The rows are `ExprOpTest.SubstringOfVisitorEdges` in
`jets/rete/expr_op_test.cc`; the operator is `SubstringOfVisitor` in `jets/rete/expr_op_strings.h`.

## `char_at` at the edges — 2026-11-14

`(?text char_at ?index)` is the character of `?text` at `?index`, counted from 0, as a text of one
character (see the characters above). The index must be an `int` value (32-bit) and `?text` a text;
anything else, such as a `long` index, throws `Invalid arguments for char_at` and fails the session's
`ExecuteRules`, except null, either operand, which is null since 2026-12-11.

| Case | Result | Example: text `"abc"` |
|---|---|---|
| the index is within the text | the character there | 0: `"a"`; 2: `"c"` |
| the index at or past the end of the text | null | 3: null; 10: null |
| a negative index | null | -1: null |

**Outside the text `char_at` is null, where `substring_of` gives `""`.** It has always been null,
and a rule can tell null from `""`: `is_literal`, `length_of`, `== ""`, and a consequent that writes
the value all give a different result. So it is kept rather than aligned with `substring_of`. A
negative index was null before 2026-11-14 too, but only because the comparison converted it to an
unsigned value larger than any text; the operator now compares in signed 64-bit arithmetic, as
`substring_of` does, and the results are the same. The rows are `CharAt.TheEdges` in
`jets/rete/expr_op_test.cc`; the operator is `CharAtVisitor` in `jets/rete/expr_op_strings.h`.

## `replace_char_of` reads characters — 2026-11-13

`(config replace_char_of ?text)` replaces, in `?text`, every occurrence of each character of the
configuration resource's `jets:replace_chars` by its `jets:replace_with`. Both must be text; anything
else inserts `(jets:iState jets:exception "…")` and the expression is null.

| Case | Result | Example |
|---|---|---|
| ASCII characters | each replaced | `"-."` by `"_"` on `"1-800.555"`: `"1_800_555"` |
| an empty `jets:replace_with` | the characters removed | `"-."` by `""` on `"1-800.555"`: `"1800555"` |
| a character outside ASCII | that character only | `"é"` by `"e"` on `"été à Paris"`: `"ete à Paris"` |
| a replacement of several characters | inserted as given | `"-"` by `"—"` on `"a-b"`: `"a—b"` |
| an empty `jets:replace_chars` | the text unchanged | |
| a `jets:replace_chars` that is not valid UTF-8 | null, and the exception | |

**A character is a UTF-8 character, not a byte.** Each character of `jets:replace_chars` is
replaced as its whole byte sequence. ASCII characters are one byte each, so ASCII behaves as it
always has.

**The characters are replaced in turn**, in the order `jets:replace_chars` gives them, each over the
text the earlier turns produced. A later character is therefore also replaced where an earlier turn
inserted it: `"ab"` by `"bb"` on `"a"` gives `"bbbb"`, and `"ba"` by `"bb"` gives `"bb"`.

**Before 2026-11-13 `jets:replace_chars` was read byte by byte.** A character outside ASCII, such as
`é` (bytes `0xC3 0xA9`), was replaced one byte at a time. That broke every character sharing one of
its bytes, such as `à` (`0xC3 0xA0`), and left invalid UTF-8 behind: `"é"` by `"e"` on `"été à"`
gave `"eetee e"` followed by a stray byte. The retired Go engine worked on characters
(`expr_operator_str_replace_char.go` at `go-engine-final`). The rows are
`ExprOpTest.ReplaceCharOfVisitorCharacters` in `jets/rete/expr_op_test.cc`; the operator is
`ReplaceCharOfVisitor` in `jets/rete/expr_op_strings.h`. Since 2026-11-14 `length_of`,
`substring_of` and `char_at` count characters too, above.

## Aggregate configurations — 2026-11-14

`sorted_head`, `min_of`, `max_of`, `sum_values` and `join_values` take a configuration resource as
their right operand. `jets:entity_property` and `jets:value_property` on it name the properties
walked, `(?s entityProperty ?o).(?o valueProperty ?v)`, so each must be a resource. A configuration
with a literal for either property, or missing the property its operator needs, throws that
operator's configuration error, which fails the session's `ExecuteRules`.

| Operator | Configurations it accepts |
|---|---|
| `sorted_head` | `jets:entity_property`, `jets:value_property` and `jets:operator` (`"<"` or `">"`) |
| `min_of`, `max_of` | `jets:entity_property`, with or without `jets:value_property`; or no configuration: the right operand is the multi-valued property itself |
| `sum_values`, `join_values` | `jets:entity_property` with `jets:value_property`, or `jets:value_property` alone; or no configuration, as above |

A right operand carrying neither property is not a configuration, and is the multi-valued property
itself for the operators that take one. `min_of` and `max_of` with `jets:entity_property` alone
give the least or greatest object of `(?s entityProperty ?o)`. `join_values` also reads an optional
`jets:separator`, which must be text.

| Configuration | Before | Now |
|---|---|---|
| `sorted_head` with no `jets:operator` | the process crashed, on a null dereference (until 2026-11-13) | the configuration error |
| `sorted_head` with no `jets:entity_property` or `jets:value_property`, or another operator | the configuration error | the configuration error |
| a literal for `jets:entity_property` or `jets:value_property`, such as `"hasItem"`, on any of the five | null, silently | the configuration error |
| `min_of` or `max_of` with `jets:value_property` and no `jets:entity_property` | null, silently | the configuration error |
| `sum_values` with `jets:entity_property` and no `jets:value_property` | null, silently | the configuration error |
| `join_values` with `jets:entity_property` and no `jets:value_property` | the configuration error | the configuration error |
| `min_of` or `max_of` with an operand that is not an existing resource | null, silently | the configuration error; *null since 2026-12-13* |
| `sorted_head`, `sum_values` or `join_values` with an operand that is not an existing resource | the configuration error | the configuration error; *since 2026-12-13 null, or `sorted_head`'s configuration error for its configuration* |

**Until 2026-11-14 a literal for either property was looked up as a property**: it matched no
triple, so the aggregate was null, and nothing said why. A `min_of` or `max_of` configuration with
`jets:value_property` alone was read as the multi-valued property itself, `(?s config ?v)`, and a
`sum_values` configuration with `jets:entity_property` alone summed `(?s entityProperty ?o).(?o config ?v)`;
both match nothing, so they were null too. **The configurations that computed a value compute the
same one.** Before 2026-11-13 a `sorted_head` configuration with no `jets:operator` crashed the
process.

**An existing resource** is one the session or the rule base holds. Every resource a rule names,
a configuration, a property or a volatile `_0:` resource, is created when the rule base is loaded,
before any triple is asserted, and a variable is bound to a node of a triple, so both hold one. What
maps to nothing is a name an expression built and never asserted, such as `create_resource("x")`
given straight to the aggregate: no triple can hold it. A resource that exists and has no triple
is not an error: the aggregate over nothing is null, as it always was. Until 2026-11-14 `min_of` and
`max_of` gave null for an operand that is not an existing resource; the other three threw. All five
now throw `Invalid argument for <operator>, lhs and rhs must be existing resources`, naming both
operands (`get_aggregate_operands`). *Superseded on 2026-12-13: such an operand reads as a resource
with no triple, so the aggregate is null, or `sorted_head` throws its configuration error for a
configuration it does not hold (see* An aggregate over a resource the session does not hold*,
above).*

**Use the result of `create_resource` or `create_uuid_resource` as a term of a consequent.** Both
build a resource the session does not hold yet, and a consequent creates it when it evaluates the
term of the triple it asserts. Given as an operand to another operator in the same expression, the
resource exists only if the session already holds it, because a rule names it or an earlier
consequent created it; otherwise `exist` gives false, `exist_not` true, `size_of` 0, and an
aggregate throws the error above (*null since 2026-12-13*).

The checks are `get_aggregate_operands`, `names_a_property` and `check_aggregate_config_properties`
in `jets/rete/expr_op_arithmetics.h`, used by `SortedHeadVisitor`, `MinOfVisitor`, `MaxOfVisitor`,
`doMinMaxOf`, `SumValuesVisitor` and `JoinValuesVisitor`. The cases are
`ExprOpTest.SortedHeadConfigMissingAProperty` and `ExprOpTest.SortedHeadConfigWithALiteralProperty`
in `jets/rete/expr_op_test.cc`, and `MinMaxOfValidConfigs`, `MinMaxOfConfigWithALiteralProperty`,
`MinMaxOfConfigMissingTheEntityProperty`, `SumJoinValuesConfigWithALiteralProperty`,
`SumValuesConfigMissingTheValueProperty` and `AggregateOfAnUnknownResource` of `ExprOpSpecialtyTest`
in `jets/rete/expr_op_specialty_test.cc`.

## Values and operators — 2026-10-22

Go jetstore#2331, C++ jetstore#2333.

**`sum_values`.** The sum does not depend on the order the graph holds the values in.
- A null is skipped wherever it comes. No value, or only nulls, gives null.
- Numbers alone: a double anywhere makes the sum a double, every value converted.
- Integers alone are summed exactly, in the widest integer type present (int32 < uint32 < int64 <
  uint64), else int64, else a double. A Go int reaches C++ as an int32 and a uint as a uint32 (the
  bridge's `create_int` and `create_uint`), so Go gave a uint while the sum fit 32 unsigned bits.
- Any value that is not a number (text, a date, a resource) makes the sum null, text alone
  included. `join_values` is what concatenates text.

Before: Go started from an int 0 and truncated every double added to it, a null nulled the sum, and
no value summed to 0. C++ nulled the sum when a null came first and skipped it later, and an int met
before a double truncated the double. On a mix of text and numbers the old fold gave `"x25"` or
nothing, depending on which came first.

**Double literals.** A double literal is the double given, as it always was on C++.
- Go's `ResourceManager.NewDoubleLiteral` rounded every double to 15 bits of mantissa (0.891089
  became 0.891082763671875, 1234567.89 became 1234560).
- That reached rule literals, input record values, lookup values and a consequent's computed double
  (`ReifyResource`).
- Two doubles one ulp apart are now two literals, as on C++.
- -Inf is its own literal; Go returned +Inf for it.

**A value written into text.** Every operator that writes a value into text wrote the
same text on both engines. That is text plus a value, `to_text`, `create_entity`, `create_resource`
(Go; C++ has no double case) and `join_values`.
- A double is `std::to_chars(..., std::chars_format::fixed)` with no precision: the fewest digits
  that read back as the same double, in plain notation, never an exponent. 991 is `"991"`,
  1234567.5 is `"1234567.5"`, 0.00001 is `"0.00001"`.
- From 2^53 up it is the double's exact digits (1e23 is `"99999999999999991611392"`).
- NaN is `"nan"` (sign dropped), and the infinities are `"inf"` and `"-inf"`, as `std::to_string`
  wrote them.
- A date is `YYYY-MM-DD`, a datetime `YYYY-MM-DDTHH:MM:SS`, with `.ffffff` only when the
  microseconds are not zero (boost's `to_iso_extended_string`), and a null is `"null"`.
- C++'s side is `rdf::double_to_text` and `rdf::to_string`; Go's was `rdf.TextOf` and
  `rdf.FormatDouble` (`jets/jetrules/rdf/text.go` at `go-engine-final`). The shared table was `DoubleTextCases` (28 rows,
  `jets/jetrules/rdf/text_test.go` at `go-engine-final`); its C++ copy, `DoubleToText.ShortestDigitsNeverAnExponent`, stays.
- Before: C++ wrote `std::to_string`'s six decimals (`"rate: 991.000000"`). Go wrote `%v`, with an
  exponent from 1e6 and below 1e-4 (`1.2345675e+06`), or `%G` with 15 digits (`1E+06`) for a minted
  name. A date came out as Go's struct (`{2025-06-05 00:00:00 +0000 UTC}`). `join_values` wrote `%g`'s
  six significant digits on both.
- `apply_format` follows the rule's own format string and is unchanged.
- **`Node.String()` was not this rendering.** It was the Go engine's debugging and export form, and
  wrote a date as the struct.

**`literal_regex`.** Both engines returned capture group 1, and null when nothing
matches. A pattern with no group 1, or a group 1 that took no part in the match, gives `""`, as
C++'s unmatched `sub_match` does. Go returned the whole match, or `""` on no match, before #2331. `apply_regex`
was Go's alias, with the same meaning; C++ never registered it.

**Arithmetic.** In `+`, `-`, `*` and `/`, any double operand makes the result a double, both
operands converted, whichever side it is on.
- Before: `+` and `-` truncated *int op double* to an int on both engines (`2 + 0.5` was 2, `0.5 + 2`
  was 2.5), and Go's `*` too.
- Two integers keep C++'s rule: the left operand's type, the right converted to it, and integer
  division. Go gained its missing uint cases.
- The shared table was `TestArithmeticTyping` (`jets/jetrules/rdf/ast_math_operators_test.go` at `go-engine-final`); its
  C++ copy is `ArithmeticTypes.TheSharedTypingTable`.

**Comparisons.** This covers `==`, `!=`, `<`, `<=`, `>` and `>=`.
- Integers with integers, int against uint included, compare by value (`std::cmp_*`): int 5 equals
  uint 5.
- Any double operand compares as two doubles, by C++'s rule: each value rounded to 15 significant
  digits (`round_to_digits`), then Knuth's `fcmp` at machine epsilon (`rdf::is_eq` and its siblings,
  `jets/rdf/rdf_ast.h`).
- A NaN or an infinity is never equal and never ordered, and `!=` is the negation of `==`.
- Before:
  - Go used a relative 1e-10 tolerance, and called a NaN literal equal to itself (one shared node).
  - Go had no uint case at all.
  - C++ cast the double to the integer's type for `==` (`5 == 5.5` was true, a `uint64` was cut to
    `uint32`, and a double out of the integer's range threw).
  - C++'s int-against-double `<` and `>` skipped the rounding, so an infinity ordered above every
    number.
- Go reproduced C++'s rounding with a port of glibc's `__ieee754_log10` (`glibcLog10`) and glibc's
  powers of ten (`pow10Table`), both mirroring x86-64 glibc 2.39 (`jets/jetrules/rdf/compare.go` at `go-engine-final`).
  The shared table was `ComparisonCases` (`jets/jetrules/rdf/compare_test.go` at `go-engine-final`); its C++ copy is
  `Comparisons.TheSharedTable`.
- **Fast path, the same in both engines and result-preserving.** Equal doubles are equal. Doubles
  further apart than 2e-14 of the larger keep their plain order: rounding moves each by at most
  5e-15 of itself and is monotonic. Only closer pairs are rounded. Each engine checked this against
  the slow rule on 10^6 pairs. Roughly measured on Go, a double against an int went from 49 to 15 ns.
- **Tiny doubles.** Below about 1e-294 the rounding's scaling factor overflowed, the rounded value
  was NaN, and `fcmp` takes NaN for equal, so `1e-300 == 5` and `1e-300 <= -7` were true. Such a
  value is now compared unrounded.

**Division by zero.** An integer divided by an integer zero is null, as it was on both engines. A double
operand divides as IEEE does: `+inf`, `-inf`, and NaN for 0/0. Before, C++ raised SIGFPE and ended
the process, and Go gave NaN for all of them. The shared table was `DivisionByZeroCases`; its C++
copy is `ArithmeticTypes.DivisionByZero`.

**Four operations that failed the session give null — decided 2026-10-23.** Each threw or trapped and ended the session; each now gives null, as integer division by
zero does, so the session goes on and the rule's consequent sees no value. Only a session that
failed before computes anything different. Each has its rows in a table of `expr_op_test.cc`:

| Operation | Was | Rows |
|---|---|---|
| the minimum `int32` or `int64` divided by -1, directly or through a mixed integer type | SIGFPE, which ended the process | `ArithmeticTypes.DivisionByZero` |
| `+ - * /` on two integer types, the right operand out of the left operand's range: an `int32` plus a large `int64`, a `uint32` plus -1 | `boost::numeric_cast` threw | `ArithmeticTypes.TheSharedTypingTable` |
| text plus a named resource, either way round | threw in a session's rule | `ArithmeticTypes.TheSharedTypingTable` |
| `lookup` or `multi_lookup` with a null key | threw in a session's rule | `Lookups.ANullKeyIsNull` |
| *Added 2026-10-23, from the review of the first four:* `to_int` of a number out of `int32`'s range | `boost::numeric_cast` threw | `ArithmeticTypes.ToIntOutOfRangeIsNull` |
| text with a blank node, null with text and a double with text, either way round, in each of `+ - * /`; text plus null and text plus a double still concatenate | threw in a session's rule | `ArithmeticTypes.TheSharedTypingTable` |
| `lookup` or `multi_lookup` with a blank-node key | threw in a session's rule | `Lookups.ANullKeyIsNull` |
| *Added 2026-10-24:* **every type mismatch of `+ - * /` and `abs`**: a number with text, a named resource, a blank node or null, either way round, and two operands neither of which the operator takes; text first in `+` still concatenates, by design | threw in a session's rule | `ArithmeticTypes.EveryTypeMismatchIsNull` |
| `to_int` and `to_double` of what they cannot read: text that does not read as their type, empty or blank text, null, a named resource, a blank node or a date | threw in a session's rule; text it could not read threw with no row too | `ArithmeticTypes.ToIntAndToDoubleOfWhatTheyCannotReadIsNull` |
| `to_int` of a NaN | converted to `int32` by undefined behaviour, which `numeric_cast` does not check (the minimum `int32` on x86-64) | `ArithmeticTypes.ToIntAndToDoubleOfWhatTheyCannotReadIsNull` |
| `lookup` or `multi_lookup` with a key or a table of a type it does not take: a double, a date or a datetime key, a table named by anything but a resource or text | threw in a session's rule | `Lookups.AKeyOrTableOfAnotherTypeIsNull` |

`+ - * /` are their `Impl` visitors wrapped in `NullWhenOutOfRange`, which turns a
`bad_numeric_cast` into null (`expr_op_arithmetics.h`); integer division goes through
`integer_quotient`. An operand that fits converts as before. **"In a session's rule" was not a
detail**: with no beta row, as the shared tables call a visitor, an operator's catch-all gave null
for operands it does not take; with a row, it threw. So a table that calls a visitor with no row can
pass for a case that fails a session, and every row of the cases above calls it with a row. Until
2026-10-24 the null mixes were added one overload at a time; **since then the catch-alls of `+ - * /`,
`abs`, `to_int`, `to_double`, `lookup` and `multi_lookup` are null, with a row or without**, and the
overloads that only gave null are gone. A grid of those operators over 33 operand values, each pair
with a row, counts **3,641 cells that threw from a type mismatch and none now** (2026-10-24; 1,650
in an earlier grid of 44 values over `+ - * /`, `lookup` and `multi_lookup`, 2026-10-23).
~~**Other operators' catch-alls still throw in a session's rule**: `age_as_of` and
`age_in_months_as_of` on anything but their dates, and `to_text` of a blank node, among those the
grid counts. They are not arithmetic, and the change of 2026-10-24 did not name them.~~ **Since
2026-11-27 they are null too**, with a row or without: see *Undefined behaviour and the last
throwing catch-alls* below.

**Undefined behaviour and the last throwing catch-alls give null — 2026-11-27.** Six operations
either were undefined behaviour in C++, so their result was whatever the compiler made of it, or
threw and failed the session. Each now gives null, as the operations above do, so a rule's
consequent sees no value. Only a value at a limit, or an operand the operator does not take,
computes anything different; every other value computes as it did. The rows are in
`expr_op_test.cc`:

| Operation | Was | Rows |
|---|---|---|
| `+ - *` on two signed integers whose result does not fit the left operand's type (`int32` or `int64`): `INT32_MAX + 1`, `INT32_MIN - 1`, `65536 * 65536`, the minimum times -1, also through a mixed integer type | signed overflow, undefined behaviour; `INT32_MAX + 1` gave `INT32_MIN` on x86-64 | `ArithmeticTypes.SignedOverflowIsNull` |
| `abs` of the minimum `int32` or `int64` | undefined behaviour; gave the minimum back | `ArithmeticTypes.AbsOfTheMinimumIntegerIsNull` |
| a date or a datetime plus or minus a double that is NaN, an infinity or too large for a day count (1e300, 5e9) | the double was converted to an `int` by undefined behaviour | `ArithmeticTypes.DateArithmeticOutOfRangeIsNull` |
| a date or a datetime plus or minus an integer whose day count does not fit an `int`, or that is the minimum `int32` or `int64` under a minus | an `int64` or `uint64` count was cut to an `int` silently (2^32 days was 0), a `uint32` above `INT32_MAX` became negative, and minus the minimum negated it by undefined behaviour | `ArithmeticTypes.DateArithmeticOutOfRangeIsNull` |
| a date or a datetime plus or minus days that land outside 1400-01-01 to 9999-12-31, the dates the engine holds | a date boost could not print or compare reliably | `ArithmeticTypes.DateArithmeticOutOfRangeIsNull` |
| `age_as_of` and `age_in_months_as_of` of anything but their dates (and, for `age_in_months_as_of`, text that does not read as a date), and `to_text` of a blank node | threw in a session's rule; text that is not a date threw with no row too | `ArithmeticTypes.AgeAndToTextOfWhatTheyDoNotTakeIsNull` |

- ~~**Unsigned integers still wrap**, modulo 2^32 or 2^64: `uint32 5 - 7` is 4294967294, as it was.
  That is defined in C++ and is not changed here.~~ **Unsigned overflow is null too**, since the
  second change below.
- **A double day count is still truncated toward zero** (`date + 2.9` is two days on), and a
  datetime keeps its time of day. ~~A date or a datetime *minus* a double is still not an
  operation, and null, as it was; *plus* a negative double moves back.~~ **A date or a datetime
  minus a double moves back**, since the second change below.
- The helpers are `integer_sum`, `integer_difference`, `integer_product`, `integer_abs`,
  `date_plus_days` and `datetime_plus_days` in `expr_op_arithmetics.h`; the age operators are in
  `expr_op_others.h`.

**Unsigned overflow, a date minus a double, and the date periods — a second change of
2026-11-27.** Four gaps left by the change above. The rows are in `expr_op_test.cc`:

| Operation | Was | Now | Rows |
|---|---|---|---|
| `+ - *` on two unsigned integers (`uint32` or `uint64`) whose result does not fit the left operand's type, also through a mixed integer type: `uint32 5 - 7`, `uint64` max `+ 1`, `uint32 65536 * 65536` | wrapped modulo 2^32 or 2^64: 4294967294, 0, 0 | null, as signed overflow is, so an integer result is the exact value or null whatever its signedness | `ArithmeticTypes.UnsignedOverflowIsNull` |
| a date or a datetime minus a double | not an operation: null | moves back by the double truncated toward zero, exactly as plus the negated double moves it, a date staying a date and a datetime keeping its time of day; `date - 2.9` is two days back. The limits of plus apply (a NaN, an infinity, a count too large, a date outside 1400-01-01 to 9999-12-31: null). A double minus a date is still null | `ArithmeticTypes.DateMinusADouble` |
| `day_period_of` | the unix time of the date divided by **84400**, a typing slip for 86400, plus one: it ran ahead of the platform by a day about every 42 days from 1970, skipping an integer each time; 2026-11-27 was 21277 | the unix time divided by 86400, plus one, which is what the platform computes (`CalculatePeriod`, `jets/datatable/source_period.go`) for `source_period.day_period`, `session_registry.day_period` and `$DAY_PERIOD`; 2026-11-27 is 20785 | `DatePeriods.TheyMatchThePlatformsPeriods` |
| `age_as_of`, `age_in_months_as_of`, `to_timestamp`, `month_period_of`, `week_period_of` and `day_period_of` of a date that is not a date (not-a-date, or an infinity), either operand | `age_as_of`, `age_in_months_as_of` and `month_period_of` threw `std::out_of_range` from boost, which failed the session; the others gave a meaningless number (`to_timestamp` 9223372036854) | null | `DatePeriods.NotADateIsNull` |

- **The three periods are the platform's**, the division truncating toward zero in both
  languages: `month_period_of` is `(year - 1970) * 12 + month`, `week_period_of` is
  `unix time / 604800 + 1` and `day_period_of` is `unix time / 86400 + 1`, so 1970-01-01 is month
  1, week 1 and day 1, and 1969-12-31 is month 0, week 1 and day 0. A rule may compare a date with
  the session period of the same kind. The month and week periods did not change; the day period
  changed for every date outside 1969-11-20 to 1970-02-12.
- **`to_timestamp` and the three periods still take only a date.** ~~A datetime or text throws in
  a session's rule and is null with no row, as before.~~ Anything but a date is null since
  2026-11-28 (see *`cast_to` and `to_type_of`, and the operators that take a date* above); no
  date-only operator takes a datetime as its date part (`age_as_of` gives null for one).

**Ties in `min_of`, `max_of` and `sorted_head`, and Go's `min_head_of` and `max_head_of`.**
Among equal values the first met used to win, and the graph's iteration order varies from run to
run (C++'s hash sets by address and seed; Go's maps on every range). So a tie gave a different head
on each run, and a rule set's duplicate removal kept a different record.

A tie is now two values the engine's own `==` calls equal (C++ `EqVisitor`, Go's `EQ`); from 2026-10-22 the
two agreed. On a tie, the object first in this total order wins:
1. by kind: named resource, blank node, literal, null;
2. a resource by its name and a literal by its text (the rendering above), compared as bytes;
3. on equal text, by type, signed before unsigned: int32, int64, uint32, uint64, double, text, date,
   datetime (Go: int, uint, double, text, date, datetime);
4. blank nodes by key, last.

So equal weights give the smallest name, in any insertion order. C++ has `tie_break_less`; Go had
`compareObjects` and `tieEqual` (`expr_operator_math_minmax.go` at `go-engine-final`).
- **Known limits.** A NaN, an infinity, or two values that do not compare are not a tie, and keep the
  first met, which is order-dependent. An entity named by a UUID still orders differently
  from run to run.
- **`max_of` and `min_of`** return the winner's value, so they move only between equal values of
  different types: in the direct form, 5 and 5.0 give the int every time.

## Lookups name their table — 2026-10-22

Go jetstore#2330.

Go's lookup subjects were `jets:lookup:<key>`, with no table name. So two tables looked up by one
key shared a subject, and the second lookup read the first one's cached row. In `jets_ws` the
diagnosis and procedure description lookups crossed this way. They are now C++'s names:
`jets:<T>:<key>` for `lookup`, `multi_lookup` and `lookup_rand`, and `jets:rand:<T>:<n>` for
`multi_lookup_rand`, each cached as `(<T> jets:lookup_row subject)` (Go's `LookupTableSqlite3.lookup`,
`lookup_table_sqlite3.go` at `go-engine-final`).
- **A `multi_lookup` miss** returns null and writes nothing, as it did on both, so a rule testing a
  miss with `(?x p null)` works after it.
- **An integer key**, signed or unsigned, was converted to text instead of panicking on Go. A
  null key gave no result on Go; C++ throws. *(Since 2026-10-23 a null key gives null on C++:
  see *Four operations that failed the session give null*, above.)*
- **`graphdump`** maps the current cache form to the old Go name, so dumps made before and after
  compare equal.

## Text read as a bool: one specification on both engines — 2026-10-11

**Until 2026-10-11 the two engines read a string as a bool the opposite way round.** C++
(`rdf::to_bool`) took any text but a few spellings of false as true; Go (`rdf.ParseBool` for
literals, `Node.Bool` for a filter) took any text but a few spellings of true as false, and
`Node.Bool` called `"false"` true. Rule configuration read the first letter, so `tomato` was true.
None of the four workspaces reached the difference on that day: no rule file wrote `bool("…")` or
`bool x = "…";`, and no filter tested a bare variable.

**Now one parser, `rdf::parse_bool` in C++, and `rdf.ParseBool` in Go on the same sets**: trimmed,
in any case, `true, t, yes, y, 1` and `false, f, no, n, 0`; empty is **null**; anything else is an
error. The parser decides nothing about what an error means. Each caller does, and that is the
specification:

| Where | Empty | Not empty and not in the sets |
|---|---|---|
| Rule-file bool literal | null | compile error naming file and line (`checkBoolLiteral`, compilerv2); refused at load by the engine |
| Lookup bool column (packager, `jets/workspace/lookup_tables.go`) | SQL `NULL`, served as rdf null; so is the text `NULL` in any case (`isNullCell`, since 2026-12-10) | compile error naming lookup, CSV row, column and value |
| Lookup integer or double column (packager, `numericLookupCell`), since release 4.1.27 | SQL `NULL`, served as rdf null; so is the text `NULL` in any case (since 2026-12-10) | compile error naming lookup, CSV row, column and value |
| Rule configuration (`ParseRdfNodeValue`) | null | pipeline fails at start |
| Text a rule tests for truth: filter, `and`, `or`, `not` (`and` and `or` since 2026-12-11; until then they read any text that was not empty as true and raised nothing. Since 2026-12-11 the four read every other value alike too: a resource, a blank node, a date and a datetime are true, and `not` of one is 0; see *A filter, `and`, `or` and `not` read every value alike*) | null (`not` gives null); a filter does not pass, and `and` and `or` read it as not true; no exception | `(jets:iState jets:exception "…")` and the expression is null; the rule set carries on and the pipeline reports it under `on_error` |
| `map_record` bool cell | null (an empty cell is never cast) | record-level error under the operator's `on_error` |
| Typed file read (`castToRdfTypeFromTxt`) | null | the read fails, as for a bad date or int: JetStore wrote the file |
| Rules unit test expected bool | null | the check errors |

**An empty integer or double lookup cell stopped the compile until release 4.1.27.** The packager
wrote a numeric cell into its insert unquoted, so an empty one left a bare `,,`, a syntax error, and
any other text reached SQLite as written. It is now `NULL`, as an empty bool cell is, and a value that
is not a number (a word, `NaN`, a hexadecimal or underscored form, `1e5` in an integer column) is a
compile error naming where it is.

**The text `NULL` is null in a number or bool column too, since 2026-12-10**, trimmed and in any
case (`NULL`, `null`, ` Null `), as it always was in a text column and as an empty cell is. Until
then it stopped the compile, in `lookup.db`'s packager and in the reference database's, so a public
file writing `NULL` for a missing value had to declare its number columns as text and convert them
in the rules. Any other word still stops the compile (`NULLS`, `NIL`, `N/A`).

**Three things that were wrong on the way, and are fixed with it.** `bool x = "false";` kept its
quotes, so both engines received `"false"` with the quote characters: true on C++, false on Go.
C++ `not` on any text raised `Invalid arguments for not`, failing the session, even for `"false"`.
And C++ read a SQL `NULL` in an int or double lookup column as `0` where Go served null
(`lookup_sql_helper.cc`), which mattered the moment an empty bool cell became `NULL`.

**The run-time exception is the C++ `substring_of` pattern** (`expr_op_strings.h`), which Go took up
as `ReteSession.RaiseException`: a rule-time error is data in the session, not a failed
`ExecuteRules`, so one bad value in one row does not stop the others.
