---
title: Pipelines and sessions
description: Process configurations, pipeline entries and runs, how a run starts, what its status means, and why the session is what JetStore traces and deletes by.
kind: explanation
sidebar:
  order: 6
---

A **pipeline** reads registered inputs, processes them in steps, and writes data tables and files.
Three things go into making one run, each owned by someone different, and every run writes under a
**session id** of its own.

## Process, pipeline entry, run

| | What it says | Owned by | `CI` example |
|---|---|---|---|
| **Process configuration** | what the process does: its pipeline configuration, the classes it reads and the tables it writes | the workspace | `Patient_Profile_Template` runs `pipes_config/patient_profile_template.pc.json`, reads `hc:Eligibility`, `hc:MedicalClaim` and `hc:PharmacyClaim`, and writes `cintel:Patient_Profile` |
| **Pipeline entry** | which of a client's data the process reads, its rule settings, and whether it starts by itself; made in the *Pipeline Configuration* flow | the client's configuration | for `CI`: the `hc:Eligibility` table as its main input, the two claims tables merged in over a six-period lookback, and it starts automatically |
| **Run** (pipeline execution) | one execution of a pipeline entry, on particular inputs | nobody: it is a record | one row on Home's *Pipelines Status* tab, with its status and session id |

The process is defined once, in the workspace, by the Knowledge Engineer, in
`process_config/base__workspace_init_db.sql`. Each client then has its own pipeline entries for it,
made in the *Pipeline Configuration* flow, and each pipeline entry can run many times.

