---
title: Workspaces
description: The Workspaces screen, the registry of the workspaces on an installation, and every action it offers on a selected workspace, from opening and compiling it to committing, pulling and exporting client configuration.
kind: reference
---

The *Workspaces* screen (*Workspace Registry*) lists the workspaces registered on the installation,
each with its git repository and branch, and is where a workspace is opened, compiled, committed,
pulled, and where a client's configuration is exported into it or loaded from it. What a workspace is,
and why a change to it must be compiled and committed, is explained in
[Workspaces](/docs/user/concepts/workspaces/).

**Reach it** from *Workspaces* in the top bar. It needs the `workspace_ide` capability: without it,
the entry is shown disabled.

![The Workspace Registry with its two rows of buttons above a table holding one workspace, jets_ws, on branch main, active.](../../../../assets/screenshots/user/screens/workspaces/registry.png)

## The table

One row per registered workspace. Tick a row to select it: the buttons act on the selected workspace,
and most are disabled until a row is selected.

| Column | What it shows |
|---|---|
| **Workspace Name** | The workspace's name, which is also its key and its folder name on the installation. |
| **Workspace Branch** | The branch of the repository the workspace is taken from. |
| **Feature Branch** | The local branch changes are made on, when there is one. |
| **Workspace Repo** | The git repository the workspace is versioned in. |
| **Description** | Free text. |
| **Status** | Whether the workspace is the **active** one, and the state of its last operation: `in progress` while a compile runs, `error` when the last git operation failed. |
| **User Email** | Who made the last change. |
| **Last Update** | When the row last changed, which is usually the last compile. The table is sorted on it, newest first. |

![The same table with jets_ws ticked: every action is enabled except Delete, because jets_ws is the active workspace.](../../../../assets/screenshots/user/screens/workspaces/registry-selected.png)

## Actions on the first row

| Button | What it does | Enabled when |
|---|---|---|
| **Add/Update** | Opens the *Add / Update Workspace* dialog: with no row selected it registers a new workspace, with one it updates the selected one. | always |
| **Open** | Opens the selected workspace in the [Workspace IDE](/docs/user/screens/workspace-ide/). | a row is selected and nothing is in progress on it |
| **Export Client Config** | Opens a dialog that writes one client's configuration from the database into the workspace, as `process_config/<client>_workspace_init_db.sql`. Its **All clients** choice writes every client's file in one go, except JetStore's own clients `Any` and `JetsA` (since release 4.1.27). The export is refused, naming the row, when one of the client's pipelines names an input or a process that no longer exists (since release 4.1.26). The refusal is shown on the screen (since release 4.1.27; before that, the dialog closed as though the file had been written). With *All clients*, the other clients' files are still written, and the message names each client not exported. See [the workspace and a client's configuration](/docs/user/concepts/workspaces/#the-workspace-and-a-clients-configuration). | a row is selected |
| **Load Client Config** | Opens the [Load Client Configurations](/docs/user/screens/flows/load-client-configurations/) flow for the selected workspace, which loads client configuration files from the workspace into the database. | a row is selected |
| **Delete** | Asks for confirmation, then deletes the installation's local copy of the workspace and its row. The repository is not touched. | a row is selected that is not the active workspace |

![The Add / Update Workspace dialog for jets_ws: the name and branch are read-only because jets_ws is the active workspace, and the repository, feature branch and description can be changed.](../../../../assets/screenshots/user/screens/workspaces/add-update-dialog.png)

The *Add / Update Workspace* dialog has **Workspace Name**, **Workspace URI** (the repository),
**Workspace Branch**, **Feature Branch** and **Description**. All but the description are required.
The feature branch must differ from the workspace branch (since release 4.1.27).
The name and the branch cannot be changed on the active workspace. **Add / Update** registers the
workspace and, when its folder does not exist yet, checks the branch out from the repository.

![The Export Client Configuration dialog, with jets_ws and client CI chosen.](../../../../assets/screenshots/user/screens/workspaces/export-client-config-dialog.png)

## Actions on the second row

| Button | What it does |
|---|---|
| **Compile Workspace** | Compiles the selected workspace: the rules into `workspace.db`, the lookups into `lookup.db`, with the user flows and table documents checked. The status shows `in progress` until it finishes; **Refresh** to see it change. Only the active workspace can be compiled. |
| **Rules Unit Tests** | Opens the [Rules Unit Tests](/docs/user/screens/flows/rules-unit-tests/) flow for the selected workspace. |
| **Commit & Push Workspace** | Opens a dialog asking for a **Commit Message**, then commits the workspace's changes, the saved overrides included, to its branch and pushes them. A file deleted in the IDE is deleted from the branch (since release 4.1.26; until then the commit pushed it emptied). Once pushed, the overrides are cleared, since the repository now holds them. **A saved change to a file JetStore installs is left out** and stays an override of this installation, and the commit's log names it: JetStore replaces such a file on every build and the build refuses an edited copy in the repository. **It is refused when the workspace is on its workspace branch** rather than on a feature branch, and nothing is committed: set a feature branch with *Add/Update* first (since release 4.1.27; until then the commit went to the workspace branch, the one the installation builds from). |
| **Push Only** | Pushes commits already made, without compiling. Changes no commit carries, the overrides included, are not sent; the log says so. Refused, like the commit, on the workspace branch (since release 4.1.27). |
| **Pull Workspace** | Opens the [Pull Workspace Changes](/docs/user/screens/flows/pull-workspace-changes/) flow. A workspace registered without a repository opens it too, with the URI empty. |
| **Git Status** | Opens a dialog that runs `git status` in the installation's copy of the workspace. |
| **Git Command** | Opens a dialog that runs the git commands you type, one per line, in the installation's copy of the workspace. |
| **View Last Log** | Shows the output of the last git operation on the workspace. |
| **Refresh** | Reads the table again. |

Committing and pushing use the identity and token of your [Git Profile](/docs/user/screens/git-profile/).
The result of each git operation is kept as the workspace's last log.

![The Commit and Push dialog for jets_ws, with the default commit message.](../../../../assets/screenshots/user/screens/workspaces/commit-dialog.png)

![The Git Command dialog for jets_ws, with an empty box for the commands.](../../../../assets/screenshots/user/screens/workspaces/git-command-dialog.png)

## Capabilities

Every button that writes, and every dialog's confirming button, needs `workspace_ide`, as does the
screen itself. An installation without access to a git repository still offers the git buttons; they
record a notice in the last log instead of running git, and an override stays in the database until
it can be committed.

## See also

- [Work on a workspace](/docs/user/how-to/work-on-a-workspace/)
