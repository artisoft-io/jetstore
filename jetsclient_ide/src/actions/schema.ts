/**
 * The action grammar.
 *
 * A flow's actions, authored as data in a `.ua.json` document beside its
 * `.uf.json`. Authored in Zod and emitting draft 2020-12 JSON Schema, for the
 * same reasons as the flow schema — and under the same constraint: **only constructs that
 * emit.** A rule written with `.refine()` would hold in the browser and be
 * silently absent in Go.
 *
 * ## Fourteen primitives become thirteen steps and nine value forms
 *
 * The action-grammar sizing counts fourteen primitives across the 58 action
 * arms. That is not the same as fourteen steps, and the difference is not a
 * discrepancy: three of the fourteen — `unpack`, `unpackToList`, `toPgArray` —
 * are *conversions of a value*, not things an action does, and `concat` is a
 * fourth. They become `Value` forms below, where they can appear anywhere a value
 * can, rather than steps that only make sense next to a `set`.
 *
 * `notify` likewise covers what the Dart spreads over a spinner, a snackbar and
 * an alert dialog.
 *
 * ## Why a separate document rather than fields on the flow
 *
 * 27 distinct `stateAction` names and 18 table
 * action keys reference a vocabulary that is mostly shared — `unpack`-then-post
 * appears sixteen times — and the same action is reachable both from a state and
 * from a table's action bar. A map of named actions per flow lets one entry serve
 * both; inlining bodies into the flow document would duplicate them.
 */

import { z } from "zod";

import { ConditionSchema, toJSONSchemaInlineRoot } from "../userflow/schema";

/** Same identifier rule as the flow schema, and for the same reasons. */
export const Identifier = z
  .string()
  .min(1)
  .regex(/^[A-Za-z0-9_.-]+$/, "must be a bare identifier")
  .meta({ description: "A key naming a form-state entry, action, state or table" });

/**
 * A value an action can produce, in nine forms.
 *
 * `fromKey` is `unpack` — a scalar, or the first element of a selection array
 * (`delegate_helpers.dart:10`); it is the single most common operation in the
 * corpus at 123 sites, so it gets the shortest spelling.
 *
 * `fromKeyList` is `unpackToList`, which also decodes a Postgres `{a,b}` literal
 * (`:28`); `pgArrayFromKey` is the same conversion outwards (`:247`).
 *
 * `fromKeyAtIndex` is meaningful **only inside a fan-out** and the interpreter
 * rejects it elsewhere. That is a rule the schema cannot state — it is about
 * context, not shape — and it is listed in `interpret.ts` among the three the
 * schema leaves to run time.
 *
 * `template` is `concat`: `{key}` references are substituted with `unpack`ed
 * values. It covers both the string-building sites, including
 * `pcSetProcessInputRegistryKey`, which concatenates four keys with no separator.
 */
export const ValueSchema = z
  .union([
    z.strictObject({ literal: z.string() }),
    z.strictObject({ fromKey: Identifier }),
    z.strictObject({ fromKeyList: Identifier }),
    z.strictObject({ pgArrayFromKey: Identifier }),
    /**
     * `unpackToList(x)?.join(',')` — a selection as a bare comma-separated list.
     *
     *
     * **Not `pgArrayFromKey` with the braces left off, and the difference is a
     * server-side type assertion.** `makePgArray` produces `{a,b}` and returns
     * `'{}'` for a missing key; this produces `a,b` and returns **null**, because
     * the Dart's `?.` propagates and the null is what the server reads as *load
     * them all*: `loadWorkspaceConfigAction` branches on
     * `Data[0]["updateDbClients"] != nil` and then does `clients.(string)`
     * (`jets/datatable/workspace_helper_functions.go`, `loadWorkspaceConfigAction`).
     * A `{}` there would be one client literally named `{}`; a `[]string` would
     * panic the goroutine.
     *
     * **Two sites in the Dart, both in the workspace pull flows, and three in the
     * documents** — `updateDbClients`, written once in `loadConfigInternal` and
     * once in `wpPullWorkspaceOkUF` (`workspace_pull/form_action_delegates.dart:44`,
     * `:103`); `loadConfigInternal` is a helper two arms call, and the document
     * grammar has no helper, so `wpLoadConfigOkUF` and `wpLoadAllClientConfigUF`
     * each spell it out. That is a weaker
     * justification than `require` or `rows: "everyGroup"` had, and it is stated
     * rather than dressed up: this form is *required*, not convenient. Without it
     * the two flows post no `updateDbClients` at all and the server loads every
     * client's configuration where the user asked for three.
     */
    z.strictObject({ csvFromKey: Identifier }),
    z.strictObject({ fromKeyAtIndex: Identifier }),
    z.strictObject({ template: z.string().min(1) }),
    z.strictObject({ userEmail: z.literal(true) }),
    // `"${DateTime.now().millisecondsSinceEpoch}"`, plus the row index inside a
    // fan-out — which is how `load_files` gives each row a distinct session id.
    z.strictObject({ nowMillis: z.literal(true) }),
  ])
  .meta({ id: "Value", description: "A value read from form state, the session, or a literal" });