A process may also set env variables for every one of its runs, in its `env_json` (see
[the process configuration](/docs/developer/workspace/system-tables/#table-process_config)). Where that
sits among the other places a run's settings come from, the workspace's, a client's and a vendor's
global configuration, the pipeline configuration, the schema event and the source configuration, is
in [Global configuration settings](/docs/user/concepts/global-configuration/).

**A word on names.** A **pipeline entry** is the client's row described above, the one the
*Pipeline Configuration* flow makes and edits; the flow's screens still call it a pipeline
configuration (*Select a Pipeline Configuration*), and its table is `pipeline_config`. The `.pc.json`
file in the workspace's `pipes_config/` is the process's **pipeline configuration**: the steps a run
goes through. Developers also call it the compute pipes configuration, and its every field is in the
[pipeline configuration reference](/docs/developer/reference/generated/pipeline-configuration/). All
three guides keep to these two names. Until 2026-12-13 this page called the
client's row the *pipeline configuration* and the `.pc.json` the *pipeline definition*: before
2026-12-11 the rest of the User and Installation Guides used *pipeline configuration* for either, and
from 2026-12-11 they kept to this page's two names while the Developer's Guide went on calling the
`.pc.json` a pipeline configuration.

## Inputs: main, merged and lookback

A pipeline entry names a **main input**, and may name **merged inputs** read beside it. Each
input is a source of data: a client's file source, or a data table another pipeline wrote.

`CI`'s `Map_Eligibility` reads one input, the eligibility files of `D1`. `Patient_Profile_Template`
reads the mapped `hc:Eligibility` table as its main input, and merges the `hc:MedicalClaim` and
`hc:PharmacyClaim` tables into it. Its claims inputs have a **lookback** of six periods, so a run reads
the claims of earlier months as well as those of the month it runs for: a patient's profile is built
from a history of claims, not from one month's.

## How a run starts

- **By hand**, with *Start Pipeline* on Home's *Pipelines Status* tab, or the *Start Pipeline* flow:
  choose the pipeline entry, then its main input from the input registry. This needs the
  `run_pipelines` capability.
- **By itself**, when its pipeline entry is marked automated and all its inputs are
  registered for the same period. A registered file can start a pipeline, and so can the output of
  another run, which is how pipelines chain.

In `CI`, the three `Map_*` pipelines are started by hand. When they finish, their tables are registered
in the input registry, and `Patient_Profile_Template`, which is automated, starts when its inputs for
the period are all there.

An installation limits how many runs go at once. A run started beyond the limit waits as *pending*
and starts when others finish.

## What happens in a run

The pipeline configuration says what each step does. Most runs **shard** their input: they split it
across several workers, by domain key, so that one member's records all go to the same worker. The
mapping pipelines read each row, apply the source mapping, and write the mapped table.
`Patient_Profile_Template` sorts and merges each member's eligibility and claims, hands each member's
records to the [rule engine](/docs/user/concepts/rule-engine/) as one unit, writes what the rules
conclude to `cintel:Patient_Profile`, and renders a text briefing on each patient from a template.

`Patient_Profile` is the same pipeline with one difference: a language model, rather than a
template, writes the briefing. It needs the installation's infer server running; the template arm
does not, which is why the examples use it.

A run can also end with **reports**: SQL scripts from the workspace's `reports/` folder, run against
what it wrote.

## What a run's status means

| Status | Meaning | Its output |
|---|---|---|
| `pending` | waiting for a free place under the installation's limit | none yet |
| `submitted` | started, and running | none yet |
| `completed` | finished; the rules may have raised errors for some members, which the *Process Errors* screen lists | registered |
| `errors` | finished, but the rules raised errors for some members; recorded only by releases before 3.1.0, and such a run is `completed` now | registered |
| `recovered` | a worker failed, and its step was run again and succeeded; recorded only by releases from before July 2024, and a run with a failed worker is `failed` now | registered |
| `failed` | stopped by an error, a worker that failed among them, by its time limit, or by someone stopping it | not registered |
| `timed_out` | stayed *submitted* longer than the installation allows, without its end being recorded; since 2026-12-20 a run that runs out of time, or is stopped, is `failed` instead, and this status is rare | not registered |

*Registered* means its tables were added to the input registry, so pipelines that read them can use
them, and automated ones start. A run's details show each step and shard, and its errors.

## Sessions

**Every run has a session id, and so does every registered file.** Every row a run writes to a data
table carries its session id, and so does every file it writes, and every record JetStore keeps about
the run. When a run finishes with usable output, its session is entered in the **session registry**,
on Home's *Session Registry* tab. A file's session is registered when the file is.

The session is how a result is traced: a profile row's session leads to its run, the run's inputs to
their sessions, and those to the files that arrived. It is also how a run is repeated: a pipeline
reads an input by its session, so the same session gives the same input.

## Deleting a session

**The session is the unit of deletion.** A session's rows are spread over many tables, the data
tables it wrote, the staging table, and JetStore's own records of the run, and deleting by session
removes all of them together, in one transaction, so nothing is left half deleted.

A deletion also takes the sessions **derived from** the one deleted: every run that read it as its
main input, and every run that read those, in turn. The *Delete* action on the *Session Registry* tab
lists them all before anything is removed. A session that a pending or submitted run is reading waits
until that run ends. Deleted runs leave their status rows on the *Archived Pipelines* tab, so the
record of what ran survives the data.

Deleting a session needs the `delete_session` capability. An installation may also delete sessions
older than its retention period on a schedule, by the same path. *Preview Purge*, on the same tab,
shows what the next scheduled run would delete, and deletes nothing (since release 4.1.27).

An installation may also keep a session's **table data** for less time than the session. The
scheduled purge then deletes, at the shorter age, the session's rows in the data and staging tables
and its process errors, and keeps everything else, its registration, its runs and their details,
until the session itself ages out. The *Session Registry* tab shows when, under *Table Data Purged
At*. Pipelines do not read those rows, but a report run again on such a session, or a look at its
rows, finds none. See
[Purge Data Lambda](/docs/install/reference/stack-components/#purge-data-lambda-optional).

A deletion keeps the session's **registrations**, marked deleted, while a run that read them, live
or on the *Archived Pipelines* tab, refers to them: an archived run still names its input's source,
and the scheduled purge deletes a marked registration once no run refers to it. A marked
registration is not shown on the *Data Registry* tab and no pipeline can start from it.

A deletion also keeps one thing of a file the session registered first: the feed, the file key and when it
first arrived, so that the feed checks keep reading a later registration of the same file as
re-processing rather than as a new delivery (see
[Feed content checks](/docs/user/concepts/feed-content-checks/#what-counts-as-a-delivery-and-how-re-processing-is-reported)).

The detection checks' findings on a session, and shadow triage's verdicts on its runs, go with it.
Its incidents do not, at once: an incident stands for every delivery or run of its condition, so it
stays while one of them is held, and the scheduled purge deletes it, with its hypotheses and history,
once none is. A page that links to it then says it was purged. See
[Incidents](/docs/user/screens/incidents/#an-incident-that-has-been-purged).

## See also

- [Pipeline Configuration](/docs/user/screens/flows/pipeline-configuration/)
- [Start Pipeline](/docs/user/screens/flows/start-pipeline/)
- [Home](/docs/user/screens/home/)
- [Pipeline Execution Details](/docs/user/screens/pipeline-execution-details/)
- [Process Errors](/docs/user/screens/process-errors/)
- [Run a pipeline](/docs/user/how-to/run-a-pipeline/)
- [Delete a session](/docs/user/how-to/delete-a-session/)
