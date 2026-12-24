/**
 * The application shell: session, chrome, navigation, and the banner region.
 *
 * The piece that turns the original single-screen editor into an
 * application that can host screens. Everything a screen should not have to
 * reimplement lives here; everything specific to a screen stays in it.
 *
 * ## The `/ide/` question, settled here
 *
 * **Superseded 2026-08-26, and kept as the record of the decision.** The Flutter
 * app is gone, the bundle is served at `/` (`appAssetPrefix`,
 * `jets/apiserver/static_ide.go`; vite's `base` and `BASENAME`), and the debt the
 * last paragraph names was paid then.
 *
 * The shell had to decide the relationship between this bundle and the
 * IDE's url space rather than inherit it, because vite bakes `base` into every
 * asset url at build time and a bundle cannot be moved without rebuilding.
 *
 * **One bundle, still mounted at `/ide/`.** Two facts decided it, neither of them
 * taste:
 *
 *  - The apiserver's handler for the prefix is already a SPA handler: a request
 *    under `/ide/` that names no file falls back to `index.html`
 *    (`appHandler`, `jets/apiserver/static_ide.go`). **Client-side routes under it already
 *    work**, so hosting more screens here needs no server change, no second
 *    build, and no second copy of the api client.
 *  - The cost of renaming the prefix later does **not** grow with the number of
 *    screens. Routes inside this app are relative to the router's `basename`, so
 *    adding twenty screens adds no new mentions of `/ide/`. Today the
 *    prefix is named in one Go constant, one Dart line that opens this app
 *    (`jetsclient/lib/modules/workspace_ide/screen_delegates_helpers.dart:94`),
 *    the vite `base`, and the `basename` below. It will be named in the same
 *    places after more screens are added.
 *
 * So the name is now inaccurate — this is the React application, not only the
 * IDE — and that is a cosmetic debt with a bounded, non-growing price. The
 * moment to pay it is when the Flutter app retires and the static routes are
 * consolidated, which `static_ide.go`'s header comment then anticipated; doing it now would
 * spend a change to an app being replaced and break existing links to buy
 * nothing.
 */

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ComponentType,
} from "react";
import { createPortal } from "react-dom";
import { Link, NavLink, Outlet, useLocation, useMatch, useResolvedPath } from "react-router-dom";

import { ApiClient, type User } from "../api/client";
import { BASENAME } from "../base";
import { Login } from "../components/Login";
import { withReturnTo } from "../screens/routes";
import { formatBuildInfo } from "./buildInfo";
import { BuildInfoFooter, BuildInfoProvider, type BuildInfoSlot } from "./buildInfoFooter";
import { ApiProvider, useCan } from "./capabilities";
import { RouteTitle } from "./documentTitle";
import { RouteFavicon } from "./favicon";
import { openHelp } from "./helpTopics";
import { NavEntryProvider, type NavEntrySlot } from "./navEntry";
import { NotificationsProvider, useBannerSlot, useNotifications } from "./notifications";
import { PipelineHoldIndicator } from "./pipelineHold";
import { useActivityRefresh } from "./useActivityRefresh";
import { PromptsProvider } from "./prompts";
import {
  CLIENT_LIST_QUERY,
  clientList,
  selectedClient,
  setClientList,
  setSelectedClient,
  subscribeToClient,
} from "./selectedClient";

export type Theme = "light" | "dark";

/** Kept under the original editor's key so a returning user keeps their choice. */
const THEME_KEY = "jetstore-ide-theme";

export interface NavItem {
  to: string;
  label: string;
  /** When set, the item is hidden unless the user holds the capability. */
  capability?: string;
  /**
   * When true, the item is **absent** unless this stack is a hub (`User.hub`),
   * and is then gated on `capability` like every other entry. Absent rather
   * than disabled, unlike a missing capability: a stack that is not a hub has no
   * such screen to offer, and its top bar is the one it had before the hub
   * existed. The fleet screen's entry (`fleet/`).
   */
  hubOnly?: boolean;
}

