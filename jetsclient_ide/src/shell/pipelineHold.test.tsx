/**
 * @vitest-environment jsdom
 *
 * The pipeline hold: the two `ApiClient` calls, the top bar's dot (hidden,
 * green, amber, grey, and where it sits), and the dialog that holds and
 * releases pipeline starts. The shell is rendered whole, with everything below
 * `fetch` real, so the dot is tested where it is drawn.
 */

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";

import { ApiClient, PermissionDeniedError } from "../api/client";
import { AppShell, type NavEntry } from "./AppShell";
import { PIPELINE_HOLD_POLL_MS } from "./pipelineHold";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  localStorage.clear();
});

const RUNNING = {
  available: true,
  held: false,
  held_by: "",
  since: "",
  reason: "",
  pending_count: 0,
  can_change: true,
};

const HELD = {
  available: true,
  held: true,
  held_by: "ada@example.com",
  since: "2026-12-11T14:05:00Z",
  reason: "database maintenance",
  pending_count: 3,
  can_change: true,
};

type Answer = { status: number; body: unknown };

/**
 * A signed-in client. `hold` answers each /pipelineHold post, given its body;
 * every other post answers `{}`. The bodies posted to /pipelineHold are kept.
 */
async function signedIn(hold: (body: Record<string, unknown>) => Answer) {
  const posted: Record<string, unknown>[] = [];
  const fetchImpl = vi.fn(async (url: string, init: RequestInit) => {
    if (url === "/login") {
      return new Response(JSON.stringify({ token: "t0", name: "Ada", user_email: "ada@example.com" }), {
        status: 200,
      });
    }
    if (url === "/pipelineHold") {
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      posted.push(body);
      const answer = hold(body);
      return new Response(JSON.stringify(answer.body), { status: answer.status });
    }
    return new Response("{}", { status: 200 });
  });
  const api = new ApiClient("", fetchImpl as unknown as typeof fetch);
  await api.login("ada@example.com", "pw");
  return { api, posted, fetchImpl };
}

/** Answers `status` with `current`, and `set` with `current` changed as asked. */
function server(initial: Record<string, unknown>) {
  let current = { ...initial };
  return (body: Record<string, unknown>): Answer => {
    if (body["action"] === "set") {
      current = {
        ...current,
        held: body["held"],
        reason: body["held"] === true ? body["reason"] : "",
        held_by: body["held"] === true ? "ada@example.com" : "",
        pending_count: body["start_pending"] === true ? 0 : current["pending_count"],
      };
    }
    return { status: 200, body: { ...current, token: "t1" } };
  };
}

const NAV: NavEntry[] = [
  { to: "/home", label: "Home" },
  { kind: "client-filter" },
  { to: "/workspaces", label: "Workspaces" },
];

