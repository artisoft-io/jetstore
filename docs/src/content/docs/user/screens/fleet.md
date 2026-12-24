---
title: Fleet
description: The Fleet screen of a hub, which shows its spokes, the JetStore and workspace versions they run, and their failed runs, firing alarms, detections and refused batches, by group.
kind: reference
---

A **hub** is a JetStore stack that other stacks, its **spokes**, report to (see
[Deploy a hub and its spokes](/docs/install/how-to/hub-and-spokes/)). The *Fleet* screen shows what
the hub has received from them: which spokes it knows and whether they are still reporting, which
versions they run, and what went wrong on them. Nothing on it acts on a spoke.

**Reach it** from *Fleet* in the top bar. **The entry is only there on a hub**: a stack deployed
without `JETS_HUB_ENABLED=true` has no *Fleet* entry, and the screen's address answers as an
address with no screen does. On a hub the screen needs the `hub_view` capability, which the
`designated_admin` role holds; without it the entry is shown disabled.

Everything on the screen is what the spokes sent, under the hub's contract: names, versions, codes
and times, never a file key, an error message or a member's data. A spoke's own screens have the
detail.

## The bar

| Control | What it does |
|---|---|
| **Silent after** | How long a spoke may go without sending a batch before it is shown *silent*: the hub's `JETS_HUB_SILENT_AFTER_MIN`, 180 minutes when it is unset. If the server does not say its setting, the screen takes 180 minutes and says so. |
| **Group** | Shows one group of spokes, or *All groups*. It narrows every section of the screen. |
| **Show removed spokes** | Also shows the stacks out of the fleet, marked, in every section. Off when the screen opens. |
| **Refresh** | Reads everything again. The screen does not refresh by itself. |

**A spoke's group** is the `group` its entry in the hub's `JETS_HUB_SPOKES_JSON` gives it. A spoke
that reports through another hub, and so is not in this hub's list, belongs to the group of the hub
it reports through, shown *(its parent's)*. A spoke with no group up to the top of the tree is in
*(no group)*. **The group is changed in the deployment setting, not on the screen**: the hub reads
the setting again on every cycle, so a group edited anywhere else would not last.

**The fleet** is what the hub's alarms count: every spoke listed in `JETS_HUB_SPOKES_JSON`, and every
stack that reports through one. A spoke dropped from the list is **removed**: the hub keeps its row
and its records, but it and the stacks below it leave the fleet. A stack whose parent the hub does
not know is **not in the fleet** either. By default the screen leaves both out of every section,
as the alarms do; *Show removed spokes* shows them, marked.

## Spokes

One row per spoke in the fleet, **each spoke nested under the hub it reports through** when it is a
spoke of one of this hub's spokes. The heading counts the spokes shown, the silent ones and, when
they are shown, the ones out of the fleet.

| Column | What it shows |
|---|---|
| **Stack** | The spoke's `stack_id`. |
| **Group** | Its group, as above. |
| **Parent** | The spoke of this hub its records come through; empty for a direct spoke. |
| **Last seen** | When the hub stored its latest batch, in UTC, and how long ago by the hub's clock; *never* until its first batch. |
| **Status** | *silent* when its latest batch is older than the *Silent after* setting, or when it has never sent one and was listed longer ago than that; *never* when it has never sent a batch and is still within that time since it was listed, so a hub deployed before its spokes does not show them silent; *reporting* otherwise. *removed*, with the time it was found dropped, or *not in the fleet*, when it is shown out of the fleet. These are the rules of the hub's `SilentSpokes` alarm. |
| **JetStore** | The JetStore release it runs. |
| **Workspace**, **Version** | Its active workspace, and the version of it last compiled. |

## Rollout

How many of the spokes shown run each JetStore version, and each workspace and version, per group.
A spoke that has sent no versions yet is counted as *not reported*.

## Failed runs

The 100 most recent pipeline runs whose status is *failed*, latest first, by their last update.

| Column | What it shows |
|---|---|
| **Spoke**, **Group** | Where the run ran. |
| **Run** | The run's key on the spoke, which finds it on the spoke's Home screen. |
| **Client**, **Org** | The run's client, and the org of its main input. |
| **Process**, **Object type** | The run's process and main object type. |
| **Failure class**, **Failure source** | What kind of failure it was, and where JetStore read it from. The failure's details stay on the spoke. |
| **Started**, **Last update** | In UTC. |
| **Records read**, **Dropped** | The records read from the run's main input, and dropped by its retain window. |

**A count may read `1-10`.** A spoke suppresses a count from 1 to 10 before it sends it, unless it
is deployed with `JETS_HUB_NO_ACO_DATA=true`, and the hub shows the count as it arrived. **The
screen never adds counts up**, so a suppressed count is never undone by a total.

## Firing alarms

The CloudWatch alarms of the spokes that are in the *ALARM* state, with the spoke and the time the
alarm last changed state. Why an alarm fired stays on the spoke.

## Detections

The 100 most recent anomalies and causal hypotheses the spokes' detection found, latest first: the
spoke, whether it is an anomaly or a hypothesis, the run it is about, an anomaly's signal and
subject type with its observed value and expected range, or a hypothesis's cause and where it was
raised, with its confidence, and when it was detected. An observed value is sent only when it is a
number, or a date for the delivery signals.

## Refused batches

The 100 most recent batches the hub's ingestion refused, latest first: the spoke whose prefix it
was written under, why it was refused, when, and the object's key in the hub's bucket. The hub keeps
nothing of a refused batch's content.