/**
 * What goes in a request's `data` array.
 *
 * **`wholeState` is the common case and that surprised the sizing.** Eight of the
 * sixteen posts send the form state object itself as the row, after normalising
 * some keys in place — `mkStartPipelinePayload`
 * (`start_pipeline/form_action_delegates.dart:44`) does exactly that. A grammar
 * that made the author enumerate every field would be longer than the Dart, so
 * the primitive is *project and normalise*, not *build*.
 *
 * `fanOut` has one site and it is in a proof flow, so it cannot be postponed:
 * `lfLoadFilesUF` (`load_files/form_action_delegates.dart:57`) walks the selected
 * file keys and zips six parallel column arrays into one row each.
 */
export const RowsSchema = z
  .union([
    z.strictObject({ rows: z.literal("none") }),
    z.strictObject({
      rows: z.literal("fields"),
      fields: z.record(Identifier, ValueSchema),
    }),
    z.strictObject({
      rows: z.literal("wholeState"),
      /** Applied to the state copy before it is sent, in this order. */
      normalise: z.array(z.strictObject({ key: Identifier, as: ValueSchema })).optional(),
      omit: z.array(Identifier).optional(),
    }),
    /**
     * One row per validation group.
     *
     * **The Dart spells it `getInternalState()`** (`jets_form_state.dart`), which
     * returns the whole `List<Map<String, dynamic>>` rather than one group's map,
     * and `mapperOk` posts exactly that: a repeating form's rows *are* its groups
     * (`file_mapping/form_action_delegates.dart`, `fileMappingFormActions`).
     * `wholeState` is the same idea for a form with one group and cannot serve
     * this one — it would post the first row and drop the rest silently.
     *
     * **`normalise` is evaluated in the action's group, not in each row's**, and
     * that is the behaviour rather than an oversight. The Dart loops
     * `for (i in groups) { setValue(i, table_name, tableName); setValue(i,
     * user_email, ...) }` before sending — one form-level value copied into every
     * row. Evaluating per row would make `normalise` a way to read the row, which
     * is what the row already is.
     */
    z.strictObject({
      rows: z.literal("everyGroup"),
      normalise: z.array(z.strictObject({ key: Identifier, as: ValueSchema })).optional(),
      omit: z.array(Identifier).optional(),
    }),
    z.strictObject({
      rows: z.literal("fanOut"),
      /** The list-valued key whose length decides how many rows are sent. */
      over: Identifier,
      fields: z.record(Identifier, ValueSchema),
    }),
  ])
  .meta({ id: "Rows", description: "How the request's data array is built" });

/**
 * The endpoints a flow may post to.
 *
 * Narrowed from the four `ServerEPs` declares (`constants.dart:897`) to
 * the two any flow uses. `/purgeData` and `/inferServer` are reachable from
 * compiled screens and are not things an authored document should be able to
 * name.
 */
export const EndpointSchema = z
  .enum(["/dataTable", "/registerFileKey"])
  .meta({ id: "Endpoint" });

