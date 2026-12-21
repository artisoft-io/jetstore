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
failed run. A hub sees the run among its publisher's failed runs, with that `failure_source`.

**The run is recorded only if it is still `submitted`** (`StatusUpdate.OnlyIfSubmitted`). A run
already recorded is left as it is: an execution that timed out while its own status update ran, or a
run the sweep below already marked `timed_out`. An event the Lambda cannot read (an execution not
started by the apiserver, or an input too large for the event to carry) is logged and not retried.

## What the event does not carry

The execution's input does not carry the run's cpipes env, which the sharding starter computes and
puts in the `errorUpdate` a task's catch passes. Without it:

- a loader run (the `Jets_Loader` pipeline) writes the server's failed-run metric, so
  `autoServerFailed` fires rather than `autoLoaderFailed`, and its `input_loader_status` row is not
  updated;
- the input's `notify_api_gateway_override`, `no_notifications` for a pipeline, holds, so no failure
  notification is sent, as none was before the rule.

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
