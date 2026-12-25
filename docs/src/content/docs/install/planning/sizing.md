---
title: Sizing an installation
description: What has a size in a JetStore installation (the database, the ECS tasks, the Lambdas, the compute-pipes cluster and the inference server), the default the code gives each, and the setting that changes it.
kind: explanation
sidebar:
  order: 7
---

A JetStore installation has five things to size: the Aurora database, the ECS tasks, the Lambdas, the
compute-pipes cluster that runs each pipeline, and the optional inference server. Most sizes are set
once, at synth time, by environment variables read in `cdk/jetstore_one`; a few are fixed in the
stack's code and change only with JetStore; and the compute-pipes cluster is sized per pipeline, in its
configuration, with a deployment-wide fallback. This page gives the default the code has for each and
the setting that changes it. It gives no recommendation for a particular volume of data: that depends
on the workspace's pipelines, and is found by running them.

Every synth variable below is read in `cdk/jetstore_one/jetstore_one.go` or `cdk/jetstore_one/stack/`,
and logged when the stack is synthesised.

## The database

The database is an Aurora PostgreSQL Serverless v2 cluster with one writer instance
(`NewJetstoreOneStack`, `cdk/jetstore_one/jetstore_one.go`). Its size is a capacity range in Aurora
capacity units (ACU), and Aurora scales within it.

| Setting | Default | Effect |
|---|---|---|
| `JETS_DB_MIN_CAPACITY` | `0.5` | The lowest capacity, paid for even when idle. Must parse as a number, or the synth refuses to run |
| `JETS_DB_MAX_CAPACITY` | `6` | The highest capacity Aurora scales to. Must parse as a number |
| `JETS_DB_VERSION` | `15.10` | The lowest engine version the stack declares, `major.minor`; a deployed cluster Aurora has upgraded past it keeps its own. Anything else stops the synth |
| `JETS_DB_MAINTENANCE_WINDOW` | the one RDS assigned | The weekly window, in UTC, in which Aurora upgrades the cluster, such as `sun:07:00-sun:07:30` |

How the version and the window are managed, and how to move the cluster to a new Aurora serverless
platform version, is in [Upgrade the database](/docs/install/how-to/upgrade-the-database/).

The minimum and maximum also set two of the database alarms (`jetstore_alarms.go`):
*ServerlessDatabaseCapacity* fires at 80% of `JETS_DB_MAX_CAPACITY`, and *FreeableMemory* when free
memory falls below half of the minimum capacity's memory (one ACU is counted as 2 GiB). An alarm on the
maximum is the signal that the range is too small.

**What uses connections.** Each running service opens its own pool, and the pools add up against the
database's connection limit, which grows with its capacity:

| Process | Pool | Set by |
|---|---|---|
| apiserver | 10 | the `-dbPoolSize` flag (`jets/apiserver/main.go`); the task definition passes none |
| apiserver, restricted reader and IDE logins | 10 and 4 | `JETS_READER_POOL_SIZE`, `JETS_IDE_POOL_SIZE` (`jets/datatable/restricted_logins.go`) |
| compute-pipes ECS task (`cpipes_native_server`) | 3, and never less | `JETS_DB_POOL_SIZE` (`jets/cmds/cpipes_native_server/main.go`) |
| compute-pipes node Lambdas | 3, and never less | `CPIPES_DB_POOL_SIZE` (`lambdas/compute_pipes/cp_node/main.go`, `cp_node_native/main.go`) |
| register-key, starter, run-reports and API Lambdas | 5 | fixed (`dbc.NewDbConnection`) |
| status-update Lambda | 3 | fixed |

The node Lambdas and the ECS task run once per shard, so a pipeline's connections are its concurrency
(below) times its pool, for every pipeline running at once.

## The ECS tasks

All the ECS tasks run on Fargate, x86-64 (`stack/build_ui_service.go`, `stack/build_ecs_tasks.go`,
`stack/build_agentic_detect.go`).

| Task | CPU units | Memory (MiB) | Ephemeral storage | Set by |
|---|---|---|---|---|
| UI service (apiserver), one task always running | 1024 | 4096 | 40 GiB | fixed |
| Compute-pipes task | 4096 | 24576 | 150 GiB | `JETS_CPIPES_TASK_CPU`, `JETS_CPIPES_TASK_MEM_LIMIT_MB` |
| Run-reports task | 1024 | 3072 | 100 GiB | fixed |
| Agentic detection task, when built | 512 | 1024 | Fargate's default | fixed |

