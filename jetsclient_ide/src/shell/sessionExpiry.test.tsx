/**
 * @vitest-environment jsdom
 *
 * The session ends at the expiry after the user's last action, and not before.
 *
 * A fake apiserver that keeps the real one's rules (`jets/apiserver/server.go`,
 * `authh`): a token lasts 60 minutes from when it was minted, every request with
 * a live token gets a fresh one, except a background request, which gets none,
 * and a dead token is a 401. The clock is faked, so hours pass in a test.
 */

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";

import {
  ApiClient,
  BACKGROUND_REQUEST_HEADER,
  SessionExpiredError,
  TOKEN_REFRESH_AGE_MS,
} from "../api/client";
import { AppShell, type NavEntry } from "./AppShell";

const MINUTE = 60_000;
const EXPIRY = 60 * MINUTE;
const START = new Date("2026-12-22T09:00:00Z").getTime();

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(START);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  localStorage.clear();
});

type Request = { path: string; action: unknown; background: boolean; token: string };

function fakeServer() {
  const issued = new Map<string, number>();
  let next = 0;
  const mint = () => {
    const token = `t${next++}`;
    issued.set(token, Date.now());
    return token;
  };
  const requests: Request[] = [];
  const fetchImpl = vi.fn(async (url: string, init: RequestInit) => {
    if (url === "/login") {
      return new Response(JSON.stringify({ token: mint(), name: "Ada", user_email: "ada@example.com" }), {
        status: 200,
      });
    }
    const headers = new Headers(init.headers);
    const token = (headers.get("Authorization") ?? "").replace(/^Bearer /, "");
    const background = headers.has(BACKGROUND_REQUEST_HEADER);
    const body = JSON.parse(String(init.body ?? "{}")) as Record<string, unknown>;
    requests.push({ path: url, action: body["action"], background, token });
    const at = issued.get(token);
    if (at === undefined || Date.now() - at >= EXPIRY) {
      return new Response(JSON.stringify({ error: "Unauthorized" }), { status: 401 });
    }
    const reply: Record<string, unknown> =
      url === "/pipelineHold"
        ? { available: false, held: false, held_by: "", since: "", reason: "", pending_count: 0, can_change: false }
        : {};
    if (!background) reply["token"] = mint();
    return new Response(JSON.stringify(reply), { status: 200 });
  });
  return { fetchImpl, requests };
}

async function signedIn() {
  const server = fakeServer();
  const api = new ApiClient("", server.fetchImpl as unknown as typeof fetch);
  await api.login("ada@example.com", "pw");
  return { api, ...server };
}

/** One background poll, as the top bar's indicator sends it; its 401 signs out. */
async function poll(api: ApiClient): Promise<void> {
  try {
    await api.pipelineHoldStatus({ background: true });
  } catch (err) {
    if (!(err instanceof SessionExpiredError)) throw err;
  }
}

/** Polls every 30 seconds until `minutes` have passed. */
async function idleFor(api: ApiClient, minutes: number): Promise<void> {
  for (let s = 30_000; s <= minutes * MINUTE; s += 30_000) {
    vi.setSystemTime(Date.now() + 30_000);
    await poll(api);
  }
}

describe("a background request", () => {
  it("carries the header, and a user request does not", async () => {
    const { api, requests } = await signedIn();
    await api.pipelineHoldStatus({ background: true });
    await api.pipelineHoldStatus();
    await api.dataTable({ action: "read" });
    expect(requests.map((r) => r.background)).toEqual([true, false, false]);
  });

  it("does not keep an idle session alive: the poll's 401 at the expiry signs out", async () => {
    const { api } = await signedIn();
    await idleFor(api, 59);
    expect(api.isAuthenticated).toBe(true);
    await idleFor(api, 2);
    expect(api.isAuthenticated).toBe(false);
  });

  it("leaves a user request extending the session, as every one did", async () => {
    const { api } = await signedIn();
    await idleFor(api, 50);
    await api.dataTable({ action: "read" });
    await idleFor(api, 50);
    expect(api.isAuthenticated).toBe(true);
    await idleFor(api, 11);
    expect(api.isAuthenticated).toBe(false);
  });
});

describe("refreshIfAged", () => {
  it("sends nothing while the token is younger than 10 minutes", async () => {
    const { api, requests } = await signedIn();
    vi.setSystemTime(START + TOKEN_REFRESH_AGE_MS - 1);
    await api.refreshIfAged();
    expect(requests).toHaveLength(0);
  });

  it("refreshes an older token once, however many times it is asked at once", async () => {
    const { api, requests } = await signedIn();
    vi.setSystemTime(START + TOKEN_REFRESH_AGE_MS);
    await Promise.all([api.refreshIfAged(), api.refreshIfAged(), api.refreshIfAged()]);
    expect(requests.map((r) => [r.path, r.action, r.background])).toEqual([
      ["/dataTable", "refresh_token", false],
    ]);
    // The new token is the one used next, and is young again.
    await api.refreshIfAged();
    await api.dataTable({ action: "read" });
    expect(requests).toHaveLength(2);
    expect(requests[1]!.token).toBe("t1");
  });

  it("does nothing signed out, and a dead token signs out without throwing", async () => {
    const { api, requests } = await signedIn();
    vi.setSystemTime(START + EXPIRY);
    await api.refreshIfAged();
    expect(api.isAuthenticated).toBe(false);
    await api.refreshIfAged();
    expect(requests).toHaveLength(1);
  });
});

const NAV: NavEntry[] = [{ to: "/mapping", label: "Mapping" }];

function renderShell(api: ApiClient) {
  render(
    <MemoryRouter initialEntries={["/mapping"]}>
      <Routes>
        <Route path="/" element={<AppShell api={api} nav={NAV} />}>
          <Route path="mapping" element={<input aria-label="mapping cell" />} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

/** Lets the requests a key press started land. */
async function settle() {
  await act(async () => {
    for (let i = 0; i < 5; i++) await Promise.resolve();
  });
}

describe("the shell", () => {
  it("keeps a mapping with a key press every few minutes alive past the expiry, and it saves", async () => {
    const { api, requests } = await signedIn();
    renderShell(api);
    const cell = screen.getByLabelText("mapping cell");
    // Three hours of work, a key press every 4 minutes, no request but the polls.
    for (let minute = 4; minute <= 180; minute += 4) {
      vi.setSystemTime(START + minute * MINUTE);
      await poll(api);
      fireEvent.keyDown(cell, { key: "a" });
      await settle();
    }
    expect(api.isAuthenticated).toBe(true);
    const refreshes = requests.filter((r) => r.action === "refresh_token");
    expect(refreshes.length).toBeGreaterThan(10);
    expect(refreshes.every((r) => !r.background)).toBe(true);
    // The save, the request the refresh exists for.
    await expect(api.dataTable({ action: "insert_rows" })).resolves.toEqual({});
  });

  it("counts a click as activity too", async () => {
    const { api, requests } = await signedIn();
    renderShell(api);
    vi.setSystemTime(START + 30 * MINUTE);
    fireEvent.pointerDown(screen.getByLabelText("mapping cell"));
    await settle();
    expect(requests.filter((r) => r.action === "refresh_token")).toHaveLength(1);
  });

  it("signs out a tab nobody touches, at the expiry", async () => {
    const { api } = await signedIn();
    renderShell(api);
    expect(screen.getByLabelText("mapping cell")).toBeTruthy();
    await act(async () => {
      await idleFor(api, 61);
    });
    expect(api.isAuthenticated).toBe(false);
    expect(screen.queryByLabelText("mapping cell")).toBeNull();
  });
});