/**
 * The server actions an authored flow may invoke. **This is the
 * security boundary rather than a tidy-up.**
 *
 * `/dataTable` dispatches **thirty** action names, including `exec_ddl`,
 * `reset_domain_tables`, `rerun_db_init`, `raw_query_tool`, `delete_workspace_files`
 * and `start_server`. Until this enum existed the grammar's `action` was a bare
 * identifier, so a `.ua.json` could name any of them — and the person authoring
 * it needs only `workspace_ide`.
 *
 * **What that was and was not.** Every one of the 58 insert targets in
 * `jets/datatable/sql_stmts.go` is gated, by a capability or by `AdminOnly`, and
 * the request carries the *running* user's token — so a hostile document could
 * not do anything the user running it could not already do. The exposure was
 * that it could do it **without them meaning to**: a button labelled "Next" that
 * posts `reset_domain_tables` is a confused-deputy problem, not an escalation.
 *
 * **Why an enum in the schema rather than a check in Go.** The schema is already
 * emitted, already committed under `jets/userflow/schema/`, and already enforced
 * on the save path by the save-time validator. An allowlist expressed here is
 * enforced server-side for free, is visible to the author in the same place
 * everything else about the document is, and is probed by the negative suite
 * like any other constraint. A second mechanism would have been a second thing
 * to keep in step.
 *
 * **Adding to this list is a code change and a redeploy, deliberately.** That is
 * the cost of an allowlist and the reason it is worth having.
 */
