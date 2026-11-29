---
title: CPIPES Execution Details
description: The CPIPES Execution Details screen, one row per step of a run with its node count and its records in and out, totalled over its nodes; reached from Home's Pipelines Status tab.
kind: reference
---

*CPIPES Execution Details* shows the size of one run, step by step: how many nodes each step ran on,
and how many records went in and came out, added up over the nodes. Compute pipes, *CPIPES*, is the
part of JetStore that runs pipelines. Open it to see where a run's records grow or shrink, or
which step is the large one.

**Capability:** `jetstore_read`.

**Reached from** Home's *Pipelines Status* tab: select a run, then *View Execution Stats*. It opens
in a pop-up over Home, headed with the run's session id; *Close* or Escape returns to Home with the
run still selected. The screen also has an address of its own, `executionStatsDetails/<session id>`,
for a link to one run's statistics.

![The CPIPES Execution Details pop-up of the completed run of Patient_Profile_Template, headed with its session id: its seven steps, step index 0 to 6, with step ids reducing00 for the sharding step, then PharmacyClaim, MedicalClaim, Eligibility.sharded, PharmacyClaim.sharded, MedicalClaim.sharded and Eligibility.sorted, on one node each, reading 22, 257 or 301 records, and the last writing 44 records from 22.](../../../../assets/screenshots/user/screens/cpipes-execution-details/completed-run.png)

The rows are sorted by input size, the largest first. The table has no buttons.

| Column | What it holds |
|---|---|
| Process Name | the process run |
| Step Index | the step's position in the pipeline's list of steps, the sharding step being 0; empty on rows written before JetStore 4.1.26 |
| CPIPES Step Id | the step, by what it reads: `reducing00` for the sharding step, then the step id of the stage a step reads, or its input channel's name when it reads earlier sessions' files (by `file_key`); two steps that read the same stage share it, and the index tells them apart |
| Nbr Nodes | how many nodes ran the step |
| Total Input Files Size (Mb) | the size of the files the step read, in megabytes, over all nodes |
| Total Input Records Count | the records it read |
| Total Output Records Count | the records it wrote |
| Session ID | the run's session |

In the image, the last step reads each of the 22 members once and writes two records for each, a
patient profile and a briefing, so its output is twice its input.

The totals are written when the run ends, so a run that is still going shows no rows yet; for
it, and for each shard of each step, with errors, see
[Pipeline Execution Details](/docs/user/screens/pipeline-execution-details/).
