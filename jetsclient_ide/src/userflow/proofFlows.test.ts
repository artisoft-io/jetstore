/**
 * The flows that run from documents, driven end to end.
 *
 * **This is the test the whole phase was built to make possible.** Everything
 * before it checked one piece against the Dart: the query builder's payload, the
 * table's paging, the schema's shape, the grammar's steps. This drives a flow
 * the way a user does — press Next, watch the graph move, press Save, watch the
 * request go — with nothing compiled in but the widgets.
 *
 * The flow, its actions and its forms are all read from the documents.
 *
 * **It was widened from "the two proof flows" to "the flows that run".** The
 * harness below is the flow runner minus a DOM, so a migrated flow belongs here
 * whether or not it is one of the original two — and `loadConfigUF` and
 * `workspacePullUF` are the pair that share a delegate file, which is the thing
 * the re-partition has to get right and which no single-flow test can see.
 * `mapFileUF` is the exception and stays in `FlowRunner.test.tsx`: its form
 * repeats, so it needs the screen that sizes the groups.
 */

import { describe, expect, it } from "vitest";

import { emptyRegistry, type EscapeRegistry } from "../actions/escapes";
import {
  currentDataRegistryFilters,
  currentHomeFilters,
  homeFiltersFormValidator,
  resetHomeFilters,
  savedHomeFilterState,
  seedFromHomeFilters,
  setIdFilter,
  updateHomeFilters,
} from "../actions/homeFilters";
import { resubmitPipeline } from "../actions/pipelineResubmit";
import { downloadMapping, loadRawRows } from "../actions/fileMapping";
import {
  readXlsxSheetOption,
  saveSourceConfigForFileType,
  sourceConfigFormValidator,
} from "../actions/sourceConfig";
import { runAction, type ActionHost } from "../actions/interpret";
import { previewClientPurge, previewOrgPurge, previewSourceConfigPurge } from "../actions/clientPurge";
import type { JetsRow } from "../datatable/types";
import { ActionDocumentSchema, type ActionDocument } from "../actions/schema";
import clientRegistryActionsDoc from "../../../jets/workspace_assets/user_flows/clientRegistryUF.ua.json";
import fileMappingActionsDoc from "../../../jets/workspace_assets/user_flows/fileMappingUF.ua.json";
import homeFiltersActionsDoc from "../../../jets/workspace_assets/user_flows/homeFiltersUF.ua.json";
import pipelineConfigActionsDoc from "../../../jets/workspace_assets/user_flows/pipelineConfigUF.ua.json";
import loadConfigActionsDoc from "../../../jets/workspace_assets/user_flows/loadConfigUF.ua.json";
import loadFilesActionsDoc from "../../../jets/workspace_assets/user_flows/loadFilesUF.ua.json";
import sourceConfigActionsDoc from "../../../jets/workspace_assets/user_flows/sourceConfigUF.ua.json";
import startPipelineActionsDoc from "../../../jets/workspace_assets/user_flows/startPipelineUF.ua.json";
import workspacePullActionsDoc from "../../../jets/workspace_assets/user_flows/workspacePullUF.ua.json";
import { FormState } from "../datatable/formState";
import { FormDocumentSchema, type FormDocument } from "./form";
import clientRegistryFormsDoc from "../../../jets/workspace_assets/user_flows/clientRegistryUF.form.json";
import fileMappingFormsDoc from "../../../jets/workspace_assets/user_flows/fileMappingUF.form.json";
import homeFiltersFormsDoc from "../../../jets/workspace_assets/user_flows/homeFiltersUF.form.json";
import pipelineConfigFormsDoc from "../../../jets/workspace_assets/user_flows/pipelineConfigUF.form.json";
import loadConfigFormsDoc from "../../../jets/workspace_assets/user_flows/loadConfigUF.form.json";
import loadFilesFormsDoc from "../../../jets/workspace_assets/user_flows/loadFilesUF.form.json";
import sourceConfigFormsDoc from "../../../jets/workspace_assets/user_flows/sourceConfigUF.form.json";
import startPipelineFormsDoc from "../../../jets/workspace_assets/user_flows/startPipelineUF.form.json";
import workspacePullFormsDoc from "../../../jets/workspace_assets/user_flows/workspacePullUF.form.json";
import { advance, back, evaluateCondition, isStandardAction, startAt, step, FlowError } from "./engine";
import clientRegistryFlowDoc from "../../../jets/workspace_assets/user_flows/clientRegistryUF.uf.json";
import fileMappingFlowDoc from "../../../jets/workspace_assets/user_flows/fileMappingUF.uf.json";
import homeFiltersFlowDoc from "../../../jets/workspace_assets/user_flows/homeFiltersUF.uf.json";
import pipelineConfigFlowDoc from "../../../jets/workspace_assets/user_flows/pipelineConfigUF.uf.json";
import loadConfigFlowDoc from "../../../jets/workspace_assets/user_flows/loadConfigUF.uf.json";
import loadFilesFlowDoc from "../../../jets/workspace_assets/user_flows/loadFilesUF.uf.json";
import sourceConfigFlowDoc from "../../../jets/workspace_assets/user_flows/sourceConfigUF.uf.json";
import startPipelineFlowDoc from "../../../jets/workspace_assets/user_flows/startPipelineUF.uf.json";
import workspacePullFlowDoc from "../../../jets/workspace_assets/user_flows/workspacePullUF.uf.json";
import { UserFlowSchema, type UserFlow } from "./schema";
import { isFormValid, validateForm } from "./validateForm";

const field = { group: 0, key: "t" };

function harness(
  flowDoc: unknown,
  actionsDoc: unknown,
  formsDoc: unknown,
  /**
   * The escapes this run resolves. Defaulted to `emptyRegistry`, which is what
   * every flow before `homeFiltersUF` needed — it is the first whose behaviour
   * is partly in an escape body, so it is the first that has to supply one.
   */
  registry: EscapeRegistry = emptyRegistry,
  /**
   * What a `query` step reads. Defaulted to *no rows*, which is what every flow
   * else needs — `pipelineConfigUF` is the only one with a `query` step at
   * all, so it is the only caller that has to supply one.
   */
  query: ActionHost["query"] = async () => null,
  /**
   * What a `read` answers. Defaulted to *no rows*, which is what every flow
   * before `fileMappingUF` needed — its `downloadMapping` is the first escape
   * of the corpus that reads rows rather than writing them.
   */
  read: ActionHost["read"] = async () => [],
) {
  const flow = UserFlowSchema.parse(flowDoc) as UserFlow;
  const actions = ActionDocumentSchema.parse(actionsDoc) as ActionDocument;
  const forms = FormDocumentSchema.parse(formsDoc) as FormDocument;
  const formState = new FormState();
  const posts: { endpoint: string; body: Record<string, unknown> }[] = [];
  const events: string[] = [];
  const downloads: { fileName: string; content: string }[] = [];

  /**
   * The jump an action asked for, applied after the press as `FlowRunner` applies
   * it (`press`, *An action's `goToState` is applied last*). Added 2026-10-01 for
   * Until then no flow this harness
   * drove *depended* on a jump landing — the two `pc*GotTo*` arms were pressed and
   * their event asserted — and the *+ Add* and *Cancel* arms are jumps that the
   * rest of a walk has to start from.
   */
  let jump: string | null = null;
  const host: ActionHost = {
    validate: () => true,
    confirm: async () => true,
    post: async (r) => {
      posts.push(r);
      return { statusCode: 200 };
    },
    query,
    read,
    download: (fileName, content) => downloads.push({ fileName, content }),
    notify: (level, message) => events.push(`notify:${level}:${message}`),
    setBusy: (b) => events.push(b ? "busy" : "idle"),
    goToState: (s) => {
      events.push(`goToState:${s}`);
      jump = s;
    },
    close: () => events.push("close"),
    userEmail: () => "user@example.com",
    now: () => 1_700_000_000_000,
  };

  let position = startAt(flow);
  const formFor = (key: string) => forms.forms[flow.states[key]!.formConfig]!;

  const press = async (action: string) => {
    const outcome = await pressOnly(action);
    if (jump !== null) {
      position = advance(position, jump);
      jump = null;
    }
    return outcome;
  };

  const pressOnly = async (action: string) => {
    if (!isStandardAction(action)) {
      // A form button naming an entry in the action document. Its *message* is
      // what a caller here asserts on, the same thing `step` returns for a
      // standard button — `runAction` also reports whether it completed, and the
      // engine is the only party that needs to know.
      return (
        await runAction({
          action: actions.actions[action]!,
          host,
          formState,
          field,
          registry,
          flowKey: "test",
        })
      ).message;
    }
    const result = await step(action, {
      flow,
      position,
      formState,
      group: 0,
      runStateAction: (name) =>
        runAction({
          action: actions.actions[name]!,
          host,
          formState,
          field,
          registry,
          flowKey: "test",
        }),
      validate: () => isFormValid(formFor(position.stateKey), formState, 0),
      exit: () => events.push("exit"),
    });
    position = result.position;
    return result.outcome;
  };

  return {
    flow,
    forms,
    formState,
    posts,
    events,
    downloads,
    press,
    formFor,
    at: () => position.stateKey,
    visited: () => position.visited,
  };
}

// **The corpus half of `validateDocumentSet` moved to `shippingFlows.test.ts`**
// (2026-10-01). It was an `it.each` here over
// ten flows named by hand, against fourteen on disk; it now walks the directory,
// so a flow added there is set-checked without anybody listing it.
// `documentSet.test.ts` still carries the cases that make each check fire.

/**
 * **`register_file_key, end to end` stood here until 2026-10-01**, when
 * `registerFileKeyUF` was retired: its
 * one state submitted `put_schema_event_to_s3` with a file key the user typed. The
 * Pipeline Status table's *Put Schema Event* dialog submits it now, with
 * the file key decided by the server, and is tested with the Home screen.
 */
describe("load_files, end to end", () => {
  const setup = () => harness(loadFilesFlowDoc, loadFilesActionsDoc, loadFilesFormsDoc);

  const selectSourceConfig = (h: ReturnType<typeof setup>) => {
    h.formState.setValue(0, "lfSourceConfigTable", ["sc-1"]);
    h.formState.setValue(0, "client", ["CI"]);
    h.formState.setValue(0, "org", ["D1"]);
    h.formState.setValue(0, "object_type", ["hc:Eligibility"]);
    h.formState.setValue(0, "table_name", ["CI_D1_hc:Eligibility"]);
  };

  it("will not advance until a source config is selected", async () => {
    const h = setup();
    expect(h.at()).toBe("select_source_config");
    await h.press("ufNext");
    expect(h.at()).toBe("select_source_config");

    selectSourceConfig(h);
    await h.press("ufNext");
    expect(h.at()).toBe("select_file_keys");
    expect(h.visited()).toEqual(["select_source_config", "select_file_keys"]);
  });

  it("goes back to the first step, and refuses to go further", async () => {
    const h = setup();
    selectSourceConfig(h);
    await h.press("ufNext");
    await h.press("ufPrevious");
    expect(h.at()).toBe("select_source_config");
    await expect(h.press("ufPrevious")).rejects.toThrow(FlowError);
  });

  it("loads the selected files and exits", async () => {
    const h = setup();
    selectSourceConfig(h);
    await h.press("ufNext");
    h.formState.setValue(0, "lfFileKeyStagingTable", ["fk-1", "fk-2"]);
    h.formState.setValue(0, "file_key", ["a.csv", "b.csv"]);
    h.formState.setValue(0, "input_registry.session_id", ["11", "22"]);
    h.formState.setValue(0, "source_period_key", ["101", "202"]);

    await h.press("ufCompleted");

    expect(h.posts).toHaveLength(1);
    const body = h.posts[0]!.body as { action: string; data: Record<string, string>[] };
    expect(body.action).toBe("insert_rows");
    // One row per selected file key — the fan-out, driven by the document.
    expect(body.data.map((r) => r["file_key"])).toEqual(["a.csv", "b.csv"]);
    expect(body.data.map((r) => r["session_id"])).toEqual(["1700000000000", "1700000000001"]);
    expect(body.data[0]!["client"]).toBe("CI");
    expect(h.events).toContain("exit");
  });

  it("cancelling runs no action at all", async () => {
    // `ufCancel` is the one exit that skips the state's action, which is what
    // makes it a cancel rather than a save.
    const h = setup();
    selectSourceConfig(h);
    await h.press("ufNext");
    await h.press("ufCancel");
    expect(h.posts).toHaveLength(0);
    expect(h.events).toContain("exit");
  });
});

describe("the page stack", () => {
  it("unwinds to an already-visited page rather than pushing a duplicate", () => {
    // `sourceConfigUF` reconverges on one state from four different branches;
    // a plain stack would send Previous back through the branch.
    const position = { stateKey: "c", visited: ["a", "b", "c"] };
    expect(advance(position, "b").visited).toEqual(["a", "b"]);
    expect(advance(position, "d").visited).toEqual(["a", "b", "c", "d"]);
  });

  it("refuses to go back from the first page", () => {
    expect(() => back({ stateKey: "a", visited: ["a"] })).toThrow(FlowError);
  });
});

describe("conditions", () => {
  const formState = new FormState();
  formState.setValue(0, "scalar", "csv");
  formState.setValue(0, "one", ["csv"]);
  formState.setValue(0, "many", ["a", "b"]);

  it("unwraps a one-element selection on either side of equals", () => {
    // `user_flow_config.dart:168` — the reason a table's selection compares
    // equal to a literal without the author unwrapping it.
    expect(evaluateCondition({ op: "equals", key: "one", value: "csv" }, formState, 0)).toBe(true);
    expect(evaluateCondition({ op: "equals", key: "scalar", valueFromKey: "one" }, formState, 0)).toBe(true);
  });

  it("is false rather than throwing when either side is missing", () => {
    expect(evaluateCondition({ op: "equals", key: "absent", value: "csv" }, formState, 0)).toBe(false);
    expect(evaluateCondition({ op: "contains", key: "absent", value: "a" }, formState, 0)).toBe(false);
  });

  it("requires a list on the left of contains, and a scalar on the right", () => {
    expect(evaluateCondition({ op: "contains", key: "many", value: "b" }, formState, 0)).toBe(true);
    expect(evaluateCondition({ op: "contains", key: "scalar", value: "csv" }, formState, 0)).toBe(false);
  });

  it("treats an empty string and an empty list alike", () => {
    formState.setValue(0, "blank", "");
    expect(evaluateCondition({ op: "isNullOrEmpty", key: "blank" }, formState, 0)).toBe(true);
    expect(evaluateCondition({ op: "isNullOrEmpty", key: "absent" }, formState, 0)).toBe(true);
    expect(evaluateCondition({ op: "isNullOrEmpty", key: "many" }, formState, 0)).toBe(false);
  });

  it("combines with not, and, or", () => {
    const yes = { op: "equals", key: "scalar", value: "csv" } as const;
    const no = { op: "equals", key: "scalar", value: "xlsx" } as const;
    expect(evaluateCondition({ op: "not", condition: no }, formState, 0)).toBe(true);
    expect(evaluateCondition({ op: "and", conditions: [yes, no] }, formState, 0)).toBe(false);
    expect(evaluateCondition({ op: "or", conditions: [yes, no] }, formState, 0)).toBe(true);
  });
});

