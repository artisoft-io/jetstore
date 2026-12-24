---
title: "Timed-out and aborted runs"
description: "How a run whose state machine execution timed out or was stopped is recorded failed: the execution end rule, the status update's reading of the event, and the sweep that stays as the backstop."
kind: explanation
sidebar:
  order: 3
---

A pipeline or reports run is a state machine execution: `cpipesSM` or `cpipesNativeSM` for a
pipeline, `reportsSM` for reports. Each task of the state machine has a catch (`MkCatchProps`,
`cdk/jetstore_one/stack`) that routes its own failure to the status update Lambda, which records the
run `failed` with its failure details, and writes the failed-run metric the `autoServerFailed` and
`autoLoaderFailed` alarms watch.

Two ends of an execution are not a failure of any task, so no catch sees them:

- **a time-out**: the execution ran past its state machine's timeout, `JETS_CPIPES_SM_TIMEOUT_MIN`
  for the cpipes state machines (60 minutes by default), and one hour for `reportsSM`;
- **an abort**: someone stopped the execution (`StopExecution`, from the Step Functions console or
  the API).

The execution then ends where it is, and the status update does not run.

## The execution end rule

Since 2026-12-20 the stack has an EventBridge rule on the default bus, `stateMachineExecutionEnded`
plus the stack suffix (`AddExecutionEndRule`, `cdk/jetstore_one/stack/execution_end_rule.go`). It
matches Step Functions' *Step Functions Execution Status Change* events whose status is `TIMED_OUT`
or `ABORTED`, of the state machines the stack builds. Step Functions sends those events for every
execution of a standard state machine; nothing turns them on. The rule's target is the status update
Lambda itself.

The event carries the execution's ARN, its status and its input. The input is what the apiserver
passed when it started the execution (`startStateMachine`, `jets/datatable/pipeline_execution.go`),
and its `errorUpdate` is the argument the state machine's own error task would have passed the
Lambda: the run's `pipeline_execution_status` key, its file key and, for a pipeline, `cpipesMode`.
So the event maps back to its run with no lookup.

The Lambda (`cdk/jetstore_one/lambdas/status_update`) tells the event from a task's argument by its
`detail-type`, and reads it with `StatusUpdateArgumentsFromExecutionEvent`
(`jets/datatable/execution_status_event.go`). The run is recorded as any failed run is
(`StatusUpdate.CoordinateWork`, `jets/datatable/status_update.go`), with:

| Column | Value |
|---|---|
| `status` | `failed` |
| `failure_details` | *The state machine execution timed out* (or *was aborted*), *so the run was stopped where it was*, and the execution's ARN; the event's cause after it, when it has one |
| `failure_class` | the event's error, verbatim, when it has one; empty otherwise |
| `failure_source` | `execution_status` |

The run's first failed node's error, when one recorded an error, is put ahead of the details, as for
any failed run, and `failure_source` is then `node_error_message`. The failed-run metric is written,
the pipeline coordinator map is updated, and the session is locked in `session_registry`, as for any
failed run. A hub sees the run among its publisher's failed runs, with that `failure_source`, and
the failed-run alarm among its firing alarms: `autoLoaderFailed` for a loader run,
`autoServerFailed` for any other.

**The run is recorded only if it is still `submitted`** (`StatusUpdate.OnlyIfSubmitted`). A run
already recorded is left as it is, and so is a run the sweep below already marked `timed_out`.

**The status write is a claim** (`claimStatus`, `jets/datatable/status_update.go`). An execution can
time out while its own last status update runs, so two status updates of one run can run at once:
the run's own and the rule's. Each writes the status in one conditional statement, the rule's when
the run is still `submitted`, the run's own when no status update has recorded the run yet
(`completed` or `failed`). The first to write records the run: its status, the failed-run metric,
the steps, the registrations, the coordinator map and the notification. The other changes nothing
and stops. Until 2026-12-20 the rule's update read the status and wrote it afterwards, so both could
record the run, the last write keeping its status. The notification is now sent after the status is
written; it was sent before.

