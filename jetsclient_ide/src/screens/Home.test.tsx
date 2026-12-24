/**
 * @vitest-environment jsdom
 *
 * **The claim: the front door runs in the app, filtered.**
 *
 * On `WorkspaceRegistry.test.tsx`'s shape, which is on `FlowRunner.test.tsx`'s.
 * Everything below the api client is real and the only stub is `fetch`.
 *
 * ## What this file is mostly about, and why
 *
 * **The request, not the rows.** Three separate filters reach this screen's
 * tables — `homeFilters`, `dataRegistryFilters` and `selectedClient` — and none
 * of them is visible on screen. A screen that dropped all three renders three
 * perfectly correct tables of every client's rows, which is the hazard measured
 * on the execution details screens (deleting `routeParams` failed 3 of 8 cases
 * and passed 5) and the original one of a test that checks only the rows.
 *
 * So the cases below assert the `whereClauses` the table actually posted, and
 * the two mutations that would silence each filter are run and their numbers
 * recorded in the change's description rather than asserted to be caught.
 *
 * ## The harness renders the banners
 *
 * `AppShell` draws them and this tree does not, so a case asserting `role=alert`
 * after a refusal would find a *field* error and pass — one of the three failure
 * modes measured on 2026-08-25. `Banners` supplies the missing region.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes, useParams } from "react-router-dom";

import { ApiClient } from "../api/client";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider, useNotifications } from "../shell/notifications";
import { PromptsProvider } from "../shell/prompts";
import { answerConfirm, answerPrompt } from "../shell/promptsTesting";
import { resetHomeFilters, updateHomeFilters } from "../actions/homeFilters";
import { FormState } from "../datatable/formState";
import { resetSelectedClient, setSelectedClient } from "../shell/selectedClient";
import pipelineExecStatusTable from "../../../jets/workspace_assets/table_configs/pipelineExecStatusTable.tc.json";
import { RELOAD_HINT } from "../userflow/store";
import { Home, documentFindings } from "./Home";

afterEach(() => {
  cleanup();
  resetHomeFilters();
  resetSelectedClient();
  putSchemaEventResponse = { status: 200, body: {} };
  startPendingResponse = { status: 200, body: { pending_count: 0 } };
  loginCapabilities = ["run_pipelines"];
  loginCustomButtons = undefined;
  stageFiles = {};
  schemaEvents = {};
  workspaceTableDocument = pipelineExecStatusTable;
  previewResponse = { status: 200, body: { rows: previewRows } };
  deleteResponse = { status: 200, body: { queued: 2, waiting: ["2002"] } };
  purgePreviewResponse = { status: 200, body: purgePreviewBody };
  purgePreviewGate = null;
});

/**
 * `pipeline_execution_status` rows, positional as the server returns them.
 *
 * Column 10 is `session_id` and column 13 is `failure_details` — the two indices
 * `viewStatusDetails` and `viewFailureDetails` name in `navigationParams`, so
 * getting them wrong here is what the parameter assertions would catch.
 */
const execRows: (string | null)[][] = [
  [
    "1", "pc1", "acme", "loader", "claim", "2026", "8", "25", "failed",
    "s3://in/claims.csv", "sess-1", "req-1", null, "boom: the third shard died",
    "42", "{}", "u@x", "00:01:12", "now",
  ],
];

/** `input_registry` rows. */
const registryRows: (string | null)[][] = [
  ["1", "acme", "acme_org", "claim", "2026", "8", "25", "claim_staging", "sess-1", "File", "s3://in/claims.csv", "u@x", "now", "7"],
];

/**
 * `session_registry_view` rows, positional in `sessionRegistryTable.tc.json`'s
 * column order: session_id, client, source_type, year, month, day, file_key,
 * process_name, status, last_update, deletion_status,
 * deletion_reason, deletion_requested_by, deletion_requested_at,
 * table_data_purged_at, session_num, source_period_key. A live file session, a mapping session with a deletion
 * queued, and a user's tombstone.
 */
const sessionRows: (string | null)[][] = [
  ["1001", "acme", "file", "2026", "11", "1", "s3://in/claims.csv", null, null, "2026-11-01 10:00", null, null, null, null, null, "1001", "7"],
  ["2002", "(unknown)", "domain_table", "2026", "11", "2", null, "map_records", "completed", "2026-11-02 10:00", "pending", "user", "u@x", "2026-11-08 09:00", null, "2002", "7"],
  ["3003", "acme", "file", "2026", "11", null, null, null, null, "2026-11-04 10:00", "done", "user", "u@x", "2026-11-03 09:00", null, "3003", null],
];

/**
 * The three execution pop-ups' tables, positional in their documents' column
 * order: `pipelineExecDetailsTable` (twelve), `cpipesExecDetailsTable` (seven)
 * and `processErrorsTable` (eleven). Each holds one cell no other table here
 * does, so a case can wait for the pop-up's own rows.
 */
const detailRows: (string | null)[][] = [
  ["101", "0", "failed", "shard 0 could not parse row 44", "p1", "load", "12", "4000", "7", "0", "0", "00:00:31"],
];
const statsRows: (string | null)[][] = [["pc1", "reducing01", "8", "220", "44000", "43000", "sess-1"]];
const errorRows: (string | null)[][] = [
  ["11", "1", "pc1", "claim", "CLM-1", "jk-1", "dob", "date of birth is in the future", "sess-1", "0", "now"],
];

/** `process_config` rows, as the Session Registry filters' process list reads them. */
const processRows: (string | null)[][] = [["Map_MedicalClaim"], ["Map_Eligibility"]];

/** What `/dataTable` answers to `resubmit_pipeline`: no run copied with another configuration. */
const resubmitPipelineResponse: { status: number; body: unknown } = {
  status: 200,
  body: { session_id: "9010", pipeline_config_keys: [1], remapped: [] },
};

/** What `/dataTable` answers to `resubmit_sessions_as_pending`. */
const resubmitSessionsResponse: { status: number; body: unknown } = {
  status: 200,
  body: { resubmitted: 1, sessions: ["9009"], no_run: [], already_pending: [] },
};

/**
 * `pipeline_execution_status_archive` rows: the pipelines columns, then archived_at and archive_reason,
 * in `pipelineArchiveTable.tc.json`'s order (26 since *Skipped Steps*, 2026-11-28).
 */
const archiveRows: (string | null)[][] = [
  [
    "9", "pc1", "acme", "map_records", "claim", "2026", "8", "25", "completed",
    "s3://in/old.csv", "sess-9", "in-9", "req-9", null, "42", "{}", "4000", "0", null, null,
    "2 merge_inputs (merge): empty stage", "u@x", "00:02:00", "then", "2026-11-08 09:30", "user",
  ],
];

/**
 * What `preview_session_deletion` answers: the selected file session, and the
 * mapping session reading it, whose run is active. The shape the design agreed;
 * `sessionDeletion.ts`'s `previewRowOf` is the one reader of it.
 */
const previewRows = [
  {
    session_id: "1001", client: "acme", source_type: "file", month_period: null,
    reads_session: "", process_name: "", object_type: "claim", active: false,
  },
  {
    session_id: "2002", client: "(unknown)", source_type: "domain_table", month_period: 313,
    reads_session: "1001", process_name: "map_records", object_type: "claim", active: true,
  },
];
let previewResponse: { status: number; body: unknown } = { status: 200, body: { rows: previewRows } };
let deleteResponse: { status: number; body: unknown } = {
  status: 200,
  body: { queued: 2, waiting: ["2002"] },
};

/**
 * What `preview_purge` answers: the settings, the two cutoffs and the dry
 * run's lines, in the shape `jets/apiserver`'s `previewPurge` writes.
 */
const purgePreviewBody = {
  lines: [
    "Purging all sessions prior to 2026-10-31 07:00:00 +0000 UTC, RETENTION_DAYS 30 (dry run, a preview from the UI: nothing is deleted)",
    "Candidates: 3 sessions past retention, 1 orphan sessions",
    "Session purge: DRY RUN, nothing written: 2 sessions deleted (retention 1, orphan 1), 1 refused (a run pending or submitted), 0 failed",
    "   DRY RUN, nothing written: 4 rows from DomainA",
  ],
  retention_days: 30,
  table_data_days: 20,
  table_data_capped: false,
  audit_retention_days: 0,
  started_at: "2026-11-30T07:00:00Z",
  purge_from: "2026-10-31T07:00:00Z",
  table_data_from: "2026-11-10T07:00:00Z",
  elapsed_ms: 1234,
};
let purgePreviewResponse: { status: number; body: unknown } = { status: 200, body: purgePreviewBody };
/** When set, `preview_purge` is answered only once it resolves: the spinner's case. */
let purgePreviewGate: Promise<void> | null = null;

interface Posted {
  body: Record<string, unknown>;
  path?: string;
}

/**
 * What `/registerFileKey` answers to `put_schema_event_to_s3`. The default is the
 * server's 200 with an empty body; a case that wants the refusal sets a 400 with
 * the message `PutSchemaEventToS3` returns for an empty event.
 */
let putSchemaEventResponse: { status: number; body: unknown } = { status: 200, body: {} };

/** What `/dataTable` answers to `start_pending_tasks`, *Check Pending*'s post. */
let startPendingResponse: { status: number; body: unknown } = { status: 200, body: { pending_count: 0 } };

/** The signed-in user's capabilities; one case removes `run_pipelines`. */
let loginCapabilities = ["run_pipelines"];

/** The login response's `custom_buttons`; absent unless a case sets it. */
let loginCustomButtons: unknown = undefined;

/**
 * The S3 stage as `fetch_file_from_stage` sees it, by path under the stage
 * prefix. A path not here is answered 404, which is what the handler says for a
 * missing object.
 */
