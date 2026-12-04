/**
 * @vitest-environment jsdom
 *
 * **A flow that opens on its table, adds, and comes back to it, in the app.**
 * 2026-10-01.
 *
 * Until this file no test rendered a flow that jumped and returned: an
 * assessment found the proof-flow walks, the schema tests and the
 * fidelity check all pinning structure, and nothing driving *add, then back to
 * the table* through the screen a user sees. `proofFlows.test.ts` drives the same
 * documents through `engine` + `interpret` in memory; what is checked here is the
 * part that only exists in `FlowRunner` — the jump applied after a table button,
 * the table re-reading when the flow lands back on it, and a dialog's action
 * closing the dialog rather than the flow.
 *
 * **The stub server is stateful, which is the point.** An insert adds a row and
 * an update replaces one, so *the new entry is on the table* is a statement about
 * what the screen read back after the save, not about what was posted.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, NavLink, Route, Routes, useLocation } from "react-router-dom";

import { ApiClient } from "../api/client";
import type { JetsRow } from "../datatable/types";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider, useNotifications } from "../shell/notifications";
import { PromptsProvider } from "../shell/prompts";
import clientTable from "../../../jets/workspace_assets/table_configs/client.tc.json";
import orgTable from "../../../jets/workspace_assets/table_configs/org.tc.json";
import scSourceConfigKey from "../../../jets/workspace_assets/table_configs/scSourceConfigKey.tc.json";
import inputFormatTable from "../../../jets/workspace_assets/table_configs/input_format.tc.json";
import scSingleOrMultiPart from "../../../jets/workspace_assets/table_configs/scSingleOrMultiPartFileOption.tc.json";
import irDomainKeyCheckTable from "../../../jets/workspace_assets/table_configs/irDomainKeyCheckTable.tc.json";
import clientRegistryFlow from "../../../jets/workspace_assets/user_flows/clientRegistryUF.uf.json";
import clientRegistryActions from "../../../jets/workspace_assets/user_flows/clientRegistryUF.ua.json";
import clientRegistryForms from "../../../jets/workspace_assets/user_flows/clientRegistryUF.form.json";
import sourceConfigFlow from "../../../jets/workspace_assets/user_flows/sourceConfigUF.uf.json";
import sourceConfigActions from "../../../jets/workspace_assets/user_flows/sourceConfigUF.ua.json";
import sourceConfigForms from "../../../jets/workspace_assets/user_flows/sourceConfigUF.form.json";
import startPipelineFlow from "../../../jets/workspace_assets/user_flows/startPipelineUF.uf.json";
import startPipelineActions from "../../../jets/workspace_assets/user_flows/startPipelineUF.ua.json";
import startPipelineForms from "../../../jets/workspace_assets/user_flows/startPipelineUF.form.json";
import pipelineConfigKey from "../../../jets/workspace_assets/table_configs/pipeline_config_key.tc.json";
import mainInputRegistryKey from "../../../jets/workspace_assets/table_configs/main_input_registry_key.tc.json";
import spSummaryDataSources from "../../../jets/workspace_assets/table_configs/spSummaryDataSources.tc.json";
import { FlowRoute } from "../App";
import { FlowRunner } from "./FlowRunner";
import { withReturnTo } from "./routes";

afterEach(cleanup);

const serialise = (v: unknown) => `${JSON.stringify(v, null, 2)}\n`;

/** The committed documents, which is what a workspace installs. */
const files: Record<string, string> = {
  "user_flows/clientRegistryUF.uf.json": serialise(clientRegistryFlow),
  "user_flows/clientRegistryUF.ua.json": serialise(clientRegistryActions),
  "user_flows/clientRegistryUF.form.json": serialise(clientRegistryForms),
  "table_configs/client.tc.json": serialise(clientTable),
  "table_configs/org.tc.json": serialise(orgTable),
  "user_flows/sourceConfigUF.uf.json": serialise(sourceConfigFlow),
  "user_flows/sourceConfigUF.ua.json": serialise(sourceConfigActions),
  "user_flows/sourceConfigUF.form.json": serialise(sourceConfigForms),
  "table_configs/scSourceConfigKey.tc.json": serialise(scSourceConfigKey),
  "table_configs/input_format.tc.json": serialise(inputFormatTable),
  "table_configs/scSingleOrMultiPartFileOption.tc.json": serialise(scSingleOrMultiPart),
  "table_configs/irDomainKeyCheckTable.tc.json": serialise(irDomainKeyCheckTable),
  "user_flows/startPipelineUF.uf.json": serialise(startPipelineFlow),
  "user_flows/startPipelineUF.ua.json": serialise(startPipelineActions),
  "user_flows/startPipelineUF.form.json": serialise(startPipelineForms),
  "table_configs/pipeline_config_key.tc.json": serialise(pipelineConfigKey),
  "table_configs/main_input_registry_key.tc.json": serialise(mainInputRegistryKey),
  "table_configs/spSummaryDataSources.tc.json": serialise(spSummaryDataSources),
};