function renderShell(api: ApiClient) {
  render(
    <MemoryRouter initialEntries={["/home"]}>
      <Routes>
        <Route path="/" element={<AppShell api={api} nav={NAV} />}>
          <Route path="home" element={<p>screen: home</p>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

const DOT = /^Pipeline starts:/;

/** Lets the answers already queued land: the fetch stub, its body, and the state they set. */
async function settle() {
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
}

async function dot(): Promise<HTMLElement> {
  return screen.findByRole("button", { name: DOT });
}

describe("ApiClient and /pipelineHold", () => {
  it("asks for the status with the bearer token and reads the answer", async () => {
    const { api, posted, fetchImpl } = await signedIn(() => ({ status: 200, body: HELD }));
    const status = await api.pipelineHoldStatus();

    expect(posted).toEqual([{ action: "status" }]);
    const [, init] = fetchImpl.mock.calls[1] as [string, RequestInit];
    expect((init.headers as Record<string, string>)["Authorization"]).toBe("Bearer t0");
    expect(status).toEqual({
      available: true,
      held: true,
      heldBy: "ada@example.com",
      since: "2026-12-11T14:05:00Z",
      reason: "database maintenance",
      pendingCount: 3,
      canChange: true,
    });
  });

  it("reads an answer with no fields as a deployment with no hold", async () => {
    const { api } = await signedIn(() => ({ status: 200, body: {} }));
    expect((await api.pipelineHoldStatus()).available).toBe(false);
  });

  it("sends a change in the server's field names, and a 403 as a refusal", async () => {
    const { api, posted } = await signedIn((body) =>
      body["action"] === "set" && body["held"] === true
        ? { status: 403, body: { error: "unauthorized: requires pipeline_hold" } }
        : { status: 200, body: RUNNING },
    );
    await api.setPipelineHold({ held: false, reason: "", startPending: true });
    expect(posted[0]).toEqual({ action: "set", held: false, reason: "", start_pending: true });

    await expect(api.setPipelineHold({ held: true, reason: "x", startPending: false })).rejects.toBeInstanceOf(
      PermissionDeniedError,
    );
    expect(api.isAuthenticated).toBe(true);
  });
});

describe("the pipeline hold dot", () => {
  it("is absent when the deployment has no hold", async () => {
    const { api, posted } = await signedIn(() => ({ status: 200, body: { ...RUNNING, available: false } }));
    renderShell(api);
    await screen.findByText("screen: home");
    await waitFor(() => expect(posted).toHaveLength(1));
    await settle();
    expect(screen.queryByRole("button", { name: DOT })).toBeNull();
  });

  it("is absent when the server has no such endpoint", async () => {
    const { api, posted } = await signedIn(() => ({ status: 404, body: { error: "not found" } }));
    renderShell(api);
    await screen.findByText("screen: home");
    await waitFor(() => expect(posted).toHaveLength(1));
    await settle();
    expect(screen.queryByRole("button", { name: DOT })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("is green and says so in words when pipelines start", async () => {
    const { api } = await signedIn(server(RUNNING));
    renderShell(api);
    const button = await dot();
    expect(button.getAttribute("aria-label")).toBe("Pipeline starts: running normally");
    expect(button.getAttribute("data-state")).toBe("running");
    expect(button.getAttribute("title")).toBe("Pipeline starts: running normally");
  });

  it("is amber when held, and its tooltip says who, since when, why and how many wait", async () => {
    const { api } = await signedIn(server(HELD));
    renderShell(api);
    const button = await dot();
    expect(button.getAttribute("aria-label")).toBe("Pipeline starts: on hold");
    expect(button.getAttribute("data-state")).toBe("held");
    const title = button.getAttribute("title") ?? "";
    expect(title).toMatch(/^Pipeline starts: on hold\n/);
    expect(title).toContain("Set by ada@example.com since ");
    expect(title).toContain("Reason: database maintenance");
    expect(title).toContain("3 pending tasks");
  });

  it("sits immediately left of Home", async () => {
    const { api } = await signedIn(server(RUNNING));
    renderShell(api);
    const button = await dot();
    const nav = screen.getByRole("navigation", { name: "Screens" });
    expect(button.nextElementSibling).toBe(nav);
    expect(within(nav).getAllByRole("link")[0]?.textContent).toBe("Home");
  });

  it("turns grey without a banner when a read fails, and reads again on a click", async () => {
    let failing = true;
    const answer = server(RUNNING);
    const { api, posted } = await signedIn((body) =>
      failing ? { status: 500, body: { error: "database unavailable" } } : answer(body),
    );
    renderShell(api);
    const button = await dot();
    expect(button.getAttribute("data-state")).toBe("unknown");
    expect(button.getAttribute("aria-label")).toBe("Pipeline starts: status could not be read");
    expect(button.getAttribute("title")).toContain("database unavailable");
    expect(screen.queryByRole("alert")).toBeNull();

    failing = false;
    fireEvent.click(button);
    await waitFor(() => expect(button.getAttribute("data-state")).toBe("running"));
    expect(posted).toHaveLength(2);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("reads every 30 seconds, and a failed poll raises no banner", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    let failing = false;
    const answer = server(HELD);
    const { api, posted } = await signedIn((body) =>
      failing ? { status: 500, body: { error: "database unavailable" } } : answer(body),
    );
    renderShell(api);
    const button = await dot();
    expect(button.getAttribute("data-state")).toBe("held");
    expect(posted).toHaveLength(1);

    failing = true;
    for (const reads of [2, 3]) {
      act(() => {
        vi.advanceTimersByTime(PIPELINE_HOLD_POLL_MS);
      });
      await waitFor(() => expect(posted).toHaveLength(reads));
      await waitFor(() => expect(button.getAttribute("data-state")).toBe("unknown"));
      expect(screen.queryByRole("alert")).toBeNull();
    }

    failing = false;
    act(() => {
      vi.advanceTimersByTime(PIPELINE_HOLD_POLL_MS);
    });
    await waitFor(() => expect(button.getAttribute("data-state")).toBe("held"));
  });
});

describe("the pipeline hold dialog", () => {
  it("shows the state, with the toggle at the current state and nothing to apply", async () => {
    const { api } = await signedIn(server(HELD));
    renderShell(api);
    fireEvent.click(await dot());

    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });
    const text = dialog.textContent ?? "";
    expect(text).toContain("Pipeline starts are on hold since ");
    expect(text).toContain("by ada@example.com.");
    expect(text).toContain("Reason: database maintenance.");
    expect(text).toContain("3 pending tasks are waiting for it.");
    expect((within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }) as HTMLInputElement).checked).toBe(
      true,
    );
    expect(within(dialog).queryByRole("checkbox", { name: "Start pending tasks now" })).toBeNull();
    expect((within(dialog).getByRole("button", { name: "Apply" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("says pipelines run normally when there is no hold", async () => {
    const { api } = await signedIn(server(RUNNING));
    renderShell(api);
    fireEvent.click(await dot());
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });
    expect(dialog.textContent).toContain("Pipeline starts are running normally.");
  });

  it("releases the hold and starts the pending tasks now, by default", async () => {
    const { api, posted } = await signedIn(server(HELD));
    renderShell(api);
    const button = await dot();
    fireEvent.click(button);
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });

    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }));
    const startNow = within(dialog).getByRole("checkbox", { name: "Start pending tasks now" }) as HTMLInputElement;
    expect(startNow.checked).toBe(true);
    expect(dialog.textContent).toContain("Unchecked, the pending tasks start at the server's next periodic check.");
    expect(within(dialog).queryByLabelText(/Reason/)).toBeNull();

    fireEvent.click(within(dialog).getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(posted.at(-1)).toEqual({ action: "set", held: false, reason: "", start_pending: true });
    expect(button.getAttribute("data-state")).toBe("running");
    expect(screen.getByRole("status").textContent).toContain("pending tasks are starting");
  });

  it("releases the hold and leaves the pending tasks to the server's check when asked", async () => {
    const { api, posted } = await signedIn(server(HELD));
    renderShell(api);
    fireEvent.click(await dot());
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });

    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }));
    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Start pending tasks now" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(posted.at(-1)).toEqual({ action: "set", held: false, reason: "", start_pending: false });
  });

  it("puts the hold on with the reason given", async () => {
    const { api, posted } = await signedIn(server(RUNNING));
    renderShell(api);
    const button = await dot();
    fireEvent.click(button);
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });

    expect(within(dialog).queryByLabelText(/Reason/)).toBeNull();
    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }));
    expect(within(dialog).queryByRole("checkbox", { name: "Start pending tasks now" })).toBeNull();
    fireEvent.change(within(dialog).getByLabelText(/Reason/), { target: { value: "  release 4.2 deployment " } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Apply" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(posted.at(-1)).toEqual({
      action: "set",
      held: true,
      reason: "release 4.2 deployment",
      start_pending: false,
    });
    expect(button.getAttribute("data-state")).toBe("held");
    expect(button.getAttribute("title")).toContain("Reason: release 4.2 deployment");
  });

  it("shows the state with its controls disabled to a user who cannot change it", async () => {
    const { api, posted } = await signedIn(server({ ...HELD, can_change: false }));
    renderShell(api);
    fireEvent.click(await dot());
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });

    expect(dialog.textContent).toContain("Pipeline starts are on hold");
    const toggle = within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }) as HTMLInputElement;
    expect(toggle.disabled).toBe(true);
    expect(toggle.getAttribute("aria-describedby")).not.toBeNull();
    expect((within(dialog).getByRole("button", { name: "Apply" }) as HTMLButtonElement).disabled).toBe(true);
    expect(dialog.textContent).toContain("Only the designated_admin role can change the pipeline hold");
    expect(dialog.textContent).toContain("pipeline_hold capability");

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(posted.every((body) => body["action"] === "status")).toBe(true);
  });

  it("shows the server's refusal in the dialog and stays open", async () => {
    const status = server(HELD);
    const { api } = await signedIn((body) =>
      body["action"] === "set"
        ? { status: 403, body: { error: "unauthorized: requires the pipeline_hold capability" } }
        : status(body),
    );
    renderShell(api);
    const button = await dot();
    fireEvent.click(button);
    const dialog = await screen.findByRole("dialog", { name: "Pipeline Hold" });

    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Apply" }));

    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("unauthorized: requires the pipeline_hold capability");
    expect(screen.getByRole("dialog", { name: "Pipeline Hold" })).toBe(dialog);
    expect((within(dialog).getByRole("checkbox", { name: "Hold pipeline starts" }) as HTMLInputElement).checked).toBe(
      false,
    );
    expect(button.getAttribute("data-state")).toBe("held");
    // Still signed in: a refusal is not an expiry.
    expect(api.isAuthenticated).toBe(true);
  });
});