The compute-pipes task is the one to size. It runs a reducing step when the pipeline configuration
asks for an ECS task (`use_ecs_tasks`, or `use_ecs_tasks_when`) rather than a Lambda, so it is the
choice for a step that needs more memory, disk or time than a Lambda has. The two values must be a
CPU and memory pair Fargate accepts; an invalid value for either is logged at synth and replaced by
the default.

## The Lambdas

Only the compute-pipes node Lambdas have a configurable size. The rest are fixed in the stack.

| Lambda | Memory (MiB) | Timeout | Ephemeral storage | Set by |
|---|---|---|---|---|
| `CpipesNodeLambda`, `CpipesNativeNodeLambda`, `CpipesPythonNodeLambda` | 8192 | 15 min | 10240 MiB | `JETS_CPIPES_LAMBDA_MEM_LIMIT_MB`, for all three |
| `CpipesStartShardingLambda`, `CpipesStartReducingLambda` | 256 | 15 min | default | fixed |
| `RunReportsLambda`, `CpipesRunReportsLambda` | 3072 | 15 min | 4096 MiB | fixed |
| `StatusUpdateLambda` | 256 | 15 min | default | fixed |
| `registerKeyV2` | 256 | 30 s | default | fixed |
| `SqsRegisterKeyLambda` | 128 | 30 s | default | fixed |
| `PurgeDataLambda` | 128 | 15 min | default | fixed |
| `SecretRotationLambda` | 128 | 3 min | default | fixed |
| `ApiGatewayLambda` | 256 | 1 min | default | fixed |

Sources: `stack/build_cpipes_lambdas.go`, `stack/build_lambdas.go`, `stack/build_registerkey_lambdas.go`
and `stack/build_api_lambdas.go`. Fifteen minutes is Lambda's maximum, so a step that cannot finish
within it belongs on the ECS task. The `kill_switch_min` cluster setting (below) stops a Lambda node's
reading before the timeout, so the step fails with a message naming the setting rather than a timeout.

## The state machines

| State machine | Timeout | Set by |
|---|---|---|
| `cpipesSM`, `cpipesNativeSM` | 60 min | `JETS_CPIPES_SM_TIMEOUT_MIN` (`stack/build_cpipes_sm.go`) |
| `reportsSM` | 1 hour | fixed (`stack/build_run_reports_sm.go`) |

An execution that runs past its timeout is recorded `failed` by the status update, through the
stack's execution end rule ([Stack components](/docs/install/reference/stack-components/#operations)).
The same variable is passed to the apiserver and the Lambdas. When they look for pending pipelines to
start, they mark as `timed_out` any pipeline still `submitted` ten minutes after its state machine's
timeout, `JETS_CPIPES_SM_TIMEOUT_MIN` for a pipeline and the hour for reports (`StartPendingTasks`,
`jets/datatable/pipeline_execution.go`): the backstop, for a run the rule could not record.

## The compute-pipes cluster