/**
 * The two workspace flows, which are one delegate file and two state machines.
 *
 * **The re-partition is what these test, and the payload is what it costs to get
 * wrong.** `updateDbClients` is the key the server branches on — a comma-joined
 * client list means *load these*, its absence means *load them all*
 * (`jets/datatable/workspace_helper_functions.go`, `loadWorkspaceConfigAction`) —
 * and the coverage document promoted verbatim would have posted neither.
 */
describe("load_config, end to end", () => {
  /**
   * `count` is what `domainKeyCheckCount` answers after the load: the number of
   * file registrations whose domain keys are not their source configuration's
   * (2026-12-03). `"0"` closes the flow, as the load always did; anything else
   * goes to `check_domain_keys`.
   */
  const setup = (count = "0") => {
    const queried: string[] = [];
    const h = {
      ...harness(loadConfigFlowDoc, loadConfigActionsDoc, loadConfigFormsDoc, emptyRegistry, async (name) => {
        queried.push(name);
        return { count };
      }),
      queried,
    };
    // The route's parameter, which `FlowRunner` seeds from the query string.
    h.formState.setValue(0, "workspace_name", "jets_ws");
    h.formState.setValue(0, "workspace_uri", "git@github.com:artisoft-io/jets_ws.git");
    return h;
  };

  it("starts on the form that offers the client list", () => {
    const h = setup();
    expect(h.at()).toBe("load_config");
    expect(h.formFor("load_config").rows.flat().map((f) => f.field)).toEqual([
      "text",
      "text",
      "dataTable",
      "spacer",
      "spacer",
      "button",
    ]);
  });

  it("refuses to advance with no client selected", async () => {
    const h = setup();
    const errors = validateForm(h.formFor("load_config"), h.formState, 0);
    expect(errors.map((e) => e.message)).toEqual(["Select Client to load their configuration"]);
    // `stay()` with no message: the engine leaves the errors to the caller's
    // list rather than putting a banner over them (`engine.ts`, `ufNext`).
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("load_config");
    expect(h.posts).toEqual([]);
  });

  it("carries the selection to the confirmation page as its read-only twin", async () => {
    const h = setup();
    h.formState.setValue(0, "wpClientList", ["ACME", "ORG2"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("confirm");
    expect(h.formState.getValue(0, "wpClientListRO")).toEqual(["ACME", "ORG2"]);
  });

  it("posts the selection as a comma-joined updateDbClients", async () => {
    const h = setup();
    h.formState.setValue(0, "wpClientList", ["ACME", "ORG2"]);
    await h.press("ufNext");
    expect(await h.press("wpLoadConfigOkUF")).toBeNull();
    expect(h.posts).toHaveLength(1);
    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["action"]).toBe("workspace_insert_rows");
    expect(body["fromClauses"]).toEqual([{ table: "load_workspace_config" }]);
    expect(body["workspaceName"]).toBe("jets_ws");
    const row = (body["data"] as Record<string, unknown>[])[0]!;
    expect(row["updateDbClients"]).toBe("ACME,ORG2");
    expect(row["user_email"]).toBe("user@example.com");
    expect(row["workspace_name"]).toBe("jets_ws");
    // Nothing to repair: the flow closes, as it did before the check.
    expect(h.queried).toEqual(["domainKeyCheckCount"]);
    expect(h.events).toContain("close");
    expect(h.at()).toBe("confirm");
  });

  it("goes to the domain key check after the load when a registration needs a repair", async () => {
    const h = setup("2");
    h.formState.setValue(0, "wpClientList", ["ACME"]);
    await h.press("ufNext");
    expect(await h.press("wpLoadConfigOkUF")).toBeNull();
    expect(h.events).not.toContain("close");
    expect(h.at()).toBe("check_domain_keys");
    expect(h.flow.states["check_domain_keys"]!.isEnd).toBe(true);
    expect(h.formFor("check_domain_keys").actions.map((a) => a.action)).toEqual([
      "ufCancel",
      "wpRepairDomainKeysUF",
    ]);
    // Repair posts no table name, so every source configuration's files are
    // repaired, and closes.
    expect(await h.press("wpRepairDomainKeysUF")).toBeNull();
    const repair = h.posts[1]!.body;
    expect(repair["action"]).toBe("insert_rows");
    expect(repair["fromClauses"]).toEqual([{ table: "repair/input_registry_domain_keys" }]);
    expect(repair["data"]).toEqual([{ table_name: "" }]);
    expect(h.events).toContain("close");
  });

  it("goes to the domain key check from the inline button too", async () => {
    const h = setup("1");
    expect(await h.press("wpLoadAllClientConfigUF")).toBeNull();
    expect(h.at()).toBe("check_domain_keys");
    expect(h.events).not.toContain("close");
  });

  it("sends updateDbClients as null when the inline button loads them all", async () => {
    const h = setup();
    h.formState.setValue(0, "wpClientList", ["ACME"]);
    // The inline `button` field, dispatched exactly as an action-bar button is.
    const button = h.formFor("load_config").rows.flat().find((f) => f.field === "button")!;
    expect("action" in button && button.action).toBe("wpLoadAllClientConfigUF");
    expect(await h.press("wpLoadAllClientConfigUF")).toBeNull();
    const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    // **Null, not `""` and not `{}`.** The server reads a null here as
    // "-initWorkspaceDb", which is the whole point of the button.
    expect(row["updateDbClients"]).toBeNull();
    expect(row["wpClientList"]).toBeUndefined();
    expect(h.events).toContain("close");
  });

  it("does not offer an advancing button on its end state", () => {
    // *Confirm* ran `ufCompleted` until 2026-12-03, and runs the load itself
    // since, because the load may go on to `check_domain_keys`.
    const h = setup();
    expect(h.flow.states["confirm"]!.isEnd).toBe(true);
    expect(h.formFor("confirm").actions.map((a) => a.action)).toEqual([
      "ufPrevious",
      "ufCancel",
      "wpLoadConfigOkUF",
    ]);
  });
});

describe("pull_workspace, end to end", () => {
  const setup = () => {
    const h = harness(workspacePullFlowDoc, workspacePullActionsDoc, workspacePullFormsDoc);
    for (const [key, value] of [
      ["key", "12"],
      ["workspace_name", "jets_ws"],
      ["workspace_branch", "main"],
      ["feature_branch", "jets_ai"],
      ["workspace_uri", "git@github.com:artisoft-io/jets_ws.git"],
    ] as const) {
      h.formState.setValue(0, key, value);
    }
    return h;
  };

  it("branches to the client list only when the selected-clients option is ticked", async () => {
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadSelectedClientConfgOption"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_clients");
  });

  it("goes straight to the confirmation otherwise", async () => {
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpCompileWorkspaceOption"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("confirm");
  });

  it("drops a client selection the chosen actions no longer use", async () => {
    // The `when` guard, and the reason it had to exist. The user ticks
    // "SELECTED clients", picks two, goes Previous, unticks it, and goes Next:
    // without the guarded `remove` the confirmation page still lists two
    // clients and the post still names them.
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadSelectedClientConfgOption"]);
    await h.press("ufNext");
    h.formState.setValue(0, "wpClientList", ["ACME", "ORG2"]);
    await h.press("ufNext");
    expect(h.formState.getValue(0, "wpClientListRO")).toEqual(["ACME", "ORG2"]);

    await h.press("ufPrevious");
    await h.press("ufPrevious");
    expect(h.at()).toBe("pull_workspace");
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadClientConfgOption"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("confirm");
    expect(h.formState.getValue(0, "wpClientList")).toBeUndefined();
    expect(h.formState.getValue(0, "wpClientListRO")).toBeUndefined();
  });

  it("keeps the selection when the option is still ticked", async () => {
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadSelectedClientConfgOption"]);
    h.formState.setValue(0, "wpClientList", ["ACME"]);
    await h.press("ufNext");
    expect(h.formState.getValue(0, "wpClientList")).toEqual(["ACME"]);
  });

  it("survives an untouched option table, which the Dart does not", async () => {
    // `final l = state[otherWorkspaceActionOptions] as List` is a hard cast, not
    // an assert, so in Flutter this throws — see the register. Here the guard's
    // `contains` is false on a missing key and the step is skipped.
    const h = setup();
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("confirm");
  });

  it("posts the whole state with the workspace extras beside it", async () => {
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadSelectedClientConfgOption"]);
    await h.press("ufNext");
    h.formState.setValue(0, "wpClientList", ["ACME", "ORG2"]);
    await h.press("ufNext");
    expect(await h.press("ufCompleted")).toBeNull();
    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["fromClauses"]).toEqual([{ table: "pull_workspace" }]);
    expect(body["workspaceName"]).toBe("jets_ws");
    expect(body["workspaceBranch"]).toBe("main");
    expect(body["featureBranch"]).toBe("jets_ai");
    const row = (body["data"] as Record<string, unknown>[])[0]!;
    expect(row["key"]).toBe("12");
    expect(row["workspace_uri"]).toBe("git@github.com:artisoft-io/jets_ws.git");
    expect(row["updateDbClients"]).toBe("ACME,ORG2");
    expect(row["otherWorkspaceActionOptions"]).toEqual(["wpLoadSelectedClientConfgOption"]);
    expect(row["wpPullWorkspaceConfirmOptions"]).toEqual(["wpLoadSelectedClientConfgOption"]);
  });

  it("shares wpLoadConfigConfirmUF with load_config and means the same thing", async () => {
    const h = setup();
    h.formState.setValue(0, "otherWorkspaceActionOptions", ["wpLoadSelectedClientConfgOption"]);
    await h.press("ufNext");
    h.formState.setValue(0, "wpClientList", ["ACME"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.formState.getValue(0, "wpClientListRO")).toEqual(["ACME"]);
  });
});

/**
 * The client registry flow, and the first whose *tables* run actions.
 *
 * **The step order is what these are for.** The Dart builds its request body
 * with `jsonEncode` and *then* mutates form state, so `clearSelectedRow` and
 * `state.remove(client)` sit above the `await` and change nothing that is sent
 * (`client_registry/form_action_delegates.dart`, `clientRegistryFormActions`).
 * A step grammar has no "encode now, send later": `clearSelection` writes null,
 * `setValue(…, null)` **deletes the key** (`datatable/formState.ts`, `setValue`),
 * and `wholeState` is a snapshot taken when the `post` step runs. The coverage
 * document transcribed the Dart's line order, which puts `clearSelection` before
 * the post — and `delete/client` took `client` as its only bound parameter, so
 * the delete would have run with a NULL, matched nothing, and returned 200.
 *
 * **The same order holds for *Purge Client*, which replaced that delete on
 * 2026-12-04** (`purge_client`, `jets/datatable/client_purge.go`): it reads
 * `client` off its one row, so a cleared selection would be a 400 rather than a
 * silent no-op, but the selection is still cleared only after the post.
 */
