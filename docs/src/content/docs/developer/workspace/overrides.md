---
title: "Workspace overrides"
description: "Files saved through the Workspace IDE are rows of workspace_changes that outrank the image; how they are removed and why a DELETE is not enough."
kind: explanation
sidebar:
  order: 3
---

## Overrides live in `workspace_changes`, and removing them is not a `DELETE`

**Any file saved through the IDE becomes a row in `jetsapi.workspace_changes`**, synced
onto the container at startup after the workspace is stashed. Each one logs
`*** compilation required due to override of file …` and forces a recompile on every
boot on a new image, except an override of a page of the workspace guide under `docs/`, of the
workspace's root `README.md` (since 2026-11-14) and of a runbook or its SQL under `runbooks/` (since
release 4.1.25), which nothing compiles or archives (`overrideRequiresCompile`,
`jets/workspace/compile_workspace_utils.go`). The other directories stay in: `pipes_config/`,
`provenance/` and `reports/` are archived by the compile into `workspace.tgz` or `reports.tgz`, and
`user_flows/` and `table_configs/` are checked by it. **They persist across deployments and outrank the image**, so a pipeline can be
running a version that is in neither the image nor the repository — we found a
`patient_profile.pc.json` override five weeks old on a freshly deployed container.

**The table holds two different things and only one of them is an override.** Four rows
per workspace — `workspace.db`, `lookup.db`, `workspace.tgz`, `reports.tgz` — are the
**compiled workspace itself**, rewritten by every compile and distributed to the nodes
from here. The rest are source-file overrides. A sweep that does not distinguish them
removes the distribution.

**`DeleteFileChange` does three things and `DELETE` does one.** It **restores the file
from the stash**, then removes the row, except for `.db` and `.tgz`: those skip the
restore, and a `.tgz` has its destination removed so the container takes it from the
image cache instead. A manual `DELETE` leaves the overridden file on disk and the
container serving it.

**The row goes only once the file is restored.** When the stash holds no copy of the file
(a file added on the installation after the stash was taken, or a workspace never stashed)
or the copy fails, `DeleteFileChange` returns an error naming the file
(`ErrNoStashCopy`), keeps the row and leaves the file as it is, and the Workspace Changes
screen shows the message. `DeleteAllFileChanges` with `restaureFromStash` likewise restores
the whole workspace first and keeps every row when that fails. Before this, both deleted
the rows first and only logged a failed restore, so the file kept the edit, the row that
recorded it was gone, and the screen reported success. The restore writes a temporary file
beside the target and renames it into place, so a failed copy does not leave half a file.

**The row records who saved the change.** `SaveContent` takes the signed-in user's email
from the request's token (`VerifyUserPermission`), for a file saved or deleted in the IDE
and for a client configuration saved to the workspace; a change no user made is recorded as
`system`.

**A file added in the IDE is an override from the start.** The IDE's *New file*, *Upload files* and
*Upload folder* post `add_workspace_files` (`AddWorkspaceFiles`,
`jets/datatable/workspace_add_files.go`), and the compiled views' *Add File* posts
`add_workspace_file`, which goes the same way. Each file is checked by `checkWorkspaceFileIn`, the
save's checks, against the workspace with the request's other files in place, and written by
`SaveContent`, which makes a folder the file is the first in; the start makes it the same way when it
applies the row (`SyncWorkspaceFiles`). The request is all or nothing on the checks, a file that is
there is replaced only when its row says `replace`, and only a path the IDE's tree would list
(`wsfile.ListedInIde`) can be added. `check_workspace_files` answers what an add would do and writes
nothing; the IDE shows that before an upload. Since the stash is taken at the start before the rows are
applied, it has no copy of an added file, and its revert deletes it (`addedSinceStash`, below), then
removes its folders, innermost first, while each is empty and absent from the stash
(`removeAddedFolders`), so a runbook's new `runbooks/<name>/` goes with its last file. Until
2026-11-22 *Add File* created an empty file on disk and recorded nothing, so the next start of an
installation lost it, and it emptied a file of the same name.

**A file deleted in the IDE is a row whose `status` is `deleted`, since release 4.1.26**
(`wsfile.DeleteContent`, `jets/datatable/wsfile/delete_file.go`). The `delete_workspace_files` action
checks every row first, a name with no file included, then for each file removes it from disk and
only then records it. A file added since the stash was taken has its row deleted instead, as its
revert would, so nothing is left to apply. Any other file's row is written with
`status = 'deleted'` (`wsfile.DeletedStatus`) and, as its data, the file's content just before the
delete. Each start, and the sync before a compile, a commit or after a pull, **removes** the file
named by such a row rather than writing it (`SyncWorkspaceFiles`, `wsfile.IsDeletion`), and requires
a compile as an override of the file would. So a commit stages the deletion (`git add -A`), a revert
restores the stash's copy, and a save of the file clears the status (`WriteObject` writes the save's
empty status). A failure to record the delete puts the file back.

| | until release 4.1.26 | since |
|---|---|---|
| the row | the file emptied (`SaveContent` with no content), written before the file was removed | `status = 'deleted'`, data the file's last content, written after it is removed |
| the next start | writes the file back, empty | removes the file |
| a commit | pushes the file emptied | deletes it from the branch |
| a name with no file | answered success, recorded an empty override, and the next start made the file | refused before anything is deleted |