export const ServerActionSchema = z
  .enum([
    // Writes, each gated by capability in `sql_stmts.go`.
    "insert_rows",
    "workspace_insert_rows",
    // Operational actions the flows use.
    "drop_table",
    "sync_file_keys",
    "resubmit_pipeline",
    "put_schema_event_to_s3",
    /**
     * Start the pipeline executions already in `pending` — rows inserted into
     * `pipeline_execution_status` by SQL, which otherwise wait for the next status
     * update or the apiserver's hourly sweep. The Pipeline Status table's *Check
     * Pending* button, 2026-11-05.
     *
     * Gated by `run_pipelines` in its arm of `DoDataTableAction`
     * (`jets/apiserver/api_tables.go`), the capability `resubmit_pipeline` asks
     * for, because both end in `StartPendingTasks`. It reads nothing from `data`
     * and takes no `table`.
     */
    "start_pending_tasks",
    /**
     * Export a client's configuration from the database into the workspace.
     * `/workspaces`'s *Export Client Config* dialog.
     *
     * **The first member added by a screen rather than by a flow**, and the
     * reasoning above holds unchanged: it is gated, by `workspace_ide` in
     * `SaveWorkspaceClientConfig` (`jets/datatable/workspace_data_table_action.go`),
     * and the request carries the running user's token — so a hostile document
     * could not do anything the user could not already do. What the allowlist buys
     * is that a button labelled *Next* cannot quietly do it.
     *
     * It resolves no statement out of `sqlInsertStmts`, so it takes no `table`;
     * `wsfile.SaveClientConfig` is the whole of what it reaches.
     */
    "save_workspace_client_config",
    /**
     * Create an empty workspace file, and delete workspace files. For
     * the *Add File* and *Delete* buttons on the Data Model Files and Jets Rules
     * Files tabs.
     *
     * **Two members for one pair of buttons, and the reasoning above holds
     * unchanged.** Both are gated by `workspace_ide` in their own handlers —
     * `AddWorkspaceFile` and `DeleteWorkspaceFile`
     * (`jets/datatable/workspace_data_table_action.go`), each opening with
     * `VerifyUserPermission(&SqlInsertDefinition{Capability: "workspace_ide"})` —
     * so a hostile document could not reach either without the running user
     * already holding the capability. What the allowlist buys is that a button
     * labelled *Next* cannot quietly delete a rule file.
     *
     * **Neither resolves a statement out of `sqlInsertStmts`, so neither takes a
     * `table`**, which is `save_workspace_client_config`'s shape rather than
     * `insert_rows`'. Each reads `source_file_name` off every row of `data` and
     * the workspace off the envelope, and each answers with the recomputed file
     * tree rather than with rows — see `CompiledView.tsx` for why the screen
     * refreshes the tree itself rather than reading that answer.
     */
    "add_workspace_file",
    "delete_workspace_files",
    /**
     * Revert the selected workspace changes, and revert all of them. The
     * workspace home screen's two buttons, ported from `FormKeys.workspaceHome`.
     *
     * **The reasoning above holds unchanged.** Both are gated by `workspace_ide`
     * in their own handlers — `DeleteWorkspaceChanges` and
     * `DeleteAllWorkspaceChanges` (`jets/datatable/workspace_data_table_action.go`),
     * each opening with
     * `VerifyUserPermission(&SqlInsertDefinition{Capability: "workspace_ide"})` —
     * so a hostile document could not reach either without the running user
     * already holding the capability. What the allowlist buys is that a button
     * labelled *Next* cannot quietly discard someone's uncommitted edits.
     *
     * **Neither resolves a statement out of `sqlInsertStmts`, so neither takes a
     * `table`**, which is `save_workspace_client_config`'s shape. The scoped one
     * reads **only `file_name`** off each row of `data` — the Dart also sent
     * `key`, `oid` and `user_email` and the handler reads none of them, so the
     * document sends what is read rather than what was sent. The other reads
     * nothing but the workspace off the envelope.
     *
     * **`oid` in particular is not merely unread but deprecated**: the column
     * carries `deprecated: true` in `jets/jets_schema.json` and every live row
     * held 0 when this was measured on 2026-09-05.
     */
    "delete_workspace_changes",
    "delete_all_workspace_changes",
    /**
     * Preview and queue the deletion of sessions: *Session Registry*'s *Delete*
     * (2026-11-08). Both are gated by
     * `delete_session` in their arms of `DoDataTableAction`
     * (`jets/apiserver/api_tables.go`), take no `table`, and read `session_id`
     * (a string or a list) off each row of `data`.
     *
     * `preview_session_deletion` writes nothing and answers `{rows: [...]}`, the
     * selected sessions and every session reading them through
     * `input_session_id`. `delete_sessions` also reads `expected`, the ids the
     * preview returned (a list, on one row or on each), answers 409 when the set
     * changed, and otherwise queues the set and answers `{queued, waiting}`.
     */
    "preview_session_deletion",
    "delete_sessions",
    /**
     * Preview and run the purge of a client: *Clients & Vendors*' *Purge
     * Client* (2026-12-04), which replaced *Delete Client*. Both are gated by
     * `client_config` and `delete_session` in their arms of
     * `DoDataTableAction`, take no `table`, and read `client` off the rows of
     * `data`.
     *
     * `preview_client_purge` writes nothing and answers `{rows: [plan]}`: the sessions
     * the purge queues, the configuration rows it deletes by table, what blocks
     * it, and the client's init script. `purge_client` also reads `expected`,
     * the session ids the preview listed (possibly none), answers 409 when they
     * changed or something blocks it, and otherwise queues the sessions, deletes
     * the configuration and answers `{queued, sessions, deleted, script}`.
     */
    "preview_client_purge",
    "purge_client",
    /**
     * The same for one org of a client: *Purge Organization* (2026-12-04),
     * which replaced *Delete Organization*. They read `client` and `org` (which
     * may be `""`, an org's name) off the rows of `data`, and answer as the
     * client's two do. Both purges also drop the staging tables of the source
     * configurations they delete, and answer them as `dropped`.
     */
    "preview_org_purge",
    "purge_org",
    /**
     * The same for one source configuration: the source configuration
     * screen's *Purge* (2026-12-04), which replaced its *Delete*. They read
     * `key`, the selected row's `source_config.key`, off the rows of `data`;
     * the plan carries `org` and `object_type`.
     */
    "preview_source_config_purge",
    "purge_source_config",
    /**
     * Copy the selected sessions' runs into new sessions with status `pending`,
     * and start nothing: *Session Registry*'s *Resubmit as Pending* (added
     * 2026-11-12). Gated by `run_pipelines` in its arm of `DoDataTableAction`,
     * as `resubmit_pipeline` is; takes no `table`, and reads `session_id` (a
     * string or a list) off each row of `data`, as `delete_sessions` does.
     * Answers `{resubmitted, sessions, no_run, already_pending, remapped}`;
     * `remapped` lists each run copied with the pipeline configuration that
     * replaced its own, which no longer exists.
     */
    "resubmit_sessions_as_pending",
  ])
  .meta({ id: "ServerAction", description: "A server action an authored flow may invoke" });

