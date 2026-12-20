/**
 * @vitest-environment jsdom
 *
 * The hub's fleet screen against a scripted `/dataTable`, in the shape of
 * `detection/detection.test.tsx`: a real `ApiClient` over a fetch that answers
 * each `read` from fixture rows, filtered by the request's where clauses as the
 * server would, so what is asserted is what the screen sends and how it renders
 * the answer.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiClient } from "../api/client";
import { NAV } from "../App";
import { AppShell } from "../shell/AppShell";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider } from "../shell/notifications";
import { FleetScreen } from "./FleetScreen";
import {
  NO_GROUP,
  effectiveGroups,
  formatTime,
  rollout,
  spokeTree,
  type SpokeRow,
} from "./api";

afterEach(cleanup);

type Cell = string | null;

/** Each table's rows, keyed by column name, as the hub's tables hold them. */
const TABLES: Record<string, Record<string, Cell>[]> = {
  hub_spoke: [
    { stack_id: "lob-a-hub", account: "111111111111", group_name: "Line A", parent: null, first_seen_at: "2026-12-01 08:00:00+00", last_seen_at: "2026-12-20 09:55:00+00", age_min: "5" },
    // Seen through lob-a-hub, so nothing seeds its group.
    { stack_id: "lob-a-east", account: null, group_name: null, parent: "lob-a-hub", first_seen_at: "2026-12-01 08:00:00+00", last_seen_at: "2026-12-20 03:20:00+00", age_min: "400" },
    { stack_id: "lob-b-prod", account: "222222222222", group_name: "Line B", parent: null, first_seen_at: "2026-12-01 08:00:00+00", last_seen_at: "2026-12-20 09:50:00.123+00", age_min: "10" },
    { stack_id: "new-spoke", account: "333333333333", group_name: null, parent: null, first_seen_at: null, last_seen_at: null, age_min: null },
  ],
  hub_fleet_state: [
    { origin: "lob-a-hub", jetstore_version: "2026.12.1", workspace_name: "ws_a", workspace_version: "12", observed_at: "2026-12-20 09:55:00+00" },
    { origin: "lob-a-east", jetstore_version: "2026.12.0", workspace_name: "ws_a", workspace_version: "11", observed_at: "2026-12-20 03:20:00+00" },
    { origin: "lob-b-prod", jetstore_version: "2026.12.1", workspace_name: "ws_b", workspace_version: "12", observed_at: "2026-12-20 09:50:00+00" },
  ],
  hub_pipeline_run: [
    { origin: "lob-a-east", run_key: "42", client: "ClientX", org: "OrgX", process_name: "ProcessP", main_object_type: "TypeT", status: "failed", failure_class: "States.TaskFailed", failure_source: "cause_json", start_time: "2026-12-20 02:00:00+00", last_update: "2026-12-20 02:10:00+00", main_input_records_count: "1-10", dropped_records_count: "1-10" },
    { origin: "lob-b-prod", run_key: "7", client: "ClientY", org: null, process_name: "ProcessQ", main_object_type: "TypeU", status: "failed", failure_class: "States.Timeout", failure_source: "error_json", start_time: "2026-12-20 01:00:00+00", last_update: "2026-12-20 01:30:00+00", main_input_records_count: "5000", dropped_records_count: null },
    { origin: "lob-b-prod", run_key: "8", client: "ClientY", org: null, process_name: "ProcessQ", main_object_type: "TypeU", status: "completed", failure_class: null, failure_source: null, start_time: "2026-12-20 03:00:00+00", last_update: "2026-12-20 03:30:00+00", main_input_records_count: "5000", dropped_records_count: null },
  ],
  hub_alarm_state: [
    { origin: "lob-a-hub", alarm_name: "jets-api-5xx", state: "ALARM", changed_at: "2026-12-20 09:00:00+00" },
    { origin: "lob-b-prod", alarm_name: "jets-db-cpu", state: "OK", changed_at: "2026-12-19 09:00:00+00" },
  ],
  hub_detection: [
    { origin: "lob-b-prod", detection_kind: "anomaly", run_key: "7", signal_type: "freshness", subject_type: "feed", observed_value: "2026-12-18", expected_min: "2026-12-19", expected_max: "2026-12-20", cause_category: null, locus: null, confidence: null, detected_at: "2026-12-20 04:00:00+00" },
    { origin: "lob-a-east", detection_kind: "hypothesis", run_key: "42", signal_type: null, subject_type: null, observed_value: null, expected_min: null, expected_max: null, cause_category: "upstream_data", locus: "job_failed", confidence: "0.8", detected_at: "2026-12-20 03:00:00+00" },
  ],
  hub_ingest_refusal: [
    { batch: "spokes/lob-b-prod/telemetry/20261220T080000.000Z-ab12.json", sender: "lob-b-prod", refused_at: "2026-12-20 08:00:05+00", refusal_class: "unknown_field" },
  ],
};

