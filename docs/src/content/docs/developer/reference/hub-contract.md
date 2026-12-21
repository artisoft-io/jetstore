---
title: Hub contract
description: Every field that may cross from a spoke to its hub, with its PHI review.
kind: reference
---

<!-- Generated from the registry of jets/hub/contract (registry.go). Do not edit:
     change the registry, then run UPDATE_GOLDEN=1 go test ./jets/hub/contract/ -->

The hub contract is the only thing that crosses from a spoke to its hub, from a hub to its own
parent, and from a hub to a spoke. It is a list of named fields, each reviewed: encoding refuses a
field the list does not name, decoding refuses an unknown field, an unknown kind and any contract
version other than 1, and a test fails on a struct field the list does not name.

Every field is always written: a field with no value is `null`, never absent. A refused object is
recorded by its refusal class, never by its content.

**Small-count suppression.** A field marked *suppressed* below that holds a count, or an integer
value, from 1 to 10 is sent as `"1-10"`; 0 is sent as 0. It is on unless the spoke's
deployment sets `JETS_HUB_NO_ACO_DATA=true`. A hub forwards records as it received them and computes
no total from them.

**Narrowing.** A hub that is also a spoke forwards the telemetry kinds named in
`JETS_HUB_FORWARD_KINDS` (all of them when it is unset), with its own `stack_id` appended to each
record's path. A hop can drop kinds and never add one. The control kinds (`request`, `ack`,
`runbook_result`) go one hop only.

**The one field not reviewed here** is `rows` of a released runbook result's step: it is sent
only when the person releasing the result chose to send the rows, and what they hold is that
person's decision.

## batch

A batch is one object under `spokes/<account>/<stack_id>/telemetry/`: telemetry envelopes, all from one sender.

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `batch_id` | `id` | yes |  | The batch's id, its sent time to the millisecond then a random suffix, so batch names sort by time. | A time and random digits. |
| `envelopes` | `list` of `envelope` | yes |  | The batch's envelopes, all from one sender and all of telemetry kinds. | Each envelope is checked field by field. |

## envelope

Every record travels in an envelope. A request, an ack and a runbook result are one envelope per object.

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `contract_version` | `integer` | yes |  | The contract version the envelope was encoded with; a decoder refuses any other. | A constant of the publisher's code. |
| `kind` | `enum`: `fleet_state`, `pipeline_run`, `alarm_state`, `detection`, `runbook_result`, `request`, `ack` | yes |  | The record's kind, which names its fields. | A closed vocabulary. |
| `origin` | `stack_id` | yes |  | The stack the record describes; for a request, the spoke it is addressed to. | A stack_id, chosen by the fleet's operator when the stack was deployed. |
| `path` | `stack_id_list` | yes |  | The hubs the record passed through, in order; empty at the origin. | Stack_ids, as origin. |
| `sender` | `sender` | yes |  | The stack that wrote the object: the last of path, or the origin when path is empty; empty for a request. | A stack_id, as origin. |
| `sent_at` | `timestamp` | yes |  | When the sender encoded the envelope. | A time of the platform, not of the data. |
| `record` | `record` | yes |  | The record, whose fields are its kind's. | Checked field by field against its kind. |

## fleet_state

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `jetstore_version` | `name` | yes |  | The JetStore release the stack runs (JETS_VERSION). | A release stamp of the platform. |
| `workspace_name` | `name` | yes |  | The active workspace's name (WORKSPACE). | A configuration name chosen by the deployment. |
| `workspace_version` | `name` |  |  | The latest compiled version of the workspace (jetsapi.workspace_version.version). | A version stamp the compile writes. |
| `workspace_commit` | `commit` |  |  | The workspace commit that version was compiled from (jetsapi.workspace_version.workspace_commit). | A hex sha. |
| `publisher_contract_version` | `integer` | yes |  | The contract version the origin's publisher speaks, kept as received when a hub forwards the record. | A constant of the publisher's code. |
| `observed_at` | `timestamp` | yes |  | When the publisher read these versions; the hub's heartbeat. | A time of the platform. |

