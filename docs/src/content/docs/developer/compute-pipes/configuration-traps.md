---
title: "Pipeline configuration traps"
description: "Seven things a pipeline configuration author meets that read one way and run another: how expression constants and selects are read, output channel names, the dates a rule step writes, aggregates over no rows, stage reads by step id, and rule configuration values."
kind: reference
sidebar:
  order: 6
---

**Recorded 2026-12-20, at JetStore 4.1.30.** Each entry below is a behaviour of the code, confirmed in
it, that a workspace author met while writing a reference workspace's pipelines: what the
configuration says, what the run does, the code that does it, and what to write instead. A file named
without a directory is in `jets/compute_pipes/`. Each entry also says whether the workspace IDE's save
check (`ValidateConfigDocument`, `config_document_validator.go`) could warn of it cheaply. None of
these warnings exists yet.

The counts are of the pipeline configurations in six workspaces, 116 files, on 2026-12-20.

## 1. An unquoted value without `$` is a number

A `value` leaf, and each entry of a `static_list`, is read by `parseValue` (`eval_expression.go`), in
this order: `NULL` or `null` is null, `NaN` or `NAN` is not a number, a text in single quotes is that
text, a value containing `$` is resolved against the run's env vars, a value containing `.` is a
double, and anything else is an integer. So:

- **An unquoted word is an error**: `"expr": "ACTIVE"` fails with `expecting an int: ACTIVE`. In a
  filter's `when` the start refuses it and the save does too, naming the filter
  (`validateFilterWhenLiterals`, `filter_when_literals.go`, since JetStore 4.1.29). Anywhere else, in a
  `case` column's `when`, an `eval_expr`, an aggregate's `where` or a step's `when`, it fails when the
  expression is built, at the step's start or on a node, with an error that names neither the step nor
  the column.
- **A code that looks like a number is a number, and that one is silent.** `"expr_list": ["01", "02"]`
  holds the integers 1 and 2. `IN` looks its left side up in that list as it is (`opIn`,
  `eval_operators_other.go`), so a text column holding `"01"` is never in it: the test is false, with
  no error. `==` converts a text operand to a number to compare it with a number (`opEqual`,
  `eval_operators.go`), so `"01" == 1` is true, `"1.0" == 1` is true, and a text that is not a number,
  such as `"A1"`, is an error, which takes the expression's `default` if it has one.

**Write a text constant in single quotes**, `"expr": "'01'"`, `"expr_list": ["'01'", "'02'"]`. A
number compared with a number column is written unquoted, as most of the corpus does (344 comparisons
of a column with an unquoted number).

**Save-time warning: cheap.** `checkExprLiterals` already walks a filter's `when`; walking every
expression of the document would refuse the unquoted word everywhere, because it fails at every start.
A warning for a `static_list` of unquoted numbers compared with a `select` is cheap too, and has no
case in the corpus to flag falsely (0 such lists). The save cannot tell whether the column is text,
because a channel's column types come from the workspace's classes, so it stays a warning.

## 2. A `select` of `$VAR` reads a column in a row expression, and the variable elsewhere

A `select` whose `expr` starts with `$` (`$VAR` or `${VAR}`) means two things, depending on where the
expression is (`BuildExprNodeEvaluator`, `eval_expression.go`):

- **In an expression over a step's rows** (a filter's `when`, a `case` column, an `eval_expr`, an
  aggregate's `where`), the variable's value is **the name of the column to read**. With `$CODE` set
  to `status`, the `select` reads the column `status`. When the variable is not set, `$CODE` is taken
  as a column name itself, which no channel has: the expression fails to build, or, if it has a
  `default`, silently gives the default on every row.
- **In an expression over the run's env vars** (a step's `when` in `conditional_pipes_config`, a
  transformation's `when`, a `conditional_config` `when`, `use_ecs_tasks_when`,
  `use_python_node_when`, and `addl_env`), the `select` reads the variable's value.