/**
 * `source_config`'s columns, in `scSourceConfigKey.tc.json`'s order.
 * Sixteen since Release 4.0.4 (2026-10-15), with `is_cumulative`; eighteen since
 * 2026-11-27, with `feed_profile_json` and `exclude_file_names_json`. Seventeen
 * since 2026-12-03: `automated` is deprecated and the table no longer reads it.
 */
const SOURCE_CONFIG_COLUMNS = [
  "key", "client", "org", "object_type", "table_name", "domain_keys_json",
  "code_values_mapping_json", "input_columns_json", "input_columns_positions_csv",
  "input_format", "is_part_files", "input_format_data_json", "schema_provider_json", "is_cumulative",
  "feed_profile_json", "exclude_file_names_json", "last_update",
] as const;

interface Posted {
  path: string;
  body: Record<string, unknown>;
}

/**
 * The apiserver, holding two tables' rows and changing them on a write.
 *
 * `insert_rows` into `client_registry` and `source_config` appends; into
 * `update/source_config` replaces the row with that key. Anything else this
 * screen sends and the stub does not expect is a 422, so a wrong request fails
 * by name rather than by an empty table.
 *
 * `fillers` puts that many source configurations *before* record 42, so with
 * twenty of them it is on the table's second page — and a `read` honours the
 * page's `offset` and `limit`, as the apiserver does.
 */
const RECORD_42_PROFILE = '{"declared_at": "2026-11-21", "declared_by": "analyst@example.com"}';
const RECORD_42_EXCLUDED = '["_trailer"]';