interface ReadRequest {
  action: string;
  fromClauses: { table: string }[];
  columns: { column: string }[];
  whereClauses: { column: string; values: string[] }[];
}

/** The rows of a read, filtered by its where clauses, in its column order. */
function answer(req: ReadRequest): Cell[][] {
  const table = req.fromClauses[0]?.table ?? "";
  const rows = (TABLES[table] ?? []).filter((row) =>
    req.whereClauses.every((w) => w.values.includes(String(row[w.column]))),
  );
  return rows.map((row) => req.columns.map((c) => row[c.column] ?? null));
}

async function clientWith(login: Record<string, unknown>) {
  const sent: ReadRequest[] = [];
  const fetchImpl = vi.fn(async (url: string, init?: RequestInit) => {
    if (String(url).endsWith("/login")) {
      return new Response(
        JSON.stringify({ token: "t0", name: "Operator", user_email: "operator@example.com", is_admin: false, ...login }),
        { status: 200 },
      );
    }
    const req = JSON.parse(String(init?.body ?? "{}")) as ReadRequest;
    sent.push(req);
    if (req.action !== "read") return new Response(JSON.stringify({ error: "no script" }), { status: 500 });
    const rows = answer(req);
    return new Response(JSON.stringify({ token: "t1", rows, totalRowCount: rows.length }), { status: 200 });
  }) as unknown as typeof fetch;
  const api = new ApiClient("", fetchImpl);
  await api.login("operator@example.com", "pw");
  return { api, sent };
}

const ON_A_HUB = { hub: true, hub_silent_after_min: 180, capabilities: ["jetstore_read", "hub_view"] };

function renderScreen(api: ApiClient) {
  return render(
    <ApiProvider api={api}>
      <NotificationsProvider>
        <MemoryRouter initialEntries={["/fleet"]}>
          <Routes>
            <Route path="/fleet" element={<FleetScreen api={api} />} />
          </Routes>
        </MemoryRouter>
      </NotificationsProvider>
    </ApiProvider>,
  );
}