describe("client_registry, end to end", () => {
  /** The preview's one row: the plan of purging ACME, one session. */
  const plan = {
    client: "ACME",
    sessions: [{ session_id: "s1", client: "ACME", reads_session: "", object_type: "claim", active: false }],
    tables: [{ table: "client_registry", rows: 1 }],
    staging_tables: [],
    blockers: [],
    script: "process_config/acme_workspace_init_db.sql",
  };
  const purgeRegistry: EscapeRegistry = { ...emptyRegistry, actions: { previewClientPurge, previewOrgPurge } };
  const setup = () =>
    harness(clientRegistryFlowDoc, clientRegistryActionsDoc, clientRegistryFormsDoc, purgeRegistry, undefined,
      async () => [plan as unknown as JetsRow]);

  /**
   * **Since 2026-10-01**: the flow opens on
   * the client table rather than on *Create a client* / *Add vendors*. A client is
   * added from an *Add Client* dialog on that table, as a vendor already was from
   * the `org` table, and lands on the client list. The three
   * cases this replaces walked the option step and the `create_client` state, both
   * gone.
   */
  it("opens on the client table and refuses to advance until a client is selected", async () => {
    const h = setup();
    expect(h.at()).toBe("select_client");
    expect(validateForm(h.formFor("select_client"), h.formState, 0).map((e) => e.message))
      .toEqual(["Client name is required."]);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_client");
  });

  it("leaves from the table with Close, which does not validate, and offers no Previous", async () => {
    // `ufCompleted` would validate a table that requires a selection, so a user
    // who opened the flow to look could not leave it. `ufPrevious` is
    // refused on a first page anyway, so it is not offered.
    const h = setup();
    expect(h.formFor("select_client").actions.map((a) => a.action)).toEqual(["ufCancel", "ufNext"]);
    expect(await h.press("ufCancel")).toBeNull();
    expect(h.events).toContain("exit");
  });

  it("adds a client through the dialog, closing it and keeping the selection", async () => {
    const h = setup();
    // A client already selected in the table: the dialog must not post it.
    h.formState.setValue(0, "client", ["GLOBEX"]);
    h.formState.setValue(0, "ufNewClient", "ACME");
    h.formState.setValue(0, "ufClientDetails", "a note");
    expect(await h.press("crAddClientOk")).toBeNull();

    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["action"]).toBe("insert_rows");
    expect(body["fromClauses"]).toEqual([{ table: "client_registry" }]);
    // Exactly the two columns `client_registry` takes (`sql_stmts.go`), named
    // rather than `wholeState`, so nothing of the flow's state rides along.
    expect(body["data"]).toEqual([{ client: "ACME", details: "a note" }]);
    // `transport: "insertRows"` closes the dialog on the response.
    expect(h.events).toContain("close");
    expect(h.formState.getValue(0, "ufNewClient")).toBeUndefined();
    expect(h.formState.getValue(0, "ufClientDetails")).toBeUndefined();
    // The table's selection is the user's, and adding a client does not touch it.
    expect(h.formState.getValue(0, "client")).toEqual(["GLOBEX"]);
    // And the flow has not moved: the new client lands on the client list.
    expect(h.at()).toBe("select_client");
  });

  it("names a dialog field of its own rather than the table's selection key", () => {
    // The dialog shares the flow's form state, and `client` there is the client
    // table's selection — so a field keyed `client`, as the Dart's create step
    // was, would open pre-filled with the selected client.
    const fields = setup().forms.forms["ufAddClient"]!.rows.flat();
    const keys = fields.flatMap((f) => ("key" in f ? [f.key] : []));
    expect(keys).toEqual(["ufNewClient", "ufClientDetails"]);
  });
  it("unpacks the selected client so the org table can filter on it", async () => {
    const h = setup();
    h.formState.setValue(0, "client", ["ACME"]);
    expect(await h.press("ufNext")).toBeNull();
    // The client's global configuration first (2026-12-10), then its vendors.
    expect(h.at()).toBe("client_config");
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("show_org");
    // `org.tc.json`'s where clause reads `client` as a scalar.
    expect(h.formState.getValue(0, "client")).toBe("ACME");
  });

  it("ends on show_org, which offers Previous only", async () => {
    // **No *Done* since 2026-10-02** (a product
    // decision, as for `fileMappingUF`'s `file_mapping`). It was `ufCompleted`,
    // which left the flow for `returnTo`; *Previous* goes back to the client
    // table, and *Close* there leaves the flow. The state stays `isEnd`.
    const h = setup();
    expect(h.flow.states["show_org"]!.isEnd).toBe(true);
    expect(h.formFor("show_org").actions.map((a) => a.action)).toEqual(["ufPrevious"]);
    h.formState.setValue(0, "client", ["ACME"]);
    expect(await h.press("ufNext")).toBeNull();
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("show_org");
    expect(await h.press("ufPrevious")).toBeNull();
    expect(h.at()).toBe("client_config");
    expect(await h.press("ufPrevious")).toBeNull();
    expect(h.at()).toBe("select_client");
    expect(h.events).not.toContain("exit");
  });

  /**
   * The client's global configuration (2026-12-10): a step between the client
   * table and the vendors. The `client` table binds its hidden
   * `schema_provider_json` column twice, to the field and to
   * `client_global_config_read`, so Next posts only a changed value, and a user
   * without `client_config` who only reads it still reaches the vendors.
   */
  describe("the client's global configuration step", () => {
    const configPosts = (h: ReturnType<typeof setup>) =>
      h.posts.filter((p) => (p.body["fromClauses"] as { table: string }[] | undefined)?.[0]?.table === "update/client_global_config");
    const atStep = async (stored: string | null) => {
      const h = setup();
      h.formState.setValue(0, "client", ["GLOBEX"]);
      h.formState.setValue(0, "schema_provider_json", stored === null ? null : [stored]);
      h.formState.setValue(0, "client_global_config_read", stored === null ? null : [stored]);
      expect(await h.press("ufNext")).toBeNull();
      expect(h.at()).toBe("client_config");
      return h;
    };

    it("posts nothing when the stored value is not changed", async () => {
      const h = await atStep('{"encoding": "UTF-8"}');
      expect(await h.press("ufNext")).toBeNull();
      expect(h.at()).toBe("show_org");
      expect(configPosts(h)).toEqual([]);
    });

    it("posts nothing when there is none and the field is left empty", async () => {
      const h = await atStep(null);
      h.formState.setValue(0, "schema_provider_json", "");
      expect(await h.press("ufNext")).toBeNull();
      expect(configPosts(h)).toEqual([]);
    });

    it("posts the client and the edited value, then treats it as stored", async () => {
      const h = await atStep('{"encoding": "UTF-8"}');
      h.formState.setValue(0, "schema_provider_json", '{"encoding": "ISO-8859-1"}');
      expect(await h.press("ufNext")).toBeNull();
      expect(h.at()).toBe("show_org");
      expect(configPosts(h).map((p) => p.body["data"])).toEqual([
        [{ client: "GLOBEX", schema_provider_json: '{"encoding": "ISO-8859-1"}' }],
      ]);
      expect(await h.press("ufPrevious")).toBeNull();
      expect(await h.press("ufNext")).toBeNull();
      expect(configPosts(h)).toHaveLength(1);
    });

    it("posts a cleared value, which the server stores as NULL", async () => {
      const h = await atStep('{"encoding": "UTF-8"}');
      h.formState.setValue(0, "schema_provider_json", null);
      expect(await h.press("ufNext")).toBeNull();
      expect(configPosts(h).map((p) => p.body["data"])).toEqual([[{ client: "GLOBEX", schema_provider_json: null }]]);
    });
  });

  it("purges the client it posted, with the sessions the preview listed, not the one it has just cleared", async () => {
    const h = setup();
    h.formState.setValue(0, "client", ["ACME"]);
    expect(await h.press("purgeClientAction")).toBeNull();
    expect(h.posts[0]!.body["action"]).toBe("purge_client");
    const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    expect(row).toEqual({ client: "ACME", expected: ["s1"] });
    // Cleared afterwards, which is the whole ordering question, and the
    // preview's keys with it.
    expect(h.formState.getValue(0, "client")).toBeUndefined();
    expect(h.formState.getValue(0, "client_purge_expected")).toBeUndefined();
    expect(h.formState.getValue(0, "client_purge_preview")).toBeUndefined();
  });

  it("purges an organization with its client, its org and the sessions the preview listed", async () => {
    const h = setup();
    h.formState.setValue(0, "client", "ACME");
    h.formState.setValue(0, "org", ["ACME_EAST"]);
    expect(await h.press("purgeOrgAction")).toBeNull();
    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["action"]).toBe("purge_org");
    const row = (body["data"] as Record<string, unknown>[])[0]!;
    expect(row).toEqual({ client: "ACME", org: "ACME_EAST", expected: ["s1"] });
    expect(h.formState.getValue(0, "org")).toBeUndefined();
    expect(h.formState.getValue(0, "org_purge_expected")).toBeUndefined();
    expect(h.formState.getValue(0, "org_purge_preview")).toBeUndefined();
    // The client survives: the user stays on this client's organizations.
    expect(h.formState.getValue(0, "client")).toBe("ACME");
  });

  it("posts nothing and clears nothing when the confirmation is declined", async () => {
    // The harness answers every `confirm` with yes, so this one is driven
    // directly. A declined confirmation returns null and stops the arm — a user
    // changing their mind is not an error (`actions/interpret.ts`).
    const formState = new FormState();
    formState.setValue(0, "client", ["ACME"]);
    const posts: unknown[] = [];
    const actions = ActionDocumentSchema.parse(clientRegistryActionsDoc) as ActionDocument;
    const { message: outcome } = await runAction({
      action: actions.actions["purgeClientAction"]!,
      host: {
        validate: () => true,
        confirm: async () => false,
        post: async (r) => {
          posts.push(r);
          return { statusCode: 200 };
        },
        query: async () => null,
        read: async () => [plan as unknown as JetsRow],
        download: () => undefined,
        notify: () => undefined,
        setBusy: () => undefined,
        goToState: () => undefined,
        close: () => undefined,
        userEmail: () => "user@example.com",
        now: () => 0,
      },
      formState,
      field,
      registry: purgeRegistry,
      flowKey: "test",
    });
    expect(outcome).toBeNull();
    expect(posts).toEqual([]);
    expect(formState.getValue(0, "client")).toEqual(["ACME"]);
  });

  it("adds a vendor through the dialog form, and closes either way", async () => {
    const h = setup();
    h.formState.setValue(0, "client", "ACME");
    h.formState.setValue(0, "org", "ACME_EAST");
    h.formState.setValue(0, "ufVendorDetails", "east region");
    expect(await h.press("crAddVendorOk")).toBeNull();
    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["fromClauses"]).toEqual([{ table: "client_org_registry" }]);
    const row = (body["data"] as Record<string, unknown>[])[0]!;
    expect(row["details"]).toBe("east region");
    expect(row["org"]).toBe("ACME_EAST");
    // `postInsertRows` pops the dialog on success; `transport: "insertRows"`.
    expect(h.events).toContain("close");
    // The Dart posts a *copy* with `details` added, so the key never enters form
    // state. The grammar has no copy, so the arm puts it back.
    expect(h.formState.getValue(0, "details")).toBeUndefined();
  });

  it("its dialog form is named by a table, not by a state", () => {
    // The four forms `user_flows.json` calls unreferenced are the four a table
    // opens; `ufVendor` is this flow's. It is in the form document and no
    // state's `formConfig`.
    const stateForms = new Set(Object.values(setup().flow.states).map((s) => s.formConfig));
    expect(stateForms.has("ufVendor")).toBe(false);
    expect(Object.keys(setup().forms.forms)).toContain("ufVendor");
    // `ufAddClient` is the second, since 2026-10-01: the `client` table's
    // *+ Add* opens it.
    expect(stateForms.has("ufAddClient")).toBe(false);
    expect(Object.keys(setup().forms.forms)).toContain("ufAddClient");
  });
});

/**
 * The start-pipeline flow.
 *
 * **It converted a value twice until 2026-10-15, and the paragraph that said so
 * is retired with the arm.** `spPipelineSelected` unpacked the selected
 * pipeline's merged and injected process input lists — Postgres `text[]` literals
 * arriving as one-element selections, so `unpack` then `unpackToList` —
 * for the merged-sources step and the summary's historical-sources row. Release
 * 4.0.4 removed both: the pipeline configuration names those sources, with their
 * lookback periods, so the flow chooses only the main source and sends an empty
 * `merged_input_registry_keys`.
 */
describe("start_pipeline, end to end", () => {
  const setup = () => harness(startPipelineFlowDoc, startPipelineActionsDoc, startPipelineFormsDoc);

  /** What selecting a row of `pipeline_config_key` writes into form state. */
  const selectPipelineConfig = (
    h: ReturnType<typeof setup>,
    mergedProcessInputKeys: string,
  ) => {
    h.formState.setValue(0, "pipeline_config_key", ["12"]);
    h.formState.setValue(0, "client", ["ACME"]);
    h.formState.setValue(0, "process_name", ["claimsProcess"]);
    h.formState.setValue(0, "main_process_input_key", ["3"]);
    h.formState.setValue(0, "merged_process_input_keys", [mergedProcessInputKeys]);
    h.formState.setValue(0, "injected_process_input_keys", ["{9}"]);
    h.formState.setValue(0, "main_object_type", ["hc:Claim"]);
    h.formState.setValue(0, "main_source_type", ["file"]);
    h.formState.setValue(0, "description", ["Nightly claims run"]);
    h.formState.setValue(0, "main_process_input.table_name", ["ACME_D1_hcClaim"]);
  };

  const selectMainDataSource = (h: ReturnType<typeof setup>) => {
    h.formState.setValue(0, "main_input_registry_key", ["12"]);
    h.formState.setValue(0, "main_input_file_key", ["s3://in/claims.csv"]);
    h.formState.setValue(0, "source_period_key", ["101"]);
  };

  it("will not advance until a pipeline configuration is selected", async () => {
    const h = setup();
    expect(h.at()).toBe("select_pipeline_config");
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_pipeline_config");
  });

  it("goes from the main source to the summary, whatever the pipeline merges", async () => {
    // Release 4.0.4. Until then a pipeline naming merged process inputs was sent
    // through a step choosing merged sources; the configuration now reads them
    // across its lookback periods, so there is no such step to be sent through.
    for (const merged of ["{5,6}", "{}"]) {
      const h = setup();
      selectPipelineConfig(h, merged);
      await h.press("ufNext");
      expect(h.at()).toBe("select_main_data_source");
      selectMainDataSource(h);
      await h.press("ufNext");
      expect(h.at()).toBe("summaryUF");
    }
    expect(Object.keys(setup().flow.states).sort()).toEqual([
      "select_main_data_source",
      "select_pipeline_config",
      "summaryUF",
    ]);
  });

  it("shows the main source alone on the summary", async () => {
    const h = setup();
    selectPipelineConfig(h, "{5,6}");
    await h.press("ufNext");
    selectMainDataSource(h);
    await h.press("ufNext");
    // `spSummaryDataSources` filters `input_registry` on this list.
    expect(h.formState.getValue(0, "spAllDataSourceKeys")).toEqual(["12"]);
    // Unpacked so the read-only summary field shows a string.
    expect(h.formState.getValue(0, "description")).toBe("Nightly claims run");
    // Going back and choosing another main source replaces it rather than
    // appending, which is what the old `set`-then-`appendUnique` pair did too.
    await h.press("ufPrevious");
    h.formState.setValue(0, "main_input_registry_key", ["13"]);
    await h.press("ufNext");
    expect(h.formState.getValue(0, "spAllDataSourceKeys")).toEqual(["13"]);
  });

  it("draws neither the merged-sources tables nor the historical sources", () => {
    const forms = setup().forms.forms;
    const tables = Object.values(forms).flatMap((f) =>
      (f.rows ?? []).flat().flatMap((field) => ("table" in field ? [field.table] : [])),
    );
    expect(tables.sort()).toEqual([
      "main_input_registry_key",
      "pipeline_config_key",
      "spSummaryDataSources",
    ]);
  });

  it("submits the pipeline execution as the whole state, normalised", async () => {
    const h = setup();
    selectPipelineConfig(h, "{5,6}");
    await h.press("ufNext");
    selectMainDataSource(h);
    await h.press("ufNext");
    expect(h.at()).toBe("summaryUF");
    await h.press("ufCompleted");

    expect(h.posts).toHaveLength(1);
    const body = h.posts[0]!.body as Record<string, unknown>;
    expect(body["action"]).toBe("insert_rows");
    expect(body["fromClauses"]).toEqual([{ table: "pipeline_execution_status" }]);
    // **`state[FSK.wsName] ?? ''` becomes null here and the server cannot tell.**
    // `DataTableAction.WorkspaceName` is a Go `string`
    // (`jets/datatable/data_table_action.go`, `DataTableAction`), and
    // `encoding/json` unmarshals a JSON null into a string as the zero value —
    // so the two spellings arrive identically. Stated because the divergence is
    // real and the reason it does not matter is not obvious.
    expect(body["workspaceName"]).toBeNull();

    const row = (body["data"] as Record<string, unknown>[])[0]!;
    // **An empty array literal, not an absent key**, although the pipeline
    // names merged inputs: the column is `NOT NULL` and the server's insert names
    // it (`jets/datatable/sql_stmts.go`, `pipeline_execution_status`), so an
    // omitted key would bind NULL. `pipeline_start_with_input_registry.go` sends
    // the same `"{}"` when it starts a pipeline without merged sources. Release
    // 4.0.4; until then this was the merged sources the user picked.
    expect(row["merged_input_registry_keys"]).toBe("{}");
    expect(row["pipeline_config_key"]).toBe("12");
    expect(row["main_input_registry_key"]).toBe("12");
    expect(row["client"]).toBe("ACME");
    expect(row["process_name"]).toBe("claimsProcess");
    expect(row["source_period_key"]).toBe("101");
    expect(row["status"]).toBe("submitted");
    expect(row["user_email"]).toBe("user@example.com");
    expect(row["session_id"]).toBe("1700000000000");
    // The four keys the Dart copies rather than reads: `object_type` and
    // `file_key` are the main input's, written beside the originals.
    expect(row["main_object_type"]).toBe("hc:Claim");
    expect(row["object_type"]).toBe("hc:Claim");
    expect(row["main_input_file_key"]).toBe("s3://in/claims.csv");
    expect(row["file_key"]).toBe("s3://in/claims.csv");
    // `wholeState` carries the working keys too, exactly as `data: [state]` does.
    expect(row["spAllDataSourceKeys"]).toEqual(["12"]);
    expect(h.events).toContain("busy");
    expect(h.events).toContain("idle");
    expect(h.events).toContain("exit");
  });

  it("posts nothing when the summary form does not validate", async () => {
    // The harness answers `host.validate` with yes, so the `validate` step is
    // driven directly — the Dart returns null from a failed
    // `formKey.currentState!.validate()`, which is an abort and not an error.
    const posts: unknown[] = [];
    const actions = ActionDocumentSchema.parse(startPipelineActionsDoc) as ActionDocument;
    const { message: outcome } = await runAction({
      action: actions.actions["spStartPipelineUF"]!,
      host: {
        validate: () => false,
        confirm: async () => true,
        post: async (r) => {
          posts.push(r);
          return { statusCode: 200 };
        },
        query: async () => null,
        read: async () => [],
        download: () => undefined,
        notify: () => undefined,
        setBusy: () => undefined,
        goToState: () => undefined,
        close: () => undefined,
        userEmail: () => "user@example.com",
        now: () => 0,
      },
      formState: new FormState(),
      field,
      registry: emptyRegistry,
      flowKey: "test",
    });
    expect(outcome).toBeNull();
    expect(posts).toEqual([]);
  });

  it("requires the summary's two read-only identity fields", () => {
    // `startPipelineFormValidator` answers "Select an option" for `client` and
    // `process_name` and nothing for `description`
    // (`start_pipeline/form_action_delegates.dart`, `startPipelineFormValidator`).
    // Both are read-only and both are filled by the pipeline selection, so the
    // rule fires only when that selection never happened.
    const h = setup();
    expect(validateForm(h.formFor("summaryUF"), h.formState, 0).map((e) => e.key)).toEqual([
      "client",
      "process_name",
    ]);
  });

  it("ends on summaryUF, which offers no advancing button", () => {
    const h = setup();
    expect(h.flow.states["summaryUF"]!.isEnd).toBe(true);
    expect(h.formFor("summaryUF").actions.map((a) => a.action)).toEqual([
      "ufPrevious",
      "ufCancel",
      "ufCompleted",
    ]);
  });
});

