---
title: "Compute pipes"
description: "The compute-pipes pipeline engine: its operators, the run manifest, the rule optimizer's statistics, running a pipeline locally, and engineering notes."
kind: overview
sidebar:
  label: "Overview"
  order: 0
---

Compute pipes is JetStore's pipeline engine. A pipeline configuration, a `.pc.json` in a workspace's
`pipes_config/`, declares channels and the operators that read and write them; the engine runs it in
sharding and reducing steps, on ECS tasks and Lambdas. The code is in `jets/compute_pipes/`, and a file
named on these pages without a directory is in that package.

- [Operators](/docs/developer/compute-pipes/operators/): every operator type a pipeline configuration can name, one line
  each, with the `render` operator and the inference operators `infer`, `ollama`, `vllm` and `embed` on pages of their own.
- [The run manifest](/docs/developer/compute-pipes/run-manifest/): the document a completed run writes, describing each declared
  deliverable and what was written for it.
- [Output tables](/docs/developer/compute-pipes/output-tables/): how a pipeline creates and extends the database tables it
  writes, and the closed list of column types it accepts.
- [Lookup tables](/docs/developer/compute-pipes/lookup-tables/): where a `sql_lookup` and an `s3_csv_lookup` load from,
  and the read-only login a `sql_lookup`'s query runs as.
- [The rule optimizer's statistics](/docs/developer/compute-pipes/optimizer-statistics/): how a jetrules step counts what the rule
  optimizer orders by, and how the counts reach the workspace.
- [A record's position in its source file](/docs/developer/compute-pipes/source-position/): the `jets:source_position`
  input column, the byte offset of each record of the main input in its file, for lineage.
- [Pipeline configuration traps](/docs/developer/compute-pipes/configuration-traps/): what a configuration
  author meets that reads one way and runs another, from how an unquoted constant is read to a bare
  string in a rule configuration, each with what to write instead.
- [Counting array elements in an expression](/docs/developer/compute-pipes/element-operators/): the
  `COUNT_ELEMENTS` and `COUNT_MATCHING_REGEX` operators, which count per row the elements of a
  multi-valued column, and those matching a regular expression.
- [How-to guides](/docs/developer/compute-pipes/how-to/): adding an inference backend, running a pipeline locally, and collecting
  optimizer statistics.
- [Engineering notes](/docs/developer/compute-pipes/notes/): how the engine behaves across process boundaries, and the facts that
  took real digging to establish.

Every field of a pipeline configuration is listed in the generated
[pipeline configuration reference](/docs/developer/reference/generated/pipeline-configuration/).
