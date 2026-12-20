/**
 * @vitest-environment jsdom
 *
 * The hub's requests screen against a scripted `/hubRequest`, in the shape of
 * `fleet/fleet.test.tsx`: a real `ApiClient` over a fetch that answers each
 * action, so what is asserted is what the screen sends and how it renders the
 * answer.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiClient } from "../api/client";
import { NAV } from "../App";
import { AppShell } from "../shell/AppShell";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider } from "../shell/notifications";
import { HubRequestsScreen } from "./HubRequestsScreen";
import { ackText, parseParameters, type HubRequest } from "./api";

afterEach(cleanup);

const REQUESTS: HubRequest[] = [
  {
    request_id: "20261220T100000.000Z-aaaaaaaaaaaa",
    stack_id: "spoke-a",
    request_kind: "run_runbook",
    runbook: "health",
    parameters: { min: 2 },
    requested_by: "admin@example.com",
    requested_at: "2026-12-20T10:00:00Z",
    status: "completed",
    ack: { outcome: "accepted", run_key: 7, acked_at: "2026-12-20T10:05:00Z" },
    result: {
      status: "completed",
      released_by_role: "knowledge_engineer",
      steps: [
        { step_id: "count", type: "query", status: "completed", row_count: "1-10" },
        { step_id: "listing", type: "query", status: "completed", row_count: 25, rows: [{ n: 1, label: "first" }] },
        { step_id: "enough", type: "assert", status: "completed", assert_outcome: "held" },
      ],
    },
  },
  {
    request_id: "20261220T090000.000Z-bbbbbbbbbbbb",
    stack_id: "spoke-a",
    request_kind: "run_runbook",
    runbook: "unlisted",
    parameters: {},
    requested_by: "admin@example.com",
    requested_at: "2026-12-20T09:00:00Z",
    status: "refused",
    ack: { outcome: "refused", refusal_class: "not_permitted" },
    result: null,
  },
];

async function clientWith(login: Record<string, unknown>) {
  const sent: Record<string, unknown>[] = [];
  const fetchImpl = vi.fn(async (url: string, init?: RequestInit) => {
    if (String(url).endsWith("/login")) {
      return new Response(
        JSON.stringify({ token: "t0", name: "Operator", user_email: "operator@example.com", is_admin: false, ...login }),
        { status: 200 },
      );
    }
    const req = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    sent.push({ url: String(url), ...req });
    const reply = (body: unknown) => new Response(JSON.stringify({ token: "t1", ...(body as object) }), { status: 200 });
    switch (req["action"]) {
      case "list_spokes":
        return reply({ spokes: [{ stack_id: "spoke-a", group: "Line A" }, { stack_id: "spoke-b" }] });
      case "list_requests":
        return reply({ requests: REQUESTS });
      case "propose":
        return reply({ request_id: "20261220T110000.000Z-cccccccccccc", status: "sent" });
    }
    return new Response(JSON.stringify({ error: "no script" }), { status: 500 });
  }) as unknown as typeof fetch;
  const api = new ApiClient("", fetchImpl);
  await api.login("operator@example.com", "pw");
  return { api, sent };
}

const ON_A_HUB = { hub: true, capabilities: ["jetstore_read", "hub_request"] };

function renderScreen(api: ApiClient) {
  return render(
    <ApiProvider api={api}>
      <NotificationsProvider>
        <MemoryRouter initialEntries={["/hubRequests"]}>
          <Routes>
            <Route path="/hubRequests" element={<HubRequestsScreen api={api} />} />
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

describe("the gate", () => {
  it("has no Hub requests entry off a hub, even for the admin", async () => {
    const { api } = await clientWith({ is_admin: true, capabilities: [] });
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    expect(within(nav).getByText("Home")).toBeTruthy();
    expect(within(nav).queryByText("Hub requests")).toBeNull();
  });

  it("links Hub requests on a hub, for hub_request", async () => {
    const { api } = await clientWith(ON_A_HUB);
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    const link = within(nav).getByText("Hub requests");
    expect(link.tagName).toBe("A");
    expect(link.getAttribute("href")).toBe("/hubRequests");
  });

  it("shows Hub requests disabled on a hub without hub_request", async () => {
    const { api } = await clientWith({ hub: true, capabilities: ["jetstore_read", "hub_view"] });
    renderShell(api);
    const nav = await screen.findByRole("navigation", { name: "Screens" });
    const entry = within(nav).getByText("Hub requests");
    expect(entry.tagName).not.toBe("A");
    expect(entry.getAttribute("aria-disabled")).toBe("true");
    expect(entry.getAttribute("title")).toBe("Requires the hub_request capability");
  });

  it("answers as an unrouted address off a hub, and sends nothing", async () => {
    const { api, sent } = await clientWith({ is_admin: true, capabilities: [] });
    renderScreen(api);
    expect(screen.getByText("Page not found")).toBeTruthy();
    expect(sent).toHaveLength(0);
  });

  it("names the missing capability on a hub, and sends nothing", async () => {
    const { api, sent } = await clientWith({ hub: true, capabilities: ["jetstore_read"] });
    renderScreen(api);
    expect(screen.getByText("You do not hold the hub_request capability.")).toBeTruthy();
    expect(sent).toHaveLength(0);
  });
});

describe("the requests", () => {
  it("lists each request with its status, ack and result", async () => {
    const { api, sent } = await clientWith(ON_A_HUB);
    renderScreen(api);
    const done = await screen.findByTestId(`request-${REQUESTS[0]!.request_id}`);
    expect(sent.every((r) => r["url"] === "/hubRequest")).toBe(true);
    expect(within(done).getByText("accepted, run 7")).toBeTruthy();
    expect(within(done).getByText(/released by knowledge_engineer/)).toBeTruthy();
    expect(within(done).getByText(/count \(query\): completed, 1-10 rows/)).toBeTruthy();
    expect(within(done).getByText(/enough \(assert\): completed, check held/)).toBeTruthy();
    expect(within(done).getByText("first")).toBeTruthy();
    const refused = screen.getByTestId(`request-${REQUESTS[1]!.request_id}`);
    expect(within(refused).getByText("refused: not_permitted")).toBeTruthy();
    expect(within(refused).getByText("none yet")).toBeTruthy();
  });

  it("proposes a run to the chosen spoke, with its parameters", async () => {
    const { api, sent } = await clientWith(ON_A_HUB);
    renderScreen(api);
    await screen.findByTestId(`request-${REQUESTS[0]!.request_id}`);
    const submit = screen.getByRole("button", { name: "Send request" }) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    fireEvent.change(screen.getByLabelText("Spoke"), { target: { value: "spoke-b" } });
    fireEvent.change(screen.getByLabelText("Runbook"), { target: { value: "health" } });
    fireEvent.change(screen.getByLabelText("Parameters (JSON)"), { target: { value: '{"min": {"x": 1}}' } });
    expect(submit.disabled).toBe(true);
    expect(screen.getByText("Parameter min is not a single value.")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Parameters (JSON)"), { target: { value: '{"min": 3}' } });
    expect(submit.disabled).toBe(false);
    fireEvent.click(submit);
    await waitFor(() => expect(sent.filter((r) => r["action"] === "propose")).toHaveLength(1));
    expect(sent.find((r) => r["action"] === "propose")).toEqual({
      url: "/hubRequest",
      action: "propose",
      stack_id: "spoke-b",
      runbook: "health",
      parameters: { min: 3 },
    });
    // The list is read again.
    await waitFor(() => expect(sent.filter((r) => r["action"] === "list_requests")).toHaveLength(2));
  });
});

describe("the model", () => {
  it("reads parameters as an object of single values", () => {
    expect(parseParameters("")).toEqual({});
    expect(parseParameters('{"a": 1, "b": "x", "c": null}')).toEqual({ a: 1, b: "x", c: null });
    expect(parseParameters("[1]")).toBe("The parameters are a JSON object.");
    expect(parseParameters("{")).toBe("The parameters are not JSON.");
    expect(parseParameters('{"a": [1]}')).toBe("Parameter a is not a single value.");
  });

  it("writes an ack as one line", () => {
    expect(ackText(null)).toBe("none yet");
    expect(ackText({ outcome: "accepted", run_key: 3 })).toBe("accepted, run 3");
    expect(ackText({ outcome: "refused", refusal_class: "already_running" })).toBe("refused: already_running");
  });
});