/**
 * `homeFiltersUF`, end to end.
 *
 * **The first flow whose behaviour is partly an escape**, so the harness runs with
 * a registry rather than with `emptyRegistry` — which is the point of driving it
 * here rather than only asserting the document. What the escape produces is two
 * lists of `WhereClause` objects that a *different* screen's query builder reads,
 * and nothing about the flow says whether they are right.
 */
describe("home_filters, end to end", () => {
  const registry: EscapeRegistry = {
    // `resubmitPipeline` since 2026-12-20: Resubmit's notification is the
    // server's answer, which a `post` step drops (`pipelineResubmit.ts`).
    actions: { updateHomeFilters, resubmitPipeline },
    initializers: { seedFromHomeFilters },
    rowInitializers: {},
    validators: { homeFiltersFormValidator },
    cellFilters: {},
    predicates: {},
    queries: {},
  };
  const setup = () => {
    resetHomeFilters();
    return harness(homeFiltersFlowDoc, homeFiltersActionsDoc, homeFiltersFormsDoc, registry);
  };

  it("walks its five states and ends where the table is", async () => {
    const h = setup();
    expect(h.at()).toBe("select_process");
    for (const next of ["select_status", "select_file_key_filter", "select_time_window", "view_status_table"]) {
      // The file-key state requires a filter type, so it is chosen on the way
      // through — the same value a user would pick to reach the next screen.
      if (h.at() === "select_file_key_filter") {
        h.formState.setValue(0, "hfFileKeyFilterTypeTableUF", ["None"]);
      }
      expect(await h.press("ufNext")).toBeNull();
      expect(h.at()).toBe(next);
    }
    expect(h.flow.states["view_status_table"]!.isEnd).toBe(true);
    expect(h.formFor("view_status_table").actions.map((a) => a.action)).toEqual([
      "ufPrevious",
      "ufCancel",
      "ufCompleted",
    ]);
  });

  it("compiles the answers into the two filter lists, in the Dart's order", async () => {
    const h = setup();
    h.formState.setValue(0, "process_name", ["loadFile", "runRules"]);
    h.formState.setValue(0, "status", ["failed"]);
    h.formState.setValue(0, "hfFileKeyMatchType", ["starts_with"]);
    h.formState.setValue(0, "hfFileKeySubstring", ["client1/"]);
    h.formState.setValue(0, "hfStartOffset", ["3 days"]);
    h.formState.setValue(0, "hfEndTime", ["2026-08-24T12:00:00Z"]);
    expect(await h.press("hfSelectTimeWindowUF")).toBeNull();

    // **Order is asserted, not just membership.** The list is sent as an array and
    // becomes `WHERE` clauses in that order, so a reordering is a different query
    // text against a live table (the step-order shape, on a different document).
    expect(currentHomeFilters()).toEqual([
      { table: "pipeline_execution_status", column: "process_name", defaultValue: ["loadFile", "runRules"], lookupColumnInFormState: false },
      { table: "pipeline_execution_status", column: "status", defaultValue: ["failed"], lookupColumnInFormState: false },
      { table: "pipeline_execution_status", column: "main_input_file_key", like: "client1/%", defaultValue: [], lookupColumnInFormState: false },
      { table: "pipeline_execution_status", column: "start_time", ge: "now()-interval '3 days'", defaultValue: [], lookupColumnInFormState: false },
      { table: "pipeline_execution_status", column: "start_time", le: "timestamp '2026-08-24T12:00:00Z'", defaultValue: [], lookupColumnInFormState: false },
    ]);
    expect(currentDataRegistryFilters()!.map((w) => [w.column, w.like ?? w.ge ?? w.le])).toEqual([
      ["file_key", "client1/%"],
      ["last_update", "now()-interval '3 days'"],
      ["last_update", "timestamp '2026-08-24T12:00:00Z'"],
    ]);
  });

  it("treats the None filter type as no file-key clause at all", async () => {
    const h = setup();
    // `None`'s value column is the empty string, so `fkMatchType` is `""` and the
    // Dart's switch falls to `default:` — no clause on either list.
    h.formState.setValue(0, "hfFileKeyMatchType", [""]);
    h.formState.setValue(0, "hfFileKeySubstring", ["ignored"]);
    await h.press("hfSelectFileKeyFilterUF");
    expect(currentHomeFilters()).toEqual([]);
    expect(currentDataRegistryFilters()).toEqual([]);
  });

  it("requires a file-key fragment only once a filter type other than None is chosen", () => {
    const h = setup();
    const form = h.formFor("select_file_key_filter");
    const context = { formState: h.formState, group: 0, flowKey: "homeFiltersUF" };

    // Nothing chosen: the table's own `required` rule fires and the substring's
    // cross-field rule does not.
    expect(validateForm(form, h.formState, 0).map((e) => e.key)).toEqual(["hfFileKeyFilterTypeTableUF"]);
    expect(homeFiltersFormValidator(context, "hfFileKeySubstring", null)).toBeNull();

    h.formState.setValue(0, "hfFileKeyFilterTypeTableUF", ["None"]);
    expect(homeFiltersFormValidator(context, "hfFileKeySubstring", null)).toBeNull();

    h.formState.setValue(0, "hfFileKeyFilterTypeTableUF", ["Contains"]);
    expect(homeFiltersFormValidator(context, "hfFileKeySubstring", null)).toBe(
      "Enter a file key fragment",
    );
    expect(homeFiltersFormValidator(context, "hfFileKeySubstring", ["abc"])).toBeNull();
  });

  it("saves the answers and seeds the next run from them", async () => {
    const first = setup();
    first.formState.setValue(0, "hfProcessTableUF", ["loadFile"]);
    first.formState.setValue(0, "process_name", ["loadFile"]);
    first.formState.setValue(0, "hfStartOffset", ["12 hours"]);
    await first.press("hfSelectProcessUF");
    expect(savedHomeFilterState()).toEqual({
      hfProcessTableUF: ["loadFile"],
      process_name: ["loadFile"],
      hfStartOffset: ["12 hours"],
    });

    // A second run of the flow, with a fresh form state — the router outlives the
    // screen and the form state does not, which is the whole reason
    // `formStateInitializer` exists and why `homeFiltersUF` is its only user.
    const second = harness(homeFiltersFlowDoc, homeFiltersActionsDoc, homeFiltersFormsDoc, registry);
    seedFromHomeFilters({ formState: second.formState, group: 0, flowKey: "homeFiltersUF" });
    expect(second.formState.getValue(0, "hfProcessTableUF")).toEqual(["loadFile"]);
    expect(second.formState.getValue(0, "hfStartOffset")).toEqual(["12 hours"]);
  });

  it("unpacks session_id before posting the resubmit, or the server answers 400", async () => {
    const h = setup();
    // What the table publishes: `session_id` is column 10 of the
    // `formStateBinding`, so a selection is a one-element list.
    h.formState.setValue(0, "session_id", ["sess-1"]);
    expect(await h.press("resubmitPipeline")).toBeNull();
    expect(h.posts).toHaveLength(1);
    expect(h.posts[0]!.body).toEqual({
      action: "resubmit_pipeline",
      data: [{ session_id: "sess-1" }],
    });
  });

  it("replaces the filters wholesale when a session id list is entered", () => {
    resetHomeFilters();
    setIdFilter("session_id", "s1, s2 ,s3");
    // A session id matches the run's own session or the session of its input,
    // so a file's session finds the run that read the file.
    const bySession = {
      table: "pipeline_execution_status",
      column: "session_id",
      defaultValue: ["s1", "s2", "s3"],
      lookupColumnInFormState: false,
      orWith: {
        table: "pipeline_execution_status",
        column: "input_session_id",
        defaultValue: ["s1", "s2", "s3"],
        lookupColumnInFormState: false,
      },
    };
    expect(currentHomeFilters()).toEqual([bySession]);
    // The data-registry half joins rather than filtering, and the join column
    // differs between the two prompts — `input_session_id` here.
    expect(currentDataRegistryFilters()!.map((w) => w.joinWith ?? w.defaultValue)).toEqual([
      "pipeline_execution_status.input_session_id",
      ["s1", "s2", "s3"],
    ]);
    expect(currentDataRegistryFilters()![1]).toEqual(bySession);

    setIdFilter("request_id", "r1");
    expect(currentDataRegistryFilters()![0]!.joinWith).toBe(
      "pipeline_execution_status.input_request_id",
    );
    // A request id has one column; nothing is or-ed with it.
    expect(currentHomeFilters()![0]!.orWith).toBeUndefined();
  });
});

/**
 * `pipelineConfigUF`, end to end.
 *
 * **The largest flow in the corpus and the one the plan kept until now** — ten
 * states, twelve forms, fifteen arms, ten tables. What is asserted here is what
 * the coverage document got wrong rather than what it got right: a branch it did
 * not have, an initialisation it read off its own left-hand side,
 * a query whose columns it renamed, and a concatenation that would have kept one
 * element of each list.
 *
 * **The `query` step runs for the first time.** Every earlier flow's harness
 * answered `null`, which the interpreter reads as *no rows*; this one supplies
 * the row `getProcessInputRdfTypes` returns.
 */