/**
 * The insert targets an authored flow may name.
 *
 * `insert_rows` looks its target up in `sqlInsertStmts` — 58 entries, covering
 * users, roles, workspaces and the domain tables. A flow needs eleven of them.
 * The `delete/` prefixed entries are deletes; they are here because the flows
 * genuinely delete pipeline configs, and each is gated by `client_config`
 * server-side. Clients, orgs and source configs are no longer deleted here:
 * `delete/client`, `delete/org` and `delete/source_config` were removed on
 * 2026-12-04, when the purges (`purge_client`, `purge_org`,
 * `purge_source_config`) replaced them.
 *
 * **Three arrived with the pipeline configuration flow and each is an *update* target the list had no
 * counterpart for.** `pipelineConfigUF` is the first migrated flow whose save arm
 * branches: `pcSavePipelineConfigUF` posts to `pipeline_config` when nothing is
 * selected and to `update/pipeline_config` when a row is
 * (`pipeline_config/form_action_delegates.dart`, `pcSavePipelineConfigUF`), and
 * `addProcessInputOk` does the same over `process_input` /
 * `update2/process_input` (`file_mapping/form_action_helpers.dart`,
 * `addProcessInput`). The list held the *insert* half of both pairs and neither
 * update, which is what a list assembled from the arms transcribed so far looks
 * like. All three are gated by `client_config` in `jets/datatable/sql_stmts.go`,
 * the same capability the buttons that reach them already declare.
 */