**To use a variable's value in a row expression, write a `value`**: `{"type": "value", "expr":
"${VAR}"}` is the variable's value, with its type when it is not a text (`parseValue`).

**Save-time warning: cheap.** Where an expression sits in the document says which of the two it is, so
a walk can warn of every `select` of `$` in a row expression. The corpus has none today (0 in row
expressions; 312 in env expressions, which are correct), so the warning would flag no current
configuration, and a configuration that means it can ignore it.

## 3. An output channel's name and its `channel_spec_name`

One rule, and the case that used to point the other way.

- **A channel that is not `sql` must have a `name` that differs from its `channel_spec_name`.** The
  step's start refuses one that does not, or one with no name: `output_channel.name '…' must not be
  empty or same as output_channel.channel_spec_name '…'` (`validateOutputChConfig`,
  `actions_start_common.go`). Name it for what it carries in this step, such as
  `Totals.partial` for spec `Totals`. The save does not check it (0 such channels in the
  corpus).
- **A `sql` channel has no name of its own: it is named by its `output_table_key`**, and takes its
  spec from that output table's `channel_spec_name` (`validateOutputChConfig`). Since JetStore 4.1.31
  the table's writer drains the channel named by the table's `key` (`outputTableChannel`,
  `output_table_channel.go`), so the key and the spec name may differ, and two tables may share one
  channel spec. **At JetStore 4.1.30 and before, a table whose `key` differs from its
  `channel_spec_name` hangs its step**: the writer read the channel named by the spec, which nothing
  writes, while the transformation sent its rows on the channel named by the key, which nothing read.
  On those versions give an output table a `key` equal to its `channel_spec_name`, as every output
  table in the corpus that a step writes does.

**Save-time warning: cheap**, for the first rule: it reads only the document. A channel name made of
env vars would be compared before substitution, as the start's other document checks are. The `sql`
case needs no warning since 4.1.31.

## 4. A rule step writes a date without leading zeros

A jetrules step (the native engine; the Go engine is retired) gives each date property it extracts as the text
`year-month-day` with no leading zeros, `2024-11-6`: the engine's value is read with no column type
(`RdfNodeNative.Value`, `jetrules_native_adaptor/jetrules_native_func.go`), which formats a date as
`%d-%d-%d` (`Resource.AsInterface`, `jets/bridge/bridge.go`), and the text is written to the stage as
it is (`encodeRdfTypeToTxt`, `jetrules_rdf.go`). A date that a step other than a rule step writes is
`2024-11-06`. A datetime is the engine's ISO text (`Resource.GetDatetimeIsoString`).

Read back as a date the text is the right date: a cast to `date` parses it (`CastToRdfType`), and so
does PostgreSQL. **As text, it does not sort as a date**: `2024-11-6` is greater than `2024-11-10`, so
a `max`, `min`, `<` or `>` over the column compares the wrong way. **Give the comparison or the
aggregate `"as_rdf_type": "date"`**, on the `select` or on the column transformation, so the values
are compared as dates. A regular expression over the text must allow one or two digits, as in
`^[0-9]{4}-[0-9]{1,2}`.

**Save-time warning: not cheap.** It is a property of the values a run produces, not of the
document: which columns are dates is in the workspace's classes. Writing the date with its zeros would
remove the trap and changes what deployed pipelines write to the stage, so it is a change to schedule
rather than a warning.

## 5. An aggregate over no rows writes a row of nulls

An `aggregate` sends its one row when its input ends, whether or not it read a row
(`AggregateTransformationPipe.Done`, `pipe_transformation_aggregate.go`). A `count` starts as null and
becomes a number at its first counted row (`countColumnEval.Update`, `column_evaluators_aggregate.go`),
and so do a `sum`, a `min`, a `max` and an `avrg`; a value column is null when no row set it. A
`distinct_count` is the exception: it is 0 (`distinctCountColumnEval.Done`). So:

- **A node that read no record writes one row**, every column null, its counts included. Each node
  runs the step on its own partition, so a step whose input is spread over more nodes than it has
  records writes such rows.
- **A count of nothing is null, not 0**: a `count` whose `where` matched no row is null, beside the
  counts of the same row that did match.

**Drop the empty row with a filter** after the aggregate, on a count that every read row increments,
`{"lhs": {"type": "select", "expr": "rows"}, "op": "IS NOT", "rhs": {"type": "value", "expr":
"NULL"}}`, and read a null count as 0 where the row is used.

**Save-time warning: not useful.** Whether a node reads nothing is decided by the run's data, and the
corpus has 1,375 aggregates: a warning on each would be read by nobody.

## 6. A stage read by step id does not check the file's header

A stage file is csv read by position: its header line records the columns it was written with, and
the reader gives the values the columns of its own channel spec. A read through `file_key` compares
each file's header with those columns and refuses a file that disagrees
(`stageColumnsToCheck`, `checkStageFileColumns`, `stage_columns_check.go`;
see [Reading a stage folder](/docs/developer/compute-pipes/notes/stage-session-reads/)). **A read by
`read_step_id` is not checked**, because the same run wrote the file. When the reading channel's spec
lists the columns in another order, or lists more or fewer than the writing channel's spec, the values
are read into the wrong columns, and a text value in a text column passes unnoticed.

**Read a stage with the spec it was written with**, or keep the two specs' column lists identical.

**Save-time warning: cheap where the specs list their columns.** The start already follows
`write_step_id` to `read_step_id` across the document's steps (`validateOriginalHeadersStagePath`,
`actions_start_common.go`), and comparing the writer's and the reader's columns is the same walk. A
spec with `class_name` takes its columns from the workspace's class at the start, so for those the
check belongs in the start rather than the save. The corpus has 463 reads by step id.

## 7. A bare string in a rule configuration is text

Each value of a rule configuration (`rule_config` in a jetrules step's `jetrules_config`, and the
`rule_config_json` of `jetsapi.rule_configv2` and of the pipeline's configuration) is asserted as a
triple (`AssertRuleConfiguration`, `jetrules_utils.go`). **A bare string is asserted as a text
literal** (`ExtractRdfNodeInfoJson`). So `"rdf:type": "ex:RunConfig"` asserts the text
`ex:RunConfig`, which no rule on the class matches: the rules do not fire, and nothing reports it.
A JSON number or boolean is refused.

**Write a resource, or any value that is not text, in the typed form**:
`"rdf:type": {"value": "ex:RunConfig", "type": "resource"}`, or `{"value": "3", "type": "int"}`
(`ParseRdfNodeValue`, `jetrules_interface.go`, lists the types). The same holds in a rules unit test's
rule configuration, which goes through the same function (`jets/rulestest/harness/run.go`).

**Save-time warning: cheap** for the `rule_config` of a `.pc.json`: a bare string under `rdf:type` is
never meant, and the corpus has none (0; the two values of the corpus written so are text by design).
The tables are not workspace files the save sees.