## pipeline_run

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `run_key` | `integer` | yes |  | The run's key at the origin (pipeline_execution_status.key), used instead of its session id. | A serial number; the session id is not sent because a caller may supply it. |
| `client` | `name` | yes |  | The run's client code (pipeline_execution_status.client). | A configuration name from client_registry, not a person. |
| `org` | `name` |  |  | The org code of the run's main input (input_registry.org), null when it has none. | A configuration name from client_org_registry, not a person. |
| `process_name` | `name` | yes |  | The run's process (pipeline_execution_status.process_name). | A configuration name of the workspace. |
| `main_object_type` | `name` | yes |  | The run's main object type (pipeline_execution_status.main_object_type). | A domain key of the workspace. |
| `status` | `token` | yes |  | The run's status (pipeline_execution_status.status). | A status the platform sets. |
| `failure_class` | `token` |  |  | The Step Functions error class of a failed run (pipeline_execution_status.failure_class). | An error type name the platform computes, with no space; failure_details, the prose beside it, is not sent. |
| `failure_source` | `open_enum`: `lambda_error_message`, `ecs_stopped_reason`, `cause_text`, `plain_string`, `unstructured`, `none`, `node_error_message`, `job`, `execution_status` |  |  | Where the run's failure details came from, one of: lambda_error_message, ecs_stopped_reason, cause_text, plain_string, unstructured, none, node_error_message, job, execution_status. The first five are the arm of the status-update decoder that produced them; none, a run that carried no failure object; node_error_message, the error of the run's first failed node, put ahead of the decoded text; job, the error a job that is not a pipeline recorded itself; execution_status, a run whose state machine execution timed out or was aborted, recorded from the execution's status change event (pipeline_execution_status.failure_source). | A closed vocabulary of the platform (the FailureSource constants of jets/datatable). |
| `start_time` | `timestamp` | yes |  | When the run was submitted, in UTC. | A time of the platform; the input span's dates are not sent. |
| `last_update` | `timestamp` | yes |  | When the run's status last changed, in UTC. | A time of the platform. |
| `workspace_version` | `name` |  |  | The compiled workspace version the run was submitted under (pipeline_execution_status.workspace_version). | A version stamp the compile writes. |
| `main_input_records_count` | `count` |  | yes | The records read from the run's main input, null until the run ends. | A count, suppressed from 1 to 10. |
| `dropped_records_count` | `count` |  | yes | The records the run's retain window dropped, null when no step names one. | A count, suppressed from 1 to 10. |

## alarm_state

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `alarm_name` | `name` | yes |  | The CloudWatch alarm's name. | A name the stack's template gives; the alarm's state reason is not sent. |
| `state` | `enum`: `OK`, `ALARM`, `INSUFFICIENT_DATA` | yes |  | The alarm's state. | A closed vocabulary of CloudWatch. |
| `changed_at` | `timestamp` | yes |  | When the alarm last changed state. | A time of the platform. |

