---
title: Read a spoke's hub publisher
description: What a spoke sends its hub, how often, and how to read where its publisher stands in jetsapi.spoke_publish_state.
kind: how-to
sidebar:
  order: 17
---

A spoke's **hub publisher** is a loop in its apiserver that sends the stack's telemetry to its parent
hub, as batches of the hub contract's records written under `spokes/<account>/<stack_id>/telemetry/`
in the parent's bucket, the account being the stack's own, which the stack passes its apiserver as
`JETS_HUB_SELF_ACCOUNT`. It is `jets/hub/publish`, and it reads and writes nothing else of the
parent's bucket. A spoke with no `JETS_HUB_SELF_ACCOUNT` (one whose template predates it) logs why
and does not start.

**It runs only on a spoke with a publish interval**: `JETS_HUB_STACK_ID`, `JETS_HUB_BUCKET` and
`JETS_HUB_PUBLISH_INTERVAL_MIN` all set (see [Deploy a hub and its spokes](/docs/install/how-to/hub-and-spokes/)). With
any of them unset it does not start, and the apiserver behaves as before.

## What a spoke sends

Every record is one of the contract's kinds, with the contract's fields and no others
([The hub contract](/docs/developer/reference/hub-contract/)). Every batch goes through the
contract's encoder, which refuses a field the contract does not name and replaces a count from 1 to
10 with `"1-10"`, unless the deployment set `JETS_HUB_NO_ACO_DATA=true`.

| Kind | What | When |
|---|---|---|
| `fleet_state` | The JetStore release (`JETS_VERSION`), the workspace and its latest compiled version and commit | Every cycle: it is the hub's heartbeat |
| `pipeline_run` | Each run of `jetsapi.pipeline_execution_status`, narrowed: its key, client, the org of its main input, process, object type, status, failure class and source, times, workspace version and two counts | When the run first appears and whenever one of those fields changes, so a run is sent as it starts, again as it ends, and again when its counts are written; the hub keeps the latest |
| `alarm_state` | Each of this stack's CloudWatch alarms: its name, state, and when the state began | When its state changes, and every alarm at least once a day |
| `detection` | Each anomaly and causal hypothesis of the agentic layer: its kinds, closed vocabularies and numbers, and a digest of its id | Once |

**What is never sent**: a run's failure details, file key, user email, session ids and input span;
an alarm's state reason; an anomaly's subject, expected basis and deviation; a hypothesis's cause and
evidence. An anomaly's value is sent when it is a decimal, or a date on a delivery signal
(`freshness`, `arrival`); any other value is sent as null, because a date read from a data column can
be one member's.

**How often.** Every `JETS_HUB_PUBLISH_INTERVAL_MIN` minutes, starting a minute after the apiserver
starts. Each cycle reads again the runs changed since a day before the previous cycle, and sends
those it has not sent as they are now. So a run whose status was written by a transaction still open
when a cycle ran is sent by the next one, provided the transaction lasted less than a day. The first
cycle sends the last seven days, and so does a cycle after the publisher was stopped for longer;
detections older than seven days are not sent.

**A record the contract refuses is dropped**, and the apiserver's log names its kind and the
refusal's class, never its content. The others are sent.

**Which alarms are this stack's.** An account may hold several stacks' alarms, and only their names
tell them apart: each is named with the stack's `JETS_STACK_SUFFIX`, which may be empty. So the stack
passes its apiserver the names of the alarms it creates, in `JETS_HUB_ALARM_NAMES`, and the publisher
asks CloudWatch for those alarms and no others. It is set by the stack, not by the deployment.

**On a hub that is also a spoke**, the publisher also forwards what its own spokes sent it, from its
`hub_*` tables: each record keeps its origin, has this stack appended to its path, and is narrowed to
`JETS_HUB_FORWARD_KINDS`. Requests, acks and released results are never forwarded, and nothing is
totalled: a count suppressed at its source stays `"1-10"`.

## Read the publisher's state

The publisher keeps two tables of its own on the spoke. Neither is sent.

`jetsapi.spoke_publish_state` has one row per stream: a kind, or `forward.<kind>` for what a hub
forwards.

```sql
SELECT stream, watermark, last_batch, last_sent_at, last_error_class, last_error_at
  FROM jetsapi.spoke_publish_state ORDER BY stream;
```

- `last_sent_at` is when a record of the stream last reached the bucket, and `last_batch` the batch
  that carried it: its object is `spokes/<account>/<stack_id>/telemetry/<last_batch>.json`.
- `watermark` is how far the windowed streams (`pipeline_run`, `forward.*`) have sent; for
  `pipeline_run` it is when the last cycle that read the runs started, and the next reads from a day
  before it. **It moves only after every batch of a cycle was written**, so a cycle that fails sends
  the same window again next time; the hub keeps one row per record, so nothing is counted twice.
  A `forward.*` watermark stays two minutes behind the database's clock, and each cycle reads past
  it to the clock: what a hub received just before its cycle is forwarded by that cycle, a spoke's
  fleet state included, which the hub stores again at every batch.
- `last_error_class` is null when the last cycle sent the stream. Otherwise it is a class, never an
  error's text:

| Class | Meaning |
|---|---|
| `aws:<code>` | S3 or CloudWatch refused, with that error code: `aws:AccessDenied` usually means the hub does not list this spoke yet, or `JETS_HUB_BUCKET` names the wrong bucket |
| `unreachable`, `timeout` | The bucket did not answer; the next cycle tries again |
| `db:<sqlstate>` | The spoke's database refused a read |
| `not_configured` | `alarm_state` only: the apiserver has no `JETS_HUB_ALARM_NAMES` (a stack deployed before it) |
| `source_absent` | `detection` only: the agentic layer's tables are not installed |

`jetsapi.spoke_publish_ledger` holds the runs, alarms and detections sent, so a run is sent again
only when a field it sends changes, an alarm when it changes or a day has passed, and a detection
once. On a hub that is also a spoke it holds the received rows forwarded since the watermark, so a
row read by two cycles is forwarded once, and a row the hub stored again is forwarded again. A run's entry holds a digest of what was sent, never its values, and is dropped a day after
the run last changed. To send every alarm again at the next cycle, or every run of the last day:

```sql
DELETE FROM jetsapi.spoke_publish_ledger WHERE stream = 'alarm_state';
DELETE FROM jetsapi.spoke_publish_ledger WHERE stream = 'pipeline_run';
```

**When two apiserver tasks run**, during a rollout, one of them runs each cycle: the cycle holds a
PostgreSQL advisory lock, and the other skips it and says so in its log.