function renderShell(api: ApiClient) {
  return render(
    <MemoryRouter initialEntries={["/home"]}>
      <Routes>
        <Route path="/" element={<AppShell api={api} nav={NAV} />}>
          <Route path="home" element={<p>home</p>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

const section = (id: string) => screen.getByTestId(`section-${id}`);

describe("the gate", () => {
  it("has no Fleet entry off a hub, even for the admin", async () => {
    const { api } = await clientWith({ is_admin: true, capabilities: [] });
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    expect(within(nav).getByText("Home")).toBeTruthy();
    expect(within(nav).queryByText("Fleet")).toBeNull();
  });

  it("has no Fleet entry when the server does not send the key", async () => {
    const { api } = await clientWith({ capabilities: ["hub_view"] });
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    expect(within(nav).queryByText("Fleet")).toBeNull();
  });

  it("links Fleet on a hub, for hub_view", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    const link = within(nav).getByText("Fleet");
    expect(link.tagName).toBe("A");
    expect(link.getAttribute("href")).toBe("/fleet");
  });

  it("shows Fleet disabled on a hub without hub_view, naming the capability", async () => {
    const { api } = await clientWith({ hub: true, capabilities: ["jetstore_read"] });
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    const entry = within(nav).getByText("Fleet");
    expect(entry.tagName).not.toBe("A");
    expect(entry.getAttribute("aria-disabled")).toBe("true");
    expect(entry.getAttribute("title")).toBe("Requires the hub_view capability");
  });

  it("answers as an unrouted address off a hub, and reads nothing", async () => {
    const { api, sent } = await clientWith({ is_admin: true, capabilities: [] });
    renderScreen(api);
    expect(screen.getByText("Page not found")).toBeTruthy();
    expect(sent).toHaveLength(0);
  });

  it("names the missing capability on a hub without hub_view, and reads nothing", async () => {
    const { api, sent } = await clientWith({ hub: true, capabilities: ["jetstore_read"] });
    renderScreen(api);
    expect(screen.getByText("You do not hold the hub_view capability.")).toBeTruthy();
    expect(sent).toHaveLength(0);
  });
});

describe("the screen", () => {
  it("reads the hub's tables through /dataTable read", async () => {
    const { api, sent } = await clientWith(ON_A_HUB);
    renderScreen(api);
    await screen.findByTestId("run-lob-a-east-42");
    const tables = sent.map((r) => r.fromClauses[0]?.table).sort();
    expect(tables).toEqual([
      "hub_alarm_state",
      "hub_detection",
      "hub_fleet_state",
      "hub_ingest_refusal",
      "hub_pipeline_run",
      "hub_spoke",
    ]);
    const runs = sent.find((r) => r.fromClauses[0]?.table === "hub_pipeline_run")!;
    expect(runs.whereClauses).toEqual([{ table: "hub_pipeline_run", column: "status", values: ["failed"] }]);
    const alarms = sent.find((r) => r.fromClauses[0]?.table === "hub_alarm_state")!;
    expect(alarms.whereClauses).toEqual([{ table: "hub_alarm_state", column: "state", values: ["ALARM"] }]);
  });

  it("shows the spokes nested under their parent, with silence and versions", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderScreen(api);
    await screen.findByTestId("spoke-lob-a-hub");
    const rows = within(section("spokes")).getAllByRole("row").slice(1);
    expect(rows.map((r) => r.getAttribute("data-testid"))).toEqual([
      "spoke-lob-a-hub",
      "spoke-lob-a-east",
      "spoke-lob-b-prod",
      "spoke-new-spoke",
    ]);
    const east = screen.getByTestId("spoke-lob-a-east");
    expect(east.getAttribute("data-depth")).toBe("1");
    expect(within(east).getByText("Line A")).toBeTruthy();
    expect(within(east).getByText("(its parent's)")).toBeTruthy();
    expect(within(east).getByText("lob-a-hub")).toBeTruthy();
    expect(within(east).getByText("silent")).toBeTruthy();
    expect(within(east).getByText("2026.12.0")).toBeTruthy();
    expect(within(east).getByText("6 h 40 min ago")).toBeTruthy();

    const hub = screen.getByTestId("spoke-lob-a-hub");
    expect(hub.getAttribute("data-depth")).toBe("0");
    expect(within(hub).getByText("reporting")).toBeTruthy();
    expect(within(hub).getByText("2026-12-20 09:55 UTC")).toBeTruthy();

    const fresh = screen.getByTestId("spoke-new-spoke");
    expect(within(fresh).getByText("never")).toBeTruthy();
    expect(within(fresh).getByText("silent")).toBeTruthy();
    expect(within(fresh).getByText(NO_GROUP)).toBeTruthy();

    expect(within(section("spokes")).getByRole("heading").textContent).toBe("Spokes (4, 2 silent)");
    expect(screen.getByTestId("fleet-silent-after").textContent).toBe("Silent after 180 minutes");
  });

  it("takes the hub's silence setting, and says when it takes the default", async () => {
    const { api } = await clientWith({ ...ON_A_HUB, hub_silent_after_min: 500 });
    renderScreen(api);
    const east = await screen.findByTestId("spoke-lob-a-east");
    expect(within(east).getByText("reporting")).toBeTruthy();
    cleanup();

    const { api: api2 } = await clientWith({ hub: true, capabilities: ["hub_view"] });
    renderScreen(api2);
    expect(screen.getByTestId("fleet-silent-after").textContent).toBe(
      "Silent after 180 minutes, the default: the server did not send its setting",
    );
    expect(within(await screen.findByTestId("spoke-lob-a-east")).getByText("silent")).toBeTruthy();
  });

  it("counts the spokes on each version per group", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderScreen(api);
    await screen.findByTestId("spoke-lob-a-hub");
    const [jetstore, workspace] = within(section("rollout")).getAllByRole("table");
    const lines = (t: HTMLElement) =>
      within(t)
        .getAllByRole("row")
        .slice(1)
        .map((r) => [...r.children].map((c) => c.textContent).join(" | "));
    expect(lines(jetstore!)).toEqual([
      "(no group) | not reported | 1",
      "Line A | 2026.12.0 | 1",
      "Line A | 2026.12.1 | 1",
      "Line B | 2026.12.1 | 1",
    ]);
    expect(lines(workspace!)).toEqual([
      "(no group) | not reported | 1",
      "Line A | ws_a 11 | 1",
      "Line A | ws_a 12 | 1",
      "Line B | ws_b 12 | 1",
    ]);
  });

  it("shows the failed runs, with each count as it arrived", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderScreen(api);
    const run = await screen.findByTestId("run-lob-a-east-42");
    const cells = [...run.children].map((c) => c.textContent);
    expect(cells).toEqual([
      "lob-a-east",
      "Line A",
      "42",
      "ClientX",
      "OrgX",
      "ProcessP",
      "TypeT",
      "States.TaskFailed",
      "cause_json",
      "2026-12-20 02:00 UTC",
      "2026-12-20 02:10 UTC",
      "1-10",
      "1-10",
    ]);
    expect(within(screen.getByTestId("run-lob-b-prod-7")).getByText("5000")).toBeTruthy();
    // The completed run is not read: the server filters on status.
    expect(screen.queryByTestId("run-lob-b-prod-8")).toBeNull();
    // Nothing on the screen adds counts up: no 5000 + 1-10 anywhere.
    expect(within(section("failed-runs")).queryByText(/total/i)).toBeNull();
  });

  it("shows the firing alarms, the detections and the refusals", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderScreen(api);
    const alarm = await screen.findByTestId("alarm-lob-a-hub-jets-api-5xx");
    expect(within(alarm).getByText("2026-12-20 09:00 UTC")).toBeTruthy();
    expect(screen.queryByTestId("alarm-lob-b-prod-jets-db-cpu")).toBeNull();

    const detections = within(section("detections")).getAllByRole("row").slice(1);
    expect(detections.map((r) => [...r.children].map((c) => c.textContent))).toEqual([
      ["lob-b-prod", "Line B", "anomaly", "7", "freshness", "feed", "2026-12-18", "2026-12-19 to 2026-12-20", "", "2026-12-20 04:00 UTC"],
      ["lob-a-east", "Line A", "hypothesis", "42", "upstream_data", "job_failed", "", "", "0.8", "2026-12-20 03:00 UTC"],
    ]);

    const refusals = within(section("refusals")).getAllByRole("row").slice(1);
    expect([...refusals[0]!.children].map((c) => c.textContent)).toEqual([
      "lob-b-prod",
      "Line B",
      "unknown_field",
      "2026-12-20 08:00 UTC",
      "spokes/lob-b-prod/telemetry/20261220T080000.000Z-ab12.json",
    ]);
  });

  it("narrows every section to a group, on the server", async () => {
    const { api, sent } = await clientWith(ON_A_HUB);
    renderScreen(api);
    await screen.findByTestId("run-lob-b-prod-7");
    const select = screen.getByLabelText("Group") as HTMLSelectElement;
    expect([...select.options].map((o) => o.textContent)).toEqual(["All groups", "Line A", "Line B", NO_GROUP]);

    sent.length = 0;
    fireEvent.change(select, { target: { value: "Line A" } });
    await waitFor(() => expect(screen.queryByTestId("run-lob-b-prod-7")).toBeNull());
    expect(screen.getByTestId("run-lob-a-east-42")).toBeTruthy();

    // The spokes and the rollout follow, the nested spoke with its parent.
    const spokes = within(section("spokes")).getAllByRole("row").slice(1);
    expect(spokes.map((r) => r.getAttribute("data-testid"))).toEqual(["spoke-lob-a-hub", "spoke-lob-a-east"]);
    expect(within(section("rollout")).queryByText("Line B")).toBeNull();
    expect(screen.getByTestId("alarm-lob-a-hub-jets-api-5xx")).toBeTruthy();
    expect(within(section("refusals")).getByText("No batch was refused.")).toBeTruthy();

    // Each record read carries the group's stack_ids, refusals by sender.
    const where = (table: string) => sent.find((r) => r.fromClauses[0]?.table === table)?.whereClauses;
    const group = ["lob-a-east", "lob-a-hub"];
    expect(where("hub_pipeline_run")).toContainEqual({ table: "hub_pipeline_run", column: "origin", values: group });
    expect(where("hub_alarm_state")).toContainEqual({ table: "hub_alarm_state", column: "origin", values: group });
    expect(where("hub_detection")).toEqual([{ table: "hub_detection", column: "origin", values: group }]);
    expect(where("hub_ingest_refusal")).toEqual([{ table: "hub_ingest_refusal", column: "sender", values: group }]);

    fireEvent.change(select, { target: { value: NO_GROUP } });
    await waitFor(() => expect(screen.queryByTestId("run-lob-a-east-42")).toBeNull());
    expect(within(section("spokes")).getAllByRole("row").slice(1).map((r) => r.getAttribute("data-testid"))).toEqual([
      "spoke-new-spoke",
    ]);
  });
});

