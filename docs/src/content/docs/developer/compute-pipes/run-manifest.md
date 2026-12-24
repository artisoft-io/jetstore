---
title: "The run manifest"
description: "The JSON document a completed pipeline run writes to S3 and the database, describing each declared deliverable and what was written for it."
kind: reference
sidebar:
  order: 1
---

**A published contract.** This document is read by parties outside this repository, who cannot
check what produced it. Anything here that changes is a breaking change for them, which is why
the document carries a version and why this page states what is guaranteed and what is not.

Added 2026-09-21. `inputs` and `files_read` added 2026-12-04, within `v1` (§3.3). An entry's
`when_false` added 2026-12-20, within `v1` (§3.4). The S3 object has a prefix of its own, apart
from the stage, and is no longer under the stage prefix (§2).

---

## 1. What it is

One JSON document per pipeline run, describing **what the run's configuration declared as
deliverables, and what the run wrote for each of them**, and the inputs it read.

Its subject is the *declaration* — the compute pipes document's own `output_tables` and
`output_files` — and never the compute graph. An edge of the graph is how the engine got there;
a deliverable is what the author asked for. A `jets_partition` sink is a shard, and a shard is
not a deliverable, so it is not in the manifest.

**It is whole or it is absent.** A manifest describes every declared deliverable of the whole
run, across every step and every worker. There is no partial manifest and no per-step manifest.

**It exists only for a run that completed.** `StatusUpdate.CoordinateWork` computes a two-way
terminal status — `completed`, `failed` — and writes the manifest on the first of those alone. A
run with a worker that failed, or that the kill switch stopped, is `failed`, which is exactly the
half-written prefix the manifest exists to make detectable. Until release 4.1.26 this page listed
three more statuses: `interrupted`, `recovered`, a run where a worker failed and the state machine
took the success path anyway, and `errors`, a run with a worker recorded `errors`, which no worker
has written since release 3.1.0. No run of the current state machine reaches any of them.

**So an absent manifest means an incomplete run** — with one caveat stated plainly in §6.

## 2. Where it is

Two stores, both written at the same moment, carrying byte-identical documents.

| Store | Where |
|---|---|
| S3 | `<JETS_s3_RUN_MANIFEST_PREFIX>/process_name=<process>/session_id=<session>/run_manifest.json` |
| Database | `jetsapi.cpipes_execution_status.run_manifest_json`, keyed by `session_id` |

The object key is run-scoped: it carries no `step_id=` and no `jets_partition=` component, which
is what makes the document one per run rather than one per slice. The bucket is the deployment's
own (`JETS_BUCKET`).

**`JETS_s3_RUN_MANIFEST_PREFIX` defaults to the input prefix with `/input` replaced by
`/run_manifests`**, as the stage prefix is derived with `/stage`: a deployment whose input prefix is
`jetstore/input` writes its manifests under `jetstore/run_manifests/`. A deployment may set it to
another prefix; the stack refuses one that overlaps the input, stage or schema triggers prefix
(`CheckRunManifestPrefix`), and a process the stack does not configure derives the same default
(`awsi.JetStoreRunManifestPrefix`).

**The manifest used to be written under the stage prefix**, at
`<JETS_s3_STAGE_PREFIX>/process_name=<process>/session_id=<session>/run_manifest.json`, beside the
run's working data, **and is not any more.** The stage holds what a run's steps pass to each other,
which a deployment may expire with an S3 lifecycle rule soon after the run; the manifest is a
published document and must outlive it. So the folder layout and the file name are unchanged and
the prefix in front of them is not. **A consumer reading the manifest from the stage must change to
the new prefix**; the database copy is where it was. Manifests written before the move stay where
they were written: nothing copies them, and the Pipeline Status screen's *Get Run Manifest* reads
the new location first and the stage second, so it finds either.

## 3. The document

```json
{
  "schema": "jetstore.cpipes.run_manifest/v1",
  "session_id": "20260921T120000",
  "process_name": "claims_load",
  "pipeline_execution_key": 412,
  "status": "completed",
  "written_at": "2026-09-21T12:04:11.238Z",
  "entries": [
    {
      "channel": "claims_out",
      "declared_in": "output_tables",
      "declared_name": "jetsapi.claims",
      "written": true,
      "location": "sql://jetsapi.claims",
      "output_type": "db_table",
      "records_count": 1300,
      "parts_count": null,
      "sinks_count": 12
    },
    {
      "channel": "export",
      "declared_in": "output_files",
      "declared_name": "export.csv",
      "written": true,
      "location": "s3://acme-out/exports/export.csv",
      "output_type": "output_file",
      "records_count": null,
      "parts_count": 1,
      "sinks_count": 1
    }
  ],
  "inputs": [
    {
      "role": "main",
      "input_registry_key": 2051,
      "file_key": "client=c1/org=o1/object_type=Claim/year=2026/month=9/day=21/claims.csv",
      "object_type": "Claim",
      "source_type": "file"
    }
  ],
  "files_read": [
    {
      "file_key": "client=c1/org=o1/object_type=Claim/year=2026/month=9/day=21/claims.csv",
      "file_size": 73400320
    }
  ]
}
```

