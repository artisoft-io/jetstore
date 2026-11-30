/**
 * @vitest-environment jsdom
 *
 * Tests for the application shell.
 *
 * The one worth reading is the last: **routes resolve under the mount prefix.**
 * Vite bakes `base` into asset urls at build time and the router's `basename`
 * has to agree with it, so a mismatch is not a redirect — it is a bundle whose
 * assets 404 and a nav link that leaves the app. It is also invisible in
 * development, where the dev server serves from the root.
 */

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useEffect, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter, Navigate, Route, Routes, useLocation } from "react-router-dom";

import { ApiClient } from "../api/client";
import { AppShell, type NavItem } from "./AppShell";
import { useNavEntry } from "./navEntry";
import { useNotifications } from "./notifications";
import { ModalDialog } from "../userflow/FormDialog";

afterEach(() => {
  cleanup();
  localStorage.clear();
});

/** An ApiClient with a live session, without touching the network. */
async function signedIn(
  capabilities: string[] = ["workspace_ide"],
  build: { jetstore_version?: string; jetstore_git_sha?: string } = {},
): Promise<ApiClient> {
  const fetchImpl = vi.fn(async () =>
    new Response(
      JSON.stringify({
        token: "t0",
        name: "Test User",
        user_email: "user@example.com",
        is_admin: false,
        capabilities,
        ...build,
      }),
      { status: 200 },
    ),
  ) as unknown as typeof fetch;
  const api = new ApiClient("", fetchImpl);
  await api.login("user@example.com", "pw");
  return api;
}

function Screen({ name }: { name: string }) {
  const { setError, setStatus } = useNotifications();
  return (
    <div>
      <p>screen: {name}</p>
      <button type="button" onClick={() => setError("something failed")}>
        raise error
      </button>
      <button type="button" onClick={() => setStatus("something worked")}>
        raise status
      </button>
    </div>
  );
}

/** Counts its mounts and asks the server once per mount, as a screen's tables do. */
let mounts = 0;
function Counted({ api }: { api: ApiClient }) {
  useEffect(() => {
    mounts += 1;
    api.endpoint("/dataTable", {}).catch(() => undefined);
  }, [api]);
  return <p>screen: counted</p>;
}

/** A screen reached from the Runbooks entry, whatever its address. */
function ClaimsRunbooks() {
  useNavEntry("/runbooks");
  return <p>screen: runbooks</p>;
}

/**
 * A screen with a dialog that can open a second over it, as a run's Process
 * Errors pop-up opens *View Rule Session*. Each raises into the banner
 * from inside.
 */
function DialogScreen() {
  const { setError } = useNotifications();
  const [outer, setOuter] = useState(false);
  const [inner, setInner] = useState(false);
  return (
    <div>
      <p>screen: dialogs</p>
      <button type="button" onClick={() => setOuter(true)}>
        open outer
      </button>
      {outer && (
        <ModalDialog label="Outer" onDismiss={() => setOuter(false)}>
          <button type="button" onClick={() => setError("outer failed")}>
            raise in outer
          </button>
          <button type="button" onClick={() => setInner(true)}>
            open inner
          </button>
          <button type="button" onClick={() => setOuter(false)}>
            close outer
          </button>
          {inner && (
            <ModalDialog label="Inner" onDismiss={() => setInner(false)}>
              <button type="button" onClick={() => setError("inner failed")}>
                raise in inner
              </button>
              <button type="button" onClick={() => setInner(false)}>
                close inner
              </button>
            </ModalDialog>
          )}
        </ModalDialog>
      )}
    </div>
  );
}

/** Surfaces the in-app location so a test can assert the basename was stripped. */
function LocationProbe() {
  const location = useLocation();
  return <span data-testid="location">{location.pathname}</span>;
}

