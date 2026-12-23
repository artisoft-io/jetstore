---
title: Ask a spoke to run a runbook
description: From a hub, propose a runbook run to one of its spokes; on the spoke, allow the runbooks a hub may request and release each result, with or without its rows.
kind: how-to
sidebar:
  order: 13
---

A hub can ask one of its spokes to run a runbook, and read what the run found once a person on the
spoke has released it. **The spoke decides every step of the way**: it starts only the runbooks it
has allowed, a step that changes the database still waits for a person there, and nothing about the
run leaves the spoke until a person releases it. See [Deploy a hub and its
spokes](/docs/install/how-to/hub-and-spokes/) for the settings.

## On the hub: propose a run

**Before you start**: your account has `hub_request`, which the `designated_admin` role grants, and
the stack is a hub (`JETS_HUB_ENABLED=true`). Off a hub the **Hub requests** entry is not in the top
bar; on a hub without the capability it is shown disabled.

1. Open **Hub requests**.
2. Choose the **spoke**. Only the hub's direct spokes are listed: a request goes one hop, so a spoke
   of a spoke is asked through its own hub.
3. Type the **runbook**'s name, as the spoke's workspace names it, and its **parameters** as a JSON
   object of single values, `{"min": 2}` for example, or leave them empty for the defaults.
4. Select **Send request**.

The request names you by your role, not by your email. Each request is listed with its **status**:

| Status | Meaning |
|---|---|
| `sent` | Written to the spoke's requests; the spoke has not answered yet. A spoke reads them every `JETS_HUB_POLL_INTERVAL_MIN` minutes |
| `accepted` | The spoke started the run; the ack gives its run number |
| `refused` | The spoke did not start it; the ack gives the reason, below |
| `completed` | A person on the spoke released the run, and its result has arrived |

A refusal reads `not_permitted` (the runbook is not on the spoke's allowed list, or the spoke has no
list), `unknown_runbook`, `invalid_parameters`, `already_running` (a run of that runbook has not
finished), `unsupported_kind` or `malformed`.

The **result** gives the run's status, the role of the person who released it, and for each step its
type, status, row count and, for a check, whether it held. A count from 1 to 10 may read `1-10`, as
every count a spoke sends may. The result carries no statement, preview or email, and **the steps'
rows only when the person who released it chose to send them**.

## On the spoke: allow the runbooks a hub may request

A spoke starts nothing a hub asks until its workspace lists the runbook in
`hub/allowed_requests.json`:

```json
{"runbooks": ["health_check", "monthly_counts"]}
```

With no such file, or one that does not read, every request is refused. The file is the
workspace's decision, kept with its history, and is read again at every request. Write it in the
workspace's repository, or open it in the [Workspace IDE](/docs/user/screens/workspace-ide/), where
a spoke lists it under **Hub Requests** (a stack that is not a spoke does not); **New file** with the
path `hub/allowed_requests.json` makes it there. It is checked on save, and the IDE shows the save's
warnings in the editor's banner.

A save into the workspace also reads the runbooks the list names:

- **a name with no `runbooks/<name>.rb.json` is refused**, since a request for it would be refused
  as `unknown_runbook`;
- **a step that does not wait for a person and needs more than the `hub_control` role holds** is a
  warning, one per step, naming the runbook and the step: a `start_pending` step, and a
  `start_pipeline`, `put_schema_event` or `compile` step with `confirm: false`. The save goes ahead.
  Today such a step is refused when it runs and the run pauses (below), but **it would run
  unattended, with nobody to accept it, if the role were given `run_pipelines` or
  `workspace_ide`**. Read the warning before you widen the role.

**The warning runs both ways.** Saving a runbook the list names, `runbooks/<name>.rb.json`, gives the
same warning for each such step, at the step, so a step added to an allowed runbook is not missed. A
runbook the list does not name, or a workspace with no list, gives none.

**A list written in the repository is checked too.** When the spoke reads the list for a request, it
makes the same check against the workspace and writes what it finds to the apiserver's log, one line
each, starting `hub control: hub/allowed_requests.json, checked against the workspace:`. It writes
them once, and again only when the list, or what the check finds, changes.

An allowed run starts as the user `hub_control`, which cannot sign in. The spoke creates the user and
its role, `hub_control`, when its poll first starts; a stack that does not poll has neither. The
role holds `runbook_execute` and `jetstore_read` only, so:

- a `query`, `wait`, `assert` or `manual` step runs, or waits, as it would for a person;
- a `ddl` step, and a `start_pipeline`, `put_schema_event` or `compile` step that asks for
  confirmation, **waits for a person on the spoke** to accept it, and runs as that person;
- a `ddl` step with a preview waits too, **with its preview owed**: `hub_control` does not preview
  statements, so the person who opens the step on the [Runbooks](/docs/user/screens/runbooks/)
  screen selects **Run the preview**, which runs it as them (they need `workspace_ide`) and rolls it
  back. **Accept** is offered once the preview has run; **Deny** at any time;
- a step that needs more than `hub_control` holds without asking for confirmation (`start_pending`,
  a pipeline step or a `compile` with `confirm: false`) fails, and the run pauses until a person
  retries or skips it.

To stop a spoke from starting anything a hub asks, empty its allowed list, or deactivate the
`hub_control` user: a later start leaves it deactivated, and keeps any role you give it. A start adds
back either of the role's two capabilities if it is missing, and removes none you add.

## On the spoke: release the result

A run a hub requested appears on the [Runbooks](/docs/user/screens/runbooks/) screen like any other,
started by `hub_control`. When it has finished, **Release** it as you would any run. Beside the
button, **Send the steps' rows to the hub** is offered for such a run only, and is off: leave it off
to send the counts and checks alone, or tick it to send the rows the steps returned as well.

The result is sent as soon as you release it. If the hub's bucket cannot be reached, it is kept and
sent at the spoke's next poll. A run no hub requested is never sent, whatever is released.
