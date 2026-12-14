---
title: How a file starts a pipeline
description: The sequence from a file landing in S3 to a running Step Functions execution, the components involved, and the four points where a file is accepted and nothing runs.
kind: explanation
sidebar:
  order: 5
---

[Architecture](/docs/install/planning/architecture/) describes what the stack contains. This describes the sequence: what
happens between a file landing in S3 and a Step Functions execution starting, which components are
involved, and the four points where a file is accepted and nothing runs.

Almost all the logic is in `jets/datatable`, not in `cdk/jetstore_one`: the Lambda's own code is the
package `cdk/jetstore_one/lambdas/register_keys/registerkey`, and it hands each file to
`RegisterFileKeys` in `jets/datatable/register_file_key_action.go`.

## The path

```
  S3 ObjectCreated
        │  filtered by prefix (and suffix, if JETS_SENTINEL_FILE_NAME is set)
        ▼
  registerKeyV2 Lambda ──── key under JETS_s3_SCHEMA_TRIGGERS ──▶ doFileSchema
        │                                                          downloads the event file,
        │ key under JETS_s3_INPUT_PREFIX                           RegisterSchemaEvent per event
        ▼                                                                │
  doFileKey: SplitFileKeyIntoComponents, "size" from the event          │
        │  site hook (BeforeRegister), when one is deployed             │
        ▼                                                                ▼
  RegisterFileKeys  ◀──────────────────────────────────────── one row, IsSchemaEvent
        │  readRegisterFileKeyRow on every row, before any write  (400 on a bad row)
        │  per row:
        │  updateFileKeyComponentCase, InsertSourcePeriod(y,m,d)  -> source_period_key
        │  no file_key                                -> skipped
        │  lookup jetsapi.source_config               -> table_name, is_part_files, domain_keys,
        │                                                exclude_file_names_json
        │  part-file gate (see below)
        │  upsert jetsapi.file_key_staging
        │  no source_config, name excluded,
        │  or no domain key                           -> staged, skipped
        │  reserveSessionId, RegisterSession          -> session_id
        │  INSERT jetsapi.input_registry              (one row per domain key)
        ▼
  StartPipelinesForInputRegistryV2
        │  process_input rows matching the registry row
        │  pipeline entries using those process inputs
        │  INSERT jetsapi.pipeline_execution_status, status='submitted'
        ▼
  InsertRows post-processing hook
        │  process_config -> state_machine_name
        │  global lock, then throttling check -> 'pending' instead of 'submitted'
        ▼
  startStateMachine
        │  ARN from JETS_CPIPES_SM_ARN / JETS_CPIPES_NATIVE_SM_ARN / JETS_REPORTS_SM_ARN
        ▼
  Step Functions execution, named by session_id
```

## Step by step

