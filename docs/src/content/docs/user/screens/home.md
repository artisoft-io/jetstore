---
title: Home
description: The Home screen's four tabs, Pipelines Status, Data Registry, Session Registry and Archived Pipelines, with every column and button, the capability each needs and where each leads.
kind: reference
---

Home is the screen JetStore opens on, and the one to come back to. It answers the day-to-day
questions about a client's data: which pipelines ran and how they ended, what data is registered for
pipelines to read, which sessions exist, and which runs were archived when their session was
deleted. It has four tabs, and the tab you are on is kept in the address, so a flow started from a
tab brings you back to it.

**Capability.** Reaching Home needs no capability, but reading its tables needs `jetstore_read`.
Some buttons need more, and each says which below. See
[Users, roles and capabilities](/docs/user/concepts/users-and-capabilities/).

**Reached from** *Home* in the top bar. It is also where JetStore lands after you sign in.

The tables follow the rules on the [Screens](/docs/user/screens/#tables) page: select a row, then
press a button; hover over a disabled button to see why. *Filter Client* in the top bar narrows all
four tabs to one client.

## Pipelines Status

Every run of a pipeline, the latest first: one row per run, with its status, its main input and its
session. What each status means is in
[Pipelines and sessions](/docs/user/concepts/pipelines-and-sessions/#what-a-runs-status-means).

**A job's failure is listed here too**, as a `failed` row. A job is work JetStore runs that is not a
pipeline: the purge, which deletes sessions past their retention (process name `purge_data`), and the
registration of the files that arrive (`register_keys`), as well as an installation's own Lambdas,
under names of their own. The row's failure details say what went wrong: for `register_keys`, the
error that stopped the file's registration, with the file in *Main Input File Key*; for `purge_data`,
the error that stopped the run, or the sessions it could not delete and why. Each failure has a
session of its own, of source type `job` on the *Session Registry* tab. A file that fails to register
is listed once, however many times it is retried; a purge that goes wrong is listed once per run. A
`purge_data` row has no client, so filtering on a client hides it.

![The Pipelines Status tab: nine runs of the CI client's pipelines, three completed Map runs and six runs of Patient_Profile_Template, pending, submitted, two failed and two completed, with the tab's buttons above them; the runs that ended show an input count, and two Map runs a dropped count, 13 and 0; the span columns are further right.](../../../../assets/screenshots/user/screens/home/pipelines-status.png)

| Column | What it holds |
|---|---|
| Client | the client the run is for |
| Process Name | the process run, such as `Patient_Profile_Template` |
| Year, Month, Day | the source period of the run's main input: the date its data is for, not the date the run took place |
| Status | `pending`, `submitted`, `completed`, `failed`, and the others the concept page lists |
| Main Input File Key | the file key of the run's main input, shortened to its file name; click to copy it whole |
| Session ID | the run's own session: every row it writes carries it |
| Input Session | the session of the main input the run read |
| Request ID | the request the input was registered under, when it came with one |
| Input Count | the records read from the run's main input, counted at its first step (`reducing00`), before the mapping step's retain window drops any; filled in when the run ends |
| Dropped Count | the records the pipeline's mapping step dropped because they fell outside its `retain_window`, a window of days around the file's date, or had no date in the window's column (see [the operators](/docs/developer/compute-pipes/operators/)); filled in when the run ends, 0 when the window dropped nothing, and empty when the pipeline has no window |
| Input Span | the days from the earliest to the latest date in one column of the mapped records, the column the pipeline's mapping step names in `calculate_span_of` (see [the operators](/docs/developer/compute-pipes/operators/)); filled in when the run ends, and empty when the pipeline names no such column or no record had a date in it |
| Core Span | the days covered by the middle 98% of those dates, from the 1st percentile to the 99th: a feed that sends a few records far older than the rest has a long Input Span and a short Core Span. Like Input Span it is measured on the records as delivered, before the retain window drops any, so together they show how much more history a feed sent than the run kept; filled in when the run ends, and empty when Input Span is |
| Skipped Steps | the steps the run passed over, in order, separated by ` \| `: each one's step index, name and step id, and why, `empty stage` when its input had no data, or `when false` when its `when` condition was not met. For example `3 Map and Sort Claims (claims.sharded): empty stage`. Empty when the run skipped no step |
| User | who started the run |
| Duration | from the run's start to its last update; for a run still going, so far; for a run that timed out, until it was declared `timed_out` |
| Loaded At | when the run's row was last updated; the tab sorts on it |

The tab has three rows of buttons. The first row acts on the whole table and needs no selection:

| Button | What it does | Capability |
|---|---|---|
| **Start Pipeline** | Opens the [Start Pipeline](/docs/user/screens/flows/start-pipeline/) flow, to start a pipeline by hand. | `run_pipelines` |
| **Refresh** | Reads the table again. | |
| **Set Filters** | Opens the [Pipeline Execution Status Filters](/docs/user/screens/flows/pipeline-execution-status-filters/) flow, to show only some runs. | |
| **Set Session Id** | Asks for one or more session ids, separated by commas, and shows only the runs whose own session, or whose input's session, is one of them. A file's session finds the runs that read the file; a run's session finds the run. The *Data Registry* tab then shows the inputs those runs read. | |
| **Set Request Id** | The same, by request id. | |
| **Clear Filters** | Removes the filters the three buttons above set, here and on the *Data Registry* and *Archived Pipelines* tabs. Disabled when there are none. | |
| **Put Schema Event** | Opens a dialog to paste a schema event, as JSON. *Save* stores it in the installation's schema triggers folder, which registers the file it describes, as if the file had just arrived. The event is a schema provider, one of the levels a run's settings come from: see [Global configuration settings](/docs/user/concepts/global-configuration/). | `run_pipelines` |
| **Check Pending** | Starts the runs waiting as `pending` that the installation's limit now has room for, such as runs inserted by SQL. | `run_pipelines` |

The second and third rows act on the selected run. The four *View* buttons other than *View Incident*
open over Home rather than leaving it: close the pop-up with *Close* or Escape and the run is still
selected, on the same page of the table and in the same order.

| Button | What it does | Capability |
|---|---|---|
| **View Execution Details** | Opens [Pipeline Execution Details](/docs/user/screens/pipeline-execution-details/) for the run in a pop-up: each step and shard. | |
| **View Process Errors** | Opens [Process Errors](/docs/user/screens/process-errors/) for the run in a pop-up: the errors its rules raised. | |
| **View Failure Details** | Opens the run's failure details, the error that stopped it, in a dialog. Empty for a run that did not fail. | |
| **View Execution Stats** | Opens [CPIPES Execution Details](/docs/user/screens/cpipes-execution-details/) for the run in a pop-up: each step, totalled over its nodes. | |
| **View Incident** | Opens the incidents the run belongs to on the [Incidents](/docs/user/screens/incidents/#finding-a-sessions-incidents) screen: those on its own session, and those of the input it read, including the incident of a feed's standing condition that the input's delivery joined without an incident of its own. | `agent_supervision` |
| **Resubmit** | Runs the selected run again, on the same inputs, under a new session, with the workspace as it is compiled now. Refused when an input the run read has since been deleted, and for a job's failure, which has no pipeline to run again. A run whose pipeline entry no longer exists, as after a client's configuration was loaded with new keys, is run with the entry that replaced it, chosen as **Resubmit as Pending** on the Session Registry chooses it; it is refused, naming the run, when no entry or more than one matches: start the pipeline again instead (since 2026-12-20; refused always before, from release 4.1.26). When a run was run with another entry, a notification says so, naming the new session and, for each such run, the entry it named and the one that replaced it, as `run 41: pipeline 1 → 11`; otherwise Resubmit shows nothing, as before (since 2026-12-20). The same holds where the table is drawn by the *Pipeline Execution Status Filters* flow, once the workspace holds this release's copy of the flow, which JetStore installs into it (see [User flows](/docs/developer/workspace/assets/user-flows/)). | `run_pipelines` |
| **Get Run Manifest** | Copies the run's manifest to the clipboard: the document a completed run writes, describing what it delivered (see [The run manifest](/docs/developer/compute-pipes/run-manifest/)). Enabled for a completed run only. | `jetstore_read` |
| **Get Schema Event** | Copies to the clipboard the schema event of the input the run was started from. | `jetstore_read` |

When the browser refuses the clipboard, the text is shown in a dialog instead, to copy by hand.

An installation can add its own buttons to the last row, each copying a file of the selected run's
to the clipboard. They are set when JetStore is deployed, and are not in this list.

![The Pipeline Failure Details dialog of the failed run, reading: while reading the stage files of Eligibility.sharded, the request timed out, followed by what the state machine reported, the task's container exited.](../../../../assets/screenshots/user/screens/home/failure-details.png)

## Data Registry

The input registry: every data set a pipeline can read, the files that arrived and the tables that
pipelines wrote, the latest first. The registrations of a deleted session are not listed: a
deletion marks them deleted (`jetsapi.input_registry_live` holds the others). Its caption is *File and Domain Table Registry*. See
[Files, file keys and the input registry](/docs/user/concepts/files-and-the-input-registry/#the-input-registry).

![The Data Registry tab: the CI client's three files of 5 January 2026, registered as source type file in their staging tables, and the three domain tables the Map pipelines wrote from them, each with its session id.](../../../../assets/screenshots/user/screens/home/data-registry.png)

| Column | What it holds |
|---|---|
| Key | the entry's key in the input registry; a pipeline's main input is chosen by it |
| Client, Organization | whose data it is, and who sent it; empty for a table a pipeline wrote |
| Domain Key | the object type the entry is registered under |
| Year, Month, Day | its source period |
| Table Name | the table the data is in: a staging table such as `CI_D1_hc:Eligibility`, or a domain table such as `hc:Eligibility` |
| Session ID | the session of the file's delivery, or of the run that wrote the table |
| Source Type | `file` or `domain_table` |
| File Key | the file key, shortened to its file name; for a domain table, the key of the file it came from |
| User | who registered it: `system` for a file, the user who ran the pipeline for a table |
| Loaded At | when it was registered |

| Button | What it does |
|---|---|
| **View Loaded Data** | Opens the selected entry's rows in [Staging Table or Domain Table View](/docs/user/screens/table-view/): the rows of its table that carry its session. |
| **Refresh** | Reads the table again. |
| **Clear Filters** | Removes the filters set on the *Pipelines Status* tab. Its file key and time filters, and its session and request ids, narrow this tab too. |

A file's entry has rows to view only once the file has been loaded into its staging table, with the
[Load Files](/docs/user/screens/flows/load-files/) flow.

## Session Registry

Every session JetStore knows of, the latest first, with the run or file it belongs to and whether
it has been deleted. It is where sessions are deleted. See
[Sessions](/docs/user/concepts/pipelines-and-sessions/#sessions).

![The Session Registry tab: nine sessions of the client CI, three of source type file and six of domain_table, with their process, run status and registration time; one, of December 2025, deleted. Resubmit as Pending sits beside Delete.](../../../../assets/screenshots/user/screens/home/session-registry.png)

| Column | What it holds |
|---|---|
| Session ID | the session |
| Client | its client; `(unknown)` when it could not be read |
| Source Type | `file` for a file's delivery, `domain_table` for a pipeline's output, `job` for a job's failure (see *Pipelines Status* above) |
| Year, Month, Day | its source period; the day is empty for a deleted session |
| File Key | the file key of the session's input registry entries |
| Process Name | the pipeline whose run is this session, for a `domain_table` session |
| Run Status | that run's status |
| Registered At | when the session was registered, or deleted for a deleted one |
| Deletion | `pending`, `failed` or `done` once a deletion is requested; empty otherwise |
| Deletion Reason | `user`, `retention` or `orphan` |
| Deletion Requested By | who deleted it, or `purge` for the retention purge |
| Deletion Requested At | when |
| Table Data Purged At | when the scheduled purge deleted the session's rows from the data and staging tables and its process errors, keeping the session; empty while they are kept. Only an installation whose table data has a shorter retention than its sessions fills it (see [Deleting a session](/docs/user/concepts/pipelines-and-sessions/#deleting-a-session)) |

| Button | What it does | Capability |
|---|---|---|
| **Delete** | Deletes the selected sessions and every session derived from them. It first lists all of them, and asks you to confirm; nothing is deleted before you do. Disabled for a session whose deletion is already requested or done. | `delete_session` |
| **Resubmit as Pending** | Copies the run of each selected session into a new session with status `pending`, after you confirm, and starts nothing. A `file` session has no run of its own and is skipped, as is a run that already has a pending copy. Refused when an input the run read is deleted or queued for deletion, naming the run. A run whose pipeline entry no longer exists, as after a client's configuration was loaded with new keys, is copied with the entry that replaced it: the client's entry for the same process whose main input has the run's input's organisation, object type and source type; it is refused, naming the run, when no entry or more than one matches (since 2026-12-19; refused always before, from release 4.1.26). The notification says what was done: how many sessions were resubmitted, which were skipped for having no run or a pending copy, and each run copied with the entry that replaced its own, as `run 41: pipeline 1 → 11` (since 2026-12-20; a fixed text before). The sessions stay selected afterwards. | `run_pipelines` |
| **Preview Purge** | Runs the scheduled purge's dry run now and shows its report, in the *Purge Preview* dialog, below. **It never deletes anything.** Needs no selection (since release 4.1.27). | `delete_session` |
| **Refresh** | Reads the table again. | |
| **Set Filters** | Opens the *Session Registry Filters* dialog, below. | |
| **Set Session Id** | Asks for session ids, separated by commas, or a range, `from..to`, either end of which may be left empty (`1000..` or `..2000`). | |
| **Clear Filters** | Removes this tab's filters. Disabled when there are none. | |

A deletion cannot be undone. What it removes, and why sessions derived from the one you select go
with it, is in [Deleting a session](/docs/user/concepts/pipelines-and-sessions/#deleting-a-session).

**Running sessions again in place of the old ones.** To process again what a set of sessions
processed, and keep only the new results: select the sessions (set a filter and tick the box in the
heading to select every session listed), press **Resubmit as Pending**, then **Delete**, which acts
on the same sessions since they stay selected, and finally press **Check Pending** on *Pipelines
Status*, which starts the pending runs. Resubmit before you delete: a run whose input is queued for
deletion is refused. The new runs read the inputs as they are when they start, so they do not read
the sessions you deleted.

**Purge Preview.** The installation's purge runs once a day, on a schedule, and deletes the
sessions past their retention; until `PURGE_DRY_RUN` is set to delete, it only reports what it
would delete, in a log an operator reads in the cloud console. *Preview Purge* runs the same dry
run now, from the same settings, so the report can be read on the day of a deployment, by anyone
with `delete_session`. The dialog shows a spinner while it runs, then says plainly
*A preview: nothing was deleted*, lists the settings it ran with (the sessions' cutoff and
`RETENTION_DAYS`, the table data's cutoff and `DOMAIN_TABLES_RETENTION_DAYS`, and whether the agent
audit trail is kept or its `AGENT_AUDIT_RETENTION_DAYS`), and shows the report's lines as the
scheduled dry run logs them, in a box that scrolls. Only the first line differs: it names the run
a preview. **A preview never deletes, whatever `PURGE_DRY_RUN` says, and records nothing**: a
session it would fail to delete is in its report, not on *Pipelines Status*. The schedule is still
the only thing that deletes. When `RETENTION_DAYS` is not set, or a setting is not a whole number
of days, the dialog says which and nothing runs; and one preview runs at a time, so a second one
while the first runs is refused with a message. A preview starts sessions for 45 seconds and
reports the rest as not reached, where the scheduled run has 12 minutes. While it runs, it holds
the rows of the sessions it reaches, so a scheduled run or a *Delete* reaching one of them waits for
it to end, about a minute at most. See
[Deleting a session](/docs/user/concepts/pipelines-and-sessions/#deleting-a-session) for what the
purge deletes.

**Session Registry Filters.** Leave a field blank for no filter. Saving replaces the tab's filters,
a session id filter included, and the dialog opens again with the values you last saved. The
process list is on the left and the other fields on the right.

![The Session Registry Filters dialog: the list of process names on the left, none ticked, and on the right, empty, Source Type and File Key Contains, File Key Date After and Before, Registered After and Before.](../../../../assets/screenshots/user/screens/home/session-registry-filters.png)

| Field | Filters to |
|---|---|
| Process Name | the sessions of the runs of the processes you tick. A `file` session has no run of its own, so ticking a process lists `domain_table` sessions only |
| Source Type | one source type: `file` or `domain_table` |
| File Key Contains | sessions whose file key contains the text, as typed, anywhere in it |
| File Key Date After, File Key Date Before | sessions whose source period, the year, month and day in the file key, is in the range. Each takes a date, a date and time or a duration ago, as below; a deleted session has no day and is not listed |
| Registered After, Registered Before | sessions registered in the window. Each takes a date (`2026-11-08`), a date and time (`2026-11-08T15:00:00Z`) or a duration ago (`3 days`) |

## Archived Pipelines

The runs whose session was deleted, by a user or by the installation's retention purge. Deleting a
session removes its run from *Pipelines Status* and keeps its row here, so the record of what ran
survives the data.

![The Archived Pipelines tab, scrolled to its last columns: two archived runs of Patient_Profile_Template, one archived on 6 January 2026 because a user deleted its session, the other on 2 January 2026 by retention; that one skipped two steps, 1 Shard PharmacyClaim Data and 4 Sort PharmacyClaim Data, each with an empty stage.](../../../../assets/screenshots/user/screens/home/archived-pipelines.png)

Its columns are those of *Pipelines Status*, and two more:

| Column | What it holds |
|---|---|
| Archived At | when the run's session was deleted and the run moved here; the tab sorts on it |
| Archive Reason | `user`, `retention` or `orphan`: a user's deletion, the retention purge, or the purge's sweep of a session whose rows remained after its registration was gone |

Its buttons, *Refresh*, *Set Filters*, *Set Session Id*, *Set Request Id* and *Clear Filters*, work
as on *Pipelines Status*, and the filters are the same ones: a filter set on either tab applies to
both. No run here can be acted on, so it has no check boxes.

## See also

- [Run a pipeline](/docs/user/how-to/run-a-pipeline/)
- [Delete a session](/docs/user/how-to/delete-a-session/)
- [Look at loaded data](/docs/user/how-to/look-at-loaded-data/)
- [Read a run's process errors](/docs/user/how-to/read-process-errors/)
