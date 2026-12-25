---
title: Pipeline Execution Details
description: The Pipeline Execution Details screen, one row for each step and shard of a run, with its status, error and record counts; reached from Home's Pipelines Status tab.
kind: reference
---

*Pipeline Execution Details* shows how one run went, step by step: a row for each shard of each
step the run reached, with its status, its error if it had one, and how many records it read and
wrote. Open it to find the step where a run stopped, or where records went missing.

A run is a sequence of steps, in the order its pipeline configuration lists them: first the sharding
step, which splits the input across workers, then the steps after it. A row names its step twice, by
its position in that list (*Step Index*) and by what it reads (*Step Id*). A step runs on one or more
shards at once; each shard is a row here. See [What happens in a run](/docs/user/concepts/pipelines-and-sessions/#what-happens-in-a-run).

**Capability:** `jetstore_read`.

**Reached from** Home's *Pipelines Status* tab: select a run, then *View Execution Details*. It
opens in a pop-up over Home, headed with the run's session id; *Close* or Escape returns to Home with
the run still selected. The screen also has an address of its own,
`executionStatusDetails/<session id>`, for a link to one run's details.

![The Pipeline Execution Details pop-up of the failed run of Patient_Profile_Template, headed with its session id: three steps completed on shard 0, step index 0 to 2, with step ids reducing00, PharmacyClaim and MedicalClaim, then step 3, Eligibility.sharded, failed with the error that stopped the run: a time-out reading the stage files of Eligibility.sharded.](../../../../assets/screenshots/user/screens/pipeline-execution-details/failed-run.png)

The rows are sorted by shard, and each shard's rows in the order its steps started, which is step
order. The table has no buttons.

| Column | What it holds |
|---|---|
| Shard ID | the shard, from 0 |
| Status | the shard's status: `completed`, `in progress`, `failed`… |
| Error Message | the error the shard stopped on, if it failed |
| Jets Partition | the partition of the input the shard read, when the step reads one partition per shard |
| Step Index | the step's position in the pipeline's list of steps, the sharding step being 0; empty on rows written before JetStore 4.1.26 |
| Step Id | the step, by what it reads: the step id of the stage it reads (`reducing00` for the sharding step, `reducing01`…), or its input channel's name when it reads earlier sessions' files (by `file_key`), such as a merge step |
| Input Files Size (Mb) | the size of the files the shard read, in megabytes |
| Input Records Count | the records it read |
| Input Bad Records Count | the records it could not read |
| Rete Sessions Count | the rule sessions it ran: one for each member whose records went to the rule engine, on the step that runs the rules |
| Output Records Count | the records it wrote |
| Errors Count | the errors its rules and mappings met, every one of them, where [Process Errors](/docs/user/screens/process-errors/) lists the first ones only; empty when the step has nothing that reports errors, and on rows written before JetStore 4.1.32 |
| Rejected Records Count | the records its rules rejected: written to no output, and each one of the errors counted beside; empty when the step runs no rules, and on rows written before JetStore 4.1.32 |
| Duration | how long the shard ran |

For the same run totalled per step, over all its shards, see
[CPIPES Execution Details](/docs/user/screens/cpipes-execution-details/). The error that stopped a
failed run as a whole is also in *View Failure Details* on [Home](/docs/user/screens/home/#pipelines-status).
