---
title: "Pipeline configuration traps"
description: "Seven things a pipeline configuration author meets that read one way and run another: how expression constants and selects are read, output channel names, the dates a rule step wrote, aggregates over no rows, stage reads by step id, and rule configuration values."
kind: reference
sidebar:
  order: 6
---

**Recorded 2026-12-20, at JetStore 4.1.30.** Each entry below is a behaviour of the code, confirmed in
it, that a workspace author met while writing a reference workspace's pipelines: what the
configuration says, what the run does, the code that does it, and what to write instead. A file named
without a directory is in `jets/compute_pipes/`. Each entry also says whether the workspace IDE's save
check (`ValidateConfigDocument`, `config_document_validator.go`) warns of it. **Since JetStore 4.1.31
it warns of traps 1, 2, 3, 6 and 7** (`configTrapFindings`, `config_document_traps.go`). Each is a
warning, shown in the editor with its JSON Pointer, and never refuses the save: the step may be one
whose `when` is never true, and the save cannot see what a run supplies, its env or the workspace's
classes. Trap 4 is removed since 4.1.31, and trap 5 depends on the values a run produces, so the save cannot warn of it,
but for two aggregates writing one column, which it warns of since 4.1.31.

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

**Save-time warning: yes, two of them, since 4.1.31.**

- `cpipes_config_unquoted_literal`: a `value` leaf or a `static_list` entry that does not parse, in
  any expression of the document other than a filter's `when`, which the save refuses instead. A
  value naming an env var (`$`) is not read, because the run resolves it.
- `cpipes_config_unquoted_number_list`: a `static_list` holding unquoted numbers that `IN` or
  `IN_NO_CASE` compares with a `select`, in an expression over a step's rows. A list compared with an
  env var, in a step's `when` for instance, is not warned of: `nbr_partitions` is a number.

The save cannot tell whether the column is text, because a channel's column types come from the
workspace's classes, so the second stays a warning. Neither fires on the corpus (0 unparsed literals
outside filters; 0 of the 56 `static_list` comparisons hold an unquoted number).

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

**Save-time warning: yes, since 4.1.31** (`cpipes_config_select_env_var`). Where an expression sits in
the document says which of the two it is (`envExpressionFields`): the env expressions are those listed
above, and every other expression is over a step's rows. The save warns of every `select` of `$` in a
row expression. The corpus has none (0 in row expressions; 312 in env expressions, which are correct
and are not warned of), and a configuration that means it can ignore the warning.

## 3. An output channel's name and its `channel_spec_name`

One rule, and the case that used to point the other way.