function stubServer(fillers = 0, domainKeyCheck = 0) {
  const posts: Posted[] = [];
  const clients: JetsRow[] = [["GLOBEX", "the first client", "2026-09-30"]];
  const sources: JetsRow[] = [
    ...Array.from({ length: fillers }, (_, i): JetsRow => [
      String(100 + i), "GLOBEX", `ORG${i}`, "claim", `GLOBEX_ORG${i}_claim`,
      null, null, null, null, "csv", "0", "", null, "0", null, null, "2026-09-30",
    ]),
    // Record 42 is cumulative, has a feed profile and excludes a file name, so
    // an edit that drops any of them is visible.
    ["42", "GLOBEX", "EAST", "claim", "GLOBEX_EAST_claim", null, null, null, null, "csv", "0", "", null, "1",
      RECORD_42_PROFILE, RECORD_42_EXCLUDED, "2026-09-30"],
  ];
  let nextKey = 43;

  const fetchImpl = vi.fn(async (url: string | URL, init?: RequestInit) => {
    const path = String(url);
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    posts.push({ path, body });
    const ok = (payload: unknown) => new Response(JSON.stringify(payload), { status: 200 });

    if (path === "/login") {
      return ok({
        token: "t0",
        name: "Test User",
        user_email: "user@example.com",
        is_admin: false,
        capabilities: ["workspace_ide", "client_config", "run_pipelines"],
      });
    }

    const table = ((body["fromClauses"] as { table: string }[] | undefined) ?? [])[0]?.table;
    switch (body["action"]) {
      case "get_workspace_uri":
        return ok({ workspace_name: "jets_ws", workspace_uri: "git@example", workspace_branch: "jets_ai", workspace_file_key_label_re: "" });

      case "get_workspace_document": {
        const name = (body["data"] as { file_name: string }[])[0]!.file_name;
        const text = files[decodeURIComponent(name.replace(/\+/g, " "))];
        return text === undefined
          ? new Response(JSON.stringify({ error: `no such file: ${name}` }), { status: 404 })
          : ok({ file_content: text });
      }

      case "read":
        if (table === "client_registry") return ok({ rows: clients, totalRowCount: clients.length });
        if (table === "source_config") {
          const offset = Number(body["offset"] ?? 0);
          const limit = Number(body["limit"] ?? 0);
          const page = limit > 0 ? sources.slice(offset, offset + limit) : sources;
          return ok({ rows: page, totalRowCount: sources.length });
        }
        if (table === "input_registry_domain_key_check" && domainKeyCheck > 0) {
          const rows = [["7", "GLOBEX", "EAST", "claim", "in/early_file.csv", "Other", "claim", "s1", "2026-12-01"]];
          return ok({ rows, totalRowCount: rows.length });
        }
        return ok({ rows: [], totalRowCount: 0 });

      case "raw_query_map": {
        const map = body["query_map"] as Record<string, string>;
        const result_map: Record<string, unknown> = {};
        for (const name of Object.keys(map)) {
          if (name === "clients") result_map[name] = clients.map((r) => [r[0]]);
          else if (name === "orgs") result_map[name] = [["EAST"], ["WEST"]];
          else if (name === "objectTypes") result_map[name] = [["claim", "rdf:Claim"]];
          // The domain key check after a save (2026-12-03): nothing to repair,
          // so the save returns to the table.
          else if (name === "domainKeyCheckCountForTable") result_map[name] = [[String(domainKeyCheck)]];
          else result_map[name] = [];
        }
        return ok({ result_map });
      }

      case "insert_rows": {
        const row = (body["data"] as Record<string, unknown>[])[0]!;
        const text = (key: string) => (row[key] == null ? null : String(row[key]));
        if (table === "client_registry") {
          clients.push([text("client"), text("details"), "2026-10-01"]);
          return ok({});
        }
        if (table === "source_config" || table === "update/source_config") {
          const key = table === "source_config" ? String(nextKey++) : text("key")!;
          const record = SOURCE_CONFIG_COLUMNS.map((column) =>
            column === "key" ? key : column === "last_update" ? "2026-10-01" : text(column),
          );
          const at = sources.findIndex((r) => r[0] === key);
          if (at === -1) sources.push(record);
          else sources[at] = record;
          return ok({});
        }
        if (table === "repair/input_registry_domain_keys") return ok({ message: "Repaired 1 file registration(s)." });
        return new Response(JSON.stringify({ error: `unexpected insert into ${table}` }), { status: 422 });
      }

      default:
        return new Response(JSON.stringify({ error: `unexpected action ${String(body["action"])}` }), { status: 422 });
    }
  }) as unknown as typeof fetch;

  return { fetchImpl, posts, clients, sources };
}

function Banners() {
  const { error, status } = useNotifications();
  return (
    <>
      {error != null && <div role="alert">{error}</div>}
      {status != null && <div role="status">{status}</div>}
    </>
  );
}

/** Every location the router has shown, as `key pathname+search`. */
const visited: string[] = [];

function LocationProbe() {
  const location = useLocation();
  const entry = `${location.key} ${location.pathname}${location.search}`;
  if (visited.at(-1) !== entry) visited.push(entry);
  return null;
}

/** The flow menu's link, written as `AppShell`'s `FlowMenu` writes it. */
function MenuLink({ to }: { to: string }) {
  const location = useLocation();
  return <NavLink to={withReturnTo(to, `${location.pathname}${location.search}`)}>the menu entry</NavLink>;
}

async function mount(
  flowKey: string,
  {
    fillers = 0,
    search = "",
    menu,
    domainKeyCheck = 0,
  }: { fillers?: number; search?: string; menu?: string; domainKeyCheck?: number } = {},
) {
  visited.length = 0;
  const server = stubServer(fillers, domainKeyCheck);
  const api = new ApiClient("", server.fetchImpl);
  await api.login("user@example.com", "pw");
  render(
    <ApiProvider api={api}>
      <NotificationsProvider>
        <PromptsProvider>
          <Banners />
          <MemoryRouter initialEntries={[`/flow/${flowKey}${search}`]}>
            <LocationProbe />
            {menu !== undefined && <MenuLink to={menu} />}
            <Routes>
              {/* `App.tsx`'s element when a case opens a menu, the bare runner otherwise. */}
              <Route
                path="/flow/:key"
                element={menu !== undefined ? <FlowRoute api={api} /> : <FlowRunner api={api} />}
              />
              <Route path="/home" element={<p>the home screen</p>} />
            </Routes>
          </MemoryRouter>
        </PromptsProvider>
      </NotificationsProvider>
    </ApiProvider>,
  );
  return server;
}