**An input too large for the event** (`detail.inputDetails.included` false) is read with Step
Functions' `DescribeExecution` (`FillExecutionEventInput`,
`jets/datatable/execution_status_event.go`). The stack allows the status update Lambda's role
`states:DescribeExecution` on the executions of the state machines the rule matches, and nothing
else; the role is `StatusUpdateLambdaRole`, the status update Lambda's own (until 2026-12-20 it was
`LambdaExecutionRole`, which the stack's other Lambdas share). When the input cannot
be read the Lambda returns the error, so Lambda retries the event, twice. An event the Lambda cannot
read otherwise (an execution not started by the apiserver) is logged and not retried.

## What the event does not carry

The execution's input does not carry the run's cpipes env, which the sharding starter computes and
puts in the `errorUpdate` a task's catch passes. So:

- **a loader run** (the `Jets_Loader` pipeline) has its env read from the run's main input schema
  provider, the schema event `startLoader` registered, where the starter's env began
  (`StatusUpdate.recoverLoaderEnv`). It then takes the path its own failed status update takes: it
  writes the loader's failed-run metric, so `autoLoaderFailed` fires, its `input_loader_status` row
  is recorded `failed` with the failure details, and the loaded file is registered, as a failed
  load's is. Until 2026-12-20 it wrote the server's metric and its `input_loader_status` row was not
  updated. Its `input_loader_status` row is recorded whether or not one of the run's workers had
  finished (`updateInputLoaderStatus`, `jets/datatable/input_loader_status.go`): the counts are
  read from `cpipes_execution_status_details` when a worker finished, and left as they were, empty,
  when none did. Until 2026-12-20 a run none of whose workers finished, every one still in
  progress when the execution timed out, left the row as the load request wrote it, `submitted`;
- the input's `notify_api_gateway_override`, `no_notifications` for a pipeline, holds, so no failure
  notification is sent, as none was before the rule.

## A sharding start that fails

The same is true of the status update the sharding start's own catch makes
(`runStartSharingTask`, `cdk/jetstore_one/stack/build_cpipes_sm.go`): the start failed before it
computed the env, so the catch passes the execution input's `errorUpdate`, with no env. Since
2026-12-20 a loader run's env is read from its schema provider there too (`recoverLoaderEnv` runs
for every compute pipes status update with no env), so a loader run whose sharding start failed
writes the loader's failed-run metric, has its `input_loader_status` row recorded `failed` with the
failure details and no counts, and has its file registered, as a failed load's is. Until then it
wrote the server's metric and its `input_loader_status` row stayed `submitted`. A run that is not a
loader run is recorded as before.

Such a status update can run before the apiserver has written the run `submitted`:
`StartPendingTasks` (`jets/datatable/pipeline_execution.go`) starts a pending run's state machine,
then writes it `submitted`, and a start that fails at once records the run `failed` first. Since
2026-12-20 that write is made only if the run is still `pending` (`pendingToSubmittedSQL`), so the
run keeps the status its update recorded. Until then the run was written back to `submitted`, its
failure details kept, and the sweep below marked it `timed_out` once its time-out had passed.

The other write is conditional in the same way. When the start itself fails, `StartPendingTasks`
records the run `failed` with the start's error as its failure details (`pendingToFailedSQL`,
`recordFailedStart` in `jets/datatable/pending_tasks_failed_start.go`), and since 2026-12-20 only
if the run is still `pending`. A start can return an error after its execution has begun, and that
execution's status update may already have recorded the run; it keeps that status and its details,
and `StartPendingTasks` logs that it did. Until then such a run was written `failed` over them.

## The sweep, the backstop

Each look for pending pipelines (`StartPendingTasks`, hourly in the apiserver and at each status
update) marks `timed_out` a run still `submitted` ten minutes past its state machine's timeout
(`timeOutSubmittedSQL`): `JETS_CPIPES_SM_TIMEOUT_MIN` plus ten minutes for a run of `cpipesSM` or
`cpipesNativeSM`, and `ReportsSMTimeoutMin`, the reports state machine's hour, plus ten minutes for a
run of `reportsSM`. A run says which state machine runs it by its process
(`process_config.state_machine_name`); a run whose process row is gone takes the cpipes timeout.
Until 2026-12-20 a reports run took the cpipes timeout too.

The sweep writes no failure details and no failed-run metric. With the rule in place it marks only a
run whose event was not recorded: a stack deployed before the rule, or a status update that failed.
A run the rule recorded is `failed`, not `submitted`, so the sweep leaves it alone.