- **A channel that is not `sql` must have a `name` that differs from its `channel_spec_name`.** The
  step's start refuses one that does not, or one with no name: `output_channel.name '…' must not be
  empty or same as output_channel.channel_spec_name '…'` (`validateOutputChConfig`,
  `actions_start_common.go`). Name it for what it carries in this step, such as
  `Totals.partial` for spec `Totals`. The save does not check it (0 such channels in the
  corpus).
- **A `sql` channel has no name of its own: it is named by its `output_table_key`**, and takes its
  spec from that output table's `channel_spec_name` (`validateOutputChConfig`). A jetrules step's
  `jetrules_config.output_channels` may hold `sql` entries too, as may an `anonymize` step's
  `keys_output_channel`, a `clustering` step's `correlation_output_channel` and a site operator's
  `site_config.output_channels`. **At JetStore 4.1.30 and before, a jetrules `sql` entry must carry
  a `name` anyway** (`jetrules operator output channel N has no name`), which is then replaced, and
  **a site operator's `sql` channel is not renamed**, so its `name` must be its `output_table_key` or
  the table's writer fails, naming the key. Since 4.1.31 both are named after the key like the
  others, and an entry with neither name nor key is refused: a `sql` one for its key
  (`must provide output_table_key`), one of another type for its name. **At JetStore 4.1.30
  and before, a table only such an entry names has no writer**: the step's start kept only the tables
  an `output_channel` names (`SelectActiveOutputTable`, `actions_start_common.go`), so the channel
  was written and nothing drained it. Since 4.1.31 those tables are kept too. Since JetStore 4.1.31
  the table's writer drains the channel named by the table's `key` (`outputTableChannel`,
  `output_table_channel.go`), so the key and the spec name may differ, and two tables may share one
  channel spec. **At JetStore 4.1.30 and before, a table whose `key` differs from its
  `channel_spec_name` hangs its step**: the writer read the channel named by the spec, which nothing
  writes, while the transformation sent its rows on the channel named by the key, which nothing read.
  On those versions give an output table a `key` equal to its `channel_spec_name`, as every output
  table in the corpus that a step writes does.

**Save-time warning: yes, since 4.1.31**, for the first rule (`cpipes_config_output_channel_name`): the
channels the start checks, an apply's `output_channel` (not a jetrules step's, which its
`output_channels` replace), the jetrules, `anonymize` and `clustering` further channels and an
authored error channel, as written and with each `conditional_config` entry merged in. It warns too
of a site operator's declared channel with no name and not of type `sql`, which the step's build
refuses on a node. A
channel name made of env vars is compared before substitution, as the start's other document checks
are. The corpus has none of either (0 of 2,869 channels). The `sql` case needs no warning since
4.1.31.

## 4. A rule step wrote a date without leading zeros (before JetStore 4.1.31)

Until JetStore 4.1.31 a jetrules step (the native engine; the Go engine is retired) gave each date
property it extracts as the text `year-month-day` with no leading zeros, `2024-11-6`: the engine's
value is read with no column type (`RdfNodeNative.Value`, `jetrules_native_adaptor/jetrules_native_func.go`),
which formatted a date as `%d-%d-%d` (`Resource.AsInterface`, `jets/bridge/bridge.go`), and the text
is written to the stage as it is (`encodeRdfTypeToTxt`, `jetrules_rdf.go`). **Since 4.1.31 it writes
`2024-11-06`**, as every other step does, so the text sorts as a date and a cell holding several dates
is in date order. A datetime is the engine's ISO text (`Resource.GetDatetimeIsoString`).

Read back as a date, either form is the right date: a cast to `date` parses it (`CastToRdfType`), and
so does PostgreSQL. A comparison or an aggregate over a stage written before 4.1.31 still needs
`"as_rdf_type": "date"`, on the `select` or on the column transformation, because `2024-11-6` is
greater than `2024-11-10` as text. A regular expression that allows one or two digits,
`^[0-9]{4}-[0-9]{1,2}`, matches both forms.

**Save-time warning: none needed.** The trap is removed at its source.

## 5. An aggregate over no rows writes a row of nulls

An `aggregate` sends its one row when its input ends, whether or not it read a row
(`AggregateTransformationPipe.Done`, `pipe_transformation_aggregate.go`). A `count` is 0 from the
first row it reads, counted or not (`countColumnEval.Update`, `column_evaluators_aggregate.go`), as a
`distinct_count` is (`distinctCountColumnEval.Done`). A `sum`, a `min`, a `max` and an `avrg` start as
null and become a number at their first counted row, and a value column is null when no row set it.
So:

- **A node that read no record writes one row**, every column null, its `count`s included: a `count`
  of a node that read nothing is still null, which is what lets the filter below drop that row. Each
  node runs the step on its own partition, so a step whose input is spread over more nodes than it has
  records writes such rows.
- **A count of nothing is 0**: a `count` whose `where` matched no row, or whose column was always
  null, is 0 since JetStore 4.1.31. Before then it was null, beside the counts of the same row that
  did match.
- **A count in a branch of a `case` column is the same**: 0 once the aggregate has read a row, whether
  or not a row took the branch (`caseExprEvaluator.rowRead`, `column_evaluators_case_expr.go`), and a
  `distinct_count` there writes its count (`caseExprEvaluator.Done`). Before JetStore 4.1.31 the
  `count` was null and the `distinct_count` wrote the values it held, not their count.
- **Across the branches of a `case`, a `count` or a `distinct_count` shares its column only with its
  own kind.** Each keeps its own kind of value in the column while the rows are read, an int64 or the
  set of values seen, and reads it back as that kind. Another kind of column writing there (a
  `distinct_count` beside a `count`, a `sum`, a `min`, a `max`, a `value`) stopped the pipeline with
  a panic at the next row the count's branch took, or mixed its value with the count's; beside a
  `count`, an `avrg` ignored every value, the count's 0 being one it cannot average with. The start
  refuses such a `case`, naming the column and the two kinds, and the save with it (`validateCaseColumnKinds`, `case_column_kinds.go`, finding
  `cpipes_config_case_column_kind`). The other aggregates and the columns that are not aggregates
  may share a column across the branches: a value one cannot combine with is ignored and logged.
  The corpus puts no aggregate in a `case` (2026-12-20).
- **Two columns of one transformation writing one output column are refused on the same terms.**
  Outside a `case` both write the column on every row, so a `count` and a `sum` both named `n` stop
  the pipeline by the second row, in either order, and a `count` followed by an `avrg`, or a
  `distinct_count` followed by a `sum` or a `min`, leaves the count and drops the other column's
  values. The start and the save refuse such a pair, naming the two columns by their place in the
  list (`columns[3] and columns[5]`), the output column and the two kinds (`checkColumnListKinds`,
  `case_column_kinds.go`, same finding). The columns of a `map_reduce`'s `apply_map`, and those of
  its `apply_reduce`, are lists of their own; a `case` column counts as writing what its branches
  write, and a `map_reduce` what its `apply_reduce` writes. The builder of a `case` column
  (`BuildCaseExprTCEvaluator`, `column_evaluators_case_expr.go`), for a configuration that reaches a
  node without the start's check, refuses a `count` beside another kind across the branches, and
  since JetStore 4.1.31 reads a branch's `map_reduce` as writing what its `apply_reduce` writes too
  (`checkCaseKinds`, `case_column_kinds.go`). Before then it read it as writing its own name, so a
  `map_reduce` reducing with a `count` in one branch and a `sum` of the same column in another was
  built, and stopped the node with a panic.
- **The other pairs are not refused, and only some of them mean something.** A later column writes
  over an earlier one, and a `lookup` writes only when it finds a row, so a `select` followed by a
  `lookup` is a default the lookup replaces. A `map_record` without `new_record` writes into the row it
  reads, so several `map` columns of one name apply their cleansing functions in turn: the corpus
  strips a phone number's `-`, `(` and `)` with three. **Two aggregates on one column outside a `case`
  never mean anything**: they add into one value, so two `count`s count each row twice, a `sum` and a
  `min` give neither. Measured 2026-12-20 in 116 configurations: 9 output columns are written by two
  columns of one list or more, 8 by `map`s chained that way and 1 by two identical `count`s; none by
  a refused pair.

**Save-time warning, for two aggregates on one column, since JetStore 4.1.31.** The save warns of two
aggregate columns (`count`, `distinct_count`, `sum`, `min`, `max`, `avrg`) of one list writing one
output column with kinds the start does not refuse: two `count`s, two `distinct_count`s, or any two of
`sum`, `min`, `max` and `avrg` (`aggregateColumnSharingFindings`, `case_column_kinds.go`, finding
`cpipes_config_aggregate_shared_column`). The warning is at the second column's JSON Pointer and names
the columns by their place in the list, the output column and the kinds:

```
/pipes_config/0/apply/0/columns/5: columns[2] and columns[5] write column 'rows_without_key',
each with a count: two aggregates of one list add into one value, so two counts count each row twice
and a sum and a min give neither; give each its own column
```

The lists are those the refusal reads, a transformation's columns, a `conditional_config`'s `then`, a
`map_reduce`'s `apply_map` and `apply_reduce`, and also each branch of a `case`, whose columns write
on the same rows. The branches of one `case` are not one list: each writes on the rows it takes, so a
`sum` in one branch and a `sum` in the other are a sum over both, and are not warned of. A pair the
start refuses is left to that error, and columns that are not aggregates, chained `map`s or a `select`
then a `lookup`, are not warned of. **The start says nothing of it**: a pipeline that runs, runs
unchanged. It fires once in the 116 configurations, on the two identical `count`s (2026-12-20).

**Drop the empty row with a filter** after the aggregate, on a count that every read row increments,
`{"lhs": {"type": "select", "expr": "rows"}, "op": "IS NOT", "rhs": {"type": "value", "expr":
"NULL"}}`. Reading a null count as 0 is now needed only for that empty row.

**Save-time warning for the empty row: not useful.** Whether a node reads nothing is decided by the
run's data, and the corpus has 1,375 aggregates: a warning on each would be read by nobody.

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

**Save-time warning: yes, since 4.1.31, where both specs list their columns**
(`cpipes_config_stage_read_columns`). The save follows each `read_step_id`, of a main input or a merge
channel, to the stage output channels whose `write_step_id` it is, and compares the reading channel's
spec with each writer's, naming the first column that differs. A spec with `class_name`,
`same_columns_as_input` or `has_dynamic_columns` takes its columns from elsewhere at the start, and a
writer with `use_original_headers` writes the file's own, so those are not compared: for them the
check belongs in the start rather than the save. The corpus has 460 reads by step id, 111 of them
between two specs that list their columns, and all 111 agree.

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

**Save-time warning: yes, since 4.1.31**, for the `rule_config` of a `.pc.json`
(`cpipes_config_rule_config_type`): a bare string under `rdf:type` is never meant. The corpus has none
(its one `rdf:type` is typed; the two bare strings of the corpus are text by design, under other
properties, and are not warned of). The tables are not workspace files the save sees.