let stageFiles: Record<string, string> = {};

/** `input_registry.schema_provider_json` by registry key, for *Get Schema Event*. */
let schemaEvents: Record<string, string | null> = {};

/** The workspace's `pipelineExecStatusTable.tc.json`; one case serves a newer one. */
let workspaceTableDocument: unknown = pipelineExecStatusTable;

function stubServer() {
  const posts: Posted[] = [];
  const fetchImpl = vi.fn(async (url: string | URL, init?: RequestInit) => {
    const path = String(url);
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    posts.push({ body, path });

    if (path === "/login") {
      return new Response(
        JSON.stringify({
          token: "t0",
          name: "Test User",
          user_email: "user@example.com",
          is_admin: false,
          capabilities: loginCapabilities,
          ...(loginCustomButtons !== undefined ? { custom_buttons: loginCustomButtons } : {}),
        }),
        { status: 200 },
      );
    }

    switch (body["action"]) {
      case "get_workspace_uri":
        return new Response(JSON.stringify({ workspace_name: "test_ws" }), { status: 200 });
      // **The middle tab's document, served the way the deployment serves it.**
      // The content is the installed asset rather than a fixture, so this test
      // fails if the document and the screen stop agreeing — which is the whole
      // reason the bundled copy was removed.
      case "get_workspace_document":
        return new Response(
          JSON.stringify({ file_content: JSON.stringify(workspaceTableDocument) }),
          { status: 200 },
        );
      case "read": {
        const from = (body["fromClauses"] as { table: string }[])[0]!.table;
        // Two tables since the loader table moved to `/fileLoaderStatus`,
        // and its rows and its assertions went with it.
        const rows =
          from === "pipeline_execution_status"
            ? execRows
            : from === "session_registry_view"
              ? sessionRows
              : from === "pipeline_execution_status_archive"
                ? archiveRows
                : from === "process_config"
                  ? processRows
                  : from === "pipeline_execution_details"
                    ? detailRows
                    : from === "cpipes_execution_status_details"
                      ? statsRows
                      : from === "process_errors"
                        ? errorRows
                        : registryRows;
        return new Response(JSON.stringify({ rows, totalRowCount: rows.length }), { status: 200 });
      }
      case "raw_query": {
        // *Get Schema Event*'s read, told apart from the client picker's
        // by the column it selects.
        const query = String(body["query"]);
        if (query.includes("schema_provider_json")) {
          const key = /WHERE key = (\d+)/.exec(query)?.[1] ?? "";
          const rows = key in schemaEvents ? [[schemaEvents[key]]] : [];
          return new Response(JSON.stringify({ rows }), { status: 200 });
        }
        return new Response(JSON.stringify({ rows: [["acme"], ["globex"]] }), { status: 200 });
      }
      case "fetch_file_from_stage": {
        const path = String((body["data"] as { stage_file_path: string }[])[0]!.stage_file_path);
        return path in stageFiles
          ? new Response(JSON.stringify({ file_content: stageFiles[path] }), { status: 200 })
          : new Response(JSON.stringify({ error: `NoSuchKey: ${path}` }), { status: 404 });
      }
      case "resubmit_pipeline":
        return new Response(JSON.stringify(resubmitPipelineResponse.body), {
          status: resubmitPipelineResponse.status,
        });
      case "start_pending_tasks":
        return new Response(JSON.stringify(startPendingResponse.body), {
          status: startPendingResponse.status,
        });
      case "preview_session_deletion":
        return new Response(JSON.stringify(previewResponse.body), { status: previewResponse.status });
      case "resubmit_sessions_as_pending":
        return new Response(JSON.stringify(resubmitSessionsResponse.body), {
          status: resubmitSessionsResponse.status,
        });
      case "delete_sessions":
        return new Response(JSON.stringify(deleteResponse.body), { status: deleteResponse.status });
      case "preview_purge":
        if (purgePreviewGate !== null) await purgePreviewGate;
        return new Response(JSON.stringify(purgePreviewResponse.body), { status: purgePreviewResponse.status });
      case "put_schema_event_to_s3":
        return new Response(JSON.stringify(putSchemaEventResponse.body), {
          status: putSchemaEventResponse.status,
        });
      default:
        return new Response(
          JSON.stringify({ error: `unexpected action ${String(body["action"])}` }),
          { status: 422 },
        );
    }
  }) as unknown as typeof fetch;

  return { fetchImpl, posts };
}

function Banners() {
  const { error, status, statusTone } = useNotifications();
  return (
    <>
      {error != null && <div role="alert">{error}</div>}
      {status != null && (
        <div role="status" data-tone={statusTone}>
          {status}
        </div>
      )}
    </>
  );
}

async function mount(entry = "/home", marker = PIPELINES_MARKER) {
  const { fetchImpl, posts } = stubServer();
  const api = new ApiClient("", fetchImpl);
  await api.login("user@example.com", "pw");

  render(
    <ApiProvider api={api}>
      <NotificationsProvider>
        <PromptsProvider>
          <Banners />
          <MemoryRouter initialEntries={[entry]}>
            <Routes>
              <Route path="/home" element={<Home api={api} />} />
              <Route path="/executionStatusDetails/:session_id" element={<div>details screen</div>} />
              <Route path="/incidents/session/:session_id" element={<SessionIncidentsProbe />} />
            </Routes>
          </MemoryRouter>
        </PromptsProvider>
      </NotificationsProvider>
    </ApiProvider>,
  );
  // **A row value rather than the table's label**, and a *visible* one. A static
  // table's rows arrive one tick after its caption, so awaiting the label and
  // then querying a row is racy — a known flake, recorded rather than
  // rediscovered.
  //
  // **The marker is the pipelines table's now**, because that tab is now
  // first and default. It was `acme_org`, a loader-table row, and the
  // loader table is no longer what mounts. `acme_org` would not do for both: the
  // pipelines table hides `main_object_type`, and a hidden cell is not in the DOM
  // at all — which is the same trap the previous comment recorded, one column over.
  await screen.findByText(marker);
  return { posts, api };
}

const readsOf = (posts: Posted[], table: string) =>
  posts
    .map((p) => p.body)
    .filter(
      (b) =>
        b["action"] === "read" &&
        (b["fromClauses"] as { table: string }[] | undefined)?.[0]?.table === table,
    );

const lastRead = (posts: Posted[], table: string) => {
  const all = readsOf(posts, table);
  return all[all.length - 1];
};

const tab = (label: string) => screen.getByRole("tab", { name: label });
const button = (label: string) => screen.getByRole("button", { name: label });

/** A visible cell of the pipelines table, which `mount` now lands on. */
const PIPELINES_MARKER = "00:01:12";

/**
 * Opens a tab and waits for one of its rows.
 *
 * **Tolerant of the tab already being open.** The pipelines tab is the
 * default now, so the calls that used to click their way to it are asking for a
 * tab that is already active; clicking an active tab is harmless and the wait is
 * the part that matters. Left as calls rather than deleted, because each one
 * still documents which table its test is about.
 */
async function openTab(label: string, waitFor_: string) {
  fireEvent.click(tab(label));
  await screen.findByText(waitFor_);
}

describe("the documents", () => {
  it("parse, resolve every escape name, and declare every doAction they name", () => {
    // **With the workspace document, and that is not a detail.** The only
    // `doAction` on this screen — `resubmitPipeline` — is declared by
    // `pipelineExecStatusTable`, which is no longer bundled. Calling this with no
    // argument checks the two bundled tables, finds no `doAction` at all, and
    // returns an empty list that reads exactly like a pass.
    expect(documentFindings(pipelineExecStatusTable as never)).toEqual([]);
  });

  it("still parse when the workspace document has not arrived", () => {
    expect(documentFindings()).toEqual([]);
  });
});

describe("the table this screen shares with a flow", () => {
  /**
   * **The capability is the point of this test, and it is invisible in the DOM.**
   * `get_workspace_file_content` gates on `workspace_ide`, which only
   * `knowledge_engineer` holds; `get_workspace_document` gates on `jetstore_read`.
   * This screen is the app's front door and `ops_user` and `client_advocate` live
   * on it, so reading through the editor's action would refuse the middle tab to
   * most of the people who use it — while passing every test that stubs by path.
   */
  it("reads through the runtime action, not the editor's", async () => {
    const { posts } = await mount();
    const actions = posts.map((p) => p.body["action"]);
    expect(actions).toContain("get_workspace_document");
    expect(actions).not.toContain("get_workspace_file_content");
    const read = posts.find((p) => p.body["action"] === "get_workspace_document")!;
    expect((read.body["data"] as { file_name: string }[])[0]!.file_name).toBe(
      "table_configs%2FpipelineExecStatusTable.tc.json",
    );
  });

  /**
   * **A tab opened before a deployment keeps its bundle's schemas**, and this
   * document comes from the workspace, so it can use a value the deployment
   * added. The refusal says to reload, as a flow's does; a refusal of a document
   * that is wrong on its own terms does not.
   */
  it("asks for a reload when the workspace document holds a value this page does not know", async () => {
    const doc = structuredClone(pipelineExecStatusTable) as { actions: { style: string }[] };
    doc.actions[0]!.style = "newerStyle";
    workspaceTableDocument = doc;
    await mount("/home", "This screen's documents cannot be loaded.");
    const finding = within(screen.getByRole("alert")).getByRole("listitem").textContent!;
    expect(finding).toContain("pipelineExecStatusTable.tc.json: actions/0/style");
    expect(finding.endsWith(RELOAD_HINT)).toBe(true);
  });

  it("does not ask for a reload when the workspace document is wrong on its own terms", async () => {
    const doc = structuredClone(pipelineExecStatusTable) as { label: unknown };
    doc.label = 7;
    workspaceTableDocument = doc;
    await mount("/home", "This screen's documents cannot be loaded.");
    const finding = within(screen.getByRole("alert")).getByRole("listitem").textContent!;
    expect(finding).toContain("pipelineExecStatusTable.tc.json: label");
    expect(finding).not.toContain(RELOAD_HINT);
  });

  it("asks for the deployment's workspace rather than assuming one", async () => {
    const { posts } = await mount();
    expect(posts.map((p) => p.body["action"])).toContain("get_workspace_uri");
    const read = posts.find((p) => p.body["action"] === "get_workspace_document")!;
    expect(read.body["workspaceName"]).toBe("test_ws");
  });
});

