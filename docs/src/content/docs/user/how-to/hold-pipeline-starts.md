---
title: Hold pipeline starts
description: Put every pipeline start on hold, from the dot left of Home in the top bar, and release it, with or without starting the tasks that waited.
kind: how-to
sidebar:
  order: 12
---

**Before you start**: to change the hold your account has `pipeline_hold`, which only the
`designated_admin` role grants. Anyone can see it.

A hold stops pipelines from starting while something needs the database or the cluster quiet, such as
a database upgrade. **It does not stop a pipeline already running.** While it is on, a pipeline that
would start, from *Start Pipeline*, a file arriving, a runbook or a pipeline ending, is recorded as
`pending` instead, and starts when the hold is released. The database upgrade script puts the hold on
and releases it by itself; see [Upgrade the database](/docs/install/how-to/upgrade-the-database/).

**The dot left of *Home* in the top bar** shows the hold:

| Dot | Means |
|---|---|
| green | pipelines start normally |
| amber, with a ring | pipeline starts are on hold; hover over it for who put it on, since when, why, and how many tasks are pending |
| grey | the hold could not be read; press it to read it again |
| none | this installation has no hold |

The dot reads the hold every 30 seconds.

## Put pipeline starts on hold

1. Press the green dot. The **Pipeline Hold** dialog opens.
2. Tick **Hold pipeline starts**, and say why in **Reason (optional)**: the others see it when they
   hover over the dot.
3. Press **Apply**.

**How to tell it worked**: the dot is amber. A pipeline started now shows `pending` on Home's
*Pipelines Status* tab. Wait for the runs already going to finish before the work that needed the hold.

## Release the hold

1. Press the amber dot.
2. Untick **Hold pipeline starts**. **Start pending tasks now** appears, ticked: the tasks that waited
   start as you apply, as many as the installation's limits on concurrent runs allow. Untick it to
   leave them to JetStore's next check, which comes within the hour, or sooner when a running pipeline
   ends.
3. Press **Apply**.

**How to tell it worked**: the dot is green, and the pending tasks move to `submitted` on the
*Pipelines Status* tab.

A hold the upgrade script put on is released the same way; when the script releases it, JetStore
starts the pending tasks within a minute.
