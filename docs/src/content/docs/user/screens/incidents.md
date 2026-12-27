---
title: Incidents
description: The Incidents screen, which lists the incidents raised over pipeline runs and feed deliveries, and the page of one incident, with the evidence, the ranked hypotheses, its history and the verdict a supervisor records.
kind: reference
---

An **incident** is a problem that JetStore's detection found, or that a person raised: in a pipeline
run, a worker that failed, one that never finished, records that failed or went missing; in a feed's
deliveries, a delivery that did not come or one that departs from what the feed declares; or a
JetStore job, such as the purge, that failed; or a run whose main input held no records. JetStore
separates two things about it. Its **locus** is *where the evidence sits* in the record, which the
record establishes. Its **cause** is *a claim* about what produced it, which the record
does not establish, and which a hypothesis or a person makes. The *Incidents* screen lists the
incidents; each has a page with the evidence, the ranked hypotheses, how it reached its status, and
the controls for a person's verdict.

**Reach it** from *Incidents* in the top bar, or from the link on the [Detection](/docs/user/screens/detection/)
screen. It needs the `agent_supervision` capability. Evidence marked as protected health information
is shown only with `agent_phi_access` as well; without it the server withholds it, and the page says
which properties were withheld.

## The list

![The open incidents, each with its client, first seen, last seen and count (the file object type blank, since neither run's input is a staged file): inc_20002 on session 1767949200304, step never started, triaged with no hypothesis, and inc_20001 on session 1767868200303, worker failed, diagnosed with three hypotheses; neither has a cause claimed, and both have severity info.](../../../../assets/screenshots/user/screens/incidents/incidents-open.png)

The picker chooses **Open incidents** (the default), **Adjudicated**, or **All incidents**.
**Refresh** reads the list again. **Find by session** takes a session id and opens the incidents
that session belongs to (see [Finding a session's incidents](#finding-a-sessions-incidents) below):
the list shows each incident once, on the session it is written on, so a delivery that joined
another delivery's incident has no row of its own here.

**The list is paged**, newest first: 20 incidents a page to start with, and **Rows per page** offers
20, 40, 100 or 200. The footer says which rows are shown out of how many, with buttons for the first,
previous, next and last page. Changing the picker or the client goes back to the first page.

**The client filter in the menu applies.** With a client selected, the list keeps the incidents whose
session is registered to that client. An incident whose session no longer has a registration (its
session was deleted or purged) has no client, so it is listed only when no client is selected.

| Column | What it shows |
|---|---|
| **Incident** | The incident's id, linked to its page, and the session it concerns: a run's, or, for a feed incident, the session in which a delivery was registered. |
| **Client** | The client the incident's session is registered to: the run's, or the delivery's. Blank when no registration remains. |
| **File object type** | The type of the objects in the file the incident concerns: a run's main input file, or the delivered file, read from the file's staging record by its file key. This is the file's object type, not the domain key its input is registered under, which is the object type of the [main input source](#a-recurring-run-failure-is-one-incident) an incident's page names. Hover over the heading to see where it comes from. Blank when the file has no staging record, as for a run whose input is a domain table or a job's failure, or when no registration remains. |
| **Detected** | When it was raised. |
| **First seen**, **Last seen** | For a feed incident, the earliest and the latest of the deliveries it stands for, by when each was registered. For a run incident, first seen is the start of the run it was written on, kept after that run is deleted, and last seen is the start of the latest run of its [run condition](#the-run-condition-of-a-run-incident) still held, or *no run held* when none is. For any other incident, and a run incident written before run conditions, the time of its own session, in both. |
| **Count** | For a feed incident, how many deliveries of its condition it stands for: the deliveries placed in it, as its page's [Condition](#the-condition-of-a-feed-incident) section counts them, so a delivery that went to a later incident of the same condition is not counted. For a run incident, how many runs of its run condition **still held** are placed in it: the count falls as retention deletes runs. For any other incident, and a run incident written before run conditions, 1. Hover to see which. |
| **Locus** *evidence* | Where the evidence sits, such as *Worker failed*. Hover for what the locus means. A per-record failures incident shows its **error code** beneath the locus, because each code is an incident of its own, and a *Job failed* incident shows the **job** that failed. |
| **Cause** *claim* | The cause claimed, or *not claimed*. |
| **Severity** | *info*, *low*, *medium*, *high* or *critical*. |
| **Status** | Where the incident is in its lifecycle. |
| **Hypotheses** | How many causes have been proposed for it. |

**Adjudicated** lists the incidents a person has given a verdict on that settles them: *verified*,
*reclassified* or *suppressed as benign*.

![The adjudicated incidents: inc_20003 on session 1767778200302, per-record failures reported, its error code under the locus, with its client, first seen, last seen and count (the file object type blank), the cause Source content change, severity info, verified.](../../../../assets/screenshots/user/screens/incidents/incidents-adjudicated.png)

**An empty list is not evidence that nothing went wrong.** Incidents are written by shadow triage,
which runs where the detection task is deployed; the Detection screen says whether it has run.

**A run whose session was deleted is not judged.** Deleting a session keeps its run's status on the
*Archived Pipelines* tab and deletes everything the run loci read: its worker rows, its process
errors and its stored configuration. Shadow triage selects only the runs of sessions that exist. A
run it is asked about by session, or whose session is deleted while it runs, is found in the pipeline
history and counted *not evaluable* at every run locus, with when and why the session was deleted,
so it raises no incident; the deleted records' absence is not read as a run that never started or
reported no failure. A later run of the same source carries *history truncated* when a deleted run
falls in the history it is compared with.

### Incidents about a feed's deliveries

Two loci are about a feed rather than a run. They come from feed detection, which compares each
delivery with the feed's declared profile (see
[Declare a feed profile](/docs/user/how-to/declare-a-feed-profile/)) and records what departs from
it. Shadow triage turns those findings into incidents, the same way it does for runs, and takes them
no further than *diagnosed*.

| Locus | What it means |
|---|---|
| **Delivery overdue** | No delivery of the feed arrived for the period one was due in, past the declared grace. A delivery that never came has no session of its own, so the incident is on the session of the feed's **last delivery**, the one after which nothing came. |
| **Delivery departs from profile** | A delivery arrived and departs from what the profile declares: its size, how recent its service dates are, the span they cover, a required field's completeness, its overlap with earlier deliveries, a repeat of the last delivery, or a period older than one already delivered. The locus does not say which; the detection that raised it does, and the incident's evidence names it. |

**A feed incident is on a registration session, which may have no pipeline run.** Its page shows the
run loci as *not evaluable*, because there is no run to ask, and the feed locus with the
detection's own words as its evidence. The feed is named by its **source configuration**, with that
configuration's client. When the delivery was registered under another client, such as `Any`, the
evidence says so beside it; the incident does not take that client as the feed's.

**A standing condition is one incident.** A feed that sends the same faulty file every week, or a
catch-up of many past files that all depart from the profile in the same way, is one fault that
persists, and you read it once. Consecutive deliveries of one feed whose findings fall at the same
locus form a **condition**, and shadow triage raises **one** incident for it, on its **first**
delivery. Each later delivery of the feed with a finding at that locus joins it: the locus still
shows as present on its own session, but it has no incident of its own. Which check fired does not
matter, only the locus; a delivery with findings at both loci belongs to two conditions, one at each.

- **A condition ends at the first delivery of the feed with no finding at its locus**, whether that
  delivery was checked and passed or could not be checked. A later finding starts a new condition
  and a new incident, whose evidence names the previous condition's incident. Re-processing a file
  the feed already delivered is not a delivery, so it neither ends a condition nor extends one.
- **Your verdict closes it for new evidence.** Once you reclassify an incident, suppress it as
  benign or verify it, a finding at the locus detected **after** your verdict raises a new incident
  naming the one you judged and your verdict; a finding detected before it was part of what you
  judged and joins it. Nothing is suppressed for you.
- **Where the incident is does not depend on which deliveries a triage run selected.** If a run
  reaches a later delivery of a condition first, it raises the condition's incident on the first
  delivery then. An incident already written is never moved or withdrawn: incidents raised one per
  delivery, or one per day, before conditions stay as they are, and later deliveries join the latest
  of them.
- **Old deliveries whose registrations have been purged** cannot be told apart from gaps, so before
  the feed's earliest remaining registration two findings belong to one condition only when they
  were registered on the same day (UTC).
- **A delivery deleted with its findings is not counted at all**: it neither ends a condition nor
  splits it, and the incident stays the condition's incident when its own first delivery is deleted,
  because the incident keeps which feed it is for and where its delivery stood in the feed's order.
  Its page still shows its condition, its later deliveries, and a summary read from the earliest of
  them, which says so and names that delivery.
  An incident raised before incidents kept these is found through its own delivery, and belongs to
  no condition once that delivery and its findings are deleted.

The incident's evidence says which deliveries the condition held when the incident was raised, from
when to when, whether it was still open, and the previous condition's incident with its verdict.
Which incident a later delivery joined is not stored: it is worked out again from the feed's
deliveries, findings and incidents each time it is read. The incident's page shows the condition
as it stands now, every delivery it holds included (see
[The condition of a feed incident](#the-condition-of-a-feed-incident) below), so read the page
rather than the evidence for what the condition holds today.

### A recurring run failure is one incident

A process that fails the same way run after run is one fault too. Consecutive runs of one process
for one client, from one **main input source**, with a finding at the same run locus form a **run
condition**, and shadow triage raises one incident for it, on its first run; each later run with the
finding joins it and has no incident of its own.

- **Each source of a process is a condition of its own.** A run's main input source is the client,
  org and object type its main input was registered under (a part left empty at registration, such
  as an input with no org, is left out). A process that reads the files of two
  vendors has two sources, and each vendor's runs are grouped, and judged, against that vendor's runs
  alone: a fault in one vendor's files is its own incident, and the other vendor's runs neither join
  it nor end it. A run with no main input registration has an empty source, and its process's runs
  with an empty source are grouped together. Its object type is the domain key of that registration. It is not
  the **File object type** the list shows, which is read from the file's staging record, and the two
  are often different; the incident's page names the source and says so.
- **The steps a run is expected to have are its source's.** *Step never started* compares a run
  with the earlier runs of the same process, client and source over the baseline window, so one
  vendor's runs are not expected to reach the steps only another vendor's files reach. A step is
  expected only if it ran on at least 3 of those runs **and** on at least one of the source's last 3
  runs: a step the process stopped running is reported on at most the 3 runs after it stopped, and
  on none after. Your verdict on the first says whether the change was intended.

- **Per-record failures are one incident per error code.** Every row of a run's process errors gets
  a short error code when it is read (see
  [the error code catalogue](/docs/developer/workspace/system-tables/#table-error_code_catalogue)),
  and each code is a condition of its own, so a code you judge benign does not cover another code
  that starts the next week. The incident names its code and the stored rows of every code in the
  run, with the errors the run met where they were counted and as a lower bound otherwise, and
  **never quotes a message**, because a message's tail can carry a
  record's values; the session's Process Errors rows hold the text.
- **A code below its reporting threshold raises nothing**, and a debug code never does; both are
  still counted in the incident's evidence when another code of the run raises one. Such a run
  neither joins nor ends the code's condition.
- **A condition ends only at a run whose finding at its locus is absent.** A run that could not be
  judged there, or that triage did not reach, is skipped. A deleted run is not counted at all: it
  neither ends a condition nor splits it, and the incident stays the condition's incident when its
  own first run is deleted.
- **Your verdict closes it for new evidence**, as for a feed condition: a run whose finding is found
  after your verdict raises a new incident naming the one you judged.
- **Incidents written before run conditions stay as they are**, one per run, and a condition open
  across the change gets one new incident at its first run triaged afterwards. On the list they keep
  a count of 1 and their own session's time.
- **Incidents written before the source was part of the key carry no source.** A run with a source
  does not find them, so a condition open when the source was added gets one new incident for each
  of its sources, at the first run of that source triaged afterwards. A run with no source still
  finds them, and a job's failure keeps its key.

The incident's page shows its run condition as it stands now (see
[The run condition of a run incident](#the-run-condition-of-a-run-incident) below), and a later
run's session finds the condition's incident (see
[Finding a session's incidents](#finding-a-sessions-incidents)).

### A run whose main input is empty

A file can arrive and hold no records. A run of such a file completes its **sharding** step, the
step that reads the main input and splits it among the workers, reads 0 records, and reaches none of
its later steps. Shadow triage reads it at its own locus, **Main input empty**, so the incident says
what happened without your having to read its evidence.

- **It is present** when the run's sharding step completed on every worker and read 0 records in
  all, the count Home's *Pipelines Status* shows as the run's main input records. It is not
  evaluable when the sharding step did not complete, or did not record its count.
- **On a run whose main input is empty, *Step never started* is not evaluable**, and says why: the
  later steps did not run because there was nothing to give them, which is not a missing step.
- **Its runs are grouped like any run condition**, by process, client, source and locus, so a
  vendor that sends empty files day after day is one incident, and its first file with records ends
  the condition.
- **A feed may declare empty deliveries expected.** Some vendors send an empty file on days with
  nothing to send. When the feed's profile says so (`empty_deliveries_expected`, see
  [Declare a feed profile](/docs/user/how-to/declare-a-feed-profile/#the-fields)), the locus is
  *absent* on its empty runs, its evidence names the declaration, and nothing is raised. The feed is
  the run's main input source: the source configuration of its client, org and object type.
- **No cause is proposed.** No cause class describes an empty input, so the incident has no
  hypothesis and stays *triaged*. Whether an empty file is wrong is the feed's to say.

### An error reported for a run that completed

Some of what JetStore does for a run happens after the run's status is recorded: registering the
run's outputs as inputs of the next pipeline, and updating the pipeline coordinator. When that fails
the run still reads *completed*, and JetStore writes the error to the
[`reported_event`](/docs/developer/workspace/system-tables/#table-reported_event) table for the
run's session. Shadow triage reads it at its own locus, **Run error reported**.

- **It is present** when the run's session has at least one reported event at severity *error*. Its
  evidence names the event codes, such as `output_registration_failed`, how many of each, and the
  first error's message.
- **Warnings are not read.** They are reported for a person to look at, and the run went on as
  designed, so a run with warnings alone is *absent*.
- **Its runs are grouped like any run condition**, by process, client, source and locus, so an error
  that recurs on every run is one incident, and the first run without one ends the condition.
- **No cause is proposed.** No cause class describes it, because the run did not fail, so the
  incident has no hypothesis and stays *triaged*; the reported message is the evidence of what went
  wrong.
- **It cannot say whether the error was put right since.** The reported row stays until the session
  is deleted, so outputs registered by hand afterwards leave the locus present on that run.

### A job's failure

Not everything that fails is a pipeline run. JetStore's own jobs, such as the purge of old sessions,
the registration of files as they arrive and the rotation of the stack's secrets (`rotate_secret`, with
no client), and a workspace's custom Lambdas, record a failure as a
row of its own: a status of *failed* under a session reserved for the failure, with no pipeline
entry and no input, and the job's error as its failure details. Shadow triage reads such a
row at one locus, **Job failed**, and the incident names the job.

- **A job's row is judged at *Job failed* only.** Its page shows the run loci as *not
  evaluable*, because a job is not a pipeline run: a job that failed is never read as a run that did
  not start.
- **A job that fails day after day is one incident**, grouped like a run condition, by the job, its
  client and the locus: the purge failing on five days is one incident standing for five runs, and
  its count, first seen and last seen are those runs'.
- **Only your verdict ends it.** A job records its failures and not its successes, so no later run
  says the failure is gone. Once you give the incident a verdict, the job's next failure raises a new
  incident naming the one you judged.
- **No cause is proposed.** No cause class describes a job, so the incident has no hypothesis and stays
  *triaged*; the job's error is in its run's failure details on Home's *Pipelines Status*.
- **Failures written under the old shared session are skipped.** Before a job's failure had a session
  of its own, a workspace's custom Lambdas wrote theirs under one session, `F000000000000`, shared by
  all of them. Shadow triage raises nothing for that session, because it cannot tell its failures
  apart, and the [Detection](/docs/user/screens/detection/) screen counts how many it skipped.

### Finding a session's incidents

A later delivery of a condition, or a later run of a run condition, has no incident of its own and
no row in the list, but it belongs to the condition's incident, and you can open it from the
delivery's or the run's session:

- **Find by session**, on the list, with the delivery's or the run's session id; or
- **View Incident**, on Home's [*Pipelines Status*](/docs/user/screens/home/#pipelines-status),
  with a run selected. It takes the run's session, and JetStore adds the input session of the run,
  the session the delivery it read was registered in.

Either opens a page listing, for each session, the incidents it belongs to and how:

| How | What it means |
|---|---|
| **its own incident** | The incident is written on this session: a run's incident on the run's session, or a feed incident on the delivery that raised it. |
| **a later delivery of the feed's condition** | The session is a delivery that joined the incident of its condition, which is written on another delivery, named beside it. JetStore says why it was placed there. |
| **a later run of the process's run condition** | The session is a run that joined the incident of its run condition, written on an earlier run of the same process for the same client, named beside it, with the error code for per-record failures. JetStore says why it was placed there. |
| **not raised yet** | The session carries a finding whose incident shadow triage has not written yet; the page says which session it will be written on. |

Which incident a delivery or a run belongs to is worked out by JetStore each time, by the same rule shadow
triage follows when it writes incidents, so the page and the incidents agree. A session nothing was
found on says so.

**The hypotheses offered for a feed incident:**

| Locus | Causes proposed |
|---|---|
| **Delivery overdue** | *Source delivery failure*, *Benign variation* |
| **Delivery departs from profile** | *Source content change*, *Transformation defect*, *Benign variation* |

*Transformation defect* is offered because a departure can be the mapping's rather than the
supplier's: a column the pipeline leaves unmapped looks absent from every delivery. *Benign
variation* is offered because the declaration can be wrong.

**Both are observations against a declaration, not a verdict on the feed**, and every feed
hypothesis says so. Each carries, as evidence **against** it, who declared the profile, on what date,
and how old the declaration was when the finding was detected: a profile that is out of date makes a
sound delivery depart from it. *Source delivery failure* on an overdue feed carries the declared
cadence as evidence **for** it, because the cadence is the record of what was due. *Source content
change* carries a column as evidence for it when the check that fired compared a column the profile
names: a required field, the service date or the business key. Check the profile as well as the
delivery before claiming a cause.

## An incident

![The page of inc_20001: what the record evidences (locus Worker failed, with what it cannot see; main input source, object type hc:Eligibility of client CI; session; source type and file key, nothing registered under this session; raised by no agent run, so corrections are not hash-chained; detected; step Eligibility.sharded, a stage label; shard 0; the confounder step_label_ambiguous), what has been claimed (no cause, severity info, model version 0.1.0), and the first ranked hypothesis, infrastructure failure, contradicted more than supported. No Run condition section: the condition holds this run only.](../../../../assets/screenshots/user/screens/incidents/incident.png)

| Section | What it shows |
|---|---|
| **Summary** | On a feed incident only: a few paragraphs saying what was found, in words. See [The summary of a feed incident](#the-summary-of-a-feed-incident) below. |
| **Condition** | On a feed incident only: the deliveries of the condition the incident stands for, how it ended or that it is still open, and the previous incident at the locus. See [The condition of a feed incident](#the-condition-of-a-feed-incident) below. |
| **What the record evidences** | The **locus**, what it means and what it **cannot see**; for per-record failures, the incident's **error code**, the **error codes in this run** with their rows, and a link to the session's process errors (see [The run condition of a run incident](#the-run-condition-of-a-run-incident)); the **session**; the **source type** and **file key** of each input registered under that session, `file` or `domain_table`, which find its runs on Home's *Pipelines Status* (*Set Session Id* with the session, or *Set Filters* with the file key); what **raised** it, with whether corrections to it reach an audit chain; when it was **detected**; the **step** and **shard** it is localised to, when it is; and the **confounders**, what the detector could not rule out. |
| **Run condition** | On a run incident whose condition holds more than its own run: the process, client and main input source it is keyed by, and the runs it stands for, still held, from when to when. A run incident with a source names it under *What the record evidences* as well, as its **main input source**. On a run incident with no key to find its condition by, or whose runs have all been deleted, the heading with a note saying which. See [The run condition of a run incident](#the-run-condition-of-a-run-incident) below. |
| **What has been claimed** | The **cause**, if any, the **severity** and the **model version** that raised it. |
| **Ranked hypotheses** | The causes proposed, best first. Each shows its confidence and cause category, the counts it was ranked on, and its **supporting** and **contradicting** evidence, each item with its source. A hypothesis contradicted more than supported, or raised at another locus, is marked. |
| **How this incident got here** | Every transition of its status: from, to, by *a person* or *the system itself*, when, and why. A cause set by a transition is shown too. |
| **Your verdict** | The controls below, when the status allows a transition. |

**The confidence is a ratio of evidence for and against, not a probability.** It is shown to two
decimals, and the text beside each hypothesis says what it was ranked on.

### The condition of a feed incident

A feed incident's page has a **Condition** section, after *What the record evidences*. It says, as
JetStore works it out when the page is read:

- **the feed**, how many consecutive deliveries carry a finding at the incident's locus, from which
  session to which, and **how many of them this incident stands for**;
- **whether the condition is open**, its feed's latest delivery still carrying a finding here, so the
  next may join it, or **what ended it**: the next delivery, with no finding at the locus (it was
  checked and passed, or could not be checked); a delivery carrying findings of another feed at the
  locus; or, before the feed's earliest remaining registration, a change of day;
- **each delivery**, in the feed's order: its session, which opens that session's incidents; the
  file key the feed delivered in it, or *no registration of the feed* for a session that carries a
  finding and no registration; when its finding was detected; which checks fired; and its
  incident: *this incident*, another incident linked by its id, or *not raised yet*. A delivery is
  in another incident when that incident was written for it before conditions (one per delivery or
  per day), or when its finding came after a person's verdict on this one;
- **the previous incident at the locus**: the latest incident on an earlier delivery of the same
  condition, which for an incident raised after a person's verdict is the one judged, or else the
  incident of the feed's previous condition, each with the verdict a person gave it, or *with no
  verdict*. When the previous
  condition's incident is not written yet, the section says so and names the session it will be
  written on.

**It can differ from the incident's evidence, and the page is the one that is current.** The
evidence is the condition as it was when the incident was raised, and is never changed. Deliveries
that joined since appear only here; and an incident raised while shadow triage was working through
older deliveries, newest first, may name in its evidence a previous condition whose incident was not
yet written, while this section links it.

A feed incident whose session carries findings of two feeds at the locus belongs to no single
feed's condition, and the section says so instead. A run incident has a run condition instead (see
the next section).

### The run condition of a run incident

A run incident's page reads its [run condition](#a-recurring-run-failure-is-one-incident) as
JetStore works it out when the page is read.

**A per-record failures incident names its code and counts, never a message.** *What the record
evidences* shows:

- **the error code** the incident is for, read from the rule or operator that raised the rows and
  never from their values;
- **the error codes in this run**: every code the run's process errors were given, most rows first,
  with the rows stored for each and whether it reports. **The rows are a lower bound**: each
  operator stops storing rows at its maximum error count, so the run may have failed more records
  than it stored. **The *Errors* column is every error the run met with the code**, stored or not. It
  is shown when every worker of the run completed and counted its errors by code, which a run before
  the count was added, one with a failed worker, or one with an operator of your own workspace does
  not. A code reports by its stored rows, never by this count. A run that has been deleted has no codes left to show;
- **a link to the session's process errors**, the *Process Errors* screen of the incident's session,
  where the rows and their messages are read under your own permissions. The incident shows no
  message because a message's tail can carry a record's values.

**The Run condition section** follows *What the record evidences*, when the condition holds more
than the incident's own run. It says:

- **the process and the client**, and the error code for per-record failures;
- **how many runs still held this incident stands for**, its **first seen**, the start of the run it
  was written on, and its **last seen**, the start of its latest run still held. **The count is of
  runs still held**: retention deletes runs, a deleted run is not counted, and the count falls as the
  condition ages. First seen stays at the run the incident was written on, and the section says when
  that run has been deleted;
- **whether it is open**, no later run of the process having the finding absent, or **the run that
  ended it**;
- **how many later runs of the condition are in a later incident**, raised because their finding
  came after a person's verdict on this one;
- **each run**, in start order: its session, which opens that session's incidents; when it started;
  for per-record failures, the code's rows stored in it and a link to its process errors.

An incident whose condition holds only its own run shows no section, as before run conditions; the
list counts it as 1. An incident written before run conditions, or on a run with no live run header,
carries no key to find its condition by, and one whose runs have all been deleted has none left; the
section says which.

### The summary of a feed incident

A feed incident's page opens with a **summary**: the incident in a few paragraphs, written for the
person who receives the feed rather than for the person who wrote the detectors. It says:

- **which feed**, as its source configuration names it, with its client, its object type and
  whether it is cumulative or incremental, and when the finding was made. When the delivery was
  registered under another client, such as `Any`, it says so;
- **what departed from what**: one sentence per check that fired, with what was measured beside
  what the profile declares. For example, *the required field paid_amount carries a value in 12.3%
  of the delivery's rows; the declaration requires at least 95.0%*, or, for an overdue feed, the
  last period delivered, the day the next became overdue, and the declared cadence. When the run that
  read the delivery dropped records outside its retain window, the measurement can be how many it
  dropped as outside the declared span, or that the newest date of service is *more than* a number
  of days old, because no record with a date was kept;
- **whose findings these are**, when the delivery the incident was written on has been deleted: the
  summary says it is no longer held, and that the findings it gives are those of the earliest delivery
  the incident still stands for, with that delivery's session and registration date. The readings
  stay the ones ranked from the deleted delivery's findings;
- **what the condition's deliveries measured**, when the incident stands for several: for each
  check, the lowest and highest value found, or the one value when they all measured alike, and in
  how many of the deliveries. For example, *the size ranged from 188,111 to 227,649 bytes in each of
  the eight deliveries*. It covers the deliveries the incident stands for, and not later ones that
  belong to another incident. A delivery a check is not counted for carries no such finding: it was
  judged within the declaration, or not judged. No limit is given, because it can differ between
  deliveries, as an expected size does when it follows the feed's recent ones; the sentence then
  says so;
- **the readings, best first**: each proposed cause in plain words and by its name, with its
  confidence, how many items of evidence are for and against it, and how evidenceable that cause is
  at this locus. These are the hypotheses listed further down the page, in the same order;
- **the case against every reading**: who declared the feed's profile, on what date, and how old the
  declaration was when the finding was made. A delivery is judged against what somebody wrote down,
  so a stale declaration is the first thing to doubt;
- **the condition**: how many deliveries of the feed the incident stands for, and when the first and
  the last of them were registered. Then whether the condition is **still open**, because the feed's
  latest delivery carries the finding, or how it **ended**: at a delivery with no finding at the
  locus, or by your verdict, after which a later delivery is new evidence. Such a delivery is named
  with the incident it belongs to, or counted as having none yet. **A condition is raised as one
  incident, so give it one verdict.** Incidents written one per delivery before conditions are named
  as other incidents of the same condition;
- **the incident before it** at the same locus: the incident you judged, with your verdict and its
  date, when this one was opened by a later finding; otherwise the feed's previous condition, its
  deliveries and its incident with any verdict, or *no incident yet* when it has not been raised.
  This is read when the page is read, so it names an incident raised after this one, which the
  evidence of this incident cannot.

**The summary is rendered by a fixed template, not written by a model**, and the page says so. It is
built when the page is read, from the incident's findings, the feed's profile and the ranked
readings, and it is not stored. Two consequences follow:

- It describes the profile **as it is now**. If the profile was declared again after the incident
  was found, the summary says the declaration it names came later, and is not the one the delivery
  was judged against. The hypotheses' evidence keeps the declaration as it was at detection.
- It carries only counts, shares, sizes, dates and names from the feed's configuration. **No
  member, claim or key value appears in it**, because nothing it is built from carries one.

When a summary cannot be built, for instance because the anomaly table is not installed, the page
says so and gives the reason; the rest of the incident is shown as usual. A run incident has no
summary.

![Lower on the same page: the end of the third hypothesis's contradicting evidence, the two transitions by the triage classifier, triage@1, each not hash-chained, with its rationale, and the verdict section with a reason box, a cause list and three buttons: Reclassified, Remediation proposed and Suppressed as benign.](../../../../assets/screenshots/user/screens/incidents/incident-verdict.png)

### An incident that has been purged

**An incident goes once no session it stands for is held.** Deleting a session, by a person or by the
installation's retention, deletes its findings, and its incident stays as long as a later delivery or
run of its condition is held and placed in it. The scheduled purge deletes it once none is, with its
hypotheses, its history and its verdicts.

A link to it then opens a page saying **the incident is no longer held** and what became of it: it
was purged when the session it was written on was deleted, or, when JetStore has no record of that
session at all, it was purged or the link is mistyped. Such links are a proposal's trigger, on the
*Proposals* screens, and the history of a later incident that names it, such as one raised after a
person's verdict on it; that incident's page lists each incident its history names that has been
purged, under *How this incident got here*.

### Recording a verdict

Write a **reason**, then press the button of the status you move the incident to: there is one per
transition its current status allows. To **reclassify**, choose the cause you claim as well; both
the cause and the reason are then required. The verdict is recorded as yours, as a person's, and the
classification the incident carried before it is kept beside the new one. *Closed* and *suppressed as
benign* are terminal: nothing on the page writes to them.

The statuses run *detected*, *triaged*, *diagnosed*, *remediation proposed*, *awaiting approval*,
*remediating*, *resolved*, *verified* and *closed*; a triaged incident may instead be *reclassified*
or *suppressed as benign*. Shadow triage takes an incident no further than *diagnosed*; every later
step is a person's.

**A diagnosed incident takes a person's verdict too**: *suppressed as benign*, when the finding is a
false alarm, or *reclassified*, choosing the cause you hold, which may be the one ranked first. These
two are the verdicts a person gives on an incident shadow triage raised, and only a person can give
them; neither acts on anything, so shadow mode holds. A reclassified incident returns to *triaged*,
and *suppressed as benign* is terminal.