How many nodes a pipeline runs on, and how many at once, is decided when it starts, from the
`cluster_config` section of its pipeline configuration (`ClusterSpec`, `jets/compute_pipes/pipes_model.go`;
every field is in the [pipeline configuration reference](/docs/developer/reference/generated/pipeline-configuration/#clusterspec)).
None of its fields has a default in the code: a field left out is zero, and the fallbacks are the
ones below.

- **Shards.** The input is cut into shards of `default_shard_size_mb`, or the size the matching tier
  of `cluster_sharding_tiers` gives; a tier applies when the total input size is at least its
  `when_total_size_ge_mb`, and may be limited to one input format (`selectClusterShardingTier`,
  `jets/compute_pipes/actions_shard_file_keys.go`). The format, and the compression below, are those
  the sharding step's nodes read its input channel with: the channel's own, else those of the schema
  provider it names, else, on a `stage` channel, the defaults `headerless_csv` and `snappy`
  (`shardingFileSettingsOf`). Until release 4.1.26 the format was always the main input schema
  provider's, which differs from the channel's when the sharding step is a later step (step 0
  carries a `when` that does not hold), or when a `stage` channel names no format. The tiers are read in order, so list them from the
  largest threshold down. Without a shard size the pipeline does not start: the start fails with an
  invalid cluster config error, except for a pipeline that only merges files, whose input is one
  shard. With a `shard_offset`, a file larger than the shard's maximum size is split across shards: a
  csv, headerless_csv or fixed-width file into byte ranges, a parquet file into shares of its rows;
  any other file, or any file without a `shard_offset`, is read whole by one node. A **compressed**
  csv, headerless_csv or fixed-width file is never split, whatever its size: a byte range of a
  compressed file is not one a node can read, so the file is one shard, downloaded and read whole by
  one node, and a file too large for that node fails the pipeline there. Whether a file is compressed
  is the input channel's `compression` as its nodes read it (`splitsFilesOf`,
  `jets/compute_pipes/actions_shard_file_keys.go`): `snappy`, `gzip`, or `zip` (an archive holding
  exactly one file). A fixed-width file is read compressed as a csv file is; until release 4.1.26 the
  fixed-width reader ignored the compression and read a `snappy` file's compressed bytes as rows. As a
  measure of what one node reading a compressed file costs: on a workstation, a csv of 1 GB and 9.7
  million rows was read in about 12 s uncompressed and about 19 s as gzip or zip (391 MB), and the
  decompression alone took about 7 s of that (2026-12-03); a Lambda node is slower, so size
  `kill_switch_min` and the node for the largest compressed file. A compression no reader reads stops
  the pipeline at its start, and its save in the IDE, naming the channel (`validateCompressions`,
  `jets/compute_pipes/input_compression.go`). Keep the input of a sharding step uncompressed
  (`"compression": "none"` on a `stage` channel) for its files to be split, and size
  `default_shard_size_mb` and the node so that the largest compressed file fits. A node handed a byte
  range of a compressed file refuses it, naming the file (`ReadCsvFile`, `ReadFixedWidthFile`). Until release 4.1.26 a
  compressed file was split as an uncompressed one is, and each node decompressed its fragment as is,
  reading wrong rows or failing. Only the main
  input is sharded: the sharding step may not have a merge channel, and the start refuses one there,
  naming the step and the channel (`validateMergeChannelPlacement`,
  `jets/compute_pipes/merge_channel_placement.go`). Shards are cut by size, not by key, so no shard
  holds every row of a key and a merge there is not defined. A merge channel is read by a step after
  the sharding step, by the same partition as that step's main input. Until release 4.1.26 the
  sharding start accepted a merge channel and split its files across shards beside the main input's,
  numbered on their own: a shard past the main input's count was never read, and with a
  `shard_offset` a large merge channel file, compressed by default, was split into byte ranges that
  its reader cannot read.
- **Line breaks in quoted fields.** A csv file cut into byte ranges is read, on each node after the
  first, from the last line break in the range's first `shard_offset` bytes (`ReadCsvFile`,
  `jets/compute_pipes/actions_read_csv_file.go`). A line break inside a quoted field cannot be told
  from one that ends a record, so when it is the last before a cut, the node starts inside a record.
  What happens then depends on the quoting settings of the input channel:

  | Setting | What the run does |
  |---|---|
  | none (the default) | The node most often fails on a quote it does not expect. Since release 4.1.32 the error says that a quoted line break near the cut is the likely cause |
  | `use_lazy_quotes` | The quote is read as text: the record is lost and one is made up from its last line. There is no error when that line has as many fields as a record, or with `variable_fields_per_record`. Since release 4.1.32 the sharding start logs a warning when it cuts a file of such a channel (`warnLazyQuotesCut`) |
  | `use_lazy_quotes_special` | Every line break ends a record, quoted or not, whether the file is cut or not. **Do not use it on a file whose fields hold line breaks** |

  For a file whose quoted fields may hold line breaks, leave `shard_offset` out, so that one node
  reads the file whole, or set the shard maximum (`default_shard_max_size_mb`, or the tier's
  `shard_max_size_mb`) above the file's size.
- **Partitions.** The number of partitions for the reducing steps is the number of sharding nodes,
  capped at `max_nbr_partitions`. From `multi_step_sharding_thresholds` nodes up, it is the square root
  of the node count plus one, so a large input is reduced in two levels. A step that hashes on a key
  with no `nbr_jets_partitions` takes this count, and its `max_nbr_jets_partitions` can only lower it.