export const InsertTargetSchema = z
  .enum([
    "client_registry",
    "client_org_registry",
    /**
     * The global configuration of a client and of a client organization, the
     * schema provider every pipeline run of its files starts from
     * (`jets/compute_pipes/global_config.go`): `clientRegistryUF`'s second step
     * and its vendor table's *Global Configuration* dialog. Each updates its own
     * registry row, after the server checks the value
     * (`normaliseGlobalConfig`, `jets/datatable/global_config.go`), and is gated
     * by `client_config`. The workspace's, `update/workspace_global_config`, is
     * posted by the shell's *Global Configuration* dialog, which is no flow, so
     * it is not here.
     */
    "update/client_global_config",
    "update/org_global_config",
    "pipeline_config",
    "update/pipeline_config",
    "delete/pipeline_config",
    "process_input",
    "update2/process_input",
    "source_config",
    "update/source_config",
    "pipeline_execution_status",
    "input_loader_status",
    "process_mapping",
    "delete/process_mapping",
    "pull_workspace",
    "load_workspace_config",
    /**
     * The domain key repair (`jets/datatable/input_registry_domain_keys.go`,
     * `RepairInputRegistryDomainKeys`). It writes no row of its own: it brings
     * file registrations into line with their source configuration's domain
     * keys, those of the one `table_name` its row names, or all when it is
     * empty. `sourceConfigUF` and `loadConfigUF` post it from their check pages.
     * Gated by `client_config`, the capability that saves a source configuration.
     */
    "repair/input_registry_domain_keys",
    /**
     * The two `/userAdmin` writes.
     *
     * **These are the only two entries in `sql_stmts.go` carrying
     * `AdminOnly: true`**, and that changes what admitting them costs. Every
     * other member of this enum is gated by a *capability*, which several roles
     * hold; `VerifyUserPermission` refuses these unless `user.IsAdmin()`
     * (`jets/datatable/data_table_action.go`, `VerifyUserPermission`), and
     * `IsAdmin` is `u.Email == AdminEmail` (`jets/user/user.go`, `IsAdmin`) — one
     * account. So an authored document naming one of these gains its author
     * nothing at all unless the author *is* that account, which is a stronger
     * statement than the one the eight `/workspaces` entries above can make.
     *
     * `Capability: "none"` beside `AdminOnly` is not a hole: `HasCapability`
     * answers true for the admin account whatever it is asked, so the string is a
     * sentinel that clears the *"missing capability on sql statement"*
     * configuration check and nothing more. Both arms are still required.
     *
     * **What the allowlist buys here is the same thing it buys everywhere**: a
     * button labelled *Save* in some other flow cannot quietly delete an account,
     * even for the one user for whom the server would allow it.
     */
    "update/users",
    "delete/users",
    /**
     * The three `/ruleConfig` writes.
     *
     * All three declare `Capability: "client_config"` in
     * `jets/datatable/sql_stmts.go`, which is the same capability the dialog's
     * *Save* button and the table's *Delete* button both name — checked in both
     * directions, since a client that asks for less than the server enforces is a
     * 401 the user cannot explain.
     *
     * `rule_configv2` and `update/rule_configv2` are the insert and update halves
     * of one dialog, which is the pairing `workspace_registry` above already has;
     * the branch is a `when` guard on `key`.
     */
    "rule_configv2",
    "update/rule_configv2",
    "delete/rule_configv2",
    /**
     * The eight `/workspaces` writes, and the first entries added for
     * a screen rather than a flow.
     *
     * **Six of the eight are not tables**, which is worth saying because this
     * enum is called `InsertTarget` and `pull_workspace` above already was one.
     * `WorkspaceInsertRows` looks its argument up in `sqlInsertStmts` and then
     * branches on the *name* to do the work — `commit_workspace` runs a commit and
     * a push, `compile_workspace` compiles, `git_command_workspace` runs the git
     * commands the dialog collected (`jets/datatable/workspace_data_table_action.go`,
     * `WorkspaceInsertRows`). The row inserted afterwards is a record of what
     * happened, so the name names an operation and the enum is an allowlist of
     * operations.
     *
     * **All eight declare `Capability: "workspace_ide"`** in
     * `jets/datatable/sql_stmts.go`, and `VerifyUserPermission` refuses without
     * it. That is the same capability the `/workspaces` route itself is gated on
     * and the same one every OK button in the seven dialogs declares — checked in
     * both directions rather than assumed, because a client that asks for less
     * than the server enforces is a 401 the user cannot explain and a client that
     * asks for more is a button nobody can press.
     *
     * `workspace_registry` and `update/workspace_registry` are the insert and
     * update halves of one dialog, which is the pairing already met with
     * `pipeline_config`; the branch is a `when` guard on `key` in
     * `screens/documents/workspaceRegistry.ua.json`.
     */
    "workspace_registry",
    "update/workspace_registry",
    "commit_workspace",
    "push_only_workspace",
    "compile_workspace",
    "delete_workspace",
    "git_command_workspace",
    "git_status_workspace",
    /**
     * Start rules unit tests. Added
     * 2026-10-11: `rulesUnitTestUF`'s *Start Test(s)* posts the selected test
     * cases with `rows: "fanOut"`, one row per test.
     *
     * **An operation, like the six `/workspaces` names above, and reached the same
     * way**: `workspace_insert_rows`, which is already a member of
     * `ServerActionSchema`, so that list does not change. Its statement in
     * `sqlInsertStmts` declares `Capability: "workspace_ide"`
     * — the capability the *Rules Unit Tests* button declares and every other
     * `/workspaces` write requires — and its pre-hook refuses a workspace other
     * than the active one and inserts each test as `queued`.
     *
     * **A new enum member, not a new union variant**: nothing in `src/userflow/`
     * switches over the targets, so no reader breaks.
     */
    "rules_unit_test",
  ])
  .meta({ id: "InsertTarget", description: "A table an authored flow may write to" });

/**
 * One step. Thirteen kinds, discriminated by `do`, and every
 * one of them may carry the `when` guard.
 *
 * `post`'s `spinner` defaults to **false**, which is measured rather than
 * assumed: only 6 of the 16 posts inside action arms show one. The other spinner
 * sites are in helper functions the grammar does not reproduce.
 *
 * `escape` is the way out, and the count is the useful part: four arms of 58 need
 * it. A fifth appearing is expected; a fiftieth would mean the grammar is
 * wrong.
 */