/**
 * The client filter's slot in the row, as a nav entry rather than a fixed
 * position. From a defect report, which specifies the order as
 * *Home | Filter Client | Workspaces | Workspace IDE | Proposals | Query Tool |
 * Infer Server Admin* — the filter sits second, between two links.
 *
 * **The array is the order**, which is why this is an entry and not a prop: the
 * alternative was rendering the picker after the first item by name, and a
 * position expressed as *after the item whose `to` is `/home`* is a rule nobody
 * can see from the array they are editing.
 */
export interface ClientFilterSlot {
  kind: "client-filter";
}

export type NavEntry = NavItem | ClientFilterSlot;

const isClientFilter = (e: NavEntry): e is ClientFilterSlot =>
  "kind" in e && e.kind === "client-filter";

/**
 * One entry of the flow menu the brand becomes.
 *
 * `to` is a full route rather than a flow key, because **one of the five entries
 * is not a flow**: *Rules Config* is `screens/RuleConfig.tsx` at `/ruleConfig`,
 * which the report listed among the missing flows because nothing in the
 * navigation named it. Keying on flow ids would have forced that one
 * to be a special case.
 *
 * `capability`, when set, is what the entry needs: without it the entry is shown
 * **disabled, not hidden**, with a title naming the capability, as `NavItem` and
 * every other gated control are (`capabilities.tsx`). Added 2026-11-07 for *User
 * Administration*, the first entry that is not open to every signed-in user.
 */
export type FlowMenuItem = FlowMenuLink | FlowMenuDialog;

export interface FlowMenuLink {
  to: string;
  label: string;
  capability?: string;
}

/**
 * An entry that opens a dialog over the current screen rather than leaving it:
 * *Global Configuration*, the workspace's, since 2026-12-10. The shell renders
 * `dialog` while it is open and passes the api and the way to close it, so the
 * shell names no screen.
 */
export interface FlowMenuDialog {
  dialog: ComponentType<{ api: ApiClient; onClose(): void }>;
  label: string;
  capability?: string;
}

export interface AppShellProps {
  api: ApiClient;
  nav: NavEntry[];
  /** When non-empty, the brand becomes the menu that opens these. */
  flowMenu?: FlowMenuItem[];
}

/**
 * Wraps the shell so screens can raise banners into it.
 *
 * The provider sits outside `ShellChrome` rather than inside it because the
 * chrome renders the banners and the screens fill them: one of the two has to be
 * the parent, and a screen that could not raise an error before the chrome
 * mounted would drop the first failure of every session.
 */
export function AppShell(props: AppShellProps) {
  return (
    <ApiProvider api={props.api}>
      <NotificationsProvider>
        {/* Above `ShellChrome` rather than inside it because
            `ShellChrome` returns `<Login>` when there is no user, and the icon
            belongs to the url rather than to the session. See `favicon.ts`. */}
        <RouteFavicon />
        {/* The page title — the same shape one element over. */}
        <RouteTitle />
        {/* Since 2026-10-02: the app's own `confirm`
            and `prompt`, which every screen asks instead of the browser's. See
            `prompts.tsx`. */}
        <PromptsProvider>
          <ShellChrome {...props} />
        </PromptsProvider>
      </NotificationsProvider>
    </ApiProvider>
  );
}

/**
 * A nav item the user cannot reach: visible and inert, not absent.
 *
 * See `capabilities.tsx` — every gated control in the Flutter app disables
 * rather than hides, and the shell first diverged from that here without noticing.
 */
function DisabledNavItem({ label, reason }: { label: string; reason?: string }) {
  return (
    <span
      className="navlink is-disabled"
      aria-disabled="true"
      {...(reason ? { title: reason } : {})}
    >
      {label}
    </span>
  );
}