describe("pipeline_config, end to end", () => {
  const processConfigRow = { key: "pc-42", input_rdf_types: "rdf:Claim" };
  const setup = () =>
    harness(
      pipelineConfigFlowDoc,
      pipelineConfigActionsDoc,
      pipelineConfigFormsDoc,
      emptyRegistry,
      async () => processConfigRow,
    );

  /** Everything `pcAddPipelineConfigUF`'s form needs to pass its own rules. */
  const fillAddForm = (h: ReturnType<typeof setup>) => {
    h.formState.setValue(0, "client", ["acme"]);
    h.formState.setValue(0, "process_name", ["loadFile"]);
  };

  /**
   * **Since 2026-10-01**: the flow opens on
   * the pipeline configuration table, *+ Add* jumps to the add page, and *Save*
   * on the summary returns to the table rather than leaving the flow — for an
   * edit as well as an add. The two branch cases this replaces walked the
   * add-or-edit option step, which is gone.
   */
  it("adds from the table, walks the wizard, and saves back onto the table", async () => {
    const h = setup();
    expect(h.at()).toBe("select_pipeline_config");
    expect(await h.press("pcGoToAddPipelineConfig")).toBeNull();
    expect(h.at()).toBe("add_pipeline_config");
    expect(h.visited()).toEqual(["select_pipeline_config", "add_pipeline_config"]);

    fillAddForm(h);
    await h.press("ufNext");
    expect(h.at()).toBe("select_main_process_input");

    h.formState.setValue(0, "pcMainProcessInputKey", ["pi-1"]);
    await h.press("ufNext");
    expect(h.at()).toBe("view_merge_process_inputs");
    await h.press("ufNext");
    expect(h.at()).toBe("view_injected_process_inputs");
    await h.press("ufNext");
    expect(h.at()).toBe("set_pipeline_automation");

    h.formState.setValue(0, "source_period_type", ["month_period"]);
    h.formState.setValue(0, "automated", ["1"]);
    h.formState.setValue(0, "rule_config_json", ["[]"]);
    await h.press("ufNext");
    expect(h.at()).toBe("summaryUF");

    expect(await h.press("ufNext")).toBeNull();
    expect(h.posts.map((p) => p.body["fromClauses"])).toEqual([[{ table: "pipeline_config" }]]);
    // Back on the table, with the page stack unwound rather than grown, so
    // *Previous* there is refused as it is on any first page.
    expect(h.at()).toBe("select_pipeline_config");
    expect(h.visited()).toEqual(["select_pipeline_config"]);
    expect(h.events).not.toContain("exit");
  });

  it("edits from the table and saves back onto it, as an update", async () => {
    const h = setup();
    h.formState.setValue(0, "pcPipelineConfigTable", ["cfg-9"]);
    h.formState.setValue(0, "main_process_input_key", ["pi-1"]);
    h.formState.setValue(0, "merged_process_input_keys", ["{}"]);
    h.formState.setValue(0, "injected_process_input_keys", ["{}"]);
    h.formState.setValue(0, "client", ["acme"]);
    h.formState.setValue(0, "process_name", ["loadFile"]);
    h.formState.setValue(0, "source_period_type", ["month_period"]);
    h.formState.setValue(0, "automated", ["1"]);
    h.formState.setValue(0, "rule_config_json", ["[]"]);
    expect(h.formFor("select_pipeline_config").actions.map((a) => [a.action, a.label])).toEqual([
      ["ufCancel", "Close"],
      ["ufNext", "Edit"],
    ]);
    await h.press("ufNext");
    expect(h.at()).toBe("select_main_process_input");
    for (const state of ["view_merge_process_inputs", "view_injected_process_inputs", "set_pipeline_automation", "summaryUF"]) {
      await h.press("ufNext");
      expect(h.at()).toBe(state);
    }
    await h.press("ufNext");
    expect(h.posts.map((p) => p.body["fromClauses"])).toEqual([[{ table: "update/pipeline_config" }]]);
    expect(h.at()).toBe("select_pipeline_config");
    // The save clears the table's selection, as Cancel does (below).
    expect(h.formState.getValue(0, "pcPipelineConfigTable") ?? null).toBeNull();
  });

  it("clears the table's selection on Cancel from an edit, so Edit needs a fresh tick", async () => {
    // 2026-10-01: a bare `goToState` left the
    // edited record selected in form state, and the table re-publishes it only
    // when it is on the page the table reads (`FlowRunner.addReturn.test.tsx`).
    const h = setup();
    h.formState.setValue(0, "pcPipelineConfigTable", ["cfg-9"]);
    h.formState.setValue(0, "main_process_input_key", ["pi-1"]);
    await h.press("ufNext");
    expect(h.at()).toBe("select_main_process_input");
    expect(await h.press("pcCancelToList")).toBeNull();
    expect(h.at()).toBe("select_pipeline_config");
    expect(h.formState.getValue(0, "pcPipelineConfigTable") ?? null).toBeNull();
    // And *Edit* is refused until a row is ticked again.
    await h.press("ufNext");
    expect(h.at()).toBe("select_pipeline_config");
  });

  it("cancels from any page of the wizard back to the table, not out of the flow", async () => {
    const h = setup();
    await h.press("pcGoToAddPipelineConfig");
    fillAddForm(h);
    await h.press("ufNext");
    h.formState.setValue(0, "pcMainProcessInputKey", ["pi-1"]);
    await h.press("ufNext");
    expect(h.at()).toBe("view_merge_process_inputs");
    expect(await h.press("pcCancelToList")).toBeNull();
    expect(h.at()).toBe("select_pipeline_config");
    expect(h.posts).toEqual([]);
    expect(h.events).not.toContain("exit");
    // Every page past the table offers it in Cancel's place.
    for (const [key, state] of Object.entries(h.flow.states)) {
      const actions = h.forms.forms[state.formConfig]!.actions.map((a) => a.action);
      if (key === "select_pipeline_config") expect(actions).not.toContain("pcCancelToList");
      else expect([key, actions.includes("pcCancelToList")]).toEqual([key, true]);
      expect([key, actions.includes("ufCompleted")]).toEqual([key, false]);
    }
  });

  it("starts + Add empty after an edit, so the save inserts", async () => {
    // **The insert-or-update key.** `pcSavePipelineConfigUF`
    // updates whenever `pcPipelineConfigTable` holds a key, and a flow run holds
    // one form state, so *edit → back to the table → + Add → Save* would update
    // the configuration just edited. Walked here through every page the edit path
    // can write to, the dialog's keys included, and then *+ Add* must leave
    // nothing behind — not "the key that decides insert or update", **nothing**,
    // which is the claim the clear-state list makes.
    const h = setup();
    h.formState.setValue(0, "pcPipelineConfigTable", ["cfg-9"]);
    for (const key of ["key", "process_config_key", "main_object_type", "main_source_type", "description",
      "entity_rdf_type"]) h.formState.setValue(0, key, [`${key}-9`]);
    h.formState.setValue(0, "client", ["acme"]);
    h.formState.setValue(0, "process_name", ["loadFile"]);
    h.formState.setValue(0, "main_process_input_key", ["pi-1"]);
    h.formState.setValue(0, "merged_process_input_keys", ["{5}"]);
    h.formState.setValue(0, "injected_process_input_keys", ["{6}"]);
    h.formState.setValue(0, "source_period_type", ["month_period"]);
    h.formState.setValue(0, "automated", ["1"]);
    h.formState.setValue(0, "rule_config_json", ["[]"]);
    h.formState.addSelectedRow(0, "pcPipelineConfigTable", "cfg-9", ["cfg-9"]);
    await h.press("ufNext");
    h.formState.setValue(0, "pcMainProcessInputKey", ["pi-1"]);
    h.formState.addSelectedRow(0, "pcMainProcessInputKey", "pi-1", ["pi-1"]);
    // The process-input dialog, opened from the main-input table on the edit path.
    for (const key of ["org", "object_type", "source_type", "table_name", "lookback_periods",
      "user_email", "serverError", "pcProcessInputRegistry", "pcProcessInputRegistry4MI"]) {
      h.formState.setValue(0, key, `${key}-dialog`);
    }
    await h.press("ufNext");
    h.formState.setValue(0, "pcViewMergedProcessInputKeys", ["5"]);
    h.formState.setValue(0, "pcMergedProcessInputKeys", ["7"]);
    await h.press("ufNext");
    h.formState.setValue(0, "pcViewInjectedProcessInputKeys", ["6"]);
    h.formState.setValue(0, "pcInjectedProcessInputKeys", ["8"]);
    await h.press("ufNext");
    await h.press("ufNext");
    expect(h.at()).toBe("summaryUF");
    h.formState.setValue(0, "pcSummaryProcessInputs", ["5"]);
    await h.press("ufNext");
    expect(h.at()).toBe("select_pipeline_config");
    expect(h.posts.at(-1)!.body["fromClauses"]).toEqual([{ table: "update/pipeline_config" }]);

    await h.press("pcGoToAddPipelineConfig");
    expect(h.at()).toBe("add_pipeline_config");
    expect(h.formState.snapshot(0)).toEqual({});
    expect(h.formState.selectedRows(0, "pcPipelineConfigTable")).toEqual([]);
    expect(h.formState.selectedRows(0, "pcMainProcessInputKey")).toEqual([]);

    fillAddForm(h);
    await h.press("ufNext");
    h.formState.setValue(0, "pcMainProcessInputKey", ["pi-2"]);
    for (let i = 0; i < 4; i += 1) await h.press("ufNext");
    h.formState.setValue(0, "source_period_type", ["month_period"]);
    h.formState.setValue(0, "automated", ["0"]);
    h.formState.setValue(0, "rule_config_json", ["[]"]);
    await h.press("ufNext");
    expect(h.at()).toBe("summaryUF");
    await h.press("ufNext");
    expect(h.posts.at(-1)!.body["fromClauses"]).toEqual([{ table: "pipeline_config" }]);
  });

  it("initialises the two key lists to empty and reads the query by column name", async () => {
    // The initialisation and the `into` correction together, because they are the two halves
    // of one arm. Both lists must be *present and empty*, because the arms that
    // grow them are the flow's whole middle.
    const h = setup();
    await h.press("pcGoToAddPipelineConfig");
    fillAddForm(h);
    await h.press("ufNext");

    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual([]);
    expect(h.formState.getValue(0, "injected_process_input_keys")).toEqual([]);
    // `key` and `input_rdf_types::text`, not `process_config_key` and
    // `entity_rdf_type` — the columns the statement selects.
    expect(h.formState.getValue(0, "process_config_key")).toBe("pc-42");
    expect(h.formState.getValue(0, "entity_rdf_type")).toBe("rdf:Claim");
  });

  it("stops the add arm when the process name is missing, after the initialisation", async () => {
    // The Dart's null check is *below* the three assignments, so a flow that
    // fails here still has its lists. Step order is the subject.
    const h = setup();
    expect(await h.press("pcAddPipelineConfigUF")).toBe(
      "Error: null process_name in formState",
    );
    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual([]);
  });

  it("unpacks the selection before decoding the array literal inside it", async () => {
    // Inherited from the start-pipeline flow with nothing to build: `merged_process_input_keys`
    // is `int[] NOT NULL DEFAULT '{}'`, every column of a data-table read is
    // scanned into a `sql.NullString`, and the table publishes a secondary column
    // as a one-element list. So form state holds `["{5,6}"]`.
    const h = setup();
    h.formState.setValue(0, "merged_process_input_keys", ["{5,6}"]);
    h.formState.setValue(0, "injected_process_input_keys", ["{}"]);
    h.formState.setValue(0, "main_process_input_key", ["pi-1"]);
    await h.press("pcSelectPipelineConfigUF");
    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual(["5", "6"]);
    expect(h.formState.getValue(0, "injected_process_input_keys")).toEqual([]);
    // The last step re-publishes the main key so the table shows it selected.
    expect(h.formState.getValue(0, "pcMainProcessInputKey")).toBe("pi-1");
  });

  it("jumps to the add page and comes back, which is the edge that once broke", async () => {
    const h = setup();
    await h.press("pcGoToAddPipelineConfig");
    fillAddForm(h);
    await h.press("ufNext");
    h.formState.setValue(0, "pcMainProcessInputKey", ["pi-1"]);
    await h.press("ufNext");
    expect(h.at()).toBe("view_merge_process_inputs");

    // The button is *inside the rows* rather than in the action bar (the
    // `button` field), and pressing it runs an arm whose first step is
    // `goToState`. The harness runs the arm; the screen applies the jump, which
    // is why the event is what is asserted here.
    h.formState.setValue(0, "pcMergedProcessInputKeys", ["pi-7"]);
    expect(await h.press("pcGotToAddMergeProcessInputUF")).toBeNull();
    expect(h.events).toContain("goToState:add_merge_process_inputs");
    // And it clears the add page's own selection on the way in, so a second visit
    // does not open with the previous choice ticked.
    expect(h.formState.getValue(0, "pcMergedProcessInputKeys")).toBeUndefined();

    h.formState.setValue(0, "pcMergedProcessInputKeys", ["pi-7"]);
    await h.press("pcAddMergeProcessInputUF");
    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual(["pi-7"]);
    // Twice does not duplicate, which is what `appendUnique` is for.
    h.formState.setValue(0, "pcMergedProcessInputKeys", ["pi-7"]);
    await h.press("pcAddMergeProcessInputUF");
    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual(["pi-7"]);

    h.formState.setValue(0, "pcViewMergedProcessInputKeys", ["pi-7"]);
    await h.press("pcRemoveMergedProcessInput");
    expect(h.formState.getValue(0, "merged_process_input_keys")).toEqual([]);
  });

  it("collects every process input key rather than the first of each list", async () => {
    // **The `appendUnique` widening, measured.** The Dart concatenates
    // `[injected, merged, main].expand((x) => x)`; before this flow an `appendUnique`
    // over a list took element zero, so this would have been
    // `["inj-1", "mrg-1", "pi-1"]` and the summary table would have shown three
    // rows where the configuration has five.
    const h = setup();
    h.formState.setValue(0, "injected_process_input_keys", ["inj-1", "inj-2"]);
    h.formState.setValue(0, "merged_process_input_keys", ["mrg-1", "mrg-2"]);
    h.formState.setValue(0, "main_process_input_key", "pi-1");
    expect(await h.press("pcPrepareSummaryUF")).toBeNull();
    expect(h.formState.getValue(0, "ufAllProcessInputKeys")).toEqual([
      "inj-1",
      "inj-2",
      "mrg-1",
      "mrg-2",
      "pi-1",
    ]);
  });

  it("inserts when nothing is selected and updates when a row is", async () => {
    // The coverage document had one unguarded insert, so the flow's
    // *Edit an Existing Pipeline Configuration* branch would have added a second
    // row rather than changing the one the user picked.
    const fill = (h: ReturnType<typeof setup>) => {
      h.formState.setValue(0, "process_name", "loadFile");
      h.formState.setValue(0, "process_config_key", "pc-42");
      h.formState.setValue(0, "client", "acme");
      h.formState.setValue(0, "rule_config_json", "[]");
      h.formState.setValue(0, "source_period_type", "month_period");
      h.formState.setValue(0, "main_process_input_key", "pi-1");
      h.formState.setValue(0, "main_object_type", "Claim");
      h.formState.setValue(0, "main_source_type", "file");
      h.formState.setValue(0, "automated", "1");
      h.formState.setValue(0, "description", "nightly");
      h.formState.setValue(0, "merged_process_input_keys", ["5", "6"]);
      h.formState.setValue(0, "injected_process_input_keys", []);
    };

    const add = setup();
    fill(add);
    expect(await add.press("pcSavePipelineConfigUF")).toBeNull();
    expect(add.posts).toHaveLength(1);
    expect(add.posts[0]!.body["fromClauses"]).toEqual([{ table: "pipeline_config" }]);
    const inserted = (add.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    expect(inserted["key"]).toBeUndefined();
    // `makePgArray`, outwards: the column is `int[]` and the wire form is the
    // Postgres literal, not a JSON array.
    expect(inserted["merged_process_input_keys"]).toBe("{5,6}");
    expect(inserted["injected_process_input_keys"]).toBe("{}");
    expect(inserted["user_email"]).toBe("user@example.com");
    // pipeline_config.max_rete_sessions_saved is deprecated: nothing reads it, and
    // the flow no longer writes it (the column's default stands).
    expect(inserted["max_rete_sessions_saved"]).toBeUndefined();

    const edit = setup();
    fill(edit);
    edit.formState.setValue(0, "pcPipelineConfigTable", ["cfg-9"]);
    expect(await edit.press("pcSavePipelineConfigUF")).toBeNull();
    expect(edit.posts).toHaveLength(1);
    expect(edit.posts[0]!.body["fromClauses"]).toEqual([{ table: "update/pipeline_config" }]);
    expect((edit.posts[0]!.body["data"] as Record<string, unknown>[])[0]!["key"]).toBe("cfg-9");
  });

  it("deletes the selected configuration and clears the table behind it", async () => {
    const h = setup();
    h.formState.setValue(0, "key", ["cfg-9"]);
    h.formState.setValue(0, "pcPipelineConfigTable", ["cfg-9"]);
    expect(await h.press("deletePipelineConfig")).toBeNull();
    expect(h.posts).toHaveLength(1);
    expect(h.posts[0]!.body["fromClauses"]).toEqual([{ table: "delete/pipeline_config" }]);
    const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    expect(row["key"]).toBe("cfg-9");
    // **The Dart encodes the payload before clearing the selection and this
    // clears first, so `pcPipelineConfigTable` is absent here and present
    // there.** `delete/pipeline_config` declares `ColumnKeys: []string{"key"}`
    // (`jets/datatable/sql_stmts.go`), so the server reads one column and the
    // difference cannot be observed. The other order would be observable: the
    // Dart clears the selection whether or not the delete succeeds.
    expect(row["pcPipelineConfigTable"]).toBeUndefined();
  });

  it("saves a process input from the dialog, adding or updating on the same test the Dart uses", async () => {
    // `addProcessInputOk` is not one of the 58: it lives in
    // `modules/actions/config_delegates.dart` because the dialogs carry their own
    // delegate. Its add/update test is on `key` *unpacked or not* — the Dart reads
    // `formState.getValue(0, FSK.key) != null` rather than `unpack(...)`, which is
    // why the guard here is `isNull` where `pcSavePipelineConfigUF`'s is
    // `isNullOrEmpty`.
    const add = setup();
    add.formState.setValue(0, "client", ["acme"]);
    add.formState.setValue(0, "org", ["north"]);
    add.formState.setValue(0, "source_type", ["file"]);
    add.formState.setValue(0, "object_type", ["Claim"]);
    add.formState.setValue(0, "table_name", ["claims"]);
    add.formState.setValue(0, "lookback_periods", "0");
    expect(await add.press("addProcessInputOk")).toBeNull();
    expect(add.posts[0]!.body["fromClauses"]).toEqual([{ table: "process_input" }]);
    expect((add.posts[0]!.body["data"] as Record<string, unknown>[])[0]!["org"]).toBe("north");

    const update = setup();
    update.formState.setValue(0, "key", "pi-3");
    update.formState.setValue(0, "source_type", ["domain_table"]);
    expect(await update.press("addProcessInputOk")).toBeNull();
    expect(update.posts[0]!.body["fromClauses"]).toEqual([{ table: "update2/process_input" }]);
    // An org belongs to a file or a database table and to nothing else, so the
    // Dart blanks it for every other source type.
    expect((update.posts[0]!.body["data"] as Record<string, unknown>[])[0]!["org"]).toBe("");
  });

  it("refuses to save a process input with no source type", async () => {
    const h = setup();
    h.formState.setValue(0, "client", ["acme"]);
    expect(await h.press("addProcessInputOk")).toBe(
      "Cannot save this data source: its source type is not set.",
    );
    expect(h.posts).toHaveLength(0);
  });

  it("derives the registry key from four values, and clears it when one is missing", async () => {
    const h = setup();
    h.formState.setValue(0, "process_name", "loadFile");
    h.formState.setValue(0, "object_type", "Claim");
    h.formState.setValue(0, "table_name", "claims");
    h.formState.setValue(0, "source_type", "file");
    await h.press("pcSetProcessInputRegistryKey");
    expect(h.formState.getValue(0, "pcProcessInputRegistry")).toBe("loadFileClaimclaimsfile");
    expect(h.formState.getValue(0, "pcProcessInputRegistry4MI")).toBe("loadFileClaimclaimsfile");

    // The Dart removes both keys and returns rather than concatenating nulls into
    // a key that would match no row. A `template` with a missing key substitutes
    // the empty string, so the guard is what stops a plausible-looking wrong key.
    const partial = setup();
    partial.formState.setValue(0, "process_name", "loadFile");
    await partial.press("pcSetProcessInputRegistryKey");
    expect(partial.formState.getValue(0, "pcProcessInputRegistry")).toBeUndefined();
    expect(partial.formState.getValue(0, "pcProcessInputRegistry4MI")).toBeUndefined();
  });

  it("saves on Next from the summary and returns to the table, and carries its default values and digit-only inputs", () => {
    // **Until 2026-10-01 the summary was the flow's end state**, with *Save &
    // Done* as `ufCompleted`; it now returns to the table, and the schema
    // forbids a transition on an end state, so it is an ordinary state whose
    // default is the table.
    const summary = pipelineConfigFormsDoc.forms.pcSummaryUF;
    expect(summary.actions.map((a) => [a.action, a.label])).toEqual([
      ["ufPrevious", "Previous"],
      ["pcCancelToList", "Cancel"],
      ["ufNext", "Save"],
    ]);
    const state = setup().flow.states["summaryUF"]!;
    expect("isEnd" in state && state.isEnd).toBeFalsy();
    expect("defaultNextState" in state && state.defaultNextState).toBe("select_pipeline_config");
    // `defaultValue` and `digitsOnly`, built here because this flow is their only consumer: four
    // `defaultValue` sites in the 50-form corpus and two `digitsOnly`, all six on
    // these twelve forms.
    const ruleConfig = summary.rows.flat().find((f) => "key" in f && f.key === "rule_config_json");
    expect(ruleConfig).toMatchObject({ defaultValue: "[]", isReadOnly: true });
    const lookback = pipelineConfigFormsDoc.forms.pcNewProcessInputDialog.rows
      .flat()
      .find((f) => "key" in f && f.key === "lookback_periods");
    expect(lookback).toMatchObject({ defaultValue: "0", textRestriction: "digitsOnly" });
  });
});

/**
 * `fileMappingUF`, the flow above the worksheet.
 *
 * **Two states and four arms, and three of the four are reached from the table
 * rather than from a state** — which is the shape predicted earlier and
 * this is the seventh flow to meet. `fmFileMappingTableUF` carries all three
 * kinds the dispatcher reads: a `showScreen` into `mapFileUF`, a `showDialog`
 * that opens `loadRawRowsDialog`, and a `doAction` naming `downloadMapping`.
 *
 * **The two escapes are driven here rather than only resolved**, for the reason
 * the `homeFiltersUF` block gives: what they produce — a CSV the browser saves, and a payload
 * the server parses — is not visible from the document, and the document is the
 * only thing the set checks look at.
 */
describe("file_mapping, end to end", () => {
  const registry: EscapeRegistry = {
    ...emptyRegistry,
    actions: { downloadMapping, loadRawRows },
  };
  const setup = (read?: ActionHost["read"]) =>
    harness(
      fileMappingFlowDoc,
      fileMappingActionsDoc,
      fileMappingFormsDoc,
      registry,
      undefined,
      read,
    );

  /** What a selected row of `fmInputSourceMappingUF` publishes. */
  const selectSource = (h: ReturnType<typeof setup>) => {
    h.formState.setValue(0, "fmInputSourceMappingUF", ["17"]);
    h.formState.setValue(0, "client", ["ACME"]);
    h.formState.setValue(0, "org", ["EAST"]);
    h.formState.setValue(0, "object_type", ["claim"]);
    h.formState.setValue(0, "table_name", ["acme_east_claim"]);
  };

  it("will not advance until a file configuration is selected", async () => {
    const h = setup();
    expect(h.at()).toBe("select_source_config");
    expect(validateForm(h.formFor("select_source_config"), h.formState, 0).map((e) => e.message)).toEqual([
      "A file configuration must be selected.",
    ]);
    // `stay()` with no message, as `load_config` above: the engine leaves the
    // errors to the caller's list rather than putting a banner over them.
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_source_config");
  });

  it("unpacks all four of the selection's columns on the way through", async () => {
    const h = setup();
    selectSource(h);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("file_mapping");
    // Each arrived as a one-element list from the table's `formStateBinding` and
    // is a scalar now. `table_name` is the one that matters most: the second
    // state's table filters `process_mapping` on it, and a `["x"]` there would
    // match nothing (`fmFileMappingTableUF.tc.json`, its `where`).
    for (const [key, value] of [
      ["client", "ACME"],
      ["org", "EAST"],
      ["object_type", "claim"],
      ["table_name", "acme_east_claim"],
    ]) {
      expect(h.formState.getValue(0, key!)).toBe(value);
    }
  });

  it("ends on file_mapping, which offers Previous only", () => {
    // **No *Done* since 2026-10-02** (a product
    // decision). It was `ufCompleted`, which left the flow for `returnTo`; the way
    // back is *Previous* to the source table, and *Close* there leaves the flow.
    // The state stays `isEnd`: an end state need not offer `ufCompleted`
    // (`mapFileUF`'s `fmMappingFormUF` does not either), while a non-end one must
    // declare a `defaultNextState` no button would use.
    const h = setup();
    expect(h.flow.states["file_mapping"]!.isEnd).toBe(true);
    expect(h.formFor("file_mapping").actions.map((a) => a.action)).toEqual(["ufPrevious"]);
  });

  it("goes back from file_mapping to the source table, and does not exit", async () => {
    const h = setup();
    selectSource(h);
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("file_mapping");
    expect(await h.press("ufPrevious")).toBeNull();
    expect(h.at()).toBe("select_source_config");
    expect(h.events).not.toContain("exit");
  });

  it("downloads the mapping as a csv, quoting every cell and skipping nulls", async () => {
    const rows = [
      ["ACME", "EAST", "claim", "hc:dob", "DOB", "to_date", null, null, null],
      ["ACME", "EAST", "claim", "hc:id", "MEMBER_ID", null, null, "0", "id required"],
    ];
    const reads: unknown[] = [];
    const h = setup(async (request) => {
      reads.push(request);
      return rows;
    });
    selectSource(h);

    expect(await h.press("downloadMapping")).toBeNull();

    // **The three `unpack`s are what this asserts.** The where clauses carry
    // scalars; a selection published as `["ACME"]` would send `values: [["ACME"]]`
    // and match no row, with a 200 and an empty file.
    const body = (reads[0] as { body: Record<string, unknown> }).body;
    expect(body["whereClauses"]).toEqual([
      { table: "source_config", column: "client", values: ["ACME"] },
      { table: "source_config", column: "org", values: ["EAST"] },
      { table: "source_config", column: "object_type", values: ["claim"] },
      { table: "source_config", column: "table_name", joinWith: "process_mapping.table_name" },
    ]);

    expect(h.downloads).toHaveLength(1);
    expect(h.downloads[0]!.fileName).toBe("mapping.csv");
    expect(h.downloads[0]!.content.split("\n")).toEqual([
      '"client","org","object_type","data_property","input_column","function_name","argument","default_value","error_message"',
      '"ACME","EAST","claim","hc:dob","DOB","to_date",,,',
      '"ACME","EAST","claim","hc:id","MEMBER_ID",,,"0","id required"',
      "",
    ]);
  });

  it("says the read failed rather than saving an empty file", async () => {
    const h = setup(async () => null);
    selectSource(h);
    // Null rather than the message, which is the Dart's: `downloadMapping`
    // returns null from every branch and shows a snackbar
    // (`file_mapping/form_action_helpers.dart`, `downloadMapping`).
    expect(await h.press("downloadMapping")).toBeNull();
    expect(h.events).toContain("notify:error:Unknown Error reading data from table");
    expect(h.downloads).toEqual([]);
  });

  it("posts the pasted text as one row and closes the dialog", async () => {
    const h = setup();
    h.formState.setValue(0, "raw_rows", "client,org\nACME,EAST\n");
    h.formState.setValue(0, "table_name", "acme_east_claim");

    expect(await h.press("loadRawRows.Ok")).toBeNull();
    expect(h.posts).toHaveLength(1);
    expect(h.posts[0]!.body["action"]).toBe("insert_raw_rows");
    expect(h.posts[0]!.body["fromClauses"]).toEqual([{ table: "raw_rows/process_mapping" }]);
    // The whole of form state as one row, `user_email` written in first — which
    // is what `InsertRawRows` reads before it parses anything
    // (`jets/datatable/data_table_action.go`, `InsertRawRows`).
    const data = h.posts[0]!.body["data"] as Record<string, unknown>[];
    expect(data).toHaveLength(1);
    expect(data[0]!["user_email"]).toBe("user@example.com");
    expect(data[0]!["raw_rows"]).toBe("client,org\nACME,EAST\n");
    expect(h.events).toContain("close");
  });

  it("records the server's message under serverError and closes anyway", async () => {
    const h = setup();
    // `postInsertRows` pops on every branch, which is why the dialog goes away
    // and the message is left in form state for the screen behind it
    // (`modules/actions/delegate_helpers.dart`, `postInsertRows`).
    const actions = ActionDocumentSchema.parse(fileMappingActionsDoc) as ActionDocument;
    const { message: outcome } = await runAction({
      action: actions.actions["loadRawRows.Ok"]!,
      host: {
        validate: () => true,
        confirm: async () => true,
        post: async () => ({ statusCode: 409 }),
        read: async () => [],
        download: () => undefined,
        query: async () => null,
        notify: () => undefined,
        setBusy: () => undefined,
        goToState: () => undefined,
        close: () => undefined,
        userEmail: () => "user@example.com",
        now: () => 0,
      },
      formState: h.formState,
      field,
      registry,
      flowKey: "fileMappingUF",
    });
    expect(outcome).toBe("Duplicate record. Please verify.");
    expect(h.formState.getValue(0, "serverError")).toBe("Duplicate record. Please verify.");
  });

  it("its dialog form is named by a table, not by a state", () => {
    const h = setup();
    // A form named by a table, and the last of the four forms the flow corpus calls
    // *unreferenced*. Two states, three forms; `loadRawRowsDialog` is
    // `fmFileMappingTableUF`'s `loadRawRows` `configForm`.
    const named = Object.values(h.flow.states).map((state) => state.formConfig);
    expect(named.sort()).toEqual(["fmFileMappingUF", "fmSelectSourceConfigUF"]);
    expect(Object.keys(h.forms.forms)).toHaveLength(3);
    expect(h.forms.forms["loadRawRowsDialog"]!.actions.map((a) => a.action)).toEqual([
      "loadRawRows.Ok",
      "dialogCancel",
    ]);
  });

  it("closes on cancel and posts nothing", async () => {
    const h = setup();
    expect(await h.press("dialogCancel")).toBeNull();
    expect(h.posts).toEqual([]);
    expect(h.events).toEqual(["close"]);
  });
});


/**
 * `sourceConfigUF`, the last of the nine.
 *
 * **Twelve states, twelve forms, four tables and six arms** — the largest state
 * graph in the corpus and the only flow that reaches every corner of the
 * conditional vocabulary. What is driven here rather than only asserted on the
 * document is the arithmetic no reader would check by eye: which of the nine file
 * types nulls which columns, and which of the two save targets a run picks.
 */
describe("configure_files, end to end", () => {
  const registry: EscapeRegistry = {
    ...emptyRegistry,
    actions: { readXlsxSheetOption, saveSourceConfigForFileType, previewSourceConfigPurge },
    validators: { sourceConfigFormValidator },
  };
  /**
   * `count` is what `domainKeyCheckCountForTable` answers after a save: the
   * number of the saved table's file registrations whose domain keys are not the
   * configuration's (2026-12-03). `"0"` returns to the table, as a save always
   * did; anything else goes to `check_domain_keys`.
   */
  /** What `previewSourceConfigPurge` reads: the plan of purging the selected row, one session. */
  const scPlan = {
    client: "ACME",
    org: "EAST",
    object_type: "claim",
    sessions: [{ session_id: "s1", client: "ACME", reads_session: "", object_type: "claim", active: false }],
    tables: [{ table: "source_config", rows: 1 }],
    staging_tables: ["acme_east_claim"],
    blockers: [],
    script: "process_config/acme_workspace_init_db.sql",
  };
  const setup = (count = "0") =>
    harness(sourceConfigFlowDoc, sourceConfigActionsDoc, sourceConfigFormsDoc, registry, async () => ({ count }),
      async () => [scPlan as unknown as JetsRow]);

  /** One row of `scSourceConfigKey`, as its `formStateBinding` publishes it. */
  const selectExisting = (
    h: ReturnType<typeof setup>,
    overrides: Record<string, string | null> = {},
  ) => {
    const row: Record<string, string | null> = {
      scSourceConfigKey: "42",
      key: "42",
      client: "ACME",
      org: "EAST",
      object_type: "claim",
      table_name: "acme_east_claim",
      domain_keys_json: null,
      code_values_mapping_json: null,
      input_columns_json: null,
      input_columns_positions_csv: null,
      input_format: "csv",
      is_part_files: "0",
      input_format_data_json: null,
      schema_provider_json: null,
      // Release 4.0.4. A yes, so *+ Add*'s empty snapshot below proves it cleared.
      is_cumulative: "1",
      ...overrides,
    };
    for (const [key, value] of Object.entries(row)) {
      // Every secondary key arrives as a one-element list — `resetSecondaryKeys`
      // (`components/data_table_source.dart`) — which is what the twelve `fromKey`
      // steps of `scSelectSourceConfigUF` exist to undo.
      h.formState.setValue(0, key, value === null ? null : [value]);
    }
  };

  /**
   * **Since 2026-10-01**: the flow opens on
   * the source configuration table, *+ Add* jumps to the add page, *Edit* is the
   * table page's Next, and *Save* on the summary returns to the table.
   * Every case below that walked the add-or-edit option step starts from the
   * table instead.
   */
  it("opens on the table, where + Add goes to the add page and Edit to the file type", async () => {
    const h = setup();
    expect(h.at()).toBe("select_source_config");
    expect(h.formFor("select_source_config").actions.map((a) => [a.action, a.label])).toEqual([
      ["ufCancel", "Close"],
      ["ufNext", "Edit"],
    ]);
    expect(await h.press("scGoToAddSourceConfig")).toBeNull();
    expect(h.at()).toBe("add_source_config");
    // *Previous* from the add page is the table, which is what a jump to a page
    // the stack has not visited records.
    expect(await h.press("ufPrevious")).toBeNull();
    expect(h.at()).toBe("select_source_config");

    const g = setup();
    selectExisting(g);
    expect(await g.press("ufNext")).toBeNull();
    expect(g.at()).toBe("select_file_type_option");
  });

  it("saves from the summary back onto the table, for an add and for an edit", async () => {
    const walk = async (h: ReturnType<typeof setup>) => {
      h.formState.setValue(0, "input_format", ["csv"]);
      await h.press("ufNext");
      expect(h.at()).toBe("select_single_or_multi_part_file");
      h.formState.setValue(0, "scSingleOrMultiPartFileOption", ["scSingleFileOption"]);
      // `edit_feed_profile` since 2026-11-21: the feed profile's page, after the
      // schema provider's.
      for (const state of ["edit_domain_keys", "edit_code_value_mapping", "add_schema_provider_json", "edit_feed_profile", "confirm_state"]) {
        await h.press("ufNext");
        expect(h.at()).toBe(state);
      }
      expect(await h.press("ufNext")).toBeNull();
      expect(h.at()).toBe("select_source_config");
      expect(h.visited()).toEqual(["select_source_config"]);
      expect(h.events).not.toContain("exit");
    };

    const add = setup();
    await add.press("scGoToAddSourceConfig");
    add.formState.setValue(0, "client", "ACME");
    add.formState.setValue(0, "org", "EAST");
    add.formState.setValue(0, "object_type", "claim");
    await add.press("ufNext");
    await walk(add);
    expect(add.posts.map((p) => p.body["fromClauses"])).toEqual([[{ table: "source_config" }]]);

    const edit = setup();
    selectExisting(edit);
    await edit.press("ufNext");
    await walk(edit);
    expect(edit.posts.map((p) => p.body["fromClauses"])).toEqual([[{ table: "update/source_config" }]]);
    // The save clears the table's selection, as Cancel does (below).
    expect(edit.formState.getValue(0, "scSourceConfigKey") ?? null).toBeNull();
  });

  it("goes from the save to the domain key check when the saved table's files need a repair", async () => {
    const h = setup("3");
    selectExisting(h);
    await h.press("ufNext");
    h.formState.setValue(0, "input_format", ["csv"]);
    await h.press("ufNext");
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", ["scSingleFileOption"]);
    for (let i = 0; i < 5; i += 1) await h.press("ufNext");
    expect(h.at()).toBe("confirm_state");
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("check_domain_keys");
    // The table name is kept for the check page, whose table and Repair read it,
    // although clearing the selection cleared `table_name`.
    expect(h.formState.getValue(0, "dk_check_table_name")).toBe("acme_east_claim");
    expect(h.formFor("check_domain_keys").actions.map((a) => a.action)).toEqual([
      "ufNext",
      "scRepairDomainKeysUF",
    ]);
    expect(await h.press("scRepairDomainKeysUF")).toBeNull();
    const repair = h.posts[1]!.body;
    expect(repair["action"]).toBe("insert_rows");
    expect(repair["fromClauses"]).toEqual([{ table: "repair/input_registry_domain_keys" }]);
    expect(repair["data"]).toEqual([{ table_name: "acme_east_claim" }]);
    expect(h.at()).toBe("select_source_config");
  });

  it("skips the domain key check back to the table, repairing nothing", async () => {
    const h = setup("1");
    await h.press("scGoToAddSourceConfig");
    h.formState.setValue(0, "client", "ACME");
    h.formState.setValue(0, "org", "EAST");
    h.formState.setValue(0, "object_type", "claim");
    await h.press("ufNext");
    h.formState.setValue(0, "input_format", ["csv"]);
    await h.press("ufNext");
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", ["scSingleFileOption"]);
    for (let i = 0; i < 6; i += 1) await h.press("ufNext");
    expect(h.at()).toBe("check_domain_keys");
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_source_config");
    expect(h.posts).toHaveLength(1);
  });

  it("cancels from any page of the wizard back to the table, not out of the flow", async () => {
    const h = setup();
    selectExisting(h);
    await h.press("ufNext");
    expect(h.at()).toBe("select_file_type_option");
    expect(await h.press("scCancelToList")).toBeNull();
    expect(h.at()).toBe("select_source_config");
    expect(h.events).not.toContain("exit");
    // The edited record is no longer selected (since
    // 2026-10-01; `FlowRunner.addReturn.test.tsx` has why), so *Edit* is refused
    // until a row is ticked again.
    expect(h.formState.getValue(0, "scSourceConfigKey") ?? null).toBeNull();
    await h.press("ufNext");
    expect(h.at()).toBe("select_source_config");
    for (const [key, state] of Object.entries(h.flow.states)) {
      const actions = h.forms.forms[state.formConfig]!.actions.map((a) => a.action);
      // `check_domain_keys` comes after the save, so there is nothing to cancel:
      // its *Skip* returns to the table (2026-12-03).
      if (key === "select_source_config" || key === "check_domain_keys") expect(actions).not.toContain("scCancelToList");
      else expect([key, actions.includes("scCancelToList")]).toEqual([key, true]);
      expect([key, actions.includes("ufCompleted")]).toEqual([key, false]);
    }
  });

  it("starts + Add empty after an edit, so the save inserts", async () => {
    // **The insert-or-update key.** `saveSourceConfigForFileType`
    // updates whenever `key` is set, and a flow run holds one form state, so
    // *edit → back to the table → + Add → Save* would update the record just
    // edited. Every page the edit path can write to is filled in below; *+ Add*
    // must then leave **nothing** behind, which is the claim the clear-state list
    // makes — not merely that `key` is gone.
    const h = setup();
    selectExisting(h, {
      input_format: "xlsx",
      input_format_data_json: '{"currentSheet": "Sheet2"}',
      domain_keys_json: '{"member":["id"]}',
      code_values_mapping_json: "{}",
      schema_provider_json: "{}",
      feed_profile_json: '{"declared_by":"a","declared_at":"2026-11-21"}',
    });
    h.formState.addSelectedRow(0, "scSourceConfigKey", "42", ["42"]);
    await h.press("ufNext");
    expect(h.formState.getValue(0, "currentSheet")).toBe("Sheet2");
    h.formState.setValue(0, "input_format", ["xlsx"]);
    h.formState.addSelectedRow(0, "input_format", "xlsx", ["xlsx"]);
    await h.press("ufNext");
    expect(h.at()).toBe("edit_xlsx_options");
    await h.press("ufNext");
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", ["scSingleFileOption"]);
    h.formState.addSelectedRow(0, "scSingleOrMultiPartFileOption", "scSingleFileOption", ["s"]);
    h.formState.setValue(0, "input_columns_json", '["a"]');
    h.formState.setValue(0, "input_columns_positions_csv", "a,0,3");
    // Five pages to the summary since 2026-11-21, the feed profile's included.
    for (let i = 0; i < 5; i += 1) await h.press("ufNext");
    expect(h.at()).toBe("confirm_state");
    await h.press("ufNext");
    expect(h.at()).toBe("select_source_config");
    expect(h.posts.at(-1)!.body["fromClauses"]).toEqual([{ table: "update/source_config" }]);

    await h.press("scGoToAddSourceConfig");
    expect(h.at()).toBe("add_source_config");
    expect(h.formState.snapshot(0)).toEqual({});
    for (const table of ["scSourceConfigKey", "input_format", "scSingleOrMultiPartFileOption"]) {
      expect([table, h.formState.selectedRows(0, table)]).toEqual([table, []]);
    }

    h.formState.setValue(0, "client", "ACME");
    h.formState.setValue(0, "org", "WEST");
    h.formState.setValue(0, "object_type", "claim");
    await h.press("ufNext");
    h.formState.setValue(0, "input_format", ["csv"]);
    await h.press("ufNext");
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", ["scSingleFileOption"]);
    // Six since 2026-11-21: the feed profile's page is one more before the Save.
    for (let i = 0; i < 6; i += 1) await h.press("ufNext");
    expect(h.at()).toBe("select_source_config");
    const inserted = h.posts.at(-1)!.body;
    expect(inserted["fromClauses"]).toEqual([{ table: "source_config" }]);
    const row = (inserted["data"] as Record<string, unknown>[])[0]!;
    // Nothing of the edited record rides along into the new one.
    for (const key of ["key", "domain_keys_json", "code_values_mapping_json", "schema_provider_json", "currentSheet"]) {
      expect([key, row[key]]).toEqual([key, undefined]);
    }
    // The feed profile is always sent (`sourceConfig.ts`), so the edited
    // record's arrives as the empty text, not as its profile.
    expect(row["feed_profile_json"]).toBe("");
  });

  it("routes each of the nine file types to the page it needs", async () => {
    for (const [fileType, next] of [
      ["csv", "select_single_or_multi_part_file"],
      ["headerless_csv", "edit_csv_headers"],
      ["headerless_csv_with_schema_provider", "select_single_or_multi_part_file"],
      ["xlsx", "edit_xlsx_options"],
      ["headerless_xlsx", "edit_xlsx_options"],
      ["fixed_width", "edit_fixed_width_layout"],
      ["fixed_width_with_schema_provider", "select_single_or_multi_part_file"],
      ["parquet", "select_single_or_multi_part_file"],
      ["parquet_select", "edit_csv_headers"],
    ] as const) {
      const h = setup();
      await h.press("scGoToAddSourceConfig");
      expect(h.at()).toBe("add_source_config");
      h.formState.setValue(0, "client", "ACME");
      h.formState.setValue(0, "org", "EAST");
      h.formState.setValue(0, "object_type", "claim");
      await h.press("ufNext");
      expect(h.at()).toBe("select_file_type_option");
      h.formState.setValue(0, "input_format", [fileType]);
      await h.press("ufNext");
      expect([fileType, h.at()]).toEqual([fileType, next]);
    }
  });

  it("leaves the organization out of the table name when there is none", async () => {
    // `makeTableNameFromState` forwards to `makeTableName`
    // (`modules/actions/delegate_helpers.dart`, `makeTableName`), which branches on
    // `org.isNotEmpty`; the coverage document had the three-part template alone,
    // so a *No Organization* data source would have been staged into
    // `acme__claim`.
    const withOrg = setup();
    await withOrg.press("scGoToAddSourceConfig");
    withOrg.formState.setValue(0, "client", "ACME");
    withOrg.formState.setValue(0, "org", "EAST");
    withOrg.formState.setValue(0, "object_type", "claim");
    await withOrg.press("ufNext");
    expect(withOrg.formState.getValue(0, "table_name")).toBe("ACME_EAST_claim");

    const without = setup();
    await without.press("scGoToAddSourceConfig");
    without.formState.setValue(0, "client", "ACME");
    without.formState.setValue(0, "org", "");
    without.formState.setValue(0, "object_type", "claim");
    await without.press("ufNext");
    expect(without.formState.getValue(0, "table_name")).toBe("ACME_claim");
  });

  it("unpacks the selected record and maps its part-file flag", async () => {
    const h = setup();
    expect(h.at()).toBe("select_source_config");
    selectExisting(h, { is_part_files: "1" });
    expect(await h.press("ufNext")).toBeNull();
    expect(h.at()).toBe("select_file_type_option");

    for (const [key, value] of [
      ["key", "42"],
      ["client", "ACME"],
      ["org", "EAST"],
      ["object_type", "claim"],
      ["table_name", "acme_east_claim"],
      ["input_format", "csv"],
    ] as const) {
      expect([key, h.formState.getValue(0, key)]).toEqual([key, value]);
    }
    // `automated` is neither published nor set since 2026-12-03: the column is
    // deprecated, and the save no longer writes it.
    expect(h.formState.getValue(0, "automated") ?? null).toBeNull();
    expect(h.formState.getValue(0, "scSingleOrMultiPartFileOption")).toBe("scMultiPartFileOption");
  });

  it.each([
    // `input_format`, `input_columns_json`, `input_columns_positions_csv` → result
    ["", "[\"a\"]", null, "headerless_csv"],
    ["", null, "a,0,3", "fixed_width"],
    ["", null, null, "csv"],
    ["headerless_csv", null, null, "headerless_csv_with_schema_provider"],
    ["headerless_csv", "[\"a\"]", null, "headerless_csv"],
    ["fixed_width", null, null, "fixed_width_with_schema_provider"],
    ["fixed_width", null, "a,0,3", "fixed_width"],
    ["parquet", null, null, "parquet"],
  ])(
    "infers %s + %s + %s as %s",
    async (format, columns, positions, expected) => {
      // The five-way backward-compatibility branch, as five guarded `set` steps
      // rather than an escape. Sequential guards are equivalent to the Dart's
      // if/else-if chain because each branch writes a value the later guards do
      // not match — which is the property this table exists to hold.
      const h = setup();
      selectExisting(h, {
        input_format: format,
        input_columns_json: columns,
        input_columns_positions_csv: positions,
      });
      await h.press("ufNext");
      expect(h.formState.getValue(0, "input_format")).toBe(expected);
    },
  );

  it("lifts currentSheet out of the record's format options, for xlsx only", async () => {
    const h = setup();
    selectExisting(h, {
      input_format: "headerless_xlsx",
      input_format_data_json: '{"currentSheet": "Sheet2"}',
    });
    await h.press("ufNext");
    expect(h.formState.getValue(0, "input_format_data_json")).toBe('{"currentSheet": "Sheet2"}');
    expect(h.formState.getValue(0, "currentSheet")).toBe("Sheet2");

    // The same blob on a csv record is carried through and not decoded — the
    // `when` guard on the escape step, which is the Dart's `if`.
    const csv = setup();
    selectExisting(csv, { input_format_data_json: '{"currentSheet": "Sheet2"}' });
    await csv.press("ufNext");
    expect(csv.formState.getValue(0, "currentSheet")).toBeUndefined();
  });

  it("says the options blob is not json rather than throwing", async () => {
    const h = setup();
    selectExisting(h, { input_format: "xlsx", input_format_data_json: "{not json" });
    const before = h.at();
    const outcome = await h.press("ufNext");
    // The Dart's message, mislabelled at source and reproduced.
    expect(String(outcome)).toContain("Input column names is not a valid json");
    // **And the flow stays put — fixed 2026-08-26.**
    //
    // ~~It moved on anyway, in both apps.~~ `ufNext` ran the state action,
    // `print`ed the error and advanced (`modules/actions/user_flow_actions.dart`,
    // `ActionKeys.ufNext`), and `step` returned the outcome beside the *new*
    // position — so the message reached the screen and the user was on the next
    // page regardless. This assertion was the one place that behaviour was
    // pinned rather than implicit, which is why it is the test that had to change
    // when the entry was decided.
    //
    // **This arm is the corpus's only state action that can fail on data rather
    // than on a server**, so it is also the only end-to-end place the fix is
    // observable without stubbing a failure.
    expect(h.at()).toBe(before);
    // Named as well as compared, so a future change that moves *both* the state
    // and the expectation cannot pass silently.
    expect(h.at()).toBe("select_source_config");
  });

  it("writes the sheet back as the record's format options", async () => {
    const h = setup();
    await h.press("scGoToAddSourceConfig");
    h.formState.setValue(0, "client", "ACME");
    h.formState.setValue(0, "org", "EAST");
    h.formState.setValue(0, "object_type", "claim");
    await h.press("ufNext");
    h.formState.setValue(0, "input_format", ["xlsx"]);
    await h.press("ufNext");
    expect(h.at()).toBe("edit_xlsx_options");
    h.formState.setValue(0, "currentSheet", "2");
    await h.press("ufNext");
    expect(h.formState.getValue(0, "input_format_data_json")).toBe('{"currentSheet": "2"}');
  });

  it("saves on Next from the summary, which is no longer an end state", () => {
    // **Until 2026-10-01 `confirm_state` was the flow's end**, with *Save & Done*
    // as `ufCompleted`; it now returns to the table, and an end state
    // cannot transition, so it is an ordinary state whose default is the table.
    const h = setup();
    const state = h.flow.states["confirm_state"]!;
    expect("isEnd" in state && state.isEnd).toBeFalsy();
    expect("defaultNextState" in state && state.defaultNextState).toBe("select_source_config");
    expect(h.formFor("confirm_state").actions.map((a) => [a.action, a.label])).toEqual([
      ["ufPrevious", "Previous"],
      ["scCancelToList", "Cancel"],
      ["ufNext", "Save"],
    ]);
  });


  it.each([
    ["xlsx", { input_columns_json: null, input_columns_positions_csv: null }],
    ["headerless_xlsx", { input_columns_positions_csv: null }],
    ["csv", { input_columns_json: null, input_columns_positions_csv: null, input_format_data_json: "" }],
    ["parquet", { input_columns_json: null, input_columns_positions_csv: null, input_format_data_json: "" }],
    ["headerless_csv", { input_columns_positions_csv: null, input_format_data_json: "" }],
    ["parquet_select", { input_columns_positions_csv: null, input_format_data_json: "" }],
    [
      "headerless_csv_with_schema_provider",
      {
        input_format: "headerless_csv",
        input_columns_json: null,
        input_columns_positions_csv: null,
        input_format_data_json: "",
      },
    ],
    ["fixed_width", { input_columns_json: null, input_format_data_json: "" }],
    [
      "fixed_width_with_schema_provider",
      {
        input_format: "fixed_width",
        input_columns_json: null,
        input_columns_positions_csv: null,
        input_format_data_json: "",
      },
    ],
  ])("posts %s with the columns its file type does not use nulled", async (format, expected) => {
    const h = setup();
    h.formState.setValue(0, "input_format", format);
    h.formState.setValue(0, "input_columns_json", '["a"]');
    h.formState.setValue(0, "input_columns_positions_csv", "a,0,3");
    h.formState.setValue(0, "input_format_data_json", '{"currentSheet": "0"}');
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", "scSingleFileOption");

    expect(await h.press("addSourceConfig.ok")).toBeNull();
    const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    expect(row).toMatchObject({ input_format: format, ...expected });
  });

  it("chooses insert or update by whether a record was selected", async () => {
    const add = setup();
    add.formState.setValue(0, "input_format", "csv");
    add.formState.setValue(0, "scSingleOrMultiPartFileOption", "scSingleFileOption");
    await add.press("addSourceConfig.ok");
    expect(add.posts[0]!.body["fromClauses"]).toEqual([{ table: "source_config" }]);

    const edit = setup();
    edit.formState.setValue(0, "input_format", "csv");
    edit.formState.setValue(0, "scSingleOrMultiPartFileOption", "scSingleFileOption");
    edit.formState.setValue(0, "key", "42");
    await edit.press("addSourceConfig.ok");
    expect(edit.posts[0]!.body["fromClauses"]).toEqual([{ table: "update/source_config" }]);
  });

  it("sends is_part_files as the number the column holds", async () => {
    for (const [option, value] of [
      ["scSingleFileOption", 0],
      ["scMultiPartFileOption", 1],
    ] as const) {
      const h = setup();
      h.formState.setValue(0, "input_format", "csv");
      h.formState.setValue(0, "scSingleOrMultiPartFileOption", option);
      await h.press("addSourceConfig.ok");
      const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
      expect([option, row["is_part_files"]]).toEqual([option, value]);
    }
  });

  it("refuses to save a file type or a part-file option it does not know", async () => {
    const h = setup();
    h.formState.setValue(0, "input_format", "avro");
    h.formState.setValue(0, "scSingleOrMultiPartFileOption", "scSingleFileOption");
    expect(await h.press("addSourceConfig.ok")).toBe("error");

    const g = setup();
    g.formState.setValue(0, "input_format", "csv");
    expect(await g.press("addSourceConfig.ok")).toBe("error");
    expect(g.posts).toEqual([]);
  });

  it("clears every key the delete removes, after the request has been built", async () => {
    // **The original clear-after-build mechanism, on the corpus's longest list.** The Dart
    // encodes the body and *then* empties the map, so the payload is the whole
    // record and the state is empty afterwards — thirteen keys, not the six the
    // coverage document listed.
    //
    // **The delete is the source configuration's *Purge* since 2026-12-04**: it
    // posts the row's key, unwrapped, and the sessions its preview listed, and
    // the server reads the rest of the row itself.
    const h = setup();
    selectExisting(h, { domain_keys_json: '{"member":["id"]}', schema_provider_json: "{}" });

    expect(await h.press("deleteSourceConfig")).toBeNull();
    const row = (h.posts[0]!.body["data"] as Record<string, unknown>[])[0]!;
    expect(h.posts[0]!.body["action"]).toBe("purge_source_config");
    expect(row).toEqual({ key: "42", expected: ["s1"] });
    expect(h.formState.getValue(0, "sc_purge_expected")).toBeUndefined();
    expect(h.formState.getValue(0, "sc_purge_preview")).toBeUndefined();
    for (const key of [
      "scSourceConfigKey",
      "key",
      "client",
      "org",
      "object_type",
      "input_format",
      "scSingleOrMultiPartFileOption",
      "is_part_files",
      "input_columns_json",
      "input_columns_positions_csv",
      "domain_keys_json",
      "code_values_mapping_json",
      "schema_provider_json",
    ]) {
      expect([key, h.formState.getValue(0, key)]).toEqual([key, undefined]);
    }
  });

  it("drops the staging table by name, unpacked", async () => {
    const h = setup();
    h.formState.setValue(0, "table_name", ["acme_east_claim"]);
    expect(await h.press("dropTable")).toBeNull();
    expect(h.posts[0]!.body["action"]).toBe("drop_table");
    expect(h.posts[0]!.body["data"]).toEqual([
      { schemaName: "public", tableName: "acme_east_claim" },
    ]);
  });

  it("requires the input columns only for the file types that have no header", () => {
    const h = setup();
    const form = h.forms.forms["scEditFileHeadersUF"]!;
    const escape = { validate: sourceConfigFormValidator, flowKey: "sourceConfigUF" };

    h.formState.setValue(0, "input_format", "csv");
    expect(validateForm(form, h.formState, 0, escape)).toEqual([]);

    h.formState.setValue(0, "input_format", "headerless_csv");
    expect(validateForm(form, h.formState, 0, escape).map((e) => e.message)).toEqual([
      "Input column names must be provided",
    ]);

    h.formState.setValue(0, "input_columns_json", "not json");
    expect(validateForm(form, h.formState, 0, escape)[0]!.message).toContain(
      "Input column names is not a valid json",
    );

    h.formState.setValue(0, "input_columns_json", '["a"]');
    expect(validateForm(form, h.formState, 0, escape)).toEqual([]);
  });

  it("refuses a client name of one character, as the Dart does", () => {
    const h = setup();
    const form = h.forms.forms["scAddSourceConfigUF"]!;
    const escape = { validate: sourceConfigFormValidator, flowKey: "sourceConfigUF" };
    h.formState.setValue(0, "object_type", "claim");

    h.formState.setValue(0, "client", "A");
    expect(validateForm(form, h.formState, 0, escape).map((e) => e.message)).toEqual([
      "Client name must be selected.",
    ]);
    h.formState.setValue(0, "client", "ACME");
    // The org dropdown accepts its own empty value, which is a recorded
    // divergence: the Dart tells a valueless prompt from an explicit *No
    // Organization* and `DropdownItemSchema.value` cannot.
    expect(validateForm(form, h.formState, 0, escape)).toEqual([]);
  });
});

describe("the emitted form schema", () => {
  it("matches the committed artifact", async () => {
    const { readFileSync, writeFileSync } = await import("node:fs");
    const { fileURLToPath } = await import("node:url");
    const { emitJsonSchema } = await import("./form");
    const path = fileURLToPath(new URL("./form.schema.json", import.meta.url));
    const emitted = `${JSON.stringify(emitJsonSchema(), null, 2)}\n`;
    if (process.env.UPDATE_SCHEMA === "1") writeFileSync(path, emitted);
    expect(readFileSync(path, "utf8")).toBe(emitted);
  });
});