/**
 * A guard every step may carry.
 *
 * **The grammar declined a general conditional once, on `require`, and this is
 * the narrower thing that declining bought.** That note says sixteen arms open
 * with `if (x == null) return "<message>";` and that a grammar growing `if` to
 * serve them "would be able to express far more than the corpus does" — which is
 * still true, and is why the guard is a *predicate over form state* rather than
 * an expression language. It is `ConditionSchema`, the same object a flow's
 * `choices` already carry, imported rather than restated: the port gains no new
 * comparison vocabulary, no new operators, and nothing the flow engine cannot
 * already evaluate (`userflow/engine.ts`, `evaluateCondition`).
 *
 * **Measured, because "justified beyond this flow" is a claim.** The workspace pull flow needs one:
 * `wpPullWorkspaceConfirmUF` drops a client selection the chosen actions no
 * longer use (`workspace_pull/form_action_delegates.dart:27`). The arm that needs
 * it most is not this one — `scSelectSourceConfigUF`
 * (`configure_files/form_action_delegates.dart:164`–`:225`) is six conditional
 * `set`s in a row, and the coverage pass transcribed the whole arm as the
 * `loadSourceConfigWithFileTypeInference` escape. Whether that escape survives
 * is the source-config flow's finding to make, not a promise here; the rule is that the
 * count is an upper bound.
 *
 * **A guarded step that does not run is not a failure**: the action continues at
 * the next step, which is what an `if` around a mutation means. A step that wants
 * to *stop* says `fail` or `require`.
 */
const guard = { when: ConditionSchema.optional() };

