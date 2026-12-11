/**
 * @vitest-environment jsdom
 *
 * *Global Configuration*, the first entry of the *JetStore Workspace* menu
 * (2026-12-10): the workspace's schema provider, in a dialog over the current
 * screen, read from and saved to its `workspace_registry` row.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Route, Routes } from "react-router-dom";

import { ApiClient } from "../api/client";
import { FLOW_MENU } from "../App";
import { AppShell } from "../shell/AppShell";
import { resetSelectedClient } from "../shell/selectedClient";
import { CLIENT_CONFIG, WORKSPACE_GLOBAL_CONFIG_STATEMENT } from "./WorkspaceGlobalConfig";

afterEach(() => {
  cleanup();
  resetSelectedClient();
});

interface Options {
  capabilities?: string[];
  /** The workspace's row, absent when it is not registered. */
  row?: [string, string | null] | null;
  /** The status `insert_rows` answers. */
  saveStatus?: number;
}

async function mount({ capabilities = [CLIENT_CONFIG], row = ["ws1", '{"encoding": "UTF-8"}'], saveStatus = 200 }: Options = {}) {
  const posts: Record<string, unknown>[] = [];
  const fetchImpl = vi.fn(async (url: string | URL, init?: RequestInit) => {
    if (String(url) === "/login") {
      return new Response(
        JSON.stringify({ token: "t0", name: "Someone", user_email: "someone@example.com", is_admin: false, capabilities }),
        { status: 200 },
      );
    }
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    posts.push(body);
    const table = (body["fromClauses"] as { table: string }[] | undefined)?.[0]?.table;
    if (body["action"] === "get_workspace_uri") {
      return new Response(JSON.stringify({ workspace_name: "ws1" }), { status: 200 });
    }
    if (body["action"] === "read" && table === "workspace_registry") {
      return new Response(JSON.stringify({ rows: row === null ? [] : [row] }), { status: 200 });
    }
    if (body["action"] === "insert_rows") {
      return saveStatus === 200
        ? new Response(JSON.stringify({}), { status: 200 })
        : new Response(JSON.stringify({ error: "the schema provider sets format, which a global configuration does not hold" }), {
            status: saveStatus,
          });
    }
    return new Response(JSON.stringify({ rows: [] }), { status: 200 });
  }) as unknown as typeof fetch;
  const api = new ApiClient("", fetchImpl);
  await api.login("someone@example.com", "pw");
  render(
    <MemoryRouter initialEntries={["/home"]}>
      <Routes>
        <Route path="/" element={<AppShell api={api} nav={[]} flowMenu={FLOW_MENU} />}>
          <Route path="home" element={<p>the home screen</p>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
  await screen.findByLabelText("Open a configuration flow");
  return posts;
}

const entry = () => within(screen.getByLabelText("Configuration flows")).getByText("Global Configuration");
const saves = (posts: Record<string, unknown>[]) => posts.filter((p) => p["action"] === "insert_rows");

async function openDialog() {
  fireEvent.click(entry());
  const dialog = await screen.findByRole("dialog", { name: "Workspace Global Configuration" });
  return dialog;
}

describe("the workspace's Global Configuration", () => {
  it("is the menu's first entry, a dialog gated on client_config", async () => {
    expect(FLOW_MENU[0]).toMatchObject({ label: "Global Configuration", capability: CLIENT_CONFIG });
    expect("dialog" in FLOW_MENU[0]!).toBe(true);
    await mount();
    const items = [...screen.getByLabelText("Configuration flows").children];
    expect(items[0]!.textContent).toBe("Global Configuration");
    expect(entry().tagName).toBe("BUTTON");
  });

  it("is disabled, not hidden, for a user without client_config", async () => {
    await mount({ capabilities: ["jetstore_read"] });
    expect(entry().tagName).toBe("SPAN");
    expect(entry().getAttribute("aria-disabled")).toBe("true");
    expect(entry().getAttribute("title")).toContain(CLIENT_CONFIG);
  });

  it("opens over the current screen with the active workspace's configuration", async () => {
    await mount();
    const dialog = await openDialog();
    expect(screen.getByText("the home screen")).toBeTruthy();
    expect((within(dialog).getByLabelText("Workspace") as HTMLInputElement).value).toBe("ws1");
    const field = within(dialog).getByLabelText("Schema Provider JSON") as HTMLTextAreaElement;
    await waitFor(() => expect(field.value).toBe('{"encoding": "UTF-8"}'));
    // The size of View Failure Details: a 20-line box in the default dialog.
    expect(field.rows).toBe(20);
    expect(dialog.getAttribute("data-size")).toBeNull();
  });

  it("saves the edited value to update/workspace_global_config and closes", async () => {
    const posts = await mount();
    const dialog = await openDialog();
    const field = within(dialog).getByLabelText("Schema Provider JSON");
    await waitFor(() => expect((field as HTMLTextAreaElement).value).not.toBe(""));
    fireEvent.change(field, { target: { value: '{"read_date_layout": "01/02/2006"}' } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(saves(posts)).toEqual([
      {
        action: "insert_rows",
        fromClauses: [{ table: WORKSPACE_GLOBAL_CONFIG_STATEMENT }],
        data: [{ workspace_name: "ws1", schema_provider_json: '{"read_date_layout": "01/02/2006"}' }],
      },
    ]);
    expect((await screen.findByRole("status")).textContent).toContain("workspace ws1 is saved");
  });

  it("disables Save while the text is not JSON", async () => {
    const posts = await mount();
    const dialog = await openDialog();
    const field = within(dialog).getByLabelText("Schema Provider JSON");
    await waitFor(() => expect((field as HTMLTextAreaElement).value).not.toBe(""));
    fireEvent.change(field, { target: { value: "{encoding" } });
    const save = within(dialog).getByRole("button", { name: "Save" }) as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(true));
    expect(saves(posts)).toEqual([]);
  });

  it("keeps the dialog and shows the server's reason when the save is refused", async () => {
    await mount({ saveStatus: 400 });
    const dialog = await openDialog();
    const field = within(dialog).getByLabelText("Schema Provider JSON");
    await waitFor(() => expect((field as HTMLTextAreaElement).value).not.toBe(""));
    fireEvent.change(field, { target: { value: '{"format": "csv"}' } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    expect((await screen.findByRole("alert")).textContent).toContain("does not hold");
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect((within(dialog).getByLabelText("Schema Provider JSON") as HTMLTextAreaElement).value).toBe('{"format": "csv"}');
  });

  it("says so, and offers no Save, when the workspace is not registered", async () => {
    const posts = await mount({ row: null });
    const dialog = await openDialog();
    expect((await screen.findByRole("alert")).textContent).toContain("ws1 is not registered");
    const save = within(dialog).getByRole("button", { name: "Save" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    expect(saves(posts)).toEqual([]);
  });

  it("closes on Cancel without saving", async () => {
    const posts = await mount();
    const dialog = await openDialog();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(saves(posts)).toEqual([]);
  });
});
