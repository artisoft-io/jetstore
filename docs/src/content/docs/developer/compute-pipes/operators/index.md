---
title: "Operators"
description: "Every operator type a pipeline configuration can name, one line each, with its configuration section and its own pages where it has them."
kind: overview
sidebar:
  label: "Overview"
  order: 0
---

An operator is one entry of a step's `apply` list: it reads records from its input channel and writes
them to its output channel. Its `type` names which operator it is. Every operator's fields are in the
generated [pipeline configuration reference](/docs/developer/reference/generated/pipeline-configuration/#transformationspec);
this page lists the types, and the pages below it cover the operators whose behaviour needs more than a
field list.

File names without a directory are in `jets/compute_pipes/`.

## The operator types

A configuration can name 22 types: the variants of `TransformationSpec` (`pipes_model.go`) in the
contract matrix, `tools/cpipes_contract/matrix/types.csv`. Nineteen are built-in operators that
`BuildPipeTransformationEvaluator` (`pipes_runtime_model.go`) dispatches on; `infer` is rewritten into
one of them before the pipeline is built; and two rows, `~override` and `~site`, are not types at all
but describe what an entry means when its `type` is absent or unknown (see
[below](#the-override-and-site-rows)). Each type below links its section of the configuration
reference.

### Map, filter and order records

| Type | What it does |
|---|---|
| [`map_record`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecmaprecord) | Maps each input record onto the output channel's columns through its column transformations, optionally driven by a file-mapping table (`pipe_transformation_map_record.go`). With `map_record_config.calculate_span_of` naming an output column by its canonical name, such as a date of service, it also records the run's *input span*: the days from the earliest to the latest date it mapped into that column, over every node, shown on the Home screen's Pipelines Status tab (`input_span.go`). It also records the dates' *core span*, from the nearest-rank 1st percentile date to the 99th, shown beside it. With `map_record_config.retain_window`, `{"column": …, "days_before_file_date": n, "days_after_file_date": m}`, it keeps only the records whose column is dated from the file date (`$DATE_FILE_KEY`, from the file key) less *n* days to the file date plus *m* days, bounds included, and drops the rest: those with no date in the column, those before the window and those after it, counted by reason on each node and shown as the run's *Dropped Count* (`retain_window.go`). Each day count is an integer or a string taking env vars, such as `"${RETAIN_WINDOW_DAYS}"`; `days_after_file_date` defaults to 0. The spans are measured before the window decides, on the records as delivered. A step naming a span or window column its output channel does not have is refused when the pipeline is built, as is a window whose day count is not a non-negative integer once substituted, or a run with no `$DATE_FILE_KEY`. So is a step with `new_record` whose window column nothing fills: no mapping row for it names an input column, a cleansing function or a default, and no column transformation of the step writes it. Every record would be dropped as having no date, and the run would complete with nothing kept. Until JetStore 4.1.27 such a step ran, and dropped every record. With `map_record_config.file_mapping_table_name`, the start of the step reads the mapping's target columns (`data_property` in `jetsapi.process_mapping`) and refuses the step when any is not a column of the output channel, naming every such column, sorted (`map_record_targets_check.go`). A channel with `class_name` has the class's properties and the `columns` it lists, so a mapped property the class does not have, such as a `tmp:` property, must be listed in `columns`. Before, the step's nodes failed on the first such column, one column per run. A channel with `same_columns_as_input` or `has_dynamic_columns` is left to the nodes. |
| [`filter`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecfilter) | Keeps the records for which its `filter_config.when` expression is true, drops rows without the input channel's number of columns when `row_length_strict` is set, and caps the records kept at `max_output_records` (`pipe_transformation_filter.go`). A `value` or `static_list` in its `when` that names no env var is read as a quoted text (`'ACTIVE'`), `NULL`, `NaN`, a number with a `.` as a double, or else an integer, so an unquoted word is refused: since JetStore 4.1.29 the pipeline does not start and the workspace IDE refuses to save the configuration, naming the filter's output channel and the column compared with (`validateFilterWhenLiterals`, `filter_when_literals.go`). Until then the save accepted it and the run failed when the filter was built, with an error (`expecting an int`) naming neither. |
| [`distinct`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecdistinct) | Keeps one record per value of the composite key `distinct_config.distinct_on`, the input channel's columns it names, in any order and wherever they sit in the record (`pipe_transformation_distinct.go`). It keeps the **first** record it receives for each key and sends it on unchanged as it arrives; a later record with the same key is dropped, as is a record that does not have the input channel's number of columns. The key is **exact**, not a hash: two records share it only when every named column holds the same value in both, so `("ab", "c")` and `("a", "bc")` are two keys, and a null is its own value, neither the empty string nor the text `<nil>`. A value that is not a string is compared by its text, so the string `"1"` and the number 1 are one key. A `distinct_on` that names no column is refused, naming the step: the pipeline does not start, and the workspace IDE refuses to save the configuration. A `conditional_config` override may supply it, and is refused itself when it would leave the step with none. Until JetStore 4.1.24 an empty `distinct_on` was accepted, gave every record one key, and kept only the first. The keys seen are held in memory, one set per instance of the operator: each node builds its own, and under a `splitter` each partition does, so a key is unique across nodes or partitions only when the input is partitioned on it. Until JetStore 4.1.24 the key was read from the record's first *n* columns, *n* being the number of columns named, rather than from the named ones, and its values were joined without a separator; so a `distinct_on` that was not the channel's first *n* columns deduplicated on the wrong columns. |
| [`sort`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecsort) | Sorts the input records in memory on a composite key or a domain key, and sends them on in that order (`pipe_transformation_sort.go`). |
| [`aggregate`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecaggregate) | Reduces all its input records to one output record, with aggregate column functions such as `sum`, `count` and `max` (`pipe_transformation_aggregate.go`). |

#### A retain window per feed

The window's length is a pipeline parameter like any other, so one pipeline can default it and a feed can
override it, with no mechanism of the window's own. The pipeline configuration names an env var for the
day count and defaults it with a `context` entry of type `default_value`:

```json
"context": [{"type": "default_value", "key": "${RETAIN_WINDOW_DAYS}", "expr": "180"}],
...
"map_record_config": {"retain_window": {"column": "service_date", "days_before_file_date": "${RETAIN_WINDOW_DAYS}"}}
```

A feed that needs another length sets the same key in the `env` of its source configuration's
`schema_provider_json`, for example `{"env": {"${RETAIN_WINDOW_DAYS}": "270"}}`. When a run starts, that
env is merged into the main input's env, and the context entries are applied after it; `default_value`
fills a key only when it is still unset, so the feed's value wins and every other feed gets the default
(see [context and buckets](/docs/developer/compute-pipes/notes/context-and-buckets/)). A feed declared
cumulative is the usual case: each delivery restates its history and the run reads the latest delivery
only, so it needs a longer window than an incremental feed. The value is read when the pipeline is
built, so a feed's override that is not a non-negative integer stops the run at its start.

### Bundle records

| Type | What it does |
|---|---|
| [`group_by`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecgroupby) | Groups consecutive input records into bundles, by a composite key, a domain key or a fixed count; each output record is one bundle (`pipe_transformation_group_by.go`). A `splitter` may not read its output (see [below](#merge-channels-splitters-and-bundles)). |
| [`merge`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecmerge) | Merges records from several input channels, all sorted in the same order, into bundles on a grouping key (`pipe_transformation_merge.go`). Its other input channels are the `merge_channels` of the step's first pipe, which may be used only on a step after the sharding step, and not when that pipe is a `splitter`; a `splitter` may not read its output either (see [below](#merge-channels-splitters-and-bundles)). |

#### Merge channels, splitters and bundles

A step's merge channels are read from its first pipe's `input_channel.merge_channels`, by that pipe's
operators: `merge`, and `jetrules`, which asserts their classes. Three placements are not defined, and the
start refuses them, naming the step and the channel; the workspace IDE refuses to save the configuration
too (`validateMergeChannelPlacement`, `merge_channel_placement.go`):

- **A merge channel on any pipe but the first.** Every reader of merge channels, from the listing of their
  files to the `merge` and `jetrules` operators, reads the first pipe's, so one on a later pipe would be
  read by nothing, and a `merge` in that pipe would merge only the first pipe's merge channels. The
  refusal names the pipe too. Put the merge channels and the `merge` in the first pipe.
- **A merge channel on the sharding step.** The sharding step cuts its main input into shards by size,
  not by key, so no node holds every row of a key, and a merge channel's files cut the same way would
  not meet the main input rows of their keys. A step after the sharding step reads each merge channel
  by the same partition as its main input, which the step before wrote by key: merge there. The check
  reads no `when`, so a step that only steps with a `when` precede counts as the sharding step, since it
  is the one that runs when none of those holds; so does the first step of `reducing_pipes_config`.
- **A merge channel on a step whose first pipe is a `splitter`.** A splitter builds its operators once
  per split value, while the node reads each merge channel into one channel, so each split's `merge`
  would take some of the merge channel's rows and none would see them all. Merge in a `fan_out`, and
  split its output in a later pipe.

A merge channel on a `fan_out` first pipe, with a `splitter` on a later pipe of the same step reading
another channel, such as the rules' output, is valid: that splitter never reads the merge channels.

A `splitter` may not read **grouped rows**: a channel whose records are bundles, declared by
`input_channel.has_grouped_rows`, or written by a `group_by` or `merge` operator of the step, a
`conditional_config` override included (`validateSplitterInputs`, same file). A splitter reads each
record as one row, so on a bundle its column or `shard_on` key is taken by position among the bundle's
rows, and the split is not by any value of the rows. Split the rows before they are grouped.

All four were accepted until release 4.1.26; a merge channel on a later pipe was ignored.

A `splitter` of `splitter_config.type` `ext_count` cuts each split value's rows into partitions of
`partition_row_count` rows, and each partition's operators read their rows as the first partition's do,
with the input channel's domain keys: a `group_by` or `sort` on a domain key works in every partition.
Until release 4.1.26 the partitions after the first read their rows without the domain keys: an
operator on a domain key failed to build in them, and a `hash` computing a domain key ignored the
domain keys' hashing override (`jets:hashing_override`) there (`splitInputChannel`, `pipe_executor_splitter.go`).

### Run rules

| Type | What it does |
|---|---|
| [`jetrules`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecjetrules) | Runs each input record or bundle as a rule session on a pool of workers, and extracts the output records from the session by type, one output channel per type; it has no single `output_channel` (`pipe_transformation_jetrules.go`). Its `jetrules_config.process_name`, once the run's variables are substituted, names a rule sequence of the workspace or a rule set (a main rule file), as `workspace_control.json` lists them, the rule sequence taken first. The start refuses a step whose name is neither, or that has none, naming the process, the step and the value: the pipeline does not start. Until release 4.1.26 the start accepted it and every node of the step failed. A name holding a variable the start does not have, or any variable when the document has an `addl_env`, is left to the run. |

### Profile and protect data

| Type | What it does |
|---|---|
| [`analyze`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecanalyze) | Profiles every column of the input and emits one record per column: total, null and distinct counts, lengths, and with its parse functions the minimum and maximum as dates, numbers or text (`pipe_transformation_analyze.go`). |
| [`high_freq`](/docs/developer/reference/generated/pipeline-configuration/#transformationspechighfreq) | Emits, for each selected column, the values in its top percentile by frequency (`pipe_transformation_high_freq.go`). |
| [`anonymize`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecanonymize) | Anonymises or de-identifies the columns an analysis lookup classifies as sensitive; in `anonymization` mode it can also emit the mapping from original to anonymised keys (`pipe_transformation_anonymize.go`). |
| [`shuffling`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecshuffling) | Builds a sample of synthetic records by shuffling values column by column, from a capped input sample and the columns a lookup retains (`pipe_transformation_shuffling.go`). |
| [`clustering`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecclustering) | Computes the correlation between sets of columns that a lookup table classifies; kept for future use, and not used by a production configuration today (`pipe_transformation_clustering.go`). |

### Call a model, render text

| Type | What it does |
|---|---|
| [`infer`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecinfer) | Calls an inference server once per record and adds values from the response to the record, on whichever backend the deployment names; `ResolveInferBackend` (`resolve_infer_backend.go`) rewrites it into an `ollama` or `vllm` step before the pipeline is built. See [the inference operators](/docs/developer/compute-pipes/operators/infer/). |
| [`ollama`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecollama) | The ollama backend of `infer`, also named directly: one generate or chat call per record, values extracted from the response (`pipe_transformation_ollama.go`). See [the ollama backend](/docs/developer/compute-pipes/operators/infer-ollama/). |
| [`vllm`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecvllm) | The vLLM backend of `infer`, also named directly: one call per record to a vLLM server's OpenAI-compatible API (`pipe_transformation_vllm.go`). See [the vLLM backend](/docs/developer/compute-pipes/operators/infer-vllm/). |
| [`embed`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecembed) | Calls the infer server's embeddings endpoint once per record and puts the vector on the record, through the same plumbing as `ollama` (`pipe_transformation_embed.go`). |
| [`render`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecrender) | Renders one text template per record over a serialised entity and adds the text to the record (`pipe_transformation_render.go`). See [the render operator](/docs/developer/compute-pipes/operators/render/). |

### Summarise a delivery

| Type | What it does |
|---|---|
| [`claim_set_summary`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecclaimsetsummary) | Computes the delivery's claim-set summary row, the row the feed detection's claim-set checks judge from, from the records rather than from the claim-set table, in two steps: `partial` on every node of a step sharded by member emits one partial record per node, and `merge` on one node of a later step adds them and writes the row; the columns are the feed profile's (`pipe_transformation_claim_set_summary.go`). See [the claim_set_summary operator](/docs/developer/compute-pipes/operators/claim-set-summary/). |

### Write partitions

| Type | What it does |
|---|---|
| [`partition_writer`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecpartitionwriter) | Writes the records of its input channel to partition files in the stage area, as CSV, Parquet or fixed-width, and records each partition it wrote (`pipe_transformation_partition_writer.go`). A stage file in `csv` format has its channel spec's columns as its header line, and a later read takes the header's length as every row's; since JetStore 4.1.29 a record shorter than the spec is written padded with empty values, which read as null (`stageCsvRowLength`, `s3_device_writter.go`). Until then it was written at its own length, and the next read of the file failed with `wrong number of fields`. A headerless stage file and an output file are written at each record's length. |

## The ~override and ~site rows

The contract matrix needs a row for every shape an `apply` entry can take, and two shapes have no
`type` value of their own. Their tokens start with `~` so that they cannot be mistaken for one.

- **[`~override`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecoverride)**
  is an entry with no `type`, and it is meaningful only as the `then` of a
  [`conditional_config`](/docs/developer/reference/generated/pipeline-configuration/#conditionaltransformationspec)
  item. When that item's `when` is true, `ApplyAllConditionalTransformationSpec`
  (`actions_start_common.go`) applies it to the operator that holds it: a `then` with no `type` is
  merged field by field into the host operator by `MergeTransformationSpec`, while a `then` with a
  `type` replaces the host altogether. No production configuration uses it today.
- **[`~site`](/docs/developer/reference/generated/pipeline-configuration/#transformationspecsite)** is an
  entry whose `type` names none of the built-in operators. `BuildPipeTransformationEvaluator` tries the
  built-in types first, then, in its `default` branch, looks the type up in the site operator registry
  (`buildSiteOperator`, `site_operators.go`): an operator a deployment registers with `WithOperators`
  rather than one JetStore ships. A type that is neither built in nor registered fails with *unknown
  TransformationSpec type*. A site operator registered under a built-in type, or under `infer`, is ignored with a warning: the built-in wins. See
  [where a site operator runs](/docs/developer/compute-pipes/notes/site-operators/).

## Pages in this section

| Page | Kind | Covers |
|---|---|---|
| [The render operator](/docs/developer/compute-pipes/operators/render/) | reference | A configured text template over a serialised entity: configuration, notation, failure model |
| [The claim_set_summary operator](/docs/developer/compute-pipes/operators/claim-set-summary/) | reference | A delivery's claim-set summary computed in the pipeline on many nodes: its preconditions, the two-step layout, the partial record, the merge's check, and when it writes nothing |
| [How the render operator is designed](/docs/developer/compute-pipes/operators/render-design/) | explanation | Why its input is a column, the worked example that ships, and the measurement it exists because of |
| [The inference operators](/docs/developer/compute-pipes/operators/infer/) | reference | The `infer` type and backend selection, and the plumbing `ollama`, `vllm` and `embed` share |
| [What the inference measurements showed](/docs/developer/compute-pipes/operators/infer-measurements/) | explanation | Backend choice, throughput, cold start, encoding, and a template against a model |
| [The ollama backend](/docs/developer/compute-pipes/operators/infer-ollama/) | reference | The ollama backend's own keys, request and response |
| [Ollama wire payloads](/docs/developer/compute-pipes/operators/infer-ollama-payloads/) | reference | The exact ollama request bodies, and the Infer Server Admin screen's envelope |
| [The vLLM backend](/docs/developer/compute-pipes/operators/infer-vllm/) | reference | The vLLM backend's own keys, guided decoding, and its two failure modes |
| [vLLM prompt configuration](/docs/developer/compute-pipes/operators/infer-vllm-payloads/) | reference | The exact vLLM request bodies and build-time errors |

## See also

- [Write a compute-pipes operator](/docs/developer/how-to/write-a-compute-pipes-operator/): to add a type to this list.
