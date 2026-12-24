---
title: Read a hub's ingestion and alerts
description: What a hub's ingestion reads from its spokes, what it refuses, how its three alarms are raised, and how to read the refusals.
kind: how-to
sidebar:
  order: 17
---

A hub (see [Deploy a hub and its spokes](/docs/install/how-to/hub-and-spokes/)) runs its
**ingestion** in its apiserver: a loop that reads the batches its spokes write into its bucket, stores
their records in the hub's tables, and writes the counts its three alarms watch. The code is
`jets/hub/ingest`.

**It is off unless the stack is a hub.** With `JETS_HUB_ENABLED` unset, or `false`, the apiserver
reads no other hub setting, opens no bucket and starts no loop (`TestStartIsOffByDefault`). On a hub
it reads the bucket the stack's template names in `JETS_HUB_SELF_BUCKET`.

## The setting

| Setting | Value |
|---|---|
| `JETS_HUB_INGEST_INTERVAL_MIN` | How often the ingestion runs, in whole minutes from 1 to 15; 5 when unset. It is a hub setting: on a stack that is not a hub it stops the synth |

The maximum is the period of the hub's alarms. Each alarm reads the largest count written in a
15-minute period and treats missing data as not breaching, so a longer cycle would leave periods with
no count, and an alarm would return to OK while its cause stands.

## What it reads

Each cycle runs under a PostgreSQL advisory lock, so two apiserver tasks during a rollout do not both
run it. It:

1. **Updates the registry**, `jetsapi.hub_spoke`, from `JETS_HUB_SPOKES_JSON`: each direct spoke with
   its account and its `group` as `group_name`, and, the first time it is listed, `registered_at`.
   `first_seen_at` is the hub's first batch from it, null until then. A spoke no longer in the list keeps its row, with
   `removed_at` set, and its records stay. It is out of the fleet the alarms count, with every stack
   below it. Listing it again clears `removed_at`.
2. **Reads each direct spoke's new batches**: the keys under `spokes/<account>/<stack_id>/telemetry/`,
   the account being the one `JETS_HUB_SPOKES_JSON` gives the spoke, after the spoke's `last_batch`, in
   order, at most 500 a spoke a cycle. A batch name sorts by the time it was made, and the spoke writes
   its batches one after the other, so the hub reads them in the order they were sent. Then it
   **records, without reading them, the keys under the spoke's account that are not under its own
   prefix** (`account_mismatch`, below), at most 100 on either side of the prefix a cycle.
3. **Stores each batch it accepts in one transaction**: every record upserted into
   `jetsapi.hub_<kind>` on the table's identity (the origin and the record's subject, so a later record
   about the same run or alarm replaces the earlier one), the stacks below the spoke that it carries
   added to the registry with their `parent`, and the spoke's `last_seen_at` and `last_batch`. A batch
   is stored once, however a cycle ends: the batch and the spoke's `last_batch` move together.
4. **Writes the three metrics** (below).

Only the telemetry kinds are stored here (`fleet_state`, `pipeline_run`, `alarm_state`,
`detection`). Acks and runbook results are read by the hub's control.

**A stack below a spoke** is one whose records a spoke forwards: a spoke that is itself a hub. Its row
in `hub_spoke` has a `parent`, the hub it reports to, and no account. It is added the first time a
batch carries one of its records, and so is each hub on the record's path. Its `last_seen_at` is the
last time a batch carried one of its records. **A hub that forwards fewer kinds**
(`JETS_HUB_FORWARD_KINDS`) should forward `fleet_state`, the heartbeat; otherwise the stacks below it
read as silent.

## What it refuses

A batch is refused whole, and recorded in `jetsapi.hub_ingest_refusal` by its key, the spoke whose
prefix it was under (`sender`), the time and a class. **Never its content, and never the error that
refused it**, so nothing a spoke wrote reaches the table except the key it wrote at. A refused batch
is not read again; the spoke's later batches are read as usual.