const stepUnion = [
  z.strictObject({ do: z.literal("validate"), ...guard }),
  /**
   * Stop with a message unless every named key holds a value.
   *
   * **A guard, which the grammar had none of, and it is not a one-off.** Sixteen
   * arms across the delegates open with `if (x == null) return "<message>";` —
   * `config_delegates.dart` four times, `process_errors_delegates.dart` five,
   * `pipeline_config/form_action_delegates.dart` five, and
   * `file_mapping/form_action_delegates.dart` once, which is the site the file mapping flow needs:
   * `mapperOk` refuses to save when `table_name` is unset, because the rows it is
   * about to post are keyed by it.
   *
   * It is deliberately *not* a general conditional. Every one of the sixteen is
   * the same shape — a key is missing, so stop and say so — and a grammar that
   * grew `if` to serve them would be able to express far more than the corpus
   * does.
   */
  z.strictObject({
    do: z.literal("require"),
    keys: z.array(Identifier).min(1),
    message: z.string().min(1),
    ...guard,
  }),
  /**
   * A modal question; Cancel stops the action without failing it.
   *
   * **`detailFromKey` is the one computed part a confirmation may carry**, added
   * for the Session Registry's *Delete* (2026-11-08).
   * `message` stays static and authored; the detail is a form-state key whose
   * text an earlier step wrote — there, the escape `previewSessionDeletion`,
   * which lists the sessions the deletion will reach — and the dialog shows it
   * under the message with its line breaks. A key that holds nothing shows no
   * detail. It is a key rather than a template so that what is shown is what the
   * step before it computed, not a second rendering of it.
   */
  z.strictObject({
    do: z.literal("confirm"),
    message: z.string().min(1),
    detailFromKey: Identifier.optional(),
    ...guard,
  }),
  z.strictObject({ do: z.literal("set"), key: Identifier, value: ValueSchema, ...guard }),
  z.strictObject({ do: z.literal("remove"), keys: z.array(Identifier).min(1), ...guard }),
  z.strictObject({ do: z.literal("clearSelection"), key: Identifier, ...guard }),
  z.strictObject({ do: z.literal("appendUnique"), listKey: Identifier, value: ValueSchema, ...guard }),
  z.strictObject({ do: z.literal("removeFrom"), listKey: Identifier, value: ValueSchema, ...guard }),
  z.strictObject({
    do: z.literal("post"),
    endpoint: EndpointSchema,
    /** The server-side action name. Constrained — see `ServerActionSchema`. */
    action: ServerActionSchema,
    /** Becomes `fromClauses: [{table}]`. Absent for actions that name no table. */
    table: InsertTargetSchema.optional(),
    /** Top-level extras beside `data`, e.g. `workspaceName`. Values, not literals. */
    extras: z.record(Identifier, ValueSchema).optional(),
    /**
     * Which of the Dart's two POST helpers this is. Added by the coverage pass:
     * the grammar modelled `postSimpleAction` only, and `postInsertRows`
     * (`delegate_helpers.dart:63`) is a different behaviour, not a flag on the
     * same one — on success it pops the screen with a dirty-table result, and on
     * failure it records the message into form state under `serverError` and
     * pops anyway. Two arms use it.
     */
    transport: z.enum(["simple", "insertRows"]).optional(),
    spinner: z.boolean().optional(),
    /** Message shown on HTTP 409, which the Dart special-cases at four sites. */
    onConflict: z.string().min(1).optional(),
    /**
     * `false`: a 200 does not refresh the tables on screen. A refresh clears
     * their selection, and a write that changes no row they show has no reason
     * to — *Resubmit as Pending* on the Session Registry, whose sessions are
     * often the next to delete (2026-11-12). Absent: refresh.
     */
    refresh: z.boolean().optional(),
    data: RowsSchema,
    ...guard,
  }),
  /**
   * Read rows from the server into form state.
   *
   * **The sizing said this primitive had no sites and that was wrong**.
   * It grepped `queryJetsDataModel` across the delegate and helper files and
   * found none; `pcAddPipelineConfigUF` reaches it through
   * `getProcessInputRdfTypes` (`modules/actions/utils/get_process_info.dart:8`),
   * a directory the grep did not cover.
   *
   * **`name` is a registered query, not SQL.** The Dart builds a `raw_query`
   * with a SQL string inline, and carrying that into an authored document would
   * hand the allowlist a much worse problem than the one it already has — a config that
   * names a table is user-authored server instruction, and a config carrying SQL
   * is worse. So the document names a query the build registers, which is the
   * same shape `dropdownItemsQueries` needs.
   *
   * `into` maps result columns onto form-state keys. One row is read: every use
   * in the corpus takes the first row and the Dart's helper returns a map.
   */
  z.strictObject({
    do: z.literal("query"),
    name: Identifier,
    into: z.record(Identifier, Identifier),
    ...guard,
  }),
  z.strictObject({ do: z.literal("goToState"), state: Identifier, ...guard }),
  z.strictObject({ do: z.literal("close"), ...guard }),
  z.strictObject({
    do: z.literal("notify"),
    level: z.enum(["info", "error"]),
    message: z.string().min(1),
    ...guard,
  }),
  z.strictObject({ do: z.literal("fail"), message: z.string().min(1), ...guard }),
  z.strictObject({ do: z.literal("escape"), name: Identifier, ...guard }),
] as const;

export const StepSchema = z
  .union(stepUnion)
  .meta({ id: "Step", description: "One step of an action" });

export const ActionSchema = z
  .strictObject({
    description: z.string().min(1),
    steps: z.array(StepSchema).min(1),
  })
  .meta({ id: "Action", description: "A named action: a description and its steps" });

export const ActionDocumentSchema = z
  .strictObject({
    schemaVersion: z.literal(1),
    /** Resolved through the escape registry's `initializers`. */
    formStateInitializer: Identifier.optional(),
    actions: z.record(Identifier, ActionSchema),
  })
  .meta({
    id: "ActionDocument",
    title: "JetStore UserFlow action document",
    description: "The named actions of one user flow, authored as data",
  });

export type Value = z.infer<typeof ValueSchema>;
export type Rows = z.infer<typeof RowsSchema>;
export type Step = z.infer<typeof StepSchema>;
export type Action = z.infer<typeof ActionSchema>;
export type ActionDocument = z.infer<typeof ActionDocumentSchema>;

/** Draft 2020-12, which is what `santhosh-tekuri/jsonschema/v6` reads. */
export function emitJsonSchema(): unknown {
  return toJSONSchemaInlineRoot(ActionDocumentSchema);
}