- **Sizing from the stage inputs.** The tier and the partitions above follow the main input only, so
  a pipeline whose volume is in what its later steps read from the stage area, a lookback of staged
  history (`lookback_periods`) or a staged file merged in, is sized by a main input that may be a
  few hundred rows: one shard, one partition, and one node sorting the whole history. Since release
  4.1.31, `"size_with_stage_inputs": true` in `cluster_config` counts those inputs as well
  (`stageInputsSizeOf`, `jets/compute_pipes/stage_inputs_size.go`). The start lists every `stage`
  channel read through `file_key` in any step, the input channel of the step's first pipe or one of
  its merge channels, except the sharding step's own, once each, and adds their size: the tier is
  chosen by the main input's size plus theirs, and the partitions are the main input's shards plus
  the shards their size makes at that tier's shard size, before `multi_step_sharding_thresholds` and
  `max_nbr_partitions` apply as above. The main input is still cut as before, and
  `total_file_size_bytes` and `total_file_size_gb`, which a `when` reads, stay the main input's size.
  A channel read through `read_step_id` (this run's own output) is not counted; the inputs of a step
  whose `when` will not select it are, since which steps run is not known at the start; a channel
  that lists nothing or whose listing fails counts for nothing, and the start logs each channel's
  size. The listing is the one the step makes when it runs, one S3 listing per lookback period.
  Unset, nothing is listed and every count is the main input's, as before: this is the setting to
  use in place of a fixed `nbr_jets_partitions`, which gives a small client as many near-empty
  shards.
- **Concurrency.** The number of nodes running at once is the tier's `max_concurrency`, else
  `default_max_concurrency`, else the deployment's `TASK_MAX_CONCURRENCY`, else **1**
  (`GetMaxConcurrency`, `jets/compute_pipes/actions_start_common.go`). It is passed to the state
  machine's map states as `cpipesMaxConcurrency`. `TASK_MAX_CONCURRENCY` is a synth variable carried to
  the starter and node Lambdas; a value that is not a number gives 10.
- **S3 workers.** `s3_worker_pool_size` is the number of concurrent S3 transfers in a node. Unset for
  the sharding step, it is the number of partitions, at most 20 (`actions_start_sharding_cp.go`).
- **Time limit.** `kill_switch_min`, in whole minutes, is how long a node running on a Lambda may read
  its input, measured from the start of that node's invocation (`newKillSwitch`,
  `jets/compute_pipes/actions_kill_switch.go`). Every reader checks it once per row: the main input's
  csv, fixed-width, xlsx and parquet files and its generator, and a merge channel's files, which are csv
  or headerless_csv, the only formats a merge channel reads (`loadMergeInput`,
  `jets/compute_pipes/actions_load_merge_input.go`). Past it, the reader
  stops, the node records its shard `interrupted` with an error naming `kill_switch_min`, and the run
  is `failed` (see [System tables](/docs/developer/workspace/system-tables/)). It is not checked once a
  node has finished reading, while it writes its output, runs rules or merges files, so it needs a
  margin below the Lambda's fifteen minutes for what the node does after it stops reading: 13 leaves
  two minutes, and 15 or more never fires before the timeout. Saving a pipeline configuration whose
  `kill_switch_min` is 15 or more shows a warning in the Workspace IDE, and each step that runs on a
  Lambda logs the same warning at its start. The save cannot tell where a step will run, which its
  start decides (`use_ecs_tasks_when`), so it warns of every such definition, and the warning says it
  applies to the steps that run on a Lambda. The time limit does not apply on the ECS task, which has
  no such limit. The Python node applies it the same way on its Lambda, to its generator source
  (`tools/cpipes_node/cpipes_node/kill_switch.py`); a merge step reads no rows and is not checked on
  either node. Until release 4.1.26 the setting reached no node, so it never stopped one, and the
  Python node did not read it.

**Pipelines at once.** Separately from the cluster, the apiserver and the register-key Lambda hold a
new pipeline as *pending* when too many are running (`checkThrottling`,
`jets/datatable/pipeline_execution.go`). `JETS_PIPELINE_THROTTLING_JSON` sets the limits, as
`{"max_concurrent": N, "max_for_size": N, "size": GiB}`; unset or invalid, it is six pipelines at once
and no size tier. A pending pipeline starts when a running one completes. See
[How a file starts a pipeline](/docs/install/planning/ingest-data-flow/).

## The inference server

The optional inference server runs on one GPU instance in an auto scaling group of 0 to 2
(`stack/build_infer_ec2.go`).

| Setting | Default |
|---|---|
| `INFER_EC2_INSTANCE_TYPE` | `g6e.2xlarge` |
| `INFER_MEM_LIMIT_MB` | `52224` |
| `INFER_ROOT_VOLUME_GB` | `50` |
| `INFER_VOLUME_THROUGHPUT_MIBPS` | `500`, on a 100 GiB persistent volume for the model weights |

How the model server uses the GPU's memory, and the Ollama settings that size it, are in
[Inference server memory](/docs/install/planning/infer-server-memory/).

## See also

- [Operators](/docs/developer/compute-pipes/operators/): what each pipeline step does.