/**
 * **Pressing the entry of the screen you are on reloads that screen.** Reported
 * 2026-10-15: pressing *Home* on Home did nothing, so a session that had expired
 * still looked alive until something else was pressed. The router treats a link
 * to the current path as no navigation, so the shell remounts the routed screen
 * instead (`onReselect`): it fetches again, and a dead session answers 401 and
 * returns to the sign-in screen (`ApiClient`).
 *
 * **A remount and not `window.location.reload()`.** The token is held in memory
 * only (`api/client.ts`), so a browser reload would sign out a live session too.
 *
 * **Which entry is current**: the one a mounted screen claimed (`navEntry.tsx`),
 * when one did, and no other; else the entry whose address the location is or is
 * under, as `NavLink` decides it. A `Link` with the decision made here rather than
 * a `NavLink`, because `NavLink` can only mark the entry its own address matches:
 * the Runbooks screen of a workspace lives under `/workspaces/` and is reached
 * from *Runbooks*.
 */
function ShellNavItem({
  item,
  claimed,
  onReselect,
}: {
  item: NavItem;
  claimed: string | null;
  onReselect: () => void;
}) {
  const permission = useCan(item.capability);
  const location = useLocation();
  const target = useResolvedPath(item.to);
  const underAddress = useMatch({ path: target.pathname, end: false }) !== null;
  if (!permission.allowed) {
    return <DisabledNavItem label={item.label} {...(permission.reason ? { reason: permission.reason } : {})} />;
  }
  const active = claimed !== null ? claimed === item.to : underAddress;
  return (
    <Link
      to={item.to}
      className={`navlink${active ? " is-active" : ""}`}
      {...(active ? { "aria-current": "page" as const } : {})}
      onClick={() => {
        if (location.pathname === target.pathname) onReselect();
      }}
    >
      {item.label}
    </Link>
  );
}

/**
 * The client filter, which every screen's tables are queried against.
 *
 * **In the shell because it is the shell's in Flutter too** — a dropdown in the
 * left menu that `base_screen.dart` draws on every screen, writing to a router
 * field the query builder reads (`selectedClient.ts` has the whole argument).
 * Putting it on the home screen would have made a filter that narrows five other
 * screens' tables settable from one of them.
 *
 * `useSyncExternalStore` rather than `useState` plus an effect: the store is
 * module-level and mutable, and this is the hook that exists for exactly that —
 * it also lets a screen read `selectedClient()` directly without a context.
 *
 * The list is fetched once, when the shell mounts, and a failure is silent by
 * design — see the module header. Rendered before the spacer rather than beside
 * the user's name, so it sits on the navigation side as the Dart's does.
 */
function ClientPicker({ api }: { api: ApiClient }) {
  const clients = useSyncExternalStore(subscribeToClient, clientList);
  const selection = useSyncExternalStore(subscribeToClient, selectedClient);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const body = await api.dataTable<{ rows?: unknown }>({
          action: "raw_query",
          query: CLIENT_LIST_QUERY,
        });
        if (cancelled || !Array.isArray(body.rows)) return;
        setClientList(
          (body.rows as unknown[][]).map((row) => row[0]).filter((v): v is string => typeof v === "string"),
        );
      } catch {
        // Deliberately silent. The selection narrows what the user may already
        // see, so its absence shows more rows rather than fewer, and nothing in
        // the app depends on the list being populated.
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [api]);

  return (
    <select
      className="clientpicker"
      aria-label="Filter Client"
      value={selection ?? ""}
      onChange={(event) => setSelectedClient(event.target.value)}
    >
      {/* The Dart's first entry is a label with no value, and choosing it clears
          the filter: `DropdownItemConfig(label: 'Filter Client')` with `value`
          left null (`jetsclient/lib/screens/base_screen.dart`). */}
      <option value="">Filter Client</option>
      {clients.map((client) => (
        <option key={client} value={client}>
          {client}
        </option>
      ))}
    </select>
  );
}