describe("the model", () => {
  const spoke = (over: Partial<SpokeRow>): SpokeRow => ({
    stackId: "s",
    account: null,
    groupName: null,
    parent: null,
    firstSeenAt: null,
    lastSeenAt: null,
    ageMin: null,
    ...over,
  });

  it("inherits a group from the nearest ancestor that has one, and survives a loop", () => {
    const groups = effectiveGroups([
      spoke({ stackId: "top", groupName: "G" }),
      spoke({ stackId: "mid", parent: "top" }),
      spoke({ stackId: "leaf", parent: "mid" }),
      spoke({ stackId: "own", parent: "top", groupName: "H" }),
      spoke({ stackId: "x", parent: "y" }),
      spoke({ stackId: "y", parent: "x" }),
    ]);
    expect(Object.fromEntries(groups)).toEqual({ top: "G", mid: "G", leaf: "G", own: "H", x: NO_GROUP, y: NO_GROUP });
  });

  it("places every spoke once, a loop's members at the top", () => {
    const placed = spokeTree([
      spoke({ stackId: "b", parent: "a" }),
      spoke({ stackId: "a" }),
      spoke({ stackId: "c", parent: "b" }),
      spoke({ stackId: "x", parent: "y" }),
      spoke({ stackId: "y", parent: "x" }),
      spoke({ stackId: "orphan", parent: "gone" }),
    ]);
    expect(placed.map((p) => `${p.spoke.stackId}:${p.depth}`)).toEqual(["a:0", "b:1", "c:2", "orphan:0", "x:0", "y:1"]);
  });

  it("counts spokes, never the counts the spokes sent", () => {
    const spokes = [spoke({ stackId: "a", groupName: "G" }), spoke({ stackId: "b", groupName: "G" })];
    const lines = rollout(
      spokes,
      [
        { origin: "a", jetstoreVersion: "v1", workspaceName: "w", workspaceVersion: "1", observedAt: null },
        { origin: "b", jetstoreVersion: "v1", workspaceName: "w", workspaceVersion: "1", observedAt: null },
      ],
      effectiveGroups(spokes),
    );
    expect(lines.jetstore).toEqual([{ group: "G", value: "v1", spokes: 2 }]);
  });

  it("formats PostgreSQL's timestamptz text in UTC, and leaves other text alone", () => {
    expect(formatTime("2026-12-20 14:03:07.123+00")).toBe("2026-12-20 14:03 UTC");
    expect(formatTime("2026-12-20 09:03:07-05")).toBe("2026-12-20 14:03 UTC");
    expect(formatTime("2026-12-20 19:33:07+05:30")).toBe("2026-12-20 14:03 UTC");
    expect(formatTime("1-10")).toBe("1-10");
    expect(formatTime(null)).toBe("");
  });
});