describe("the screen", () => {
  it("draws four tabs, pipelines first, and mounts one", async () => {
    await mount();
    /*
      ~~The order is the document's and it is the order a user's muscle memory is
      in.~~ **Changed on a user's request**, which is the reporter's decision and
      the first time this order has been chosen rather than inherited: *Pipeline
      Execution Status* becomes first and default, relabelled *Pipelines Status*.

      ~~**`File Loader Status` is still here and is leaving.**~~ **Gone**,
      to `/fileLoaderStatus`, reached from `fileMappingUF`'s *Loader Status*
      button. Three tabs to two, which is the whole of the request's first line.
    */
    // **Four since the Session Registry (2026-11-08)**: *Session
    // Registry* third and *Archived Pipelines* fourth, the design's order.
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual([
      "Pipelines Status",
      "Data Registry",
      "Session Registry",
      "Archived Pipelines",
    ]);
    expect(screen.getAllByRole("tabpanel")).toHaveLength(1);
  });

  it("draws no caption on the pipelines table, because the tab strip names it", async () => {
    /*
      **The last line of that request, and it is at this render site rather than
      in the document.** An earlier change tried emptying `label` in `pipelineExecStatusTable.tc.json`
      and backed out: `homeFiltersUF` renders the same document out of the
      workspace, where nothing else names the table, and eight tests said so.

      Asserted as *this heading is absent while the flow's is not* rather than as
      "no `h2`", so that a change which emptied the document instead would fail
      here **and** in `FlowRunner`'s tests rather than passing both.
    */
    await mount();
    expect(screen.queryByRole("heading", { name: "Pipeline Execution Status" })).toBeNull();
    expect((pipelineExecStatusTable as { label: string }).label).toBe("Pipeline Execution Status");
  });

  it("issues one query on load, not three", async () => {
    // **The reason the tabs are reproduced rather than flattened.** Three tables
    // side by side would be three `/dataTable` reads on the application's front
    // door; the sizing's `3` counts configuration, not simultaneity.
    const { posts } = await mount();
    expect(posts.filter((p) => p.body["action"] === "read")).toHaveLength(1);
  });

  it("queries a tab's table only once it is opened", async () => {
    /*
      **The tab this asserts about has changed twice and the property has not.**
      Pipelines became first and default, so the *other* tab is the one that
      must wait; then the loader tab was removed, so the other tab is the registry.
      Rewritten each time rather than deleted, because what is under test is
      laziness rather than any particular table.
    */
    const { posts } = await mount();
    expect(readsOf(posts, "input_registry_live")).toHaveLength(0);
    await openTab("Data Registry", "claim_staging");
    expect(readsOf(posts, "input_registry_live")).toHaveLength(1);
  });
});

describe("the three filters, none of which is visible on the screen", () => {
  it("splices selectedClient into every table that has a client column", async () => {
    setSelectedClient("acme");
    const { posts } = await mount();
    const where = lastRead(posts, "pipeline_execution_status")!["whereClauses"] as Record<
      string,
      unknown
    >[];
    expect(where).toContainEqual({
      table: "pipeline_execution_status",
      column: "client",
      values: ["acme"],
    });
  });

  it("reaches both tables, because both declare a client column", async () => {
    // **Two tables, two chances to have supplied the context to one of them.**
    // The single-table assertion above passes on a screen that wired the picker
    // into the first tab and forgot the other — which is the shape of every
    // failure of a test that checks only the rows: correct where it was checked, absent where it was not.
    //
    // **Three until the loader table moved off this screen**, where the same
    // claim is `FileLoaderStatus.test.tsx`'s. It is asserted there rather than
    // dropped, because a table that leaves a screen with the filter is a table
    // that can arrive on the next one without it.
    setSelectedClient("acme");
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    await openTab("Data Registry", "claim_staging");
    for (const [table, column] of [
      ["pipeline_execution_status", "client"],
      ["input_registry_live", "client"],
    ] as const) {
      const where = lastRead(posts, table)!["whereClauses"] as Record<string, unknown>[];
      expect(where).toContainEqual({ table, column, values: ["acme"] });
    }
  });

  it("leaves the client filter off when nothing is selected, and NOT IN ('Any') on the registry", async () => {
    // The Dart's default state: `selectedClient` null, so `_addWhereClauseOnClient`
    // is false — and `inputRegistryTable` alone then gets the `Any` exclusion
    // (`data_table_source.dart`, `_makeQuery`).
    const { posts } = await mount();
    // The pipelines table now; it was the loader table, which has moved to
    // a screen of its own. Either serves — what is under test is that no client
    // clause is sent at all, on a table that has the column.
    const pipelines = lastRead(posts, "pipeline_execution_status")!["whereClauses"] as
      | Record<string, unknown>[]
      | undefined;
    expect((pipelines ?? []).some((w) => w["column"] === "client")).toBe(false);

    await openTab("Data Registry", "claim_staging");
    const registry = lastRead(posts, "input_registry_live")!["whereClauses"] as Record<string, unknown>[];
    expect(registry).toContainEqual({
      table: "input_registry_live",
      column: "client",
      not_in_values: ["Any"],
    });
  });

  it("splices homeFilters into pipelineExecStatusTable, which needs the table to be a form field", async () => {
    // **The claim this whole screen turns on.** `makeQuery` adds the home filters
    // only inside `if (field && field.key === "pipelineExecStatusTable")`; a
    // screen whose tables are not form fields — or whose field key is anything
    // else — sends none of this and renders an unfiltered table that looks
    // entirely correct.
    seedHomeFilters();
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    const where = lastRead(posts, "pipeline_execution_status")!["whereClauses"] as Record<
      string,
      unknown
    >[];
    expect(where).toContainEqual({
      table: "pipeline_execution_status",
      column: "status",
      values: ["failed"],
    });
  });

  it("splices dataRegistryFilters into inputRegistryTable and into nothing else", async () => {
    seedHomeFilters();
    const { posts } = await mount();
    // **The "nothing else" table is the pipelines one now.** It was the
    // loader table; that one has moved, and this screen's remaining pair is what
    // the claim can be made against here.
    const pipelines = (lastRead(posts, "pipeline_execution_status")!["whereClauses"] ?? []) as Record<
      string,
      unknown
    >[];
    expect(pipelines.some((w) => w["column"] === "last_update")).toBe(false);

    await openTab("Data Registry", "claim_staging");
    const registry = lastRead(posts, "input_registry_live")!["whereClauses"] as Record<string, unknown>[];
    expect(registry).toContainEqual({
      table: "input_registry_live",
      column: "last_update",
      ge: "now()-interval '3 days'",
    });
  });
});