**The row's content is there for an image from before release 4.1.26**, which writes every row's data
at its start and knows nothing of the status: on such an image the file comes back as it was before
the delete, not empty, so the delete is undone and nothing is lost; an image of release 4.1.25
still lists the row as *deleted*, in its *Change Status* column. Its start also leaves the status alone, except on a JetStore-owned
asset, where its `CheckOverrideBases` overwrites it with an asset status and the row becomes an
ordinary override of the file's last content. The current `CheckOverrideBases` leaves a deletion
alone. `workspace_changes.status` has always been in the table, so nothing changes in the schema.

**An override of a JetStore-owned asset says when JetStore changes the asset under it, since
release 4.1.25** (`jets/datatable/wsfile/override_base.go`). An owned asset is a file directly in an
asset group's directory (`data_model/`, `pipes_config/`, `user_flows/`, `table_configs/`) that the
directory's `jets_assets_manifest.json` records (`workspace_assets.InstalledHash`). A save of one
(`SaveContent`) records the manifest's hash of it, the version the override was made on, in
`jetsapi.workspace_override_base`, keyed by the override's `workspace_changes` key. Each start
(`checkWorkspaceVersion`, `CheckOverrideBases`) compares that base with the hash installed now and
writes the result to the override's `workspace_changes.status`, a column nothing wrote before, which
the Workspace Changes list shows as *Change Status*:

| status | meaning |
|---|---|
| `overrides JetStore asset` | the installed asset is the one the override was made on |
| `JetStore asset updated since override` | JetStore changed the asset since; the start logs a `*** WARNING` naming the file and the two hashes |
| `overrides JetStore asset, base unknown` | saved before release 4.1.25, or with no base table; the start lists these in one log line |

**The base is the override's, not the file's.** A re-save of the same override keeps its base, so an
unrelated edit does not clear the warning; a revert deletes the row, and a new override of the file
gets a new key and the version installed then. A base whose override is gone is deleted at the next
start. `workspace_changes` keeps its schema (update_db does not touch it), so the base has its own
table; on a database without it a save records nothing and a start flags nothing.

**`DeleteAllFileChanges` takes two flags and the two call sites set them oppositely**,
which is the clearest statement of what each is for:

| caller | `restaureFromStash` | `keepWorkspaceAndLookupDb` |
|---|---|---|
| after a git commit or push | `false` | **`true`** — keep the compiled artefacts, and after a commit the overrides of JetStore-owned assets it left out (`keepFiles`, since release 4.1.25) |
| the `delete_all_workspace_changes` action | **`true`** | `false` — clear everything |

**The doc comments on the `DeleteWorkspaceChanges` and `DeleteAllWorkspaceChanges`
handlers claim they delete "the associated large object". They do not** — there is no
`lo_unlink` in the path, and the rows we examined all carried `oid = 0`. Either the comment
is stale or the unlink is missing; until that is settled, do not rely on the comment when
reasoning about cleanup.

### The screen for it

The **Workspace Changes** list of the Workspace IDE (`WorkspaceChanges.tsx`, shown when no file is
open) lists the overrides and offers *Delete/Revert Changes* and *Delete/Revert ALL Changes*, the
`delete_workspace_changes` and `delete_all_workspace_changes` actions of
`jetsclient_ide/src/screens/documents/workspaceHome.ua.json`. A revert restores the file from the
stash taken at start-up, and deletes the override only once the file is restored. **A file added
since the stash was taken is deleted** (`addedSinceStash`, `jets/datatable/wsfile/delete_changes.go`):
the workspace has a stash, the stash has no copy, and the name is not one the stash leaves out on
purpose (`.git`, `.github`, `.gitignore`, `lookup.db`, `workspace.db`). The confirmation before each
revert says so. Any other file the stash does not hold is refused with a message, and its override
is kept.

**In dev mode the apiserver takes the stash afresh at every start, since release 4.1.25**
(`wsfile.RefreshStash`): it clears `$WORKSPACES_HOME/ws:stash/<workspace>/` and copies the workspace
again. On the stack each start is a new container, so `StashFiles` alone gives a fresh stash; a
workstation keeps `WORKSPACES_HOME`, and a stash kept from an earlier start would bring back that
start's file. Until then dev mode took no stash and every revert was refused. **On a workstation a
revert returns the file to its state when the apiserver started**: the tree is the developer's own
checkout and a dev start applies no override, so an edit saved before the start is in the stash and
stays in the file, while the revert deletes its row. Take it back with git. The stash leaves out
`.git`, `.github`, `.gitignore`, `lookup.db` and `workspace.db` rather than copying and deleting them.
Where `WORKSPACES_HOME` is inside a repository, ignore `ws:stash/` there.

*Delete/Revert ALL Changes* keeps the compiled assets (`wsfile.CompiledAssets`: `workspace.db`, `lookup.db`, `workspace.tgz`, `reports.tgz`),
their rows and their files; until November 2026 it deleted their rows and put the start-up `.tgz` files
back over the compiled ones.