function renderShell(
  api: ApiClient,
  nav: NavItem[],
  { basename, initial = "/" }: { basename?: string; initial?: string } = {},
) {
  render(
    <MemoryRouter basename={basename ?? "/"} initialEntries={[initial]}>
      <LocationProbe />
      <Routes>
        <Route path="/" element={<AppShell api={api} nav={nav} />}>
          <Route index element={<Navigate to="/workspace" replace />} />
          <Route path="workspace" element={<Screen name="workspace" />} />
          <Route path="flows" element={<Screen name="flows" />} />
          <Route path="counted" element={<Counted api={api} />} />
          <Route path="dialogs" element={<DialogScreen />} />
          <Route path="workspaces" element={<Screen name="workspaces" />} />
          <Route path="workspaces/:workspace_name/runbooks" element={<ClaimsRunbooks />} />
          <Route path="runbooks" element={<ClaimsRunbooks />} />
          <Route path="runbooks/run/:run_key" element={<ClaimsRunbooks />} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

const nav: NavItem[] = [
  { to: "/workspace", label: "Workspace IDE", capability: "workspace_ide" },
  { to: "/flows", label: "Flows" },
];

describe("AppShell", () => {
  it("shows the login screen when there is no session", () => {
    renderShell(new ApiClient(), nav);
    expect(screen.getByLabelText(/email/i)).toBeTruthy();
    // And nothing behind it: the gate is a gate, not an overlay.
    expect(screen.queryByRole("navigation")).toBeNull();
  });

  it("renders the chrome and the routed screen once signed in", async () => {
    renderShell(await signedIn(), nav);
    expect(await screen.findByText("screen: workspace")).toBeTruthy();
    expect(screen.getByRole("navigation", { name: "Screens" })).toBeTruthy();
    expect(screen.getByText("Test User")).toBeTruthy();
  });

  it("navigates between screens without a reload", async () => {
    renderShell(await signedIn(), nav);
    await screen.findByText("screen: workspace");

    fireEvent.click(screen.getByRole("link", { name: "Flows" }));
    expect(await screen.findByText("screen: flows")).toBeTruthy();
    expect(screen.queryByText("screen: workspace")).toBeNull();
  });

  it("reloads the current screen when its own entry is pressed", async () => {
    mounts = 0;
    const api = await signedIn();
    renderShell(api, [...nav, { to: "/counted", label: "Counted" }], { initial: "/counted" });
    await screen.findByText("screen: counted");
    expect(mounts).toBe(1);

    fireEvent.click(screen.getByRole("link", { name: "Counted" }));
    await waitFor(() => expect(mounts).toBe(2));
    expect(screen.getByTestId("location").textContent).toBe("/counted");

    // Another screen's entry navigates as before, with no extra remount here.
    fireEvent.click(screen.getByRole("link", { name: "Flows" }));
    expect(await screen.findByText("screen: flows")).toBeTruthy();
    expect(mounts).toBe(2);
  });

  it("returns to the login screen when the reloaded screen finds the session expired", async () => {
    mounts = 0;
    let expired = false;
    const fetchImpl = vi.fn(async () =>
      expired
        ? new Response("{}", { status: 401 })
        : new Response(
            JSON.stringify({ token: "t0", name: "Test User", user_email: "m@x.io", is_admin: true, capabilities: [] }),
            { status: 200 },
          ),
    ) as unknown as typeof fetch;
    const api = new ApiClient("", fetchImpl);
    await api.login("m@x.io", "pw");
    renderShell(api, [...nav, { to: "/counted", label: "Counted" }], { initial: "/counted" });
    await screen.findByText("screen: counted");

    expired = true;
    fireEvent.click(screen.getByRole("link", { name: "Counted" }));
    expect(await screen.findByLabelText(/email/i)).toBeTruthy();
    expect(screen.queryByText("screen: counted")).toBeNull();
  });

  it("marks the current screen in the navigation", async () => {
    renderShell(await signedIn(), nav, { initial: "/flows" });
    await screen.findByText("screen: flows");
    expect(screen.getByRole("link", { name: "Flows" }).className).toContain("is-active");
    expect(screen.getByRole("link", { name: "Workspace IDE" }).className).not.toContain("is-active");
  });

  // The Runbooks screen of a workspace lives at /workspaces/<name>/runbooks,
  // under the Workspaces entry's address, and is reached from Runbooks.
  it("marks the entry a screen claims, and not the one its address is under", async () => {
    const withRunbooks: NavItem[] = [
      { to: "/workspaces", label: "Workspaces" },
      { to: "/runbooks", label: "Runbooks" },
    ];
    const marked = () =>
      ["Workspaces", "Runbooks"].filter((name) =>
        screen.getByRole("link", { name }).className.includes("is-active"),
      );
    for (const at of ["/workspaces/jets_ws/runbooks", "/runbooks", "/runbooks/run/12"]) {
      renderShell(await signedIn(), withRunbooks, { initial: at });
      await screen.findByText("screen: runbooks");
      expect(marked()).toEqual(["Runbooks"]);
      expect(screen.getByRole("link", { name: "Runbooks" }).getAttribute("aria-current")).toBe("page");
      expect(screen.getByRole("link", { name: "Workspaces" }).getAttribute("aria-current")).toBeNull();
      cleanup();
    }

    // Leaving the screen gives the address back its say.
    renderShell(await signedIn(), withRunbooks, { initial: "/workspaces/jets_ws/runbooks" });
    await screen.findByText("screen: runbooks");
    fireEvent.click(screen.getByRole("link", { name: "Workspaces" }));
    await screen.findByText("screen: workspaces");
    expect(marked()).toEqual(["Workspaces"]);
  });

  it("disables a nav item the user has no capability for, and keeps it visible", async () => {
    // **Corrected later.** The first shell filtered the item out of the list; every gated
    // control in the Flutter app disables and stays visible
    // (`screens/base_screen.dart:155`), so hiding was a divergence introduced
    // without noticing. An application that looks different to different people,
    // with no way to tell why, is the thing that change avoided.
    renderShell(await signedIn([]), nav);
    await screen.findByText("screen: workspace");

    expect(screen.queryByRole("link", { name: "Workspace IDE" })).toBeNull();
    const inert = screen.getByText("Workspace IDE");
    expect(inert.getAttribute("aria-disabled")).toBe("true");
    expect(inert.getAttribute("title")).toContain("workspace_ide");

    expect(screen.getByRole("link", { name: "Flows" })).toBeTruthy();
  });

  it("raises a screen's error into the shell's banner, and dismisses it", async () => {
    renderShell(await signedIn(), nav);
    await screen.findByText("screen: workspace");

    fireEvent.click(screen.getByRole("button", { name: "raise error" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("something failed");

    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("draws the banner in the topmost open dialog, where it can be read and dismissed", async () => {
    // A modal dialog leaves the shell's banner region behind its
    // backdrop and inert, so an error raised from inside one was out of reach
    // until 2026-11-28.
    renderShell(await signedIn(), nav, { initial: "/dialogs" });
    await screen.findByText("screen: dialogs");

    fireEvent.click(screen.getByRole("button", { name: "open outer" }));
    const outer = await screen.findByRole("dialog", { name: "Outer" });
    fireEvent.click(within(outer).getByRole("button", { name: "raise in outer" }));
    expect(within(outer).getByRole("alert").textContent).toContain("outer failed");
    expect(screen.getAllByRole("alert")).toHaveLength(1);

    // A second dialog over the first takes it, and gives it back on closing.
    fireEvent.click(within(outer).getByRole("button", { name: "open inner" }));
    const inner = await screen.findByRole("dialog", { name: "Inner" });
    await waitFor(() => expect(within(inner).getByRole("alert").textContent).toContain("outer failed"));
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    fireEvent.click(within(inner).getByRole("button", { name: "raise in inner" }));
    expect(within(inner).getByRole("alert").textContent).toContain("inner failed");
    fireEvent.click(within(inner).getByRole("button", { name: "close inner" }));
    await waitFor(() => expect(within(outer).getByRole("alert").textContent).toContain("inner failed"));

    // Dismissed from inside the dialog.
    fireEvent.click(within(outer).getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());

    // And an error still showing when the dialog closes returns under the top bar.
    fireEvent.click(within(outer).getByRole("button", { name: "raise in outer" }));
    fireEvent.click(within(outer).getByRole("button", { name: "close outer" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("outer failed");
    expect(alert.closest("dialog")).toBeNull();
    expect(alert.parentElement?.classList.contains("app")).toBe(true);
  });

  it("lets an error supersede a status", async () => {
    // The success line from the previous action is not what the user needs to
    // read once something has failed.
    renderShell(await signedIn(), nav);
    await screen.findByText("screen: workspace");

    fireEvent.click(screen.getByRole("button", { name: "raise status" }));
    expect(await screen.findByRole("status")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "raise error" }));
    await screen.findByRole("alert");
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("returns to the login screen on sign out", async () => {
    renderShell(await signedIn(), nav);
    await screen.findByText("screen: workspace");

    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
    await waitFor(() => expect(screen.getByLabelText(/email/i)).toBeTruthy());
  });

  it("remembers the theme across mounts", async () => {
    const api = await signedIn();
    renderShell(api, nav);
    await screen.findByText("screen: workspace");

    fireEvent.click(screen.getByRole("button", { name: "Toggle colour theme" }));
    await waitFor(() =>
      expect(document.documentElement.getAttribute("data-theme")).toBe("dark"),
    );
    expect(localStorage.getItem("jetstore-ide-theme")).toBe("dark");

    cleanup();
    renderShell(api, nav);
    await screen.findByText("screen: workspace");
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
  });

  it("shows the build information at the foot of the screen", async () => {
    renderShell(
      await signedIn(["workspace_ide"], { jetstore_version: "1759338000", jetstore_git_sha: "jets_ai-6aeb790" }),
      nav,
    );
    await screen.findByText("screen: workspace");

    const footer = screen.getByRole("contentinfo", { name: "Build information" });
    expect(footer.textContent).toBe("jets_ai-6aeb790 \u00b7 built 2025-10-01");
    // The raw JETS_VERSION is the tooltip, so the number the date came from is
    // one hover away.
    expect(footer.querySelector("[title]")?.getAttribute("title")).toBe("1759338000");
    // After the routed screen, which is what puts it at the bottom of the column.
    expect(footer.parentElement?.lastElementChild).toBe(footer);
  });

  it("draws no footer when the login carried no build information", async () => {
    renderShell(await signedIn(), nav);
    await screen.findByText("screen: workspace");
    expect(screen.queryByRole("contentinfo", { name: "Build information" })).toBeNull();
  });

  it("resolves routes under the mount prefix, not the root", async () => {
    // The check that matters. The bundle is served at /ide/ and vite bakes that
    // into the asset urls; the router's basename has to agree. A mismatch is
    // invisible in development, where the dev server serves from the root.
    renderShell(await signedIn(), nav, { basename: "/ide", initial: "/ide/flows" });
    expect(await screen.findByText("screen: flows")).toBeTruthy();

    fireEvent.click(screen.getByRole("link", { name: "Flows" }));
    await waitFor(() =>
      expect(screen.getByTestId("location").textContent).toBe("/flows"),
    );

    // The href the browser sees carries the prefix; the location inside the app
    // does not. Losing the prefix here is how a nav link walks out of the app.
    const href = screen.getByRole("link", { name: "Flows" }).getAttribute("href");
    expect(href).toBe("/ide/flows");
  });
});