describe("the table's buttons", () => {
  it("draws both action rows — eight above and six below", async () => {
    // The other half: `secondRowActions` was authored and nothing drew it.
    // `TableView` draws both bars, and this table is the reason it has to.
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    for (const label of [
      "Start Pipeline",
      "Refresh",
      "Set Filters",
      "Set Session Id",
      "Set Request Id",
      "Clear Filters",
      "Put Schema Event",
      "Check Pending",
      "View Execution Details",
      "View Process Errors",
      "View Failure Details",
      "View Execution Stats",
      "View Incident",
      "Resubmit",
    ]) {
      expect(button(label)).toBeTruthy();
    }
  });

  it("puts each action row on a line of its own, the label sharing the first", async () => {
    /*
      2026-10-01. Until then both bars were
      flex items of one header row, so the "second row" sat on the first row's
      line. **This asserts the structure, not the layout** — jsdom computes no
      boxes — so it catches the rows being merged again and says nothing about
      where they land on screen; that check is a browser's. The Data Registry
      table is used for the label half because Pipeline Status draws no caption
      on this screen.
    */
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    const rowOf = (label: string) => button(label).closest(".jets-datatable__header-row");
    expect(rowOf("Start Pipeline")).not.toBeNull();
    expect(rowOf("Clear Filters")).toBe(rowOf("Start Pipeline"));
    expect(rowOf("View Execution Details")).not.toBe(rowOf("Start Pipeline"));
    expect(rowOf("Resubmit")).toBe(rowOf("View Execution Details"));

    await openTab("Data Registry", "claim_staging");
    const heading = screen.getByRole("heading", { name: "File and Domain Table Registry" });
    expect(heading.closest(".jets-datatable__header-row")).toBe(rowOf("View Loaded Data"));
  });

  /*
    **The first assertions anywhere on Clear Filters' enabled state** — the case
    above checks only that the button exists. 2026-10-01. Pipeline Status's button tests the *home* filters and Data
    Registry's tests the *data-registry* filters; a status filter sets only the
    first, which is what tells a gate wired to the wrong store from the right one.
    The pickers' half is `datatable/clearFiltersGate.test.tsx`.
  */
  it("disables Pipeline Status's Clear Filters when no home filter is set", async () => {
    // **Reverting the fix turns this red**: the by-key lookup had no entry for
    // `clearHomeFilters`, so the button was never gated.
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true);
  });

  it("enables Pipeline Status's Clear Filters once a home filter is set", async () => {
    seedStatusFilterOnly();
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(false);
  });

  it("disables Data Registry's Clear Filters when only a home filter is set", async () => {
    // A status filter narrows Pipeline Status and not this table, so there is
    // nothing here to clear — and the button beside it is enabled.
    seedStatusFilterOnly();
    await mount();
    await openTab("Data Registry", "claim_staging");
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true);
  });

  it("enables Data Registry's Clear Filters once a data-registry filter is set", async () => {
    // **Reverting the fix turns this red**: `hasDataRegistryFilters` as `false`.
    seedHomeFilters();
    await mount();
    await openTab("Data Registry", "claim_staging");
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(false);
  });

  /**
   * ~~*navigates in-app to a screen this app serves*~~, with *View Execution
   * Details*, until 2026-11-28. The three execution buttons open a pop-up over
   * Home now (`ExecutionPopup.tsx`), and the cases below are about that; the
   * in-app navigation is still *View Incident*'s, tested next.
   */
  it.each([
    ["View Execution Details", "Pipeline Execution Details", "pipeline_execution_details", "shard 0 could not parse row 44"],
    ["View Process Errors", "Pipeline Execution Errors", "process_errors", "date of birth is in the future"],
    ["View Execution Stats", "CPIPES Execution Details", "cpipes_execution_status_details", "reducing01"],
  ])("%s opens a pop-up over Home, for the selected run, and leaves the selection when it closes", async (label, title, table, cell) => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    const reads = readsOf(posts, "pipeline_execution_status").length;

    const opener = button(label);
    opener.focus();
    fireEvent.click(opener);
    const dialog = await screen.findByRole("dialog", { name: title });
    // The pop-up's own table, for the selected run's session: the request, not
    // only the rows, as for every table here.
    await within(dialog).findByText(cell);
    expect(within(dialog).getByText("Session sess-1")).toBeTruthy();
    const where = lastRead(posts, table)!["whereClauses"] as Record<string, unknown>[];
    expect(where).toContainEqual(expect.objectContaining({ column: "session_id", values: ["sess-1"] }));
    // Home is still mounted under it: no route moved, and the stub route that
    // the navigation used to reach never renders.
    expect(screen.queryByText("details screen")).toBeNull();

    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    // The run is still selected, the table was not asked again, and focus is
    // back on the button.
    const row = screen.getByText("00:01:12").closest("tr")!;
    expect((within(row).getByRole("checkbox") as HTMLInputElement).checked).toBe(true);
    expect(readsOf(posts, "pipeline_execution_status")).toHaveLength(reads);
    expect(document.activeElement).toBe(button(label));
  });

  it("closes an execution pop-up on Escape, and the selection stays", async () => {
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    fireEvent.click(button("View Execution Details"));
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Execution Details" });
    await within(dialog).findByText("shard 0 could not parse row 44");
    // Escape is the browser's `cancel` on the dialog.
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const row = screen.getByText("00:01:12").closest("tr")!;
    expect((within(row).getByRole("checkbox") as HTMLInputElement).checked).toBe(true);
  });

  it("keeps the pop-up table's own paging and sorting", async () => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    fireEvent.click(button("View Execution Details"));
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Execution Details" });
    await within(dialog).findByText("shard 0 could not parse row 44");
    const before = readsOf(posts, "pipeline_execution_details").length;
    // A sortable header is a button in the table's own header.
    fireEvent.click(within(dialog).getByRole("button", { name: /Status/ }));
    await waitFor(() => expect(readsOf(posts, "pipeline_execution_details").length).toBeGreaterThan(before));
    const sorted = lastRead(posts, "pipeline_execution_details")!;
    expect(sorted["sortColumn"]).toBe("status");
    // Still the selected run's rows.
    expect(sorted["whereClauses"]).toContainEqual(
      expect.objectContaining({ column: "session_id", values: ["sess-1"] }),
    );
  });

  it("opens the incidents of the selected run's session, for a holder of agent_supervision", async () => {
    // *View Incident*: the incidents page for the run's session, where the
    // server adds the run's input session, and so the incident of a feed
    // condition the delivery it read joined. Disabled, never hidden, without
    // the capability.
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    expect(button("View Incident").hasAttribute("disabled")).toBe(true);
    cleanup();

    loginCapabilities = ["run_pipelines", "agent_supervision"];
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect(button("View Incident").hasAttribute("disabled")).toBe(true);
    await selectRow("00:01:12");
    fireEvent.click(button("View Incident"));
    expect(await screen.findByText("incidents of sess-1")).toBeTruthy();
  });

  it("asks for a session id list with a prompt, and filters on the answer", async () => {
    // A design decision: a request kind, not a dialog, and never blocked on the
    // dialog host. `showGetInputDialog` is one `TextField` with CANCEL and OK.
    // Since 2026-10-02 the app's own prompt rather than `window.prompt`,
    // which the embedded browser pane never shows: it typed nothing and the
    // filter never moved. Typed into here, and Enter is *OK*.
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    fireEvent.click(button("Set Session Id"));
    expect(await answerPrompt("sess-1, sess-2")).toBe("Enter session IDs comma separated to filter (a run's own session or its input's)");
    await waitFor(() => {
      const where = lastRead(posts, "pipeline_execution_status")!["whereClauses"] as Record<
        string,
        unknown
      >[];
      // The run's own session or its input's: a file's session finds the run
      // that read the file (2026-11-23).
      expect(where).toContainEqual({
        table: "pipeline_execution_status",
        column: "session_id",
        values: ["sess-1", "sess-2"],
        orWith: {
          table: "pipeline_execution_status",
          column: "input_session_id",
          values: ["sess-1", "sess-2"],
        },
      });
    });
  });

  it("does nothing when the prompt is cancelled", async () => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    const before = readsOf(posts, "pipeline_execution_status").length;
    fireEvent.click(button("Set Session Id"));
    await answerPrompt(null);
    expect(readsOf(posts, "pipeline_execution_status")).toHaveLength(before);
  });

  it("opens the failure-details dialog over the screen, seeded from the selected row", async () => {
    // **The dialog host's consumer on a second screen.** The dialog is a viewer: one field
    // and one Close button, seeded from column 13 of the selected row through
    // `navigationParams`.
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    fireEvent.click(button("View Failure Details"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText(/Failure Details/)).toHaveProperty(
      "value",
      "boom: the third shard died",
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("posts resubmit_pipeline with the selected session, unpacked", async () => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    fireEvent.click(button("Resubmit"));
    await waitFor(() => {
      const post = posts.map((p) => p.body).find((b) => b["action"] === "resubmit_pipeline");
      expect(post).toBeTruthy();
      // The `set` step is the Dart's `unpack`, and it reads as a no-op —
      // without it the selection reaches the server as a one-element list and
      // every press is a 400.
      const rows = post!["data"] as Record<string, unknown>[];
      expect(rows[0]!["session_id"]).toBe("sess-1");
    });
  });

  it("shows nothing after Resubmit when no run was copied with another pipeline configuration", async () => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    await selectRow("00:01:12");
    fireEvent.click(button("Resubmit"));
    await waitFor(() => expect(posts.some((p) => p.body["action"] === "resubmit_pipeline")).toBe(true));
    // Past the point the answer would have been shown.
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(screen.queryByRole("status")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says, in the warn tone, which run Resubmit copied with the pipeline configuration that replaced its own", async () => {
    const answer = resubmitPipelineResponse.body;
    resubmitPipelineResponse.body = {
      session_id: "9010",
      pipeline_config_keys: [11],
      remapped: [{ session_id: "sess-1", new_session_id: "9010", run: 41, pipeline_config_key: 1, replaced_by: 11 }],
    };
    try {
      await mount();
      await openTab("Pipelines Status", "00:01:12");
      await selectRow("00:01:12");
      fireEvent.click(button("Resubmit"));
      const status = await screen.findByRole("status");
      expect(status.textContent).toBe(
        "Resubmitted as session 9010. " +
          "1 run copied with the pipeline configuration that replaced its own: run 41: pipeline 1 → 11.",
      );
      expect(status.dataset["tone"]).toBe("warn");
    } finally {
      resubmitPipelineResponse.body = answer;
    }
  });

  it("shows the server's refusal of Resubmit", async () => {
    const saved = { ...resubmitPipelineResponse };
    resubmitPipelineResponse.status = 400;
    resubmitPipelineResponse.body = {
      error: "error: run 41 of session_id sess-1 names pipeline configuration 1, which no longer exists",
    };
    try {
      await mount();
      await openTab("Pipelines Status", "00:01:12");
      await selectRow("00:01:12");
      fireEvent.click(button("Resubmit"));
      const alert = await screen.findByRole("alert");
      expect(alert.textContent).toContain("names pipeline configuration 1, which no longer exists");
    } finally {
      resubmitPipelineResponse.status = saved.status;
      resubmitPipelineResponse.body = saved.body;
    }
  });

  it("gates the row buttons on a selection, and the whole toolbar is not gated", async () => {
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect(button("View Execution Details").hasAttribute("disabled")).toBe(true);
    expect(button("Refresh").hasAttribute("disabled")).toBe(false);
    await selectRow("00:01:12");
    expect(button("View Execution Details").hasAttribute("disabled")).toBe(false);
  });
});

/**
 * *Put Schema Event*, 2026-10-01.
 *
 * The button opens a dialog with one text box; Save posts `put_schema_event_to_s3`
 * to `/registerFileKey` with **no** `file_key`, because the server names the
 * object (a unique `SchemaEventFileKeyStem` name), and the outcome reaches the status
 * banner. What a browser has to show — the dialog's width, and the banner
 * where a user sees it — is a browser check's half and is not asserted here.
 */
describe("Put Schema Event", () => {
  const EVENT = '{"client":"acme","object_type":"claim","file_key":"client=acme/x.csv"}';

  const putPosts = (posts: Posted[]) =>
    posts.filter((p) => p.body["action"] === "put_schema_event_to_s3");

  async function openDialog() {
    const mounted = await mount();
    await openTab("Pipelines Status", "00:01:12");
    fireEvent.click(button("Put Schema Event"));
    const dialog = await screen.findByRole("dialog", { name: "Put Schema Event" });
    return { ...mounted, dialog };
  }

  it("sits right of Clear Filters, on the first row", async () => {
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    const put = button("Put Schema Event");
    const clear = button("Clear Filters");
    expect(put.closest(".jets-datatable__header-row")).toBe(clear.closest(".jets-datatable__header-row"));
    // Immediately after it in document order, which is what *right of* is in a
    // left-to-right row; the layout itself is the browser pass's.
    const row = Array.from(
      clear.closest(".jets-datatable__header-row")!.querySelectorAll("button"),
    ).map((b) => b.textContent);
    expect(row.indexOf("Put Schema Event")).toBe(row.indexOf("Clear Filters") + 1);
    // Not row-gated: a schema event names its own file and needs no selection.
    expect((put as HTMLButtonElement).disabled).toBe(false);
  });

  it("is disabled for a user without run_pipelines, which is what the endpoint requires", async () => {
    // `RegisterFileKeyCapability` (`jets/apiserver/api_filekey.go`) is
    // `run_pipelines`; the retired flow declared `client_config`. The action
    // bar's model disables rather than hides.
    loginCapabilities = [];
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect((button("Put Schema Event") as HTMLButtonElement).disabled).toBe(true);
  });

  it("opens one text box of 51 200 characters, and no file-key field", async () => {
    const { dialog } = await openDialog();
    const box = within(dialog).getByLabelText(/Schema Event \(json\)/) as HTMLTextAreaElement;
    expect(box.maxLength).toBe(51200);
    expect(within(dialog).queryByLabelText(/File Key/i)).toBeNull();
    expect(within(dialog).getAllByRole("textbox")).toHaveLength(1);
  });

  it("posts the event to /registerFileKey with no file_key, and says so in the status banner", async () => {
    const { dialog, posts } = await openDialog();
    fireEvent.change(within(dialog).getByLabelText(/Schema Event \(json\)/), { target: { value: EVENT } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putPosts(posts)).toHaveLength(1));
    const [post] = putPosts(posts);
    expect(post!.path).toBe("/registerFileKey");
    expect(post!.body).toEqual({ action: "put_schema_event_to_s3", data: [{ event: EVENT }] });
    expect(Object.keys((post!.body["data"] as Record<string, unknown>[])[0]!)).not.toContain("file_key");

    expect((await screen.findByRole("status")).textContent).toBe("Schema event saved to the schema triggers folder");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("reports the server's 400 in the error banner", async () => {
    // The refusal `PutSchemaEventToS3` returns for an empty event. The dialog's
    // own `required` rule means a user cannot send one, so the 400 is stubbed for
    // a valid body: what is under test is that a refusal reaches the banner.
    putSchemaEventResponse = {
      status: 400,
      body: { error: "put_schema_event_to_s3: row 0: the schema event is empty" },
    };
    const { dialog, posts } = await openDialog();
    fireEvent.change(within(dialog).getByLabelText(/Schema Event \(json\)/), { target: { value: EVENT } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putPosts(posts)).toHaveLength(1));
    expect((await screen.findByRole("alert")).textContent).toBe(
      "put_schema_event_to_s3: row 0: the schema event is empty",
    );
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("keeps the dialog open over its field error when the box is empty, and posts nothing", async () => {
    // **Reverting the `completed` check in `Home.tsx`'s `onFormAction` turns this
    // red**: the dialog closed over the error it had just drawn.
    const { dialog, posts } = await openDialog();
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByText(/Please provide a Schema Event json/)).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Put Schema Event" })).toBe(dialog);
    expect(putPosts(posts)).toHaveLength(0);
  });

  it("refuses text that is not json, before the server sees it", async () => {
    const { dialog, posts } = await openDialog();
    fireEvent.change(within(dialog).getByLabelText(/Schema Event \(json\)/), { target: { value: "{ not json" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByText(/Schema Event is not a valid json/)).toBeTruthy();
    expect(putPosts(posts)).toHaveLength(0);
  });

  it("closes on Cancel without posting", async () => {
    const { dialog, posts } = await openDialog();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(putPosts(posts)).toHaveLength(0);
  });

  /**
   * 2026-11-05: the dialog kept its text after it closed, because its
   * field lived in the group the tables share and nothing cleared it. Opening it
   * again offered the last event, and Save put it a second time.
   */
  const box = (dialog: HTMLElement) =>
    within(dialog).getByLabelText(/Schema Event \(json\)/) as HTMLTextAreaElement;

  async function reopen() {
    fireEvent.click(button("Put Schema Event"));
    return screen.findByRole("dialog", { name: "Put Schema Event" });
  }

  it("opens empty again after a Save, so the same event cannot be put twice by accident", async () => {
    const { dialog, posts } = await openDialog();
    fireEvent.change(box(dialog), { target: { value: EVENT } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(putPosts(posts)).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const second = await reopen();
    expect(box(second).value).toBe("");
    // And Save on the empty box is refused by the dialog, not sent.
    fireEvent.click(within(second).getByRole("button", { name: "Save" }));
    expect(await within(second).findByText(/Please provide a Schema Event json/)).toBeTruthy();
    expect(putPosts(posts)).toHaveLength(1);
  });

  it("opens empty again after a Cancel, and without the previous open's field error", async () => {
    const { dialog } = await openDialog();
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByText(/Please provide a Schema Event json/)).toBeTruthy();
    fireEvent.change(box(dialog), { target: { value: EVENT } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const second = await reopen();
    expect(box(second).value).toBe("");
    expect(within(second).queryByText(/Please provide a Schema Event json/)).toBeNull();
  });

  it("re-reads the pipelines table after a Save", async () => {
    // The `post` step's refresh now lands on the dialog's own state, so the
    // screen requests one on `ok`; without it the table would not re-read.
    const { dialog, posts } = await openDialog();
    const before = readsOf(posts, "pipeline_execution_status").length;
    fireEvent.change(box(dialog), { target: { value: EVENT } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(readsOf(posts, "pipeline_execution_status").length).toBeGreaterThan(before),
    );
  });
});

/**
 * *Check Pending* (2026-11-05). A row inserted into
 * `pipeline_execution_status` as `pending` by SQL waits for the next status update
 * or the apiserver's hourly sweep; this button posts `start_pending_tasks`, whose arm calls `StartPendingTasks` behind
 * `run_pipelines` (`jets/apiserver/api_tables.go`). That a pipeline then starts
 * is the server's, and is not shown here.
 */
describe("Check Pending", () => {
  const startPosts = (posts: Posted[]) =>
    posts.filter((p) => p.body["action"] === "start_pending_tasks");

  it("sits right of Put Schema Event, on the first row, and needs no selection", async () => {
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    const check = button("Check Pending");
    const put = button("Put Schema Event");
    expect(check.closest(".jets-datatable__header-row")).toBe(put.closest(".jets-datatable__header-row"));
    const row = Array.from(
      put.closest(".jets-datatable__header-row")!.querySelectorAll("button"),
    ).map((b) => b.textContent);
    expect(row.indexOf("Check Pending")).toBe(row.indexOf("Put Schema Event") + 1);
    expect((check as HTMLButtonElement).disabled).toBe(false);
  });

  it("is disabled for a user without run_pipelines, as Put Schema Event is", async () => {
    loginCapabilities = [];
    await mount();
    await openTab("Pipelines Status", "00:01:12");
    expect((button("Check Pending") as HTMLButtonElement).disabled).toBe(true);
  });

  it("posts start_pending_tasks to /dataTable, says so, and re-reads the table", async () => {
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    const before = readsOf(posts, "pipeline_execution_status").length;
    fireEvent.click(button("Check Pending"));

    await waitFor(() => expect(startPosts(posts)).toHaveLength(1));
    const [post] = startPosts(posts);
    expect(post!.path).toBe("/dataTable");
    expect(post!.body).toEqual({ action: "start_pending_tasks", data: [] });
    expect((await screen.findByRole("status")).textContent).toBe(
      "Pending pipelines checked: those that can start now have been started",
    );
    await waitFor(() =>
      expect(readsOf(posts, "pipeline_execution_status").length).toBeGreaterThan(before),
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("reports the server's refusal in the error banner", async () => {
    startPendingResponse = {
      status: 403,
      body: { error: "error: unauthorized, user do not have required capability" },
    };
    const { posts } = await mount();
    await openTab("Pipelines Status", "00:01:12");
    fireEvent.click(button("Check Pending"));
    await waitFor(() => expect(startPosts(posts)).toHaveLength(1));
    expect((await screen.findByRole("alert")).textContent).toContain("required capability");
    expect(screen.queryByRole("status")).toBeNull();
  });
});

/**
 * Writes the two filter lists the way the flow does — through the escape.
 *
 * **Not by assigning the store**, which is the point: `updateHomeFilters` is what
 * `homeFiltersUF` runs, and driving it here means this screen is tested against
 * the values that flow actually produces, including the `now()-interval` string
 * recorded as debt.
 */
function seedHomeFilters() {
  const formState = new FormState();
  formState.setValue(0, "status", ["failed"]);
  formState.setValue(0, "hfStartOffset", "3 days");
  void updateHomeFilters({ formState, group: 0, flowKey: "homeFiltersUF" });
}

/** A status filter alone: sets the home filters and leaves the data-registry ones empty. */
function seedStatusFilterOnly() {
  const formState = new FormState();
  formState.setValue(0, "status", ["failed"]);
  void updateHomeFilters({ formState, group: 0, flowKey: "homeFiltersUF" });
}

/** Selects the row containing the given text and waits for the tick to settle. */
/** Stands where the incidents page of a session would render. */
function SessionIncidentsProbe() {
  const { session_id: sessionId = "" } = useParams();
  return <div>incidents of {sessionId}</div>;
}

async function selectRow(text: string) {
  const row = screen.getByText(text).closest("tr")!;
  const box = within(row).getByRole("checkbox") as HTMLInputElement;
  fireEvent.click(box);
  await waitFor(() => expect(box.checked).toBe(true));
}

/**
 * The third row: *Get Run Manifest*, *Get Schema Event*, and the deployment's
 * custom buttons after them, 2026-10-01.
 *
 * The clipboard is the browser's, so it is stubbed on `navigator`; everything
 * else is the real screen over a stubbed `fetch`. **The layout half of criterion
 * 11 is structure, not boxes** — jsdom computes none — so these say which line a
 * button is on and in what order, and a browser says where the line lands.
 */
describe("the third row", () => {
  const ORG1_BUTTONS = [
    {
      type: "fetch_stage_to_clipboard",
      key: "analysis_report_to_clipboard",
      description: "Get Analysis Report from JetStore stage s3 location to clipboard",
      label: "Analysis Report",
      replace_text: "|",
      replace_with: ",",
      fsk_params: ["process_name", "session_id"],
      file_path:
        "process_name={{process_name}}/session_id={{session_id}}/step_id=analysis_lookup/jets_partition=analysis_data/part0000-0000001.csv",
    },
  ];
  const MANIFEST = "process_name=loader/session_id=sess-1/run_manifest.json";

  let copied: string[] = [];
  let clipboardRefuses = false;
  const originalStatus = execRows[0]![8];

  function stubClipboard() {
    copied = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          if (clipboardRefuses) throw new DOMException("Document is not focused.", "NotAllowedError");
          copied.push(text);
        },
      },
    });
  }

  afterEach(() => {
    clipboardRefuses = false;
    execRows[0]![8] = originalStatus ?? null;
    Reflect.deleteProperty(navigator, "clipboard");
  });

  /** Signed in with what the buttons need, on Pipeline Status, row selected. */
  async function onSelectedRun(status = "completed") {
    loginCapabilities = ["run_pipelines", "jetstore_read"];
    execRows[0]![8] = status;
    stubClipboard();
    const mounted = await mount();
    await openTab("Pipelines Status", PIPELINES_MARKER);
    await selectRow(PIPELINES_MARKER);
    return mounted;
  }

  const lineOf = (label: string) => button(label).closest(".jets-datatable__header-row");
  const labelsOn = (line: Element | null) =>
    within(line as HTMLElement)
      .getAllByRole("button")
      .map((b) => b.textContent);

  it("draws three action rows in the report's order, the custom buttons last on the third", async () => {
    // The layout, and the custom buttons *rendered after the two built-ins*.
    loginCustomButtons = ORG1_BUTTONS;
    await onSelectedRun();
    expect(lineOf("Clear Filters")).toBe(lineOf("Start Pipeline"));
    expect(lineOf("Resubmit")).toBe(lineOf("View Execution Details"));
    const third = lineOf("Get Run Manifest");
    expect(third).not.toBe(lineOf("Start Pipeline"));
    expect(third).not.toBe(lineOf("View Execution Details"));
    expect(labelsOn(third)).toEqual(["Get Run Manifest", "Get Schema Event", "Analysis Report"]);
    // And in the DOM's order: first, second, third.
    const lines = [...document.querySelectorAll(".jets-datatable__header-row")];
    expect(lines.indexOf(lineOf("Start Pipeline")!)).toBeLessThan(lines.indexOf(lineOf("Resubmit")!));
    expect(lines.indexOf(lineOf("Resubmit")!)).toBeLessThan(lines.indexOf(third!));
  });

  it("offers Get Run Manifest on a completed run only", async () => {
    // A manifest is written for completed cpipes runs only, so the row's
    // status gates the button; a completed run that was not cpipes is the
    // next case.
    await onSelectedRun("failed");
    expect((button("Get Run Manifest") as HTMLButtonElement).disabled).toBe(true);
  });

  it("copies a completed run's manifest and says so in the banner", async () => {
    // The path is built from the selected row's process_name and session_id,
    // which the binding publishes as lists.
    stageFiles = { [MANIFEST]: '{"run":"sess-1"}' };
    const { posts } = await onSelectedRun();
    fireEvent.click(button("Get Run Manifest"));
    await screen.findByText("Run manifest copied to the clipboard.");
    expect(copied).toEqual(['{"run":"sess-1"}']);
    expect(posts.map((p) => p.body["action"])).toContain("fetch_file_from_stage");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says plainly when a completed run has no manifest, rather than reporting an error", async () => {
    // The handler's 404 is an answer here.
    await onSelectedRun();
    fireEvent.click(button("Get Run Manifest"));
    await screen.findByText(
      "There is no manifest for this run: one is written only when a cpipes run completes.",
    );
    expect(screen.queryByRole("alert")).toBeNull();
    expect(copied).toEqual([]);
  });

  it("shows the manifest in a dialog when the browser refuses the clipboard", async () => {
    stageFiles = { [MANIFEST]: '{"run":"sess-1"}' };
    clipboardRefuses = true;
    await onSelectedRun();
    fireEvent.click(button("Get Run Manifest"));
    const dialog = await screen.findByRole("dialog", { name: "Run manifest" });
    expect((within(dialog).getByRole("textbox") as HTMLTextAreaElement).value).toBe('{"run":"sess-1"}');
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Run manifest" })).toBeNull());
  });

  it("copies the schema event of the registry row main_input_registry_key names", async () => {
    // Column 14 of the row is 42; the lookup is by that key, not by
    // `input_session_id`, which can name several rows.
    schemaEvents = { "42": '{"event":"from registry 42"}' };
    const { posts } = await onSelectedRun("failed");
    fireEvent.click(button("Get Schema Event"));
    await screen.findByText("Schema event copied to the clipboard.");
    expect(copied).toEqual(['{"event":"from registry 42"}']);
    const read = posts.find((p) => String(p.body["query"] ?? "").includes("schema_provider_json"));
    expect(String(read!.body["query"])).toContain("WHERE key = 42");
  });

  it("runs a custom button: substitutes the row, applies its replacement, copies", async () => {
    loginCustomButtons = ORG1_BUTTONS;
    stageFiles = {
      "process_name=loader/session_id=sess-1/step_id=analysis_lookup/jets_partition=analysis_data/part0000-0000001.csv":
        "a|b\nc|d",
    };
    await onSelectedRun();
    fireEvent.click(button("Analysis Report"));
    await screen.findByText("Analysis Report copied to the clipboard.");
    expect(copied).toEqual(["a,b\nc,d"]);
  });

  it("draws the custom buttons on Pipeline Status only", async () => {
    loginCustomButtons = ORG1_BUTTONS;
    await onSelectedRun();
    expect(button("Analysis Report")).toBeTruthy();
    await openTab("Data Registry", "claim_staging");
    expect(screen.queryByRole("button", { name: "Analysis Report" })).toBeNull();
  });

  it("draws no custom button when the value cannot be used, and keeps the built-ins", async () => {
    loginCustomButtons = [{ type: "fetch_stage_to_clipboard", key: "x" }]; // no file_path
    await onSelectedRun();
    expect(screen.queryByRole("button", { name: "Analysis Report" })).toBeNull();
    expect(labelsOn(lineOf("Get Run Manifest"))).toEqual(["Get Run Manifest", "Get Schema Event"]);
  });
});

/**
 * *Session Registry* and *Archived Pipelines*, Home's third and fourth tabs,
 * 2026-11-08.
 *
 * As above, **the request rather than the rows**: each filter is asserted as the
 * where clause the tab posted, because a filter that reaches nothing renders a
 * correct-looking table of every row.
 */
describe("Session Registry and Archived Pipelines", () => {
  const SESSION_MARKER = "2026-11-01 10:00";
  const ARCHIVE_MARKER = "00:02:00";
  const whereOf = (posts: Posted[], table: string) =>
    ((lastRead(posts, table)?.["whereClauses"] ?? []) as Record<string, unknown>[]);

  it("queries each new tab's table only once it is opened", async () => {
    const { posts } = await mount();
    expect(readsOf(posts, "session_registry_view")).toHaveLength(0);
    expect(readsOf(posts, "pipeline_execution_status_archive")).toHaveLength(0);
    await openTab("Session Registry", SESSION_MARKER);
    expect(readsOf(posts, "session_registry_view")).toHaveLength(1);
    expect(readsOf(posts, "pipeline_execution_status_archive")).toHaveLength(0);
    await openTab("Archived Pipelines", ARCHIVE_MARKER);
    expect(readsOf(posts, "pipeline_execution_status_archive")).toHaveLength(1);
    expect(screen.getAllByRole("tabpanel")).toHaveLength(1);
  });

  it("shows the archived run's Skipped Steps, as Pipelines Status does", async () => {
    // The archive keeps the column (jetstore#2688) and until 2026-11-28 the tab did not show it.
    await mount("/home?tab=pipelineArchiveTable", ARCHIVE_MARKER);
    const panel = within(screen.getByRole("tabpanel"));
    expect(panel.getByRole("columnheader", { name: /Skipped Steps/ })).toBeTruthy();
    expect(panel.getByText("2 merge_inputs (merge): empty stage")).toBeTruthy();
  });

  it("opens on the tab the address names, which is where a flow returns to", async () => {
    // `homeFiltersUF` comes back by `returnTo`, and the archive's *Set Filters*
    // opens it: a tab held in state would come back on Pipelines Status.
    const { posts } = await mount("/home?tab=pipelineArchiveTable", ARCHIVE_MARKER);
    expect(tab("Archived Pipelines").getAttribute("aria-selected")).toBe("true");
    expect(readsOf(posts, "pipeline_execution_status")).toHaveLength(0);
  });

  it("gives the archive the home filters, on the archive's table, and the client filter", async () => {
    seedHomeFilters();
    setSelectedClient("acme");
    const { posts } = await mount();
    await openTab("Archived Pipelines", ARCHIVE_MARKER);
    const where = whereOf(posts, "pipeline_execution_status_archive");
    expect(where).toContainEqual({
      table: "pipeline_execution_status_archive",
      column: "status",
      values: ["failed"],
    });
    expect(where).toContainEqual({
      table: "pipeline_execution_status_archive",
      column: "start_time",
      ge: "now()-interval '3 days'",
    });
    expect(where).toContainEqual({
      table: "pipeline_execution_status_archive",
      column: "client",
      values: ["acme"],
    });
    // Rewritten, not added to: no clause names the live table the query lacks.
    expect(where.some((w) => w["table"] === "pipeline_execution_status")).toBe(false);
  });

  it("gates the archive's Clear Filters on the home filters", async () => {
    await mount();
    await openTab("Archived Pipelines", ARCHIVE_MARKER);
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true);
    cleanup();
    resetHomeFilters();
    seedStatusFilterOnly();
    await mount();
    await openTab("Archived Pipelines", ARCHIVE_MARKER);
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(false);
  });

  it("sends no home filter to Session Registry", async () => {
    seedHomeFilters();
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    expect(whereOf(posts, "session_registry_view")).toEqual([]);
  });

  it("turns a session-id range into two clauses on session_num", async () => {
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    fireEvent.click(button("Set Session Id"));
    expect(await answerPrompt(" 1000 .. 2000 ")).toMatch(/range from\.\.to/);
    await waitFor(() => {
      const where = whereOf(posts, "session_registry_view");
      expect(where).toContainEqual({ table: "session_registry_view", column: "session_num", ge: "1000" });
      expect(where).toContainEqual({ table: "session_registry_view", column: "session_num", le: "2000" });
    });
  });

  it("takes a range with one end open", async () => {
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    fireEvent.click(button("Set Session Id"));
    await answerPrompt("..2000");
    await waitFor(() =>
      expect(whereOf(posts, "session_registry_view")).toEqual([
        { table: "session_registry_view", column: "session_num", le: "2000" },
      ]),
    );
  });

  it("refuses a bound that is not digits, and queries nothing new", async () => {
    // The server splices `ge` and `le` as written (`visitWhereClause`), so this
    // refusal is what keeps the input out of the SQL.
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    const before = readsOf(posts, "session_registry_view").length;
    fireEvent.click(button("Set Session Id"));
    await answerPrompt("1000..2000 OR 1=1");
    expect((await screen.findByRole("alert")).textContent).toMatch(/digits only/);
    expect(readsOf(posts, "session_registry_view")).toHaveLength(before);
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true);
  });

  it("filters a comma list on session_id, and Clear Filters clears it", async () => {
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(button("Set Session Id"));
    await answerPrompt("1001, 2002");
    await waitFor(() =>
      expect(whereOf(posts, "session_registry_view")).toContainEqual({
        table: "session_registry_view",
        column: "session_id",
        values: ["1001", "2002"],
      }),
    );
    await waitFor(() => expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(button("Clear Filters"));
    await waitFor(() => expect(whereOf(posts, "session_registry_view")).toEqual([]));
    await waitFor(() => expect((button("Clear Filters") as HTMLButtonElement).disabled).toBe(true));
  });

  it("compiles the Set Filters dialog into clauses on the view", async () => {
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    fireEvent.click(button("Set Filters"));
    const dialog = await screen.findByRole("dialog");
    // The process list is the dialog's own table, over process_config.
    await within(dialog).findByText("Map_MedicalClaim");
    await selectRow("Map_MedicalClaim");
    expect(within(dialog).queryByLabelText(/Month Period/)).toBeNull();
    fireEvent.change(within(dialog).getByLabelText(/Source Type/), { target: { value: "domain_table" } });
    fireEvent.change(within(dialog).getByLabelText(/File Key Contains/), { target: { value: "client=CI" } });
    fireEvent.change(within(dialog).getByLabelText(/File Key Date Before/), { target: { value: "2026-10-31" } });
    fireEvent.change(within(dialog).getByLabelText(/Registered After/), { target: { value: "3 days" } });
    fireEvent.change(within(dialog).getByLabelText(/Registered Before/), { target: { value: "2026-11-01" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(whereOf(posts, "session_registry_view")).toEqual([
        { table: "session_registry_view", column: "process_name", values: ["Map_MedicalClaim"] },
        { table: "session_registry_view", column: "source_type", values: ["domain_table"] },
        { table: "session_registry_view", column: "file_key", like: "%client=CI%" },
        { table: "session_registry_view", column: "file_key_date", le: "timestamp '2026-10-31'" },
        { table: "session_registry_view", column: "last_update", ge: "now()-interval '3 days'" },
        { table: "session_registry_view", column: "last_update", le: "timestamp '2026-11-01'" },
      ]),
    );
    // Reopened, it holds the answers that set the filters, the process included.
    fireEvent.click(button("Set Filters"));
    const again = await screen.findByRole("dialog");
    expect(within(again).getByLabelText(/Source Type/)).toHaveProperty("value", "domain_table");
    expect(within(again).getByLabelText(/File Key Contains/)).toHaveProperty("value", "client=CI");
    const processRow = (await within(again).findByText("Map_MedicalClaim")).closest("tr")!;
    await waitFor(() =>
      expect((within(processRow).getByRole("checkbox") as HTMLInputElement).checked).toBe(true),
    );
  });

  it("has no Month Period column", async () => {
    await mount();
    await openTab("Session Registry", SESSION_MARKER);
    expect(screen.queryByRole("columnheader", { name: /Month Period/ })).toBeNull();
  });

  it("keeps the dialog open over a time it cannot read, and filters nothing", async () => {
    const { posts } = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    const before = readsOf(posts, "session_registry_view").length;
    fireEvent.click(button("Set Filters"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText(/Registered After/), {
      target: { value: "yesterday'; drop" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await within(dialog).findByText(/Enter a date/);
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(readsOf(posts, "session_registry_view")).toHaveLength(before);
  });

  it("shows a client of (unknown) as written", async () => {
    await mount();
    await openTab("Session Registry", SESSION_MARKER);
    expect(screen.getByText("(unknown)")).toBeTruthy();
  });
});

describe("Session Registry's Delete", () => {
  const SESSION_MARKER = "2026-11-01 10:00";
  const deletePosts = (posts: Posted[]) => posts.filter((p) => p.body["action"] === "delete_sessions");
  const previewPosts = (posts: Posted[]) =>
    posts.filter((p) => p.body["action"] === "preview_session_deletion");

  async function openRegistry() {
    loginCapabilities = ["run_pipelines", "jetstore_read", "delete_session"];
    const mounted = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    return mounted;
  }

  it("is disabled for a user without delete_session", async () => {
    loginCapabilities = ["run_pipelines", "jetstore_read"];
    await mount();
    await openTab("Session Registry", SESSION_MARKER);
    await selectRow("1001");
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(true);
  });

  it("is disabled until a row is selected, and on a row with a deletion", async () => {
    await openRegistry();
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(true);
    await selectRow("1001");
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(false);
    // A second row whose deletion is queued. `enableWhen` tests every selected
    // row, so the button says why in the row's terms; it said "Nothing to clear"
    // when only the first row was tested and the predicate refused.
    await selectRow("2002");
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(true);
    expect(button("Delete").getAttribute("title")).toBe("Not for a row that is pending, failed or done");
  });

  it("is disabled on a deleted session's tombstone", async () => {
    await openRegistry();
    await selectRow("3003");
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(true);
  });

  it("lists every session the deletion reaches, and Cancel posts nothing", async () => {
    const { posts } = await openRegistry();
    await selectRow("1001");
    fireEvent.click(button("Delete"));
    await screen.findByRole("dialog");
    expect(previewPosts(posts)).toHaveLength(1);
    expect(previewPosts(posts)[0]!.body["data"]).toEqual([{ session_id: "1001" }]);
    expect(screen.getByTestId("prompt-detail").textContent).toBe(
      [
        "2 sessions, 1 of them reading a selected one:",
        "1001: claim, client acme",
        "2002: map_records, client (unknown), month period 313, reads 1001, waits for its run to end",
      ].join("\n"),
    );
    expect(await answerConfirm("Cancel")).toMatch(/^Delete these sessions\?/);
    expect(deletePosts(posts)).toHaveLength(0);
  });

  it("posts the selected ids with the previewed ones as expected, says so, and re-reads", async () => {
    const { posts } = await openRegistry();
    await selectRow("1001");
    const before = readsOf(posts, "session_registry_view").length;
    fireEvent.click(button("Delete"));
    await answerConfirm("OK");
    await waitFor(() => expect(deletePosts(posts)).toHaveLength(1));
    // One row carrying the selection and the previewed ids, which the server
    // reads from the rows rather than from the envelope (jetstore#2410).
    const body = deletePosts(posts)[0]!.body;
    expect(body["data"]).toEqual([{ session_id: ["1001"], expected: ["1001", "2002"] }]);
    expect(body["expected"]).toBeUndefined();
    expect((await screen.findByRole("status")).textContent).toMatch(/^Deletion queued/);
    await waitFor(() => expect(readsOf(posts, "session_registry_view").length).toBeGreaterThan(before));
  });

  it("resubmits the selected sessions as pending once confirmed, and starts nothing", async () => {
    const { posts } = await openRegistry();
    const resubmits = () => posts.filter((p) => p.body["action"] === "resubmit_sessions_as_pending");
    expect((button("Resubmit as Pending") as HTMLButtonElement).disabled).toBe(true);
    await selectRow("2002");
    expect((button("Resubmit as Pending") as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(button("Resubmit as Pending"));
    expect(await answerConfirm("OK")).toMatch(/^Resubmit the runs of the selected sessions as pending\?/);
    await waitFor(() => expect(resubmits()).toHaveLength(1));
    expect(resubmits()[0]!.body["data"]).toEqual([{ session_id: ["2002"] }]);
    expect((await screen.findByRole("status")).textContent).toMatch(/^Resubmitted as pending/);
    expect(posts.filter((p) => p.body["action"] === "start_pending_tasks")).toHaveLength(0);
  });

  it("keeps the sessions selected after Resubmit as Pending, ready for Delete", async () => {
    await openRegistry();
    await selectRow("1001");
    fireEvent.click(button("Resubmit as Pending"));
    await answerConfirm("OK");
    expect((await screen.findByRole("status")).textContent).toMatch(/^Resubmitted as pending/);
    const box = within(screen.getByText("1001").closest("tr")!).getByRole("checkbox") as HTMLInputElement;
    // Past the point a refresh would have landed: the selection is still there.
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(box.checked).toBe(true);
    expect((button("Delete") as HTMLButtonElement).disabled).toBe(false);
  });

  it("says what Resubmit as Pending did: the counts, and each run copied with another pipeline", async () => {
    const answer = resubmitSessionsResponse.body;
    resubmitSessionsResponse.body = {
      resubmitted: 1,
      sessions: ["9009"],
      no_run: ["1001"],
      already_pending: [],
      remapped: [{ session_id: "2002", new_session_id: "9009", run: 41, pipeline_config_key: 1, replaced_by: 11 }],
    };
    try {
      await openRegistry();
      await selectRow("2002");
      fireEvent.click(button("Resubmit as Pending"));
      await answerConfirm("OK");
      const status = await screen.findByRole("status");
      expect(status.textContent).toBe(
        "Resubmitted as pending: 1 session, whose runs wait on Pipelines Status until Check Pending starts them. " +
          "1 session with no run, skipped (1001). " +
          "1 run copied with the pipeline configuration that replaced its own: run 41: pipeline 1 → 11.",
      );
      // A copy that runs another configuration is a message the user must read.
      expect(status.dataset["tone"]).toBe("warn");
    } finally {
      resubmitSessionsResponse.body = answer;
    }
  });

  it("selects every session of the page with the heading's box, and acts on them all", async () => {
    const { posts } = await openRegistry();
    const all = screen.getByRole("checkbox", { name: "Select all rows on this page" }) as HTMLInputElement;
    fireEvent.click(all);
    await waitFor(() => expect(all.checked).toBe(true));
    fireEvent.click(button("Resubmit as Pending"));
    await answerConfirm("OK");
    const resubmits = () => posts.filter((p) => p.body["action"] === "resubmit_sessions_as_pending");
    await waitFor(() => expect(resubmits()).toHaveLength(1));
    const sent = (resubmits()[0]!.body["data"] as { session_id: string[] }[])[0]!.session_id;
    expect([...sent].sort()).toEqual(["1001", "2002", "3003"]);
  });

  it("posts nothing when Resubmit as Pending is cancelled", async () => {
    const { posts } = await openRegistry();
    await selectRow("2002");
    fireEvent.click(button("Resubmit as Pending"));
    await answerConfirm("Cancel");
    expect(posts.filter((p) => p.body["action"] === "resubmit_sessions_as_pending")).toHaveLength(0);
  });

  it("does not offer Resubmit as Pending to a user without run_pipelines", async () => {
    loginCapabilities = ["jetstore_read", "delete_session"];
    await mount();
    await openTab("Session Registry", SESSION_MARKER);
    await selectRow("2002");
    expect((button("Resubmit as Pending") as HTMLButtonElement).disabled).toBe(true);
  });

  it("reports a 409 and asks the user to select again", async () => {
    deleteResponse = { status: 409, body: { error: "the sessions to delete changed; review them again" } };
    const { posts } = await openRegistry();
    await selectRow("1001");
    fireEvent.click(button("Delete"));
    await answerConfirm("OK");
    expect((await screen.findByRole("alert")).textContent).toMatch(/changed since they were listed/);
    expect(deletePosts(posts)).toHaveLength(1);
  });

  it("reports a refused preview, asks nothing, and posts nothing", async () => {
    previewResponse = { status: 404, body: { error: "session 1001: not registered in session_registry" } };
    const { posts } = await openRegistry();
    await selectRow("1001");
    fireEvent.click(button("Delete"));
    // The server's own text, which names the session no longer registered; Home
    // dropped it and the alert read as a generic refusal.
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Could not list the sessions to delete: session 1001: not registered in session_registry",
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(deletePosts(posts)).toHaveLength(0);
  });
});

describe("Session Registry's Preview Purge", () => {
  const SESSION_MARKER = "2026-11-01 10:00";
  const previewPurgePosts = (posts: Posted[]) => posts.filter((p) => p.body["action"] === "preview_purge");

  async function openRegistry(capabilities = ["run_pipelines", "jetstore_read", "delete_session"]) {
    loginCapabilities = capabilities;
    const mounted = await mount();
    await openTab("Session Registry", SESSION_MARKER);
    return mounted;
  }

  it("is enabled for a holder of delete_session, with nothing selected", async () => {
    await openRegistry();
    expect((button("Preview Purge") as HTMLButtonElement).disabled).toBe(false);
  });

  it("is disabled for a user without delete_session, and posts nothing", async () => {
    const { posts } = await openRegistry(["run_pipelines", "jetstore_read"]);
    const previewButton = button("Preview Purge") as HTMLButtonElement;
    expect(previewButton.disabled).toBe(true);
    fireEvent.click(previewButton);
    expect(previewPurgePosts(posts)).toHaveLength(0);
  });

  it("posts preview_purge once, and shows the settings and the report's lines, saying nothing was deleted", async () => {
    const { posts } = await openRegistry();
    fireEvent.click(button("Preview Purge"));
    const dialog = await screen.findByRole("dialog", { name: "Purge Preview" });
    const report = await within(dialog).findByLabelText("Purge preview report");
    expect(previewPurgePosts(posts)).toHaveLength(1);
    expect(previewPurgePosts(posts)[0]!.body).toMatchObject({ action: "preview_purge" });
    expect(report.textContent).toBe(purgePreviewBody.lines.join("\n"));
    expect(within(dialog).getByText("A preview: nothing was deleted.")).toBeTruthy();
    const settings = within(dialog).getByRole("list", { name: "Purge settings" }).textContent ?? "";
    expect(settings).toContain("registered before 2026-10-31 07:00 UTC (RETENTION_DAYS 30 days)");
    expect(settings).toContain("before 2026-11-10 07:00 UTC (DOMAIN_TABLES_RETENTION_DAYS 20 days)");
    expect(settings).toContain("Agent audit trail: kept (AGENT_AUDIT_RETENTION_DAYS is not set)");
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Purge Preview" })).toBeNull());
    expect(previewPurgePosts(posts)).toHaveLength(1);
  });

  it("shows a spinner while the server runs the preview", async () => {
    let release: () => void = () => {};
    purgePreviewGate = new Promise<void>((resolve) => (release = resolve));
    await openRegistry();
    fireEvent.click(button("Preview Purge"));
    const dialog = await screen.findByRole("dialog", { name: "Purge Preview" });
    expect(within(dialog).getByRole("status").textContent).toMatch(/Running the purge's dry run/);
    expect(within(dialog).queryByLabelText("Purge preview report")).toBeNull();
    release();
    await within(dialog).findByLabelText("Purge preview report");
    expect(within(dialog).queryByRole("status")).toBeNull();
  });

  it("shows the 422 naming the variable that is not set, in the dialog", async () => {
    purgePreviewResponse = {
      status: 422,
      body: {
        error:
          "the purge preview cannot run: RETENTION_DAYS is not set: the purge is off at this installation, and there is nothing to preview",
      },
    };
    await openRegistry();
    fireEvent.click(button("Preview Purge"));
    const dialog = await screen.findByRole("dialog", { name: "Purge Preview" });
    expect((await within(dialog).findByRole("alert")).textContent).toBe(
      "The preview cannot run: RETENTION_DAYS is not set: the purge is off at this installation, and there is nothing to preview",
    );
    expect(within(dialog).queryByLabelText("Purge preview report")).toBeNull();
  });

  it("shows the 409 of a preview already running, in the dialog", async () => {
    purgePreviewResponse = {
      status: 409,
      body: { error: "a purge preview is already running on this server: wait for it to end, then press Preview Purge again" },
    };
    await openRegistry();
    fireEvent.click(button("Preview Purge"));
    const dialog = await screen.findByRole("dialog", { name: "Purge Preview" });
    expect((await within(dialog).findByRole("alert")).textContent).toMatch(/already running on this server/);
  });
});