/** The `insert_rows` bodies, in order, by the table they name. */
const inserts = (posts: Posted[]) =>
  posts
    .filter((p) => p.body["action"] === "insert_rows")
    .map((p) => (p.body["fromClauses"] as { table: string }[])[0]!.table);

const button = (name: string) => screen.getByRole("button", { name }) as HTMLButtonElement;

/**
 * Ticks the row of the table on screen whose cells include `text`, unless it is
 * ticked already — which on the edit path it is, because the table restores the
 * record's value from form state, and clicking it again would clear it.
 */
function tickRow(text: string) {
  const row = screen.getByText(text).closest("tr")!;
  const box = within(row).getByRole("checkbox") as HTMLInputElement;
  if (!box.checked) fireEvent.click(box);
}

describe("Clients & Vendors opens on the client table and adds from it", () => {
  it("opens on the table, with + Add on it and Close rather than Previous", async () => {
    await mount("clientRegistryUF");
    expect(await screen.findByText("GLOBEX")).toBeTruthy();
    expect(button("+ Add")).toBeTruthy();
    expect(button("Close")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Previous" })).toBeNull();
    // The step removed from the flow is not there to be shown.
    expect(screen.queryByText("Create a client and add vendors")).toBeNull();
  });

  it("adds a client in the dialog and lands back on the client list with it", async () => {
    const { posts } = await mount("clientRegistryUF");
    await screen.findByText("GLOBEX");
    fireEvent.click(button("+ Add"));

    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Client Name"), { target: { value: "ACME" } });
    fireEvent.change(within(dialog).getByLabelText("Client Details"), { target: { value: "a note" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    // The new client is on the table, which re-read after the insert — and the
    // flow is still on screen: the dialog closed, not the flow.
    expect(await screen.findByText("ACME")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByText("the home screen")).toBeNull();
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Clients & Vendors");

    expect(inserts(posts)).toEqual(["client_registry"]);
    const insert = posts.find((p) => p.body["action"] === "insert_rows")!;
    expect(insert.body["data"]).toEqual([{ client: "ACME", details: "a note" }]);
  });

  it("refuses an Add Client with no name in the dialog, and posts nothing", async () => {
    // The dialog's own `required` rule, which `validate` checked on the page
    // *under* the dialog until 2026-10-01.
    const { posts } = await mount("clientRegistryUF");
    await screen.findByText("GLOBEX");
    fireEvent.click(button("+ Add"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Add" }));

    expect(await within(dialog).findByText("Client name is required.")).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(inserts(posts)).toEqual([]);
  });
});

describe("Source Configuration opens on its table, adds and edits, and returns to it", () => {
  /** From the add page to the summary, choosing CSV and a single file. */
  async function fillAddPage(org: string) {
    const client = (await screen.findByLabelText("Client")) as HTMLSelectElement;
    await waitFor(() => expect(client.options.length).toBeGreaterThan(1));
    fireEvent.change(client, { target: { value: "GLOBEX" } });
    const orgs = (await screen.findByLabelText("Organization")) as HTMLSelectElement;
    await waitFor(() => expect(orgs.options.length).toBeGreaterThan(1));
    fireEvent.change(orgs, { target: { value: org } });
    const objectType = screen.getByLabelText("Object Type") as HTMLSelectElement;
    await waitFor(() => expect(objectType.options.length).toBeGreaterThan(1));
    fireEvent.change(objectType, { target: { value: "claim" } });
    fireEvent.click(button("Next"));
  }

  /** From the file type page to the table, through the summary's Save. */
  async function walkToSave() {
    await screen.findByText("CSV file with headers (most common)");
    tickRow("CSV file with headers (most common)");
    fireEvent.click(button("Next"));
    await screen.findByText("Data source is a single file (most common)");
    tickRow("Data source is a single file (most common)");
    fireEvent.click(button("Next"));
    for (const label of ["Domain Key(s) (json)", "Code Values Mapping (csv or json)", "Schema Provider JSON", "Feed Profile (json)"]) {
      await screen.findByLabelText(label);
      fireEvent.click(button("Next"));
    }
    await screen.findByText("File Configuration Summary");
    fireEvent.click(button("Save"));
  }

  it("adds from + Add, saves, and is back on the table with the new entry", async () => {
    const { posts } = await mount("sourceConfigUF");
    await screen.findByText("GLOBEX_EAST_claim");
    fireEvent.click(button("+ Add"));
    await fillAddPage("WEST");
    await walkToSave();

    // Back on the table — the *Edit* button is the table page's — and the row the
    // insert created is on it, read back from the server rather than assumed.
    expect(await screen.findByText("GLOBEX_WEST_claim")).toBeTruthy();
    expect(button("Edit")).toBeTruthy();
    expect(screen.getByText("GLOBEX_EAST_claim")).toBeTruthy();
    expect(inserts(posts)).toEqual(["source_config"]);
  });

  it("goes from a save to the domain key check, and Repair repairs the saved table's files", async () => {
    // 2026-12-03. A file that arrived before its source configuration's domain
    // keys were set keeps the keys it arrived under; after a save that leaves
    // any such file, the flow lists them and offers to repair them.
    const { posts } = await mount("sourceConfigUF", { domainKeyCheck: 1 });
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    await walkToSave();

    expect(await screen.findByText("in/early_file.csv")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Files Registered under Other Domain Keys" })).toBeTruthy();
    expect(screen.getByText("Files to Repair")).toBeTruthy();
    const checkRead = posts.find(
      (p) => p.body["action"] === "read" &&
        (p.body["fromClauses"] as { table: string }[])[0]!.table === "input_registry_domain_key_check",
    )!;
    expect(JSON.stringify(checkRead.body["whereClauses"])).toContain("GLOBEX_EAST_claim");

    fireEvent.click(button("Repair"));
    await screen.findByText("GLOBEX_EAST_claim");
    expect(button("Edit")).toBeTruthy();
    expect(inserts(posts)).toEqual(["update/source_config", "repair/input_registry_domain_keys"]);
    const repair = posts.find((p) =>
      (p.body["fromClauses"] as { table: string }[] | undefined)?.[0]?.table === "repair/input_registry_domain_keys")!;
    expect(repair.body["data"]).toEqual([{ table_name: "GLOBEX_EAST_claim" }]);
  });

  it("skips the domain key check back to the table, repairing nothing", async () => {
    const { posts } = await mount("sourceConfigUF", { domainKeyCheck: 1 });
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    await walkToSave();
    await screen.findByText("in/early_file.csv");
    fireEvent.click(button("Skip"));
    await screen.findByText("GLOBEX_EAST_claim");
    expect(button("Edit")).toBeTruthy();
    expect(inserts(posts)).toEqual(["update/source_config"]);
  });

  it("returns to the table after an Edit, and + Add after it inserts rather than updating", async () => {
    // **The edit path must not leak into an add.** The edit path leaves `key` and fourteen other keys
    // in the flow's one form state; *+ Add* must clear them, or the save below
    // goes to `update/source_config` with key 42 and overwrites the record just
    // edited. Proved by mutation: take `key` out of `scGoToAddSourceConfig`'s
    // `remove` list and the last assertion fails with `update/source_config`.
    const { posts, sources } = await mount("sourceConfigUF");
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    await walkToSave();
    await screen.findByText("GLOBEX_EAST_claim");
    expect(button("Edit")).toBeTruthy();
    expect(inserts(posts)).toEqual(["update/source_config"]);

    fireEvent.click(button("+ Add"));
    await fillAddPage("WEST");
    await walkToSave();

    expect(await screen.findByText("GLOBEX_WEST_claim")).toBeTruthy();
    expect(inserts(posts)).toEqual(["update/source_config", "source_config"]);
    // Both records are there: the edit did not get overwritten by the add.
    expect(sources.map((r) => [r[0], r[SOURCE_CONFIG_COLUMNS.indexOf("table_name")]])).toEqual([
      ["42", "GLOBEX_EAST_claim"],
      ["43", "GLOBEX_WEST_claim"],
    ]);
  });

  it("carries is_cumulative from the record, and from the dropdown, into the save", async () => {
    // Release 4.0.4, 2026-10-15. The flag is a dropdown on the single-or-multi-part
    // page and a read-only one on the summary; the save sends it as 0 or 1, as it
    // sends `is_part_files`, and always sends it — the statement names the column
    // and it is `NOT NULL`.
    const { posts } = await mount("sourceConfigUF");
    const saved = () =>
      posts
        .filter((p) => p.body["action"] === "insert_rows")
        .map((p) => [
          (p.body["fromClauses"] as { table: string }[])[0]!.table,
          (p.body["data"] as Record<string, unknown>[])[0]!["is_cumulative"],
        ]);

    // An edit keeps what the record says: the binding publishes it, and the
    // dropdown opens on it rather than on its default.
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    await screen.findByText("CSV file with headers (most common)");
    tickRow("CSV file with headers (most common)");
    fireEvent.click(button("Next"));
    await screen.findByText("Data source is a single file (most common)");
    expect((screen.getByLabelText("Is each delivery cumulative?") as HTMLSelectElement).value).toBe("1");
    tickRow("Data source is a single file (most common)");
    fireEvent.click(button("Next"));
    for (const label of ["Domain Key(s) (json)", "Code Values Mapping (csv or json)", "Schema Provider JSON", "Feed Profile (json)"]) {
      await screen.findByLabelText(label);
      fireEvent.click(button("Next"));
    }
    await screen.findByText("File Configuration Summary");
    fireEvent.click(button("Save"));
    await screen.findByText("GLOBEX_EAST_claim");
    expect(saved()).toEqual([["update/source_config", 1]]);

    // An add starts at the default, No, and saves what the user picks.
    fireEvent.click(button("+ Add"));
    await fillAddPage("WEST");
    await screen.findByText("CSV file with headers (most common)");
    tickRow("CSV file with headers (most common)");
    fireEvent.click(button("Next"));
    await screen.findByText("Data source is a single file (most common)");
    const cumulative = screen.getByLabelText("Is each delivery cumulative?") as HTMLSelectElement;
    expect(cumulative.value).toBe("0");
    tickRow("Data source is a single file (most common)");
    fireEvent.change(cumulative, { target: { value: "1" } });
    fireEvent.click(button("Next"));
    for (const label of ["Domain Key(s) (json)", "Code Values Mapping (csv or json)", "Schema Provider JSON", "Feed Profile (json)"]) {
      await screen.findByLabelText(label);
      fireEvent.click(button("Next"));
    }
    await screen.findByText("File Configuration Summary");
    fireEvent.click(button("Save"));
    expect(await screen.findByText("GLOBEX_WEST_claim")).toBeTruthy();
    expect(saved()).toEqual([
      ["update/source_config", 1],
      ["source_config", 1],
    ]);
  });

  it("carries the feed profile from the record into the save, and an emptied field clears it", async () => {
    // 2026-11-21. The profile is a page of its own, after the schema provider's;
    // the binding publishes the stored text, so an edit that does not touch it
    // saves it unchanged, and an emptied field is sent as "" — which the server
    // stores as no profile — rather than left out, which would keep it.
    const { posts } = await mount("sourceConfigUF");
    const saved = () =>
      posts
        .filter((p) => p.body["action"] === "insert_rows")
        .map((p) => (p.body["data"] as Record<string, unknown>[])[0]!["feed_profile_json"]);

    async function editRecord42(profile?: string) {
      await screen.findByText("GLOBEX_EAST_claim");
      tickRow("GLOBEX_EAST_claim");
      fireEvent.click(button("Edit"));
      await screen.findByText("CSV file with headers (most common)");
      tickRow("CSV file with headers (most common)");
      fireEvent.click(button("Next"));
      await screen.findByText("Data source is a single file (most common)");
      tickRow("Data source is a single file (most common)");
      fireEvent.click(button("Next"));
      for (const label of ["Domain Key(s) (json)", "Code Values Mapping (csv or json)", "Schema Provider JSON"]) {
        await screen.findByLabelText(label);
        fireEvent.click(button("Next"));
      }
      const field = (await screen.findByLabelText("Feed Profile (json)")) as HTMLInputElement;
      if (profile !== undefined) fireEvent.change(field, { target: { value: profile } });
      fireEvent.click(button("Next"));
      await screen.findByText("File Configuration Summary");
      fireEvent.click(button("Save"));
      await screen.findByText("GLOBEX_EAST_claim");
      return field;
    }

    await editRecord42();
    expect(saved()).toEqual([RECORD_42_PROFILE]);
    await editRecord42("");
    expect(saved()).toEqual([RECORD_42_PROFILE, ""]);
  });

  it("carries the excluded file names from the record into the save, and an emptied field clears them", async () => {
    // 2026-11-27. The field is on the single-or-multi-part page, under the
    // cumulative dropdown; like the feed profile, an untouched field saves the
    // stored list and an emptied one is sent as "", which the server stores as
    // no list, rather than left out, which would keep it.
    const { posts } = await mount("sourceConfigUF");
    const saved = () =>
      posts
        .filter((p) => p.body["action"] === "insert_rows")
        .map((p) => (p.body["data"] as Record<string, unknown>[])[0]!["exclude_file_names_json"]);

    async function editRecord42(list?: string) {
      await screen.findByText("GLOBEX_EAST_claim");
      tickRow("GLOBEX_EAST_claim");
      fireEvent.click(button("Edit"));
      await screen.findByText("CSV file with headers (most common)");
      tickRow("CSV file with headers (most common)");
      fireEvent.click(button("Next"));
      await screen.findByText("Data source is a single file (most common)");
      tickRow("Data source is a single file (most common)");
      const field = (await screen.findByLabelText("Files not to register (json)")) as HTMLInputElement;
      expect(field.value).toBe(RECORD_42_EXCLUDED);
      if (list !== undefined) fireEvent.change(field, { target: { value: list } });
      fireEvent.click(button("Next"));
      for (const label of ["Domain Key(s) (json)", "Code Values Mapping (csv or json)", "Schema Provider JSON", "Feed Profile (json)"]) {
        await screen.findByLabelText(label);
        fireEvent.click(button("Next"));
      }
      await screen.findByText("File Configuration Summary");
      fireEvent.click(button("Save"));
      await screen.findByText("GLOBEX_EAST_claim");
    }

    await editRecord42();
    expect(saved()).toEqual([RECORD_42_EXCLUDED]);
    // The stub now holds what was saved, so the second edit opens on the list too.
    await editRecord42("");
    expect(saved()).toEqual([RECORD_42_EXCLUDED, ""]);
  });

  it("saves is_cumulative as 0 when nobody touches it", async () => {
    const { posts } = await mount("sourceConfigUF");
    await screen.findByText("GLOBEX_EAST_claim");
    fireEvent.click(button("+ Add"));
    await fillAddPage("WEST");
    await walkToSave();
    expect(await screen.findByText("GLOBEX_WEST_claim")).toBeTruthy();
    const row = posts.filter((p) => p.body["action"] === "insert_rows").map((p) => (p.body["data"] as Record<string, unknown>[])[0]!);
    expect(row.map((r) => r["is_cumulative"])).toEqual([0]);
  });

  it("cancels from the add page back to the table rather than out of the flow", async () => {
    const { posts } = await mount("sourceConfigUF");
    await screen.findByText("GLOBEX_EAST_claim");
    fireEvent.click(button("+ Add"));
    await screen.findByLabelText("Client");
    fireEvent.click(button("Cancel"));
    expect(await screen.findByText("GLOBEX_EAST_claim")).toBeTruthy();
    expect(button("+ Add")).toBeTruthy();
    expect(screen.queryByText("the home screen")).toBeNull();
    expect(inserts(posts)).toEqual([]);
  });

  it("forgets a cancelled edit, so Edit needs a fresh selection and then shows the saved value", async () => {
    // Fixed 2026-10-01. *Cancel* returned to the
    // table with a bare `goToState`, leaving the record's selection and every key
    // the edit had changed in form state. When the table comes back it re-ticks
    // that record and re-publishes it from the row (`useTableBinding`, the restore
    // effect) — **but only if the record is on the page it reads**. Record 42 is on
    // page two here, the table comes back on page one, nothing is re-published, and
    // *Edit* with no row ticked opened record 42 with the cancelled value in it,
    // which *Save* would have written. `scCancelToList` now clears the selection
    // first, so *Edit* is refused until a row is ticked, and ticking one publishes
    // it afresh. Proved by mutation: take the `clearSelection` out of
    // `scCancelToList` and the refusal below is never shown — *Edit* opens the
    // wizard instead, with `["abandoned"]` in the domain keys.
    const { posts, sources } = await mount("sourceConfigUF", { fillers: 20 });
    await screen.findByText("GLOBEX_ORG0_claim");
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));

    async function toDomainKeys() {
      await screen.findByText("CSV file with headers (most common)");
      tickRow("CSV file with headers (most common)");
      fireEvent.click(button("Next"));
      await screen.findByText("Data source is a single file (most common)");
      tickRow("Data source is a single file (most common)");
      fireEvent.click(button("Next"));
      return (await screen.findByLabelText("Domain Key(s) (json)")) as HTMLInputElement;
    }

    let domainKeys = await toDomainKeys();
    fireEvent.change(domainKeys, { target: { value: '["abandoned"]' } });
    fireEvent.click(button("Cancel"));

    // Back on the table's first page, where record 42 is not.
    await screen.findByText("GLOBEX_ORG0_claim");
    expect(screen.queryByText("GLOBEX_EAST_claim")).toBeNull();
    fireEvent.click(button("Edit"));
    expect(await screen.findByText("A file configuration must be selected.")).toBeTruthy();
    expect(screen.queryByText("CSV file with headers (most common)")).toBeNull();

    // Ticking the record again publishes it from the row: the saved value, not
    // the cancelled one, and *Save* updates that record.
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    domainKeys = await toDomainKeys();
    expect(domainKeys.value).toBe("");

    fireEvent.click(button("Next"));
    for (const label of ["Code Values Mapping (csv or json)", "Schema Provider JSON", "Feed Profile (json)"]) {
      await screen.findByLabelText(label);
      fireEvent.click(button("Next"));
    }
    await screen.findByText("File Configuration Summary");
    fireEvent.click(button("Save"));
    await screen.findByText("GLOBEX_ORG0_claim");
    expect(inserts(posts)).toEqual(["update/source_config"]);
    const update = posts.find((p) => p.body["action"] === "insert_rows")!;
    expect((update.body["data"] as Record<string, unknown>[])[0]!["key"]).toBe("42");
    expect(sources.find((r) => r[0] === "42")![SOURCE_CONFIG_COLUMNS.indexOf("domain_keys_json")]).toBeNull();
  });

  it("leaves the flow from the table with Close, which needs no selection", async () => {
    await mount("sourceConfigUF");
    await screen.findByText("GLOBEX_EAST_claim");
    fireEvent.click(button("Close"));
    expect(await screen.findByText("the home screen")).toBeTruthy();
  });
});

describe("Start Pipeline always ends on Home", () => {
  it("leaves for /home on Cancel even when opened from the status filters flow", async () => {
    // Decided 2026-10-02. Opened
    // from `homeFiltersUF`'s status step, the url carries `returnTo` naming that
    // flow, and its *Cancel* and *Start Pipeline & Done* went back to it.
    // `exitScreenPath` is consulted before `returnTo` (`FlowRunner`, `exit`), and
    // `/home` resolves because `SERVED_SCREENS` has a row for it. Proved by
    // mutation: without the `exitScreenPath` this lands on `/flow/homeFiltersUF`,
    // whose documents the stub does not hold, and the home screen never appears.
    await mount("startPipelineUF", { search: "?returnTo=%2Fflow%2FhomeFiltersUF" });
    expect((await screen.findByRole("heading", { level: 1 })).textContent).toBe("Start Pipeline");
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("the home screen")).toBeTruthy();
  });
});

describe("opening the flow you are already in", () => {
  it("restarts it on its table, keeps where it came from, and Close leaves in one press", async () => {
    // Fixed 2026-10-01. The menu entry of the
    // current flow did nothing — same element, same load effect — and set
    // `returnTo` to the flow itself. Now `withReturnTo` carries the flow's own
    // origin over, so the link is the url already showing, and `FlowRoute` keys
    // the runner on `location.key`, which a same-url navigation still renews.
    // Mutations, each red on its own: rendering `FlowRunner` without the key
    // leaves the wizard page on screen and the table never comes back; reverting
    // `withReturnTo`'s carry-over nests the url, so the second visited url names
    // the flow inside its own `returnTo`.
    await mount("sourceConfigUF", { search: "?returnTo=%2Fhome", menu: "/flow/sourceConfigUF" });
    await screen.findByText("GLOBEX_EAST_claim");
    tickRow("GLOBEX_EAST_claim");
    fireEvent.click(button("Edit"));
    await screen.findByText("CSV file with headers (most common)");

    fireEvent.click(screen.getByRole("link", { name: "the menu entry" }));
    await screen.findByText("GLOBEX_EAST_claim");
    expect(button("Edit")).toBeTruthy();
    expect(screen.queryByText("CSV file with headers (most common)")).toBeNull();

    // The same url, under a new key: that is what the remount is keyed on.
    expect(visited.map((v) => v.split(" ")[1])).toEqual([
      "/flow/sourceConfigUF?returnTo=%2Fhome",
      "/flow/sourceConfigUF?returnTo=%2Fhome",
    ]);
    expect(new Set(visited.map((v) => v.split(" ")[0])).size).toBe(2);

    fireEvent.click(button("Close"));
    expect(await screen.findByText("the home screen")).toBeTruthy();
  });
});