**1 — The S3 notification.** **Two** notifications are registered on the bucket, both on
`OBJECT_CREATED` (`AddEventNotification`, `cdk/jetstore_one/stack/build_registerkey_lambdas.go`): one on `JETS_s3_INPUT_PREFIX`, carrying
`JETS_SENTINEL_FILE_NAME` as a **suffix** filter when that is set, and one on the schema-triggers
prefix. The Lambda is invoked directly by S3; there is no queue in front of it. Both filter the same
event type, which is why two stacks sharing a bucket need non-overlapping prefixes; see
[Sharing a bucket between UAT and PROD](/docs/install/planning/environments/#sharing-a-bucket-between-uat-and-prod).

**2 — Routing.** The Lambda's body is the package `registerkey`
(`cdk/jetstore_one/lambdas/register_keys/registerkey/registerkey.go`); the stock entry point,
`register_keys_v2/main.go`, is `registerkey.Run(nil)`. `processMessage` URL-unescapes the key, returns
for keys ending in `/`, and branches on prefix: `doFileKey` for the input prefix, `doFileSchema` for
the schema-triggers prefix. A key matching neither is logged as *untracked* and dropped.

**Before either, a re-delivered event is set aside.** One write of a file can reach the Lambda more
than once: S3 delivers each event at least once, and Lambda retries an invocation that returned an
error or timed out with the same event. `claimEvent`
(`cdk/jetstore_one/lambdas/register_keys/registerkey/event_claim.go`) records the event in
`jetsapi.s3_object_event` by its key and its **sequencer**, a value S3 sets anew for every write of a
key and repeats in a re-delivery:

| The event's row | What the delivery does |
|---|---|
| none | registers the file, and marks the row `done` |
| `done` | nothing: the file was registered |
| `started`, by an invocation that may still be running | nothing |
| `started`, longer ago than an invocation can run | **resumes** the registration: the earlier invocation died, typically of a timeout |
| `failed` (the earlier invocation returned an error) | **resumes** the registration |

**A registration is resumed, not repeated.** Before it writes any `input_registry` row, a registration
records in the event's row the input session it reserved (`OnSessionReserved`). A delivery that takes
the event over registers under that session (`ResumeSessionId`): it reuses the `input_registry` rows
already written, and starts only the pipelines that have no run yet taking that input
(`pipelineStartedFor`). A timeout is the usual reason to resume, because starting a pipeline can wait on
the state-machine lock (step 13) for longer than the Lambda's 30 seconds. A schema-triggers event is
registered afresh rather than resumed, since its file can hold several registrations.

**Writing the file again is a new event**, with a new sequencer, and registers it again, as it should.
The check is skipped, and the file registered as before, for an event with no sequencer (one not built
by S3, such as a site entry point's own) and when the row cannot be written (the table not yet
migrated). Rows are removed after seven days, and with their session when it is deleted.

**3 — Key parsing.** `doFileKey` calls `SplitFileKeyIntoComponents`
(`jets/utils/split_file_key_components.go`), which splits the key on `/` and takes every `k=v` segment
as a field, so the S3 layout carries the metadata:

```
<input-prefix>/client=ACME/vendor=SomeVendor/object_type=claims/year=2026/month=8/day=26/file.csv
```

`vendor` is also stored as `org`. A missing `year`, `month` or `day` is 1970, 1 or 1. **A value that
is present and not a number is logged and becomes 0**, because `strconv.Atoi` returns 0 with its
error; the 0 is kept because the readers of a key's date (`utils.FileKeyDate`) tell a bad date from a
real one by it. Either way the file is not refused: it lands in an
unexpected source period. `doFileKey` then sets `size` from the S3 event.

**A site handler can run here.** `JETS_REGISTER_KEY_LAMBDA_ENTRY` can point the Lambda at a site main
built on `registerkey.Run` with a `registerkey.Hook` (`registerkey/hook.go`). Its `BeforeRegister` is
called with the parsed components before the registration is built. It may add components (a
`schema_provider_json`, for example), mark the registration as a schema event, or handle the event
itself and return `done`, in which case nothing else is registered. A key the hook adds that
`RegisterFileKeys` does not read is dropped there; `warnOfUnreadHookKeys` logs a warning naming it.
The hook sees the components in whatever case the client wrote them into the path:
`updateFileKeyComponentCase` normalises `client`, `org` and `object_type` against the registry tables
later, inside `RegisterFileKeys`, so a hook that matches on any of the three must fold case itself. See
[Register Key Lambda](/docs/install/reference/stack-components/#register-key-lambda-registerkeyv2).

**A schema event takes the other branch.** `doFileSchema` downloads the event file, at the version
the S3 event names when the bucket is versioned, and reads it as one `SchemaProviderSpec` or a list
of them. `RegisterSchemaEvent` (`jets/datatable/pipeline_execution.go`) sends a
`pipeline_coordinator_map` event to its own path; any other becomes one row with `year`, `month` and
`day` from its `file_date`, the event itself as `schema_provider_json` (one of the levels a run's
settings come from, below the process and source configurations and above the global configuration;
see [Global configuration settings](/docs/user/concepts/global-configuration/)), and `request_id` from the event or its `${REQUEST_ID}` env entry. The action
is marked `IsSchemaEvent`. **An event with no `file_date`, or one that does not parse, takes the date
its `file_key` carries** as `year=`, `month=` and `day=` components (`utils.FileKeyDate`; month and day
default to 1), and 1970-01-01 only when the key carries no valid date either; a `file_date` that does
not parse is logged with its value. Until release 4.1.25 such an event registered under 1970-01-01
whatever its key carried. **A schema event that registers nothing is an error**, naming the reason,
where a file-key row that registers nothing is not.

**A `pipeline_coordinator_map` event** registers each of its `coordinated_pipes_map` steps as a schema
event and starts its `post_map_event` once **every run the steps started has finished**: the runs
whose main input's `schema_provider_json` carries the map's `request_id`
(`startPostMapWhenDone`, `jets/datatable/pipeline_coordinator.go`). A step starts one run per
automated pipeline entry on each of its source's domain keys, so two runs, or none; the map
waits for all of them, and a map whose steps start no run starts its post map event when its
registration ends. The map row is `registering` until its last step is registered, then
`in_progress`, with `nbr_tasks` the number of runs started, then `completed` when its post map event
starts; a run that fails fails the map and the post map event does not start.
**The post map event starts once**, by the call that changes the map from `in_progress` to
`completed` (`claimPostMapStart`), however many runs finish at once, and a run of the map that
finishes later, such as a rerun on one of its inputs, starts nothing. A map with no `post_map_event`
is `completed` all the same. Until release 4.1.26 the post map event was started by the call that
took the map's lock, and the lock goes with that call's session, so deleting that session while
another session's item kept the map row let a rerun start it a second time; and a run completing
while a sibling's failure was written but not yet recorded on the map started it despite the
failure. **The failure is announced once**, by the call that changes the map to `failed`
(`failPipelineCoordinatorMap`), however many runs fail, at once or later; a `completed` map is not
failed, so a run that fails after the post map event started announces nothing. The notice carries
the failed run's file key and error, with the notification overrides of the map's `post_map_event`,
or, for a map with none, those of what failed the map (the failed run's schema provider, or the step
that failed to register), and the deployment's templates and routing where those name none. For a
map with no `post_map_event` whose failure is a run that ended `failed`, the map sends nothing more:
that run's own failure notice has gone to the same place with the same overrides. A step that
failed to register sends no failure notice of its own, so the map announces it. Until
release 4.1.26 a map with no `post_map_event` announced no failure, and the failure was announced by
the call that took the map's lock, so deleting that call's session while another run of the map was still
running let that run's failure announce it a second time. Until release 4.1.25 the post map event started
when the number of finished runs reached the number of steps, so a step with two runs started it
early and a step with none left it waiting for ever.

**A run of the map has finished when its status update has recorded it**, as its
`pipeline_coordinator_map_items` row, which the status update writes after registering the run's
outputs. A run that registers its `db_table` with its own schema provider (`${REGISTER_DB_TABLE}`)
starts, on that registration, a chained run of the same map, so the map waits for the chained run
too. Until release 4.1.25 a run counted as finished once its status was written, before its outputs
were registered, so when it was the map's last run, or a sibling finished in between, the post map
event started before the chained run existed.

**A map's rows go with the last of its sessions.** Its item rows go with their runs' sessions. The
map's lock, taken once where the post map event starts or the failure is announced, goes with the
session that took it. The map row, and a lock taken by the map's registration (`register_map`, a map
whose steps started no run) or by a step that failed to register (`register_step_N`), go when the
deletion of a session the map touched leaves nothing of it: no item, no live registration naming the
map's `request_id`, and no pending or submitted run of the map (`finishedRequestsStmt`,
`jets/sessionpurge/coordinator.go`). A map still `registering` is kept. Until release 4.1.26 the map
row went with its last item, so deleting the session of the only run that had finished deleted it
while another run of the map was still running, and when that run finished the post map event never
started. Until release 4.1.25 the lock and the map row of a map that recorded no item were never
deleted.

