---
title: Load Client Configurations
description: The flow that loads clients' configuration from a workspace into the installation's database, its two steps, Load All Clients Config, and where to read the result.
kind: reference
---

*Load Client Configurations* loads the configuration a workspace holds for its clients, their
vendors, source configurations, mappings and pipeline entries, into the installation's
database, where the screens and the pipelines read it. Use it after a client's configuration has
changed in the workspace, for example after pulling a colleague's changes. See
[The workspace and a client's configuration](/docs/user/concepts/workspaces/#the-workspace-and-a-clients-configuration).

**Loading replaces what the database holds for the chosen clients with what the workspace holds.** A
change made since in the configuration flows, and not exported to the workspace, is lost.

**Capability:** `workspace_ide`.

**Opened from** the *Workspaces* screen: select a workspace, then *Load Client Config*. The button
is disabled while the workspace is being compiled. The flow returns to *Workspaces* when it ends.
Its key is `loadConfigUF`.

## Steps

### 1. Select the clients whose configuration to load

![Step 1 of the flow for the workspace jets_ws: its clients Any, CI and JetsA, with CI, Clinical Intel, ticked, and the Load All Clients Config button below.](../../../../../assets/screenshots/user/screens/flows/load-client-configurations/select-clients.png)

| Field | What it shows |
|---|---|
| **Workspace Name** | the workspace chosen on *Workspaces*, read-only |
| **Workspace URI** | the repository it is versioned in, read-only |
| **Select Clients** | the clients the installation knows, *Client Name* and *Client details*. Tick the clients to load, as many as you like; at least one is required |

**Load All Clients Config**, below the table, loads the workspace's whole configuration, its base
configuration and every client's, at once, without going to step 2, and returns to *Workspaces*, or
first to the check below.

### 2. Confirm the clients whose configuration to load

The workspace again, and the table *Clients Selected*: the clients ticked in step 1, and only those.
**Confirm** loads their configuration and returns to *Workspaces*, or first to the check below;
*Previous* goes back to change them.

### Files registered under other domain keys

A file keeps the domain keys it was registered under when it arrived, so a file that arrived before
its source configuration's domain keys were loaded, or changed, is registered under other ones, and
a pipeline keyed by the configuration's domain keys does not list it. When a load leaves any such
file, of any client, the flow lists them before returning to *Workspaces*, with the columns and the
rules described in
[Source Configuration](/docs/user/screens/flows/source-configuration/#files-registered-under-other-domain-keys).
**Close** returns to *Workspaces* and changes nothing; **Repair**, which needs `client_config`, gives
every file listed its source configuration's domain keys, then returns. No pipeline is started.

## The result

The load runs on the installation. Its output is added to the workspace's last log: on *Workspaces*,
select the workspace and press *View Last Log*. The workspace's status shows `error` if the load
failed.

Each client's file loads whole or not at all. A file exported since release 4.1.26 stops when one of
its pipelines names an input or a process the installation does not have, and the log names each one
missing (`process_input not found: ...` or `process_config not found: ...`): load the client or the
workspace configuration that defines it first, then load again.

**A file that would leave one of its pipelines reading another client's input loads nothing** (since
2026-12-19), and the log names the pipeline, which of its inputs (main, merged or historical) and the
other client's input (`a pipeline configuration may not read a process input of another client`). This
is what a file exported before release 4.1.26 does on an installation where another client already holds
one of its process input numbers, typically a new or a test installation loading several workspaces'
files: its input is skipped and its pipeline would read the other client's files. Export the client's
configuration again from the installation it came from, and load that file. *Load All Clients Config*
stops at the first file refused, as at any other error.