### 3.1 Top level

| Field | Meaning |
|---|---|
| `schema` | The document's kind and version. **Pin it.** A second document named `run_manifest.json`, produced by a different tool for a different purpose, can sit in the same bucket; this field is how they are told apart, and a shape change bumps the version rather than moving a field silently |
| `session_id` | The run's session id, which is the key both stores agree on |
| `process_name` | `pipeline_execution_status.process_name` |
| `pipeline_execution_key` | `pipeline_execution_status.key` |
| `status` | The run's terminal status. It is `completed` in every manifest that exists; it is written down so the document says what it is rather than leaving a consumer to infer it from the document's own existence |
| `written_at` | When the manifest was produced, UTC, RFC 3339 |
| `entries` | One per declared deliverable. Order follows the document: `output_tables` then `output_files` |
| `inputs` | The registered inputs the run took, the main input first, then its merged inputs by `input_registry` key. See §3.3 |
| `files_read` | Each object the run's sharding step read, once however many shards it was split into, by file key. See §3.3 |

### 3.2 An entry

**One shape, and `location` is the discriminator.** A `sql://` entry is a database deliverable
and carries a row count and no parts; an `s3://` entry is a file one and carries both. The
alternative — two arrays mirroring `output_tables` and `output_files` — would make every consumer
handle two shapes to learn one thing, and the authored split is recoverable from `declared_in`.

| Field | Meaning |
|---|---|
| `channel` | The declared key: `output_tables[].key` or the `output_files[].key`. **This is the identity.** It is what the rest of the configuration refers to the output by, and it is what the two halves of the manifest are joined on |
| `declared_in` | `output_tables` or `output_files` — which array declared it |
| `declared_name` | The name the document gave it. **Not the identity**: most `output_tables` entries in the rule corpus have a `key` differing from the table `name`, and this field is the document's text, so it may still carry an unexpanded `${…}` reference. `location` is the resolved one |
| `written` | Whether the run wrote anything for this declaration |
| `location` | Where it went, as a URI with environment variables already substituted. `sql://<schema>.<table>` or `s3://<bucket>/<key>`. Absent when `written` is false |
| `output_type` | The engine's sink kind: `db_table` or `output_file`. Redundant with `location`'s scheme by construction, and carried so that a consumer reading one need not parse the other |
| `records_count` | Rows written, summed over every worker of every step — **or `null`, which is not `0`**. See §4 |
| `parts_count` | File parts written. `null` for a `sql://` entry, which has no parts |
| `sinks_count` | How many sink instances the run folded into this deliverable. A splitter writing one output channel into many partitions reports one each |
| `error_message` | What the writers reported for this deliverable, if anything. A completed run can still have carried an error on a channel |
| `note` | The manifest's own reservation about the entry, in prose. Empty is the ordinary case |
| `when_false` | `true` when nothing was written because the operator writing this deliverable was passed over by its `when`, on every worker. Absent otherwise. See §3.4 |

### 3.3 The inputs

**Added 2026-12-04, as new fields within `v1`.** They are additive: nothing was moved or removed,
and a reader that does not know them can ignore them. A manifest written before that date has
neither field; one written since always has both, as a list that is empty when there is nothing to
list, so **an absent field means an older manifest, never "none"**.

An `inputs` entry is one registered input, as `pipeline_execution_status` names them
(`main_input_registry_key`, `merged_input_registry_keys`), with what `input_registry` says of it.

| Field | Meaning |
|---|---|
| `role` | `main` or `merged` |
| `input_registry_key` | The `input_registry` row; `null` when the run names none for its main input |
| `file_key` | The key the input was registered under: a file, or the folder of a multi-part input. For the main input, the file key the run was started with. Absent for an input with no file, such as a domain table |
| `object_type` | `input_registry.object_type`: the domain key the input was registered under, not the file's object type |
| `source_type` | `input_registry.source_type`, e.g. `file` or `domain_table` |