/**
 * The brand, as the way into the flows, as a defect report asked.
 *
 * **The Flutter left panel's menu tree held twenty distinct labels and this row
 * holds six**, which is why the flows became unreachable when that app was
 * retired: they were started from the tree, not from a screen. It was settled that
 * the panel does not come back, so the launcher lives here.
 *
 * **A `<details>` rather than a popover built out of state**, and two thirds of
 * the reason given for that were wrong.
 *
 * ~~It closes on `Escape` and on outside click for free, it is
 * keyboard-reachable without a roving tabindex, and it needs no effect that must
 * be torn down.~~ **`<details>` does neither of the first two.** It has exactly
 * one behaviour — a click on the `<summary>` toggles `open` — and no user-agent
 * closes it on `Escape` or on a click elsewhere; that is `<dialog>`, and the
 * popover API. So the menu stayed open until it was clicked shut, which is what
 * the second report on describes.
 *
 * The third clause held: it is keyboard-reachable as it stands. The element is
 * still the right choice — open state, focus order and the disclosure semantics
 * come with it, and what it does not come with is 12 lines below rather than the
 * 60 a from-scratch menu would need.
 */
function FlowMenu({ api, items }: { api: ApiClient; items: FlowMenuItem[] }) {
  const ref = useRef<HTMLDetailsElement>(null);
  /** The dialog entry whose dialog is open, if any. */
  const [open, setOpen] = useState<FlowMenuDialog | null>(null);

  /**
   * The two dismissals the element does not supply.
   *
   * **`pointerdown` and not `click`**: a menu should be gone before the press it
   * was dismissed by lands on whatever is underneath, and a `click` listener
   * closes it after. The guard is containment rather than a target test, so a
   * press on the summary itself falls through to the element's own toggle
   * instead of racing it — closing here and toggling there would reopen it.
   *
   * Bound to `document` for the lifetime of the menu rather than only while it
   * is open: the menu mounts once per session, the handlers return immediately
   * when it is shut, and an effect that re-subscribes on every toggle is more
   * moving parts than the two branches it saves.
   */
  useEffect(() => {
    const el = ref.current;
    if (el === null) return;
    const dismiss = (event: Event) => {
      if (!el.open) return;
      if (event.target instanceof Node && el.contains(event.target)) return;
      el.open = false;
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && el.open) el.open = false;
    };
    document.addEventListener("pointerdown", dismiss);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", dismiss);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  /**
   * **Where the user was when they opened the menu, so the flow can send them
   * back**. The menu is the launch point for four flows
   * (`FLOW_MENU`; "four of the eleven" until 2026-10-27) and it is reachable
   * from every screen, so without this the four would
   * exit to the same place wherever they were started — which is the defect,
   * with `/home` in place of `/workspace`.
   *
   * `withReturnTo` leaves `/ruleConfig` alone: it is a screen rather than a flow
   * and nothing there reads the parameter.
   */
  const location = useLocation();
  const here = `${location.pathname}${location.search}`;
  const Dialog = open?.dialog;
  return (
    <>
      <details className="flowmenu" ref={ref}>
        <summary className="brand" aria-label="Open a configuration flow">
          JetStore <strong>Workspace</strong>
        </summary>
        <nav className="flowmenu-items" aria-label="Configuration flows">
          {items.map((item) => (
            <FlowMenuEntry
              key={item.label}
              item={item}
              here={here}
              onNavigate={() => ref.current?.removeAttribute("open")}
              onOpenDialog={(entry) => {
                ref.current?.removeAttribute("open");
                setOpen(entry);
              }}
            />
          ))}
        </nav>
      </details>
      {Dialog !== undefined && <Dialog api={api} onClose={() => setOpen(null)} />}
    </>
  );
}

/**
 * One entry of the flow menu: a link, or, when the user lacks the entry's
 * capability, an inert item whose title names it. `useCan` reads the `ApiClient`
 * the shell provides, so the admin, whom `can` passes for every capability, sees
 * every entry enabled, as the server passes it for every capability.
 */
function FlowMenuEntry({
  item,
  here,
  onNavigate,
  onOpenDialog,
}: {
  item: FlowMenuItem;
  here: string;
  onNavigate: () => void;
  onOpenDialog: (item: FlowMenuDialog) => void;
}) {
  const permission = useCan(item.capability);
  if (!permission.allowed) {
    return (
      <span
        className="flowmenu-item is-disabled"
        aria-disabled="true"
        {...(permission.reason ? { title: permission.reason } : {})}
      >
        {item.label}
      </span>
    );
  }
  if ("dialog" in item) {
    return (
      <button type="button" className="flowmenu-item" onClick={() => onOpenDialog(item)}>
        {item.label}
      </button>
    );
  }
  return (
    <NavLink
      to={withReturnTo(item.to, here)}
      className={({ isActive }) => `flowmenu-item${isActive ? " is-active" : ""}`}
      onClick={onNavigate}
    >
      {item.label}
    </NavLink>
  );
}

/**
 * Opens the documentation page for the current screen in a new tab, signed in.
 * The work is `openHelp` (`helpTopics.ts`); this only supplies the location and
 * routes a failure to the banner.
 */
function HelpButton({ api, onError }: { api: ApiClient; onError: (message: string | null) => void }) {
  const location = useLocation();
  const onClick = () => {
    void openHelp(location.pathname, () => api.openDocsSession()).then((message) => {
      if (message !== null) onError(message);
    });
  };
  return (
    <button
      type="button"
      className="btn"
      onClick={onClick}
      // The accessible name starts with the visible word, so a user who says
      // "click Help" to speech input reaches it.
      aria-label="Help: documentation for this screen"
      title="Documentation for this screen"
    >
      Help
    </button>
  );
}

function ShellChrome({ api, nav, flowMenu }: AppShellProps) {
  const [user, setUser] = useState<User | null>(api.currentUser);
  const [theme, setTheme] = useState<Theme>(
    () => (localStorage.getItem(THEME_KEY) as Theme | null) ?? "light",
  );
  const { error, status, statusTone, setError, setStatus } = useNotifications();
  const bannerSlot = useBannerSlot();
  // Bumped when the nav entry of the current screen is pressed; it keys the
  // routed screen, so that press remounts it (`ShellNavItem`).
  const [screenNonce, setScreenNonce] = useState(0);
  const reselect = useCallback(() => setScreenNonce((n) => n + 1), []);
  // The top-bar entries the mounted screens claimed (`navEntry.tsx`), latest
  // last. A list rather than one value so that a release by a screen being
  // unmounted cannot clear the claim of the screen replacing it.
  const [navClaims, setNavClaims] = useState<Array<{ id: number; to: string }>>([]);
  const nextClaim = useRef(0);
  const claimNavEntry = useCallback((to: string) => {
    const id = ++nextClaim.current;
    setNavClaims((claims) => [...claims, { id, to }]);
    return () => setNavClaims((claims) => claims.filter((c) => c.id !== id));
  }, []);
  const navEntrySlot = useMemo<NavEntrySlot>(() => ({ claim: claimNavEntry }), [claimNavEntry]);
  const claimedNavEntry = navClaims.at(-1)?.to ?? null;

  useEffect(() => api.subscribe(setUser), [api]);
  // Refresh the token while the user is at work, so a long mapping outlives the
  // expiry; a tab nobody touches is signed out at it (`useActivityRefresh.ts`).
  useActivityRefresh(api);

  /*
    The build information. Above the
    session gate because hooks may not follow an early return; there is no user
    before sign-in, and the login screen shows no version (`version=""` below)
    because the value arrives with the login response.
  */
  const gitSha = user?.jetstoreGitSha ?? "";
  const version = user?.jetstoreVersion ?? "";
  const buildInfo = useMemo(() => formatBuildInfo(gitSha, version), [gitSha, version]);
  const [footerClaims, setFooterClaims] = useState(0);
  const claimFooter = useCallback(() => {
    setFooterClaims((n) => n + 1);
    return () => setFooterClaims((n) => n - 1);
  }, []);
  const buildInfoSlot = useMemo<BuildInfoSlot>(
    () => ({ info: buildInfo, claim: claimFooter }),
    [buildInfo, claimFooter],
  );

  useEffect(() => {
    document.documentElement.setAttribute("data-theme", theme);
    localStorage.setItem(THEME_KEY, theme);
  }, [theme]);

  const signIn = useCallback(
    async (email: string, password: string) => {
      await api.login(email, password);
      setError(null);
    },
    [api, setError],
  );

  // The session gate. Everything below it may assume a user, which is what lets
  // screens call the api without each one re-checking.
  // `BASENAME` rather than a bare "/register": this is an href out of the
  // router's tree, so it carries the prefix the router would otherwise add.
  if (!user) return <Login version="" onSubmit={signIn} registerHref={`${BASENAME}/register`} />;

  const banners = (
    <>
      {error != null && (
        <div className="banner banner-error" role="alert">
          <span>{error}</span>
          <button type="button" onClick={() => setError(null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      )}
      {status != null && error == null && (
        <div className={`banner banner-${statusTone}`} role="status">
          <span>{status}</span>
          <button type="button" onClick={() => setStatus(null)} aria-label="Dismiss">
            ×
          </button>
        </div>
      )}
    </>
  );

  return (
    <div className="app">
      <header className="topbar">
        {flowMenu && flowMenu.length > 0 ? (
          <FlowMenu api={api} items={flowMenu} />
        ) : (
          <span className="brand">
            JetStore <strong>Workspace</strong>
          </span>
        )}

        {/* Whether pipelines start: green, amber while held, and absent on a
            deployment with no hold. Left of *Home*, the first entry of the row.
            See `pipelineHold.tsx`. */}
        <PipelineHoldIndicator api={api} />

        {/* The client filter is inside the row now, at the position the report gives
            it, rather than after the row. See `ClientFilterSlot`. */}
        <nav className="mainnav" aria-label="Screens">
          {nav.map((entry) =>
            isClientFilter(entry) ? (
              <ClientPicker key="client-filter" api={api} />
            ) : entry.hubOnly && !user.hub ? null : (
              <ShellNavItem key={entry.to} item={entry} claimed={claimedNavEntry} onReselect={reselect} />
            ),
          )}
        </nav>

        <div className="spacer" />

        {/*
          The user's name is the way to the git profile screen, which is where
          the Flutter app bar puts it: an `ElevatedButton` labelled with the
          user's name that navigates to `userGitProfilePath`
          (`jetsclient/lib/components/app_bar.dart`). It is a link
          rather than a nav item because no menu names that screen, in either
          app.
        */}
        <NavLink
          to="/git-profile"
          className={({ isActive }) => `user${isActive ? " is-active" : ""}`}
          title={`${user.email} — edit git profile`}
        >
          {user.name || user.email}
        </NavLink>
        <button
          type="button"
          className="btn"
          onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
          aria-label="Toggle colour theme"
        >
          {theme === "dark" ? "Light" : "Dark"}
        </button>
        <HelpButton api={api} onError={setError} />
        <button type="button" className="btn" onClick={() => api.logout()}>
          Sign out
        </button>
      </header>

      {/* Under the top bar, or in the topmost open dialog while one is open: a
          modal dialog leaves everything outside it behind its backdrop and
          inert (`notifications.tsx`). */}
      {bannerSlot === null ? banners : createPortal(banners, bannerSlot)}

      {/* The provider wraps only the routed screen: it is the screen that may
          claim the build information for a bar of its own. */}
      <BuildInfoProvider slot={buildInfoSlot}>
        <NavEntryProvider slot={navEntrySlot}>
          <Outlet key={screenNonce} />
        </NavEntryProvider>
      </BuildInfoProvider>

      {/* Bottom left, after the screen; a screen with its own bottom bar takes
          the text into it instead. See `buildInfoFooter.tsx`. */}
      {buildInfo !== null && footerClaims === 0 && <BuildInfoFooter info={buildInfo} />}
    </div>
  );
}
