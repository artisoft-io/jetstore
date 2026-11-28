/**
 * @vitest-environment jsdom
 *
 * **The execution pop-ups on their own**, 2026-11-28: which buttons open one,
 * and the Process Errors pop-up's own dialogs, which open *inside* it. That
 * nesting is the first in the app, and it is what found the one change outside
 * this component: React hands a nested dialog's `cancel` to every ancestor's
 * handler, so Escape on *View Input Records* closed the pop-up under it too.
 * `ModalDialog` now handles only its own. Home's cases — the selection kept,
 * the request for the selected run, focus back on the button — are in
 * `Home.test.tsx`.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "react-router-dom";

import { ApiClient } from "../api/client";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider } from "../shell/notifications";
import { PromptsProvider } from "../shell/prompts";
import { ExecutionPopup, executionPopupFor, executionPopupTitle } from "./ExecutionPopup";

afterEach(cleanup);

describe("executionPopupFor", () => {
  it("opens a pop-up for the three execution templates, with the session", () => {
    expect(executionPopupFor("/executionStatusDetails/:session_id", { session_id: "s1" })).toEqual({
      view: "executionDetails",
      sessionId: "s1",
    });
    expect(executionPopupFor("/processErrors/:session_id", { session_id: "s1" })).toEqual({
      view: "processErrors",
      sessionId: "s1",
    });
    expect(executionPopupFor("/executionStatsDetails/:session_id", { session_id: "s1" })).toEqual({
      view: "executionStats",
      sessionId: "s1",
    });
  });

  it("leaves every other screen, and a template with no session, to navigate", () => {
    expect(executionPopupFor("/incidents/session/:session_id", { session_id: "s1" })).toBeNull();
    expect(executionPopupFor("/filePreviewPath/:file_key", { file_key: "k" })).toBeNull();
    expect(executionPopupFor(undefined, { session_id: "s1" })).toBeNull();
    expect(executionPopupFor("/processErrors/:session_id", {})).toBeNull();
  });

  it("titles each pop-up with its screen's heading", () => {
    expect(executionPopupTitle("executionDetails")).toBe("Pipeline Execution Details");
    expect(executionPopupTitle("processErrors")).toBe("Pipeline Execution Errors");
    expect(executionPopupTitle("executionStats")).toBe("CPIPES Execution Details");
  });
});

/** `process_errors` rows, as `ProcessErrors.test.tsx` serves them. */
const errorRows: (string | null)[][] = [
  ["11", "900", "loadClaims", "Claim", "CLM-1", "jk-1", "dob", "a long stack trace", "sess-1", "1", "now"],
];
const inputFieldRows: (string | null)[][] = [
  ["1", "Main Input", "claims", "0", "sess-main", "900", "Claim", "CLM-1"],
];

function stubServer() {
  const reads: Record<string, unknown>[] = [];
  const fetchImpl = vi.fn(async (url: string | URL, init?: RequestInit) => {
    const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    if (String(url) === "/login") {
      return new Response(
        JSON.stringify({ token: "t0", name: "T", user_email: "u@x", is_admin: false, capabilities: [] }),
        { status: 200 },
      );
    }
    if (body["action"] === "read") {
      reads.push(body);
      const table = (body["fromClauses"] as { table?: string }[] | undefined)?.[0]?.table ?? "";
      if (table === "process_errors") {
        return new Response(JSON.stringify({ rows: errorRows, totalRowCount: 1 }), { status: 200 });
      }
      return new Response(
        JSON.stringify({
          rows: [["r1", "v1"]],
          totalRowCount: 1,
          columnDef: [
            { index: 0, name: "jets:key", label: "Key" },
            { index: 1, name: "value", label: "Value" },
          ],
        }),
        { status: 200 },
      );
    }
    if (body["action"] === "raw_query_map") {
      const map = body["query_map"] as Record<string, string>;
      return new Response(
        JSON.stringify({ result_map: Object.fromEntries(Object.keys(map).map((k) => [k, inputFieldRows])) }),
        { status: 200 },
      );
    }
    return new Response(JSON.stringify({ rows: [] }), { status: 200 });
  }) as unknown as typeof fetch;
  return { fetchImpl, reads };
}

describe("the Process Errors pop-up", () => {
  it("reads the given session, and Escape on its own dialog closes that dialog only", async () => {
    const { fetchImpl, reads } = stubServer();
    const api = new ApiClient("", fetchImpl);
    await api.login("u@x", "pw");
    const onClose = vi.fn();
    render(
      <ApiProvider api={api}>
        <NotificationsProvider>
          <PromptsProvider>
            <MemoryRouter initialEntries={["/home"]}>
              <ExecutionPopup api={api} request={{ view: "processErrors", sessionId: "sess-1" }} onClose={onClose} />
            </MemoryRouter>
          </PromptsProvider>
        </NotificationsProvider>
      </ApiProvider>,
    );

    const popup = await screen.findByRole("dialog", { name: "Pipeline Execution Errors" });
    await within(popup).findByText("CLM-1");
    // No `:session_id` in the url: the session comes from the request.
    expect(reads[0]!["whereClauses"]).toContainEqual(
      expect.objectContaining({ table: "process_errors", column: "session_id", values: ["sess-1"] }),
    );

    const row = within(popup).getByText("CLM-1").closest("tr")!;
    fireEvent.click(within(row).getByRole("checkbox"));
    const view = within(popup).getByRole("button", { name: "View Input Records" });
    await waitFor(() => expect(view.hasAttribute("disabled")).toBe(false));
    fireEvent.click(view);
    const inner = await screen.findByRole("dialog", { name: "Input Records for a Domain Key" });

    fireEvent(inner, new Event("cancel", { cancelable: true }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Input Records for a Domain Key" })).toBeNull(),
    );
    // The pop-up is still open, its selection with it.
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: "Pipeline Execution Errors" })).toBeTruthy();
    expect((within(row).getByRole("checkbox") as HTMLInputElement).checked).toBe(true);

    // And Escape on the pop-up itself closes it.
    fireEvent(popup, new Event("cancel", { cancelable: true }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