**A map no session refers to goes after `RETENTION_DAYS`.** A map whose first step fails to
register, having registered nothing, or whose registration stops before its first step, is never
touched by a session. The purge deletes such a map, and its lock, once it was registered more than
`RETENTION_DAYS` ago (the map's `created_at`), whatever its status, and deletes at any age a lock
whose map row is gone; it never deletes one with an item, a live registration or a run still pending
or submitted (`PurgeUnreferencedRequests`, `jets/sessionpurge/coordinator.go`). A map registered
before release 4.1.26 counts its age from the database's migration.

**A `request_id` names one map, and cannot be reused while its map row is there.** The map row is
keyed on it, so a second `pipeline_coordinator_map` event with the same `request_id` is refused before
anything is written, with an error naming the `request_id`, the existing map's status and when it was
registered (`ProcessCoordinatorMapRegisterSchemaEvent`). The row is there while anything of the map is
left, as the two paragraphs above describe, and for a map nothing refers to any more, up to
`RETENTION_DAYS` after its registration; give every map event a new `request_id`.

**4 — Every row is read before any is written.** `RegisterFileKeys`
(`jets/datatable/register_file_key_action.go`) first passes every row of the request through
`readRegisterFileKeyRow`, which copies only the keys `RegisterFileKeys` reads
(`registerFileKeysReads`: `client`, `vendor`, `org`, `object_type`, `file_key`, `year`, `month`,
`day`, `size`, `file_size`, `schema_provider_json`, `request_id`) and converts them:

- `client`, `vendor`, `org` and `object_type` must be strings;
- `year`, `month` and `day` are converted to integers (a JSON number is read, not replaced by the
  default); absent, they keep 1970-01-01;
- `size` is the S3 object's size, from the event; `file_size` is a schema event's
  (`SchemaProviderSpec.FileSize`). The size recorded for the file is `file_size` when the row has one,
  else `size`.

A row that fails a check makes the whole request a **400, and nothing is written**, so a request
cannot leave some rows registered and others not.

**5 — Source config lookup.** For each row, after the source period is inserted (retried up to four
times on a race), a row with no `file_key` is skipped. `jetsapi.source_config` is then queried by
`(client, org, object_type)`. A database error fails the request; **no matching row is the first place
a file is accepted and nothing runs**. The file is still staged in step 7, so it is listed among the
files that arrived, but no session is reserved and no `input_registry` row is written. Domain keys a
`source_config` names twice are registered once (`uniqueDomainKeys`).

The same query reads `exclude_file_names_json`, a JSON array of substrings such as `["_trailer"]`. A
file whose **name**, the last segment of its key, contains one of them, case-sensitive, is excluded:
it is staged in step 7 and goes no further, skipped as `excluded_file_key`. This is how a source keeps
a trailer or control file sent beside its data files from registering as a delivery. A folder of the
key never excludes it, and `NULL` or `[]` excludes nothing. The column is read through `to_jsonb` of
the row, so registration also runs against a database not yet migrated to it; a stored value that is
not an array of strings is logged as a warning and excludes nothing. It is checked on every path that
registers: an S3 event, a schema event (whose `RegisterSchemaEvent` then fails, naming the reason, as
it does whenever its one row registers nothing), and the `register_keys` and `sync_file_keys` actions
of the apiserver. A loader started from the UI starts from a file's `input_registry` row, which an
excluded file does not have. It is unrelated to `${JETS_IGNORE_FILE}`, which prunes a run's input
folder listing at sharding and registers nothing.

The *Source Configuration* screen sets it (the *Files not to register (json)* field), and so can SQL,
for a source configured by a workspace's initialisation scripts, which need not name the column:

```sql
UPDATE jetsapi.source_config SET exclude_file_names_json = '["_trailer"]'
 WHERE client = 'ACME' AND org = 'SomeVendor' AND object_type = 'claims';
```

**6 — The part-file gate.** When `source_config.is_part_files = 1`, a data source is a *folder* of
parts rather than one file. The gate reads the S3 object's `size`, never a schema event's `file_size`:

- an object larger than 1 byte is **skipped**: parts are not registered one by one, excluded or not;
- an excluded object of 1 byte or less is not taken for the sentinel: it is staged under its own key;
- otherwise it is the sentinel. If `JETS_SENTINEL_FILE_NAME` is set and the key does not end with it,
  the row is skipped too, **except for a schema event**, which names a folder rather than an object;
- on the sentinel, the file name is stripped so `file_key` becomes the **folder**, and the folder is
  listed to sum its objects into `file_size`.

So a multi-part source is triggered by its sentinel, and the size throttling later sees is the whole
folder's. A schema event has no `size`, so it always takes the sentinel branch. **The folder listing
is allowed to fail**: the failure logs `Warning, got error while getting s3 folder size` and leaves
`file_size` as it was, so the row is still written and the pipeline still starts, throttled as if
the file had that size.

**7 — Staging.** The row is upserted into `jetsapi.file_key_staging`, which is unique on `file_key`:
a file registered again updates its row. A row missing a required column is skipped (`skipMissingColumn`);
`file_size` defaults to 0. This is the second point where a file is accepted and nothing runs. A row
whose `source_config` was missing, whose name its `source_config` excludes, or whose `source_config`
names no domain key other than `jets:hashing_override`, stops here.

**8 — Session.** `reserveSessionId` inserts into `jetsapi.session_reservation`, starting from the
current time in milliseconds and retrying with the next value up to 1000 times, so session ids are
unique under concurrent invocations. The session is registered (`schema.RegisterSession`) **before**
the `input_registry` rows are written and the pipelines start, because starting a pipeline can wait
on the state-machine lock for longer than the Lambda's timeout.

**9 — Input registry.** One row per domain key, skipping the special `jets:hashing_override`. The
table is unique on `(client, org, object_type, table_name, session_id)`, and every registration
reserves a new session, so each registration of a file starts its pipelines anew. That is what writing
the file again should do; a re-delivery of one write is stopped at step 2.

`RegisterFileKeys` returns `registered`, the number of rows that registered input, and `skipped` (up
to 100 rows, each with its reason) with `skipped_count`. A request in which nothing registered is
still a success, because a request of many keys skips some by design. The reasons:

| Reason | The row | Staged |
|---|---|---|
| `no_file_key` | names no file | no |
| `part_file` | is a part of a multi-part source; its sentinel registers the folder | no |
| `sentinel_name_mismatch` | is not the sentinel `JETS_SENTINEL_FILE_NAME` names | no |
| `missing_column` | lacks a `file_key_staging` column | no |
| `no_client` | names no client: its file key has no `client=` component, or an empty one (since 2026-12-13; it was `no_source_config` before) | yes |
| `no_source_config` | has no `source_config` for its client, org and object type | yes |
| `excluded_file_key` | has a name its `source_config`'s `exclude_file_names_json` excludes | yes |
| `no_domain_keys` | has a `source_config` with no domain key to register | yes |

**10 — Which pipelines are ready.** `StartPipelinesForInputRegistryV2` finds `process_input` rows
matching the registry row on client, org, object_type, table_name and source_type, then the pipeline
entries that use them. An entry with `merged_process_input_keys` needs the *other* inputs too: the
latest `input_registry` row for each is looked up **within the same source period**, and the pipeline
is only queued when all are present. This is the third point where a file is accepted and nothing runs — a merge pipeline waits,
silently, for its other inputs.

**11 — Submission.** Qualifying pipelines are inserted into `jetsapi.pipeline_execution_status` with
`status = 'submitted'`, `user_email = 'system'`.

**12 — State machine selection is data, not configuration.** The post-processing hook in `InsertRows`
reads `state_machine_name` from `jetsapi.process_config` for the process. `cpipesSM`,
`cpipesNativeSM` and `reportsSM` are the three values `startStateMachine` accepts. **Any other value
refuses the start before its row is written** (`checkStateMachineName`), with an error naming the
process and the value. That includes `serverSM`, `serverv2SM` and `loaderSM`, removed in release 3.1.0,
which a process row of an older workspace may still name. Until release 4.1.26 such a start inserted
the row and then failed, leaving a `submitted` run that nothing ran until it timed out. **Whether a pipeline runs native or not is a property of the process row in the database**,
not of `DEPLOY_CPIPES_NATIVE` — that variable only decides whether the native state machine and its
Lambda are *deployed*.

**13 — Locking and throttling.** A global lock is taken (`lockStateMachine`, keyed on the literal
`"all"` — not per state machine), then `checkThrottling`. A waiter retries with a doubling wait, about
17 minutes in all. **A lock older than five minutes is taken over** (`staleLockAfter`), since every
holder keeps it for seconds: one that old was left by a process that died holding it, a Lambda that
timed out or a task that was stopped. Each acquisition carries its own `lock_token`, and a holder
releases the lock only while it still holds its token. If the limits are exceeded the row is
written with `status = 'pending'` instead and nothing starts. This is the fourth such point,
and the only one that resolves by itself: pending tasks are drained in `last_update ASC` order as
running pipelines complete.

`JETS_PIPELINE_THROTTLING_JSON` is `{"max_concurrent": N, "max_for_size": N, "size": GiB}`, defaulting
to `{MaxConcurrentPipelines: 6}` when unset or unparseable. `size` is a GiB threshold above which a
pipeline counts against the separate `max_for_size` tier — which is why the folder-size calculation in
step 6 matters.

**14 — Start.** `awsi.StartExecution` is called with the ARN from the environment and the execution
**named by the session id**. For the cpipes machines the input is
`{startSharding: {pipeline_execution_key, file_key, session_id}, errorUpdate: {…}}`; for `reportsSM`
it is a `reportsCommand` argument vector plus success and error payloads. The ARNs come from
`JETS_CPIPES_SM_ARN`, `JETS_CPIPES_NATIVE_SM_ARN` and `JETS_REPORTS_SM_ARN`, which the stack computes
as strings before the state machines exist — see [Several stacks in one account](/docs/install/planning/multiple-stacks/).

## Inside the state machine

`cpipesSM` is: start sharding (Lambda) → sharding map → start reducing (Lambda) → reducing map → run
reports → status update. The map states take their concurrency from `$.cpipesMaxConcurrency` in the
execution payload, not from stack configuration. Every failure path is caught by `MkCatchProps`
(`States.ALL`) and routed to the status-update Lambda, so a failure updates
`pipeline_execution_status` rather than ending the execution silently.

`reportsSM` is the run-reports Fargate task followed by the same status update, with a 1-hour timeout.

## The other two entry points

**SQS.** When `JETS_SQS_REGISTER_KEY_LAMBDA_ENTRY` and `EXTERNAL_SQS_ARN` are both set, a second
Lambda consumes an external queue with batch size 1 and joins the same path. Its handler is the
code the variable names, normally installation-specific and outside this repository. The one in it,
`cdk/jetstore_one/lambdas/register_keys/sqs_register_keys`, is a test handler: it logs the event and
registers nothing.

**The UI.** The apiserver reaches `RegisterFileKeys` and the pipeline_execution_status insert through
the same `datatable` code, which is why a manually started pipeline is subject to the same throttling
and the same state-machine selection.

When a file lands and no pipeline starts, [Find why a file did not start a pipeline](/docs/install/how-to/troubleshoot-ingest/)
walks the path above in order.

## See also

- [Components, in the Developer's Guide](/docs/developer/architecture/components/): the run after registration, to its outputs.