`files_read` lists the objects the sharding step assigned to its nodes
(`jetsapi.compute_pipes_shard_registry` for the run's session): the files under the main input's
key, or under the stage folder the step reads, as listed when the run started, each with its size in
bytes. It is the sharding step's list alone: a merged input is named in `inputs`, and its files are
not listed here.

### 3.4 A deliverable passed over by its `when`

**Added 2026-12-20, as a new field within `v1`.** An operator of a pipeline may carry a `when`, and
one whose `when` is false is not run: a database load meant to be skipped on some runs is written
this way. Its table's writer still runs, finds nothing on its channel, and records what an empty load
records. So such an entry is `written: true`, with `records_count: 0` and `sinks_count` as usual,
exactly as a load that ran and matched no row; `when_false: true` is what tells the two apart.

It is `true` only when every operator that was to write the deliverable was passed over, on every
worker of every step that writes it. One that ran makes the count a measurement, and the field is
absent. **It is omitted rather than written `false`**, so a manifest of a run that passed over
nothing is byte for byte what it was before the field existed, and an absent `when_false` reads the
same in a manifest written before 2026-12-20 and in one written since: the run is not known to have
passed the deliverable over.

Two cases it does not cover. A whole step whose `when` is false is not run at all, so its tables
have no writer, and an entry written only by that step is `written: false`; the run's
`pipeline_execution_status.skipped_steps` names the step. And a table fed by the built-in error
reporting (`jetsapi.process_errors` through the synthesised error channels) never carries the
field, since its rows arrive from many operators through one channel.

The field is read from `jetsapi.pipeline_execution_channel_details.when_false`. A database whose
`update_db` has not added that column still gets a manifest, without the field.

## 4. `records_count: null` is not zero

`null` means **no row count exists for this deliverable**, not that no rows were written. The
`merge_files` multipart-copy path moves bytes and never parses a record, so the engine records a
NULL row count for it deliberately rather than inventing a `0`.

A consumer that reads `null` as `0` is reading a measurement nobody made. A consumer that wants a
total must either skip those entries or say that the total is a lower bound.

**The rule is applied per deliverable and it is one-directional**: one sink that cannot count
makes the whole entry `null`, because summing a number with a non-number gives a number that
means nothing.

## 5. The bucket in a `location` is a resolved one

A configured bucket name that still carries a `${…}` reference is not a bucket name — it is a
variable the environment did not supply. **A manifest that recorded one would name a location no
consumer can open, in the one artefact whose job is to be believed by somebody who cannot
check.** So the producer refuses: the manifest is not written at all, and the refusal is logged.

The one weaker case is noted rather than refused. A location naming the deployment's own bucket
by the `jetstore_bucket` sentinel is a legal configuration value — every writer in the engine
resolves it before recording, so a manifest carrying it is a surprise rather than a failure — but
it is not resolvable outside the deployment, and the entry's `note` says so.

## 6. What an absent manifest means, exactly

**A run that completed and left no manifest is possible, and it is the one thing a consumer
cannot distinguish.**

The manifest write is *additive*: it is observability, and a pipeline that ran correctly is not
reported failed because an observability write did not land. So a failure to build or store the
manifest is logged and the run still completes.

That is the same posture the per-channel detail rows take — and with one difference worth naming.
A missing detail row is detectable downstream by arithmetic (`sum(child) != parent`). **A missing
manifest is indistinguishable from a run that never completed.** There is no second signal.

So the log line was the whole of the signal until 2026-12-14. Since then the status update also
writes a `run_manifest_not_written` warning to
[`jetsapi.reported_event`](/docs/developer/workspace/system-tables/#table-reported_event), with the run's
session; the Status Update Lambda's log group still carries `NO RUN MANIFEST` when a run reports
`completed` in `jetsapi.pipeline_execution_status` and no manifest is found.

## 7. Where it is produced

`StatusUpdate.CoordinateWork` (`jets/datatable/status_update.go`), immediately after the switch
that computes the run's terminal status, and gated on it.

**That placement is the whole of the guard.** The Status Update Lambda is invoked on the error
path as well as the success path — `runErrorStatusLambdaTask` and `runSuccessStatusLambdaTask`
are the same Lambda object — so a producer that wrote before branching would write a manifest for
a run that failed, which is the one outcome the manifest exists to make impossible.

The declared half is read from `cpipes_execution_status.cpipes_startup_json`, which carries the
whole document. It is deliberately **not** read from `cpipes_config_json`, which holds at most one
step's configuration — the sharding step's, overwritten by each reducing step — and whose
`output_tables` is therefore the last step to have started rather than the run's.

The observed half is one `GROUP BY` over `jetsapi.pipeline_execution_channel_details` for the
run's `session_id`, grouped by `(output_type, output_channel)`. That table carries `session_id`
on the row and is written by every worker of every step, in both the Go and the Python engine, so
one query covers the run and a mixed-engine pipeline is described truthfully.

The inputs are read from `pipeline_execution_status` and `input_registry` for the run, and the
files read from `compute_pipes_shard_registry` for its session (`ReadRunInputs`).