| Class | What it means |
|---|---|
| `malformed_key` | A key under the spoke's `telemetry/` that the layout does not make. The object is not read, and the spoke's `last_batch` does not move to it: a key that sorted after every name the spoke will make would otherwise hide them. It is recorded once |
| `too_large` | An object over 8 MiB. It is not read |
| `malformed` | Not JSON, or JSON of the wrong shape |
| `unsupported_version` | A contract version this hub does not speak: upgrade the hub |
| `unknown_kind` | A kind outside the contract, or a control kind in a batch |
| `unknown_field` | A field the contract does not name |
| `missing_field` | A field of the contract absent, or a required one null |
| `invalid_value` | A value of the wrong shape for its field |
| `invalid_path` | An origin, path and sender that do not agree, or a path naming a stack twice |
| `empty_batch` | A batch with no record |
| `batch_id_mismatch` | A batch whose `batch_id` is not its object's name |
| `wrong_sender` | A record whose sender is not the spoke whose prefix it was under |
| `origin_not_descendant` | A record whose origin is neither the spoke nor a stack below it: another direct spoke, this hub itself, a path through another direct spoke, or a stack the registry already holds below another parent |
| `store_refused` | A batch the database refused to store, with a data exception or an integrity violation. The log names its SQLSTATE |
| `account_mismatch` | A key under a direct spoke's account, `spokes/<account>/`, that is not under the spoke's own prefix: it names another `stack_id`, or none. Only that account can have written it, since the bucket policy lets an account write under its own account's prefix alone. The object is not read, the spoke's `last_batch` does not move, and it is recorded once, with the spoke as `sender` |

The classes from `malformed` to `empty_batch` are the contract's (see
[Hub contract](/docs/developer/reference/hub-contract/)); the others are the ingestion's own.

A bucket or a database that does not answer is not a refusal: the spoke stays at its last batch, the
apiserver logs it, and the next cycle reads from there.

**A stack moved from under one spoke to under another** is refused as `origin_not_descendant` until
its row's `parent` is changed: a spoke cannot take over another's stacks. A direct spoke removed from
the list may reappear below another spoke without that.

## How its alerts are raised

Each cycle writes one value of each metric in the namespace `JetStore/Hub`, with no dimension, as a
line of CloudWatch embedded metric format on the apiserver's standard output (`awsi.LogMetricIn`).
**Each metric's name has the stack's `JETS_STACK_SUFFIX` appended**, which the stack passes the
apiserver as `JETS_HUB_METRIC_SUFFIX` (`SilentSpokesTwo` on a stack whose suffix is `Two`; plain
`SilentSpokes` on a stack with none), so two hub stacks in one account write and watch metrics of
their own. The names come from `jets/hub/transport` (`HubMetrics`, `HubMetricName`), which the
stack's alarms read too. CloudWatch Logs extracts the metric from the apiserver's log group, so the
ingestion needs no CloudWatch permission. The stack's three alarms (`hubSilentSpokes`,
`hubFailedRuns`, `hubFiringAlarms`, each with the stack's suffix) fire when a count is 1 or more in a
15-minute period.

| Metric | Counts |
|---|---|
| `SilentSpokes` | The stacks of the fleet, direct spokes and the stacks below them, with no batch carrying their records within `JETS_HUB_SILENT_AFTER_MIN` (180 minutes when unset). **A spoke listed and never heard from is silent once that time has passed since it was listed** (`hub_spoke.registered_at`): that is how a spoke whose publisher cannot reach the bucket shows, and a hub deployed before its spokes does not alarm at once. The fleet screen applies the same rule |
| `FailedRuns` | The runs the cycle stored as `failed` that the hub did not already hold as failed: a run sent again unchanged is not counted twice |
| `FiringAlarms` | The fleet's alarms whose latest reported state is `ALARM` |

No metric names a spoke. The fleet screen says which.

## Read the refusals

The hub's tables are `jetsapi` tables, readable from the Query Tool:

```sql
SELECT refused_at, sender, refusal_class, batch
FROM jetsapi.hub_ingest_refusal
ORDER BY refused_at DESC
LIMIT 50
```

- **A run of `wrong_sender` or `origin_not_descendant` from one spoke** is a spoke writing records it
  should not: a misconfigured `JETS_HUB_STACK_ID` on the spoke, or a stack moved in the tree.
- **`unsupported_version` or `unknown_field` after a spoke's upgrade** is a spoke on a newer contract
  than its hub: upgrade the hub.
- **`malformed_key`** is an object written under the spoke's prefix by something other than its
  publisher.
- **`account_mismatch`** with a silent spoke is almost always a spoke deployed with a
  `JETS_HUB_STACK_ID` other than the one the hub lists for its account: the key names the
  `stack_id` it used. Correct the spoke's setting, or the hub's list.

To see which stacks are silent, and since when:

```sql
SELECT stack_id, parent, group_name, registered_at, last_seen_at, removed_at
FROM jetsapi.hub_spoke
ORDER BY last_seen_at NULLS FIRST
```