## detection

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `detection_kind` | `enum`: `anomaly`, `hypothesis` | yes |  | An anomaly (jetsapi.anomaly) or a causal hypothesis (jetsapi.hypothesis). | A closed vocabulary. |
| `detection_ref` | `ref` | yes |  | The SHA-256 of the spoke's anomaly_id or hypothesis_id, so the hub tells detections apart. | A digest; the id's text, which embeds a table name and a session id, is not sent. |
| `run_key` | `integer` |  |  | The run the detection is about, when it is about one (the pipeline_run's run_key). | A serial number. |
| `signal_type` | `open_enum`: `volume`, `freshness`, `schema`, `distribution`, `rule_breach`, `cost`, `duration`, `rejection_rate`, `cardinality`, `referential`, `step_regression`, `worker_stall`, `arrival` |  |  | An anomaly's signal (anomaly_signal_type). | The closed vocabulary of anomaly_signal_type_ck. |
| `subject_type` | `open_enum`: `feed`, `pipeline`, `stage`, `run`, `table`, `column`, `worker`, `edge` |  |  | What an anomaly is about (anomaly_subject_type); its subject_ref, a name, is not sent. | The closed vocabulary of anomaly_subject_type_ck. |
| `observed_value` | `value` |  | yes | An anomaly's observed value, when it is a number or a date (anomaly_observed_value). | A number or a delivery period's date, never prose; an integer from 1 to 10 is suppressed as a count. |
| `expected_min` | `value` |  | yes | An anomaly's expected minimum, when it is a number or a date (anomaly_expected_min). | As observed_value; the expected basis, a sentence, is not sent. |
| `expected_max` | `value` |  | yes | An anomaly's expected maximum, when it is a number or a date (anomaly_expected_max). | As observed_value; the deviation magnitude is not sent, because with an expected value it would give back a suppressed count. |
| `cause_category` | `open_enum`: `source_delivery_failure`, `source_content_change`, `transport_failure`, `parse_failure`, `validation_breach`, `transformation_defect`, `infrastructure_failure`, `dependency_failure`, `capacity_or_cost_deviation`, `benign_variation` |  |  | A hypothesis's cause class (hypothesis.cause_category); null when it names none. | The closed vocabulary of hypothesis_cause_category_ck; the cause sentence and all evidence are not sent. |
| `locus` | `open_enum`: `run_not_started`, `step_never_started`, `worker_not_terminated`, `worker_failed`, `sink_failed_under_completed_worker`, `rows_lost_silently`, `per_record_failures_reported`, `per_record_failures_unreportable`, `written_not_arrived`, `delivery_overdue`, `delivery_departs_profile`, `job_failed`, `main_input_empty`, `run_error_reported` |  |  | Where in the execution record a hypothesis was raised (hypothesis_locus). | The closed vocabulary of hypothesis_locus_ck. |
| `confidence` | `number` |  |  | A hypothesis's confidence, from 0 to 1. | A number the ranker computes. |
| `detected_at` | `timestamp` | yes |  | When the anomaly was detected, or the hypothesis's incident was. | A time of the platform. |

## runbook_result

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `request_id` | `id` | yes |  | The hub's request the run was started for. | An id the hub made. |
| `runbook` | `token` | yes |  | The runbook's name, its file name without .rb.json. | A file name of the workspace, with no path. |
| `run_key` | `integer` | yes |  | The run's key at the spoke (runbook_run.key). | A serial number. |
| `status` | `open_enum`: `running`, `paused`, `completed`, `failed`, `aborted` | yes |  | The run's status (runbook_run.status). | The closed vocabulary of jets/runbook. |
| `started_at` | `timestamp` | yes |  | When the run started. | A time of the platform. |
| `finished_at` | `timestamp` |  |  | When the run finished. | A time of the platform. |
| `released_at` | `timestamp` | yes |  | When a person released the result. | A time of the platform. |
| `released_by_role` | `token` |  |  | The role of the person who released the result. | A role name; the releaser's email is not sent. |
| `steps` | `list` of `runbook_result.step` | yes |  | Each execution of each step, in order. | Each step is checked field by field; its SQL, bound values, outputs, decision and error are not sent. |

## runbook_result.step

One execution of one step of a released runbook run, in `runbook_result`'s `steps`.

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `step_id` | `token` | yes |  | The step's id in the runbook. | An identifier the runbook's author wrote. |
| `iteration` | `integer` | yes |  | The repeat iteration, from 0. | A number. |
| `type` | `open_enum`: `query`, `ddl`, `assert`, `wait`, `repeat`, `pause`, `manual`, `start_pending`, `start_pipeline`, `put_schema_event`, `compile` | yes |  | The step's type. | The closed vocabulary of jets/runbook. |
| `status` | `open_enum`: `pending`, `running`, `waiting`, `awaiting_confirmation`, `awaiting_input`, `completed`, `failed`, `skipped`, `denied`, `interrupted` | yes |  | The step's status. | The closed vocabulary of jets/runbook. |
| `row_count` | `count` |  | yes | Every row a query or wait step returned (runbook_step_run.row_count). | A count, suppressed from 1 to 10. |
| `assert_outcome` | `open_enum`: `held`, `failed` |  |  | An assert step's outcome: held, or failed (which includes a condition that could not be evaluated); null for other steps. | A closed vocabulary; the assert's message is not sent. |
| `rows` | `rows` |  |  | The step's rows, null unless the person releasing the result chose to send them. | **The releaser's decision.** The releaser's decision, made with the rows in front of them; the only field not reviewed here. |

## request

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `request_id` | `id` | yes |  | The request's id, made by the hub. | A time and random digits. |
| `request_kind` | `open_enum`: `run_runbook`, `report_versions` | yes |  | What is asked: run_runbook, or report_versions (reserved). | A closed vocabulary. |
| `runbook` | `token` |  |  | The runbook to run, for run_runbook. | A file name of the spoke's workspace, with no path. |
| `parameters` | `parameters` | yes |  | The runbook's parameters by name, as scalars or lists of scalars. | Flows from the hub to the spoke and holds what a hub user typed; nothing in it comes from a spoke. |
| `requested_by_role` | `token` | yes |  | The role of the hub user who asked. | A role name; the hub keeps the user's email in jetsapi.hub_request. |
| `requested_at` | `timestamp` | yes |  | When the hub user asked. | A time of the platform. |

## ack

| Field | Type | Required | Suppressed | Meaning | PHI review |
|---|---|---|---|---|---|
| `request_id` | `id` | yes |  | The request answered. | An id the hub made. |
| `outcome` | `enum`: `accepted`, `refused` | yes |  | Accepted or refused. | A closed vocabulary. |
| `refusal_class` | `open_enum`: `malformed`, `unsupported_kind`, `unknown_runbook`, `invalid_parameters`, `already_running`, `not_permitted`, `failed_to_start` |  |  | Why a request was refused; null when it was accepted. | A closed vocabulary; no error message is sent. |
| `run_key` | `integer` |  |  | The runbook run the request started (runbook_run.key), null when refused. | A serial number. |
| `acked_at` | `timestamp` | yes |  | When the spoke answered. | A time of the platform. |

## Field types

| Type | What it may hold |
|---|---|
| `name` | 1 to 128 printable characters, none of them `/`, `@` or `=`, which every file key and every email carries |
| `token` | 1 to 128 characters with no space, from `A-Z a-z 0-9 . _ - : + * $` |
| `enum` | one value of the field's vocabulary; a reader refuses any other, so a value added to it is a new contract version, and the readers (the hubs, and the spokes for a request) are upgraded first |
| `open_enum` | one value of the field's vocabulary when the record's origin sends it; a hub reads and forwards any `token`, so a hub on an older release accepts a value a newer release added to the vocabulary |
| `commit` | a git commit's hex sha, 7 to 64 digits |
| `stack_id` | a `stack_id`: a lowercase letter or digit, then up to 39 lowercase letters, digits and dashes |
| `stack_id_list` | a list of distinct `stack_id`s |
| `sender` | a `stack_id`, or empty for a request |
| `id` | an id made of a UTC time, `20060102T150405.000Z`, a dash and 12 hex digits |
| `ref` | 64 hex digits, the SHA-256 of an id |
| `timestamp` | an RFC 3339 time, encoded in UTC |
| `integer` | a JSON integer |
| `number` | a JSON number |
| `count` | a non-negative JSON integer, or `"1-10"` |
| `value` | a string holding a decimal number, a date (`2006-01-02`), or `"1-10"` |
| `parameters` | an object of parameter names to JSON scalars or lists of scalars |
| `rows` | a list of objects whose values are JSON scalars |
| `list` | a list of objects of the scope named |
| `record` | an object of the envelope's kind |

## The hub's tables

Each kind a spoke writes has a table in the `jetsapi` schema, whose columns are `key`, `origin`, `path`, `sender`, `batch` (the object key the record was read from) and `received_at`, then the kind's fields. The hub keeps one row per origin and identity, the latest received.

| Table | Identity |
|---|---|
| `hub_fleet_state` | `origin` |
| `hub_pipeline_run` | `origin`, `run_key` |
| `hub_alarm_state` | `origin`, `alarm_name` |
| `hub_detection` | `origin`, `detection_kind`, `detection_ref` |
| `hub_runbook_result` | `origin`, `request_id` |
| `hub_ack` | `origin`, `request_id` |

Beside them, `hub_spoke` is the registry of spokes, `hub_ingest_refusal` records each refused object by its key, sender, time and refusal class, and `hub_request` is the hub's record of the requests it sent. All of them are listed in [System tables](/docs/developer/reference/generated/system-tables/).

## Refusal classes

- `malformed`
- `unsupported_version`
- `unknown_kind`
- `unknown_field`
- `missing_field`
- `invalid_value`
- `invalid_path`
- `empty_batch`
