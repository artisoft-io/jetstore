/**
 * The single way this app talks to the Go apiserver.
 *
 * Three behaviours of that server drive the shape of this file, and all three are
 * load-bearing rather than incidental:
 *
 *  - Auth is `Authorization: Bearer <token>`, parsed in jets/user/token.go.
 *  - **Every authenticated response carries a refreshed token.** `authh` in
 *    jets/apiserver/server.go mints one on each request, so a client that does not
 *    read `token` out of each response body will eventually present a stale one.
 *    Sessions therefore last as long as the user keeps working, and stop lasting
 *    the moment they stop. **Except a background request**, below.
 *  - A 401 means the session is over; there is no refresh endpoint to fall back to.
 *    **A 403 means the session is fine and the answer is no**, which is a different
 *    thing and used to be the same one — see below.
 *
 * The token is deliberately kept in memory only. Putting it in localStorage would
 * outlive the tab and widen the blast radius of any script injection, and the
 * refresh-per-response behaviour above means a reload costs one login rather than a
 * lost day's work.
 *
 * ## A request on a timer does not extend the session
 *
 * The top bar's pipeline hold status is read every 30 seconds on every screen, and
 * the Detection and Run screens re-read while something runs. Each reply carried a
 * fresh token, so a tab left open was never signed out. **A background request now
 * sends `X-Jets-Background`** (`RequestOptions.background`), and the server checks its
 * token and mints none (`authh`, `BackgroundRequestHeader`). The session ends
 * `API_TOKEN_EXPIRATION_MIN` after the last request the user made, and the next
 * poll's 401 sends the shell to sign-in.
 *
 * **What kept a long mapping alive is kept, from the user's activity.** A mapping can
 * take longer than the expiry without a request, and losing it to a sign-in is what
 * the Flutter UI's refresh was for: its mapping form refreshed the token on an edit
 * once the token was 10 minutes old. `refreshIfAged` does the same for a key press or
 * a click anywhere in the app (`shell/useActivityRefresh.ts`).
 *
 * ## ~~A 401 means the session is over.~~ It did not, until 2026-08-25
 *
 * That sentence was this file's rule and it signed users out for pressing a button
 * they lacked a capability for. The apiserver answered 401 for both a dead token and
 * a refused capability, so `post` could not tell them apart and treated every one as
 * an expiry: a refusal presented as a session failure, on every screen with a gated
 * write.
 *
 * **The fix is on the server**, because it had to be. The obvious cheap alternative —
 * read the error string — cannot work, and that is a stronger statement than "it is
 * fragile": `requireCapability` (`jets/datatable/data_table_action.go`) collapses four
 * distinct refusals into one message, so on `/dataTable`, where nearly every post from
 * this app goes, the body separates *the middleware refused* from *a handler refused*
 * and not *your token is dead* from *you may not do this*. A handler refusal includes
 * the dead-user and database-unavailable cases. There is no string to read.
 *
 * So `jets/datatable`'s `AuthzStatusFor` now answers 403 for the two policy refusals
 * and 401 for everything else, the four gates in `jets/apiserver` pair the same way,
 * and this file reads the status. **The messages did not move**; only the status did,
 * which is what keeps the byte-identical refusals intact.
 */

import { parseCustomButtons, type CustomButton } from "../actions/customButtons";

/**
 * The banner text for an error body that is not json.
 *
 * **An html page is the load balancer's, not the apiserver's**: a 502 or 504
 * when the apiserver dropped the connection (a panic) or did not answer in time.
 * Until 2026-10-16 the banner showed that page's raw html, padding comments and
 * all (found deleting a source configuration at a client). Its `<title>`
 * names the status; the rest is markup. A bare string is the server's own words
 * and passes through, trimmed and capped.
 */
export function nonJsonErrorText(status: number, text: string): string {
  if (/^\s*</.test(text)) {
    const title = /<title>([^<]*)<\/title>/i.exec(text)?.[1]?.trim();
    return (
      `The server did not answer (${title !== undefined && title !== "" ? title : `HTTP ${status}`}). ` +
      "It may be restarting, or the request failed on the server. " +
      "Try again; if it persists, check the apiserver log."
    );
  }
  const trimmed = text.trim();
  return trimmed.length > 300 ? `${trimmed.slice(0, 300)}…` : trimmed;
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** Thrown on 401 so callers can drop to the login screen without sniffing status codes. */
export class SessionExpiredError extends ApiError {
  constructor() {
    super("Session expired, please sign in again.", 401);
    this.name = "SessionExpiredError";
  }
}

/**
 * Thrown on 403: the session is live and the server refused what was asked.
 *
 * **It extends `ApiError` and not `SessionExpiredError`, and that is the whole of
 * its contract.** Every existing consumer already discriminates on
 * `err instanceof SessionExpiredError` — `WorkspaceIde`'s `guard`, and the
 * `ProposalsScreen` and `ProposalScreen` (`src/proposals/`) — so a refusal now
 * falls into the branch that shows the message rather than the branch that clears
 * the session. Those three call sites needed no edit; they were already written for
 * a distinction the server could not make.
 *
 * The message is the server's own, because it is the only thing that says which
 * capability was wanted. `ActionButton` disables a control it can see is refused
 * (`shell/capabilities.tsx`, `permissionFor`), so a 403 reaching a user means the
 * client's picture and the server's disagreed — most often because a button carries
 * no `capability` and the statement behind it does.
 */
export class PermissionDeniedError extends ApiError {
  constructor(message: string) {
    super(message, 403);
    this.name = "PermissionDeniedError";
  }
}

/**
 * The signed-in user's git identity, as the sign-in response carries it.
 *
 * **Three fields of the four the server sends**, and the omission is
 * the point — see `LoginResponse.gitProfile` below.
 */
export interface GitProfile {
  gitName: string;
  gitEmail: string;
  gitHandle: string;
}

export interface User {
  name: string;
  email: string;
  isAdmin: boolean;
  capabilities: string[];
  jetstoreVersion: string;
  /**
   * The image's `<branch>-<sha>`, from `JETS_GIT_SHA` (`jets/apiserver/api_users.go`,
   * the `"jetstore_git_sha"` entry of the login `data` map). Empty on a
   * workstation, where nothing sets it. Rendered with `jetstoreVersion` by
   * `formatBuildInfo` (`shell/buildInfo.ts`).
   */
  jetstoreGitSha: string;
  /**
   * The deployment's own Pipeline Status buttons, from the login response's
   * `custom_buttons` (`jets/apiserver/custom_buttons.go`).
   * Empty when the deployment configures none or the value cannot
   * be used — see `actions/customButtons.ts` for why it is all or nothing.
   */
  customButtons: CustomButton[];
  devMode: boolean;
  /**
   * Whether this stack is a hub (`JETS_HUB_ENABLED`), from the login response's
   * `hub` (`jets/apiserver/hub_login.go`). False everywhere else, and when the
   * server predates the key. The fleet screen and its entry exist only on a hub
   * (`fleet/`).
   */
  hub: boolean;
  /**
   * A hub's `JETS_HUB_SILENT_AFTER_MIN`, the minutes without a batch after which
   * a spoke is silent; `null` when the response does not carry a positive one,
   * and the fleet screen then takes the default and says so.
   */
  hubSilentAfterMin: number | null;
  /**
   * The git identity, for the git profile screen.
   *
   * It lives on the user rather than on the screen because that is where the
   * Flutter app keeps it and what makes the screen's route parameterless: the
   * app bar seeds its navigation from `JetsRouterDelegate().user`
   * (`jetsclient/lib/components/app_bar.dart`, the `userGitProfilePath` button),
   * and this app reads the same three fields off the same response.
   */
  gitProfile: GitProfile;
}

/** Shape of the /login response (jets/apiserver/api_users.go). */
interface LoginResponse {
  name?: string;
  user_email?: string;
  is_admin?: boolean;
  capabilities?: string[] | null;
  token?: string;
  dev_mode?: string;
  jetstore_version?: string;
  jetstore_git_sha?: string;
  hub?: boolean;
  hub_silent_after_min?: number;
  /** Served as written by the operator; parsed by `parseCustomButtons`. */
  custom_buttons?: unknown;
  /**
   * The git profile, from `jetsUser.UserGitProfile` (`jets/apiserver/api_users.go`,
   * the `"gitProfile"` entry of the login `data` map).
   *
   * **`git_token` is in this payload and is deliberately not in `User`.**
   * `GetGitProfile` decrypts the stored token before returning it
   * (`jets/user/git_profile.go`, `GetGitProfile`) and `GitProfile.GitToken`
   * carries `json:"git_token"` with no `omitempty`, so a decrypted token is in
   * the body of every sign-in — returned over the authenticated channel to the
   * account that owns it, which is the scope worth being precise about. The
   * Flutter client reads the same three fields and drops the fourth
   * (`jetsclient/lib/modules/actions/user_delegates.dart`, the `gitProfile`
   * block).
   *
   * **Do not add it for symmetry.** Nothing keeping it means the exposure ends
   * at the response; a client that kept it would put a live credential in
   * browser memory for the length of the session and into whatever the client
   * persists. The profile screen asks the user to type the token when they want
   * to change it, which is what the Flutter form does.
   */
  gitProfile?: {
    git_name?: string;
    git_email?: string;
    git_handle?: string;
  };
}

/** The pipeline hold's endpoint (`ApiClient.pipelineHoldStatus`, `setPipelineHold`). */
export const PIPELINE_HOLD_ENDPOINT = "/pipelineHold";

/**
 * The header a background request carries (`jets/apiserver/server.go`,
 * `BackgroundRequestHeader`): the server answers it with no refreshed token.
 */
export const BACKGROUND_REQUEST_HEADER = "X-Jets-Background";

/**
 * How old the token is before a key press or a click refreshes it
 * (`ApiClient.refreshIfAged`): the Flutter UI's 10 minutes. Well inside the
 * shortest expiry the server takes, so an active user is never signed out.
 */
export const TOKEN_REFRESH_AGE_MS = 10 * 60_000;

/** How a request is sent. */
export interface RequestOptions {
  /**
   * A request sent on a timer, not for something the user did. It does not
   * extend the session.
   */
  background?: boolean;
}

/**
 * The pipeline hold, as `/pipelineHold` answers both of its actions. While it is
 * on, no pipeline starts: a start request waits as `pending`, and starts when
 * the hold is released.
 */
export interface PipelineHoldStatus {
  /** False when the deployment has no hold configured (a workstation, say). */
  available: boolean;
  held: boolean;
  /** Who set the hold; empty when it is not held. */
  heldBy: string;
  /** When the hold was set, RFC 3339; empty when it is not held. */
  since: string;
  reason: string;
  /** The start requests waiting for the hold to be released. */
  pendingCount: number;
  /** Whether this user may change it: the `pipeline_hold` capability, which the admin passes. */
  canChange: boolean;
}

export interface PipelineHoldChange {
  held: boolean;
  reason: string;
  /** Only when releasing: start the pending tasks now. */
  startPending: boolean;
}

/**
 * Reads the server's answer, defensively: a field it does not send reads as its
 * empty value, so an answer with no `available` at all is a deployment with no
 * hold rather than a crash in the top bar.
 */
function pipelineHoldStatusOf(body: unknown): PipelineHoldStatus {
  const record = body !== null && typeof body === "object" ? (body as Record<string, unknown>) : {};
  const text = (key: string) => (typeof record[key] === "string" ? (record[key] as string) : "");
  const pending = record["pending_count"];
  return {
    available: record["available"] === true,
    held: record["held"] === true,
    heldBy: text("held_by"),
    since: text("since"),
    reason: text("reason"),
    pendingCount: typeof pending === "number" && Number.isFinite(pending) ? pending : 0,
    canChange: record["can_change"] === true,
  };
}

type Listener = (user: User | null) => void;

export class ApiClient {
  private token: string | null = null;
  /** When the token in hand was issued to this client, by `Date.now()`. */
  private tokenAt = 0;
  private refreshing: Promise<void> | null = null;
  private user: User | null = null;
  private listeners = new Set<Listener>();

  /**
   * `fetchImpl` is injectable so the tests can drive this class without a network
   * or a DOM; production callers use the default.
   */
  constructor(
    private readonly baseUrl = "",
    private readonly fetchImpl: typeof fetch = globalThis.fetch.bind(globalThis),
  ) {}

  get currentUser(): User | null {
    return this.user;
  }

  get isAuthenticated(): boolean {
    return this.token !== null;
  }

  /** Notified on sign-in and sign-out so React can re-render the shell. */
  subscribe(fn: Listener): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  private emit(): void {
    for (const fn of this.listeners) fn(this.user);
  }

  /**
   * Creates an account.
   *
   * **Registration does not sign you in, and that is the Dart's behaviour rather
   * than an omission.** `CreateUser` mints a token and returns it
   * (`jets/apiserver/api_users.go`, `CreateUser`), and the Flutter client throws
   * it away: it shows *Registration Successful* and routes to the login page
   * (`user_delegates.dart`, the `ActionKeys.register` arm). Reproduced, because
   * signing a user in on the strength of a form they have just filled in is a
   * different security posture and not one this task is entitled to change.
   *
   * The three status codes the Dart distinguishes are distinguished here, since
   * *this email is taken* and *something went wrong* send a person to different
   * places. 409 is the one worth getting right — it is the common case, and the
   * unhelpful version of it costs a support ticket.
   */
  async register(name: string, email: string, password: string): Promise<void> {
    const res = await this.fetchImpl(`${this.baseUrl}/register`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      // `user_email` for the same reason as `login` above: the endpoint
      // unmarshals into `user.User`, whose Email carries `json:"user_email"`.
      body: JSON.stringify({ name, user_email: email, password }),
    });
    if (res.ok) return;
    const body = (await this.readJson(res)) as { error?: string };
    if (res.status === 409) {
      throw new ApiError("That email is already registered. Sign in instead.", res.status);
    }
    if (res.status === 406 || res.status === 422) {
      throw new ApiError(this.errorText(body, "Invalid email or password."), res.status);
    }
    throw new ApiError(this.errorText(body, "Registration failed. Please try again."), res.status);
  }

  async login(email: string, password: string): Promise<User> {
    const res = await this.fetchImpl(`${this.baseUrl}/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      // The field is `user_email`, not `email`: /login unmarshals straight into
      // user.User, whose Email carries `json:"user_email"` (jets/user/user.go).
      // Sending `email` unmarshals to an empty string and the server answers
      // "required Email" while the form plainly had one in it.
      body: JSON.stringify({ user_email: email, password }),
    });
    const body = (await this.readJson(res)) as LoginResponse;
    if (!res.ok) {
      throw new ApiError(this.errorText(body, "Sign in failed."), res.status);
    }
    if (!body.token) {
      throw new ApiError("Sign in succeeded but returned no token.", res.status);
    }
    this.setToken(body.token);
    this.user = {
      name: body.name ?? "",
      email: body.user_email ?? email,
      isAdmin: body.is_admin === true,
      capabilities: body.capabilities ?? [],
      jetstoreVersion: body.jetstore_version ?? "",
      jetstoreGitSha: body.jetstore_git_sha ?? "",
      customButtons: parseCustomButtons(body.custom_buttons),
      devMode: body.dev_mode === "true",
      hub: body.hub === true,
      hubSilentAfterMin:
        typeof body.hub_silent_after_min === "number" && body.hub_silent_after_min > 0
          ? body.hub_silent_after_min
          : null,
      gitProfile: {
        gitName: body.gitProfile?.git_name ?? "",
        gitEmail: body.gitProfile?.git_email ?? "",
        gitHandle: body.gitProfile?.git_handle ?? "",
      },
    };
    this.emit();
    return this.user;
  }

  /**
   * Records a git profile the user has just saved.
   *
   * The server writes `jetsapi.users` and answers with no profile, so the copy
   * held here would otherwise stay at what sign-in returned until the next one —
   * which is the Flutter app's bug reproduced rather than its behaviour: that app
   * writes the three fields back on to `JetsRouterDelegate().user` after a 200
   * (`jetsclient/lib/modules/actions/user_delegates.dart`,
   * `gitProfileFormActions`). This is that write, and it notifies for the same
   * reason the shell subscribes at all.
   */
  setGitProfile(profile: GitProfile): void {
    if (this.user === null) return;
    this.user = { ...this.user, gitProfile: { ...profile } };
    this.emit();
  }

  logout(): void {
    this.token = null;
    this.tokenAt = 0;
    this.user = null;
    this.emit();
  }

  /** True when the signed-in user holds a capability. Admin passes everything. */
  can(capability: string): boolean {
    if (!this.user) return false;
    return this.user.isAdmin || this.user.capabilities.includes(capability);
  }

  /**
   * POST to /dataTable, the action multiplexer (see the switch in
   * jets/apiserver/api_tables.go). Returns the decoded body with the refreshed
   * token already consumed and stripped.
   */
  async dataTable<T = Record<string, unknown>>(
    payload: Record<string, unknown>,
  ): Promise<T> {
    return this.post<T>("/dataTable", payload);
  }

  /**
   * POST to /agentic, the agentic supervision endpoint — proposal staging,
   * approval decisions and run transcripts (the switch in
   * jets/apiserver/api_agentic.go). Same envelope shape as /dataTable: an
   * `action` name and its arguments.
   *
   * Added for the agentic layer, whose screens live in `src/proposals/`;
   * this method is the whole of its footprint on the api client.
   */
  async agentic<T = Record<string, unknown>>(
    payload: Record<string, unknown>,
    options: RequestOptions = {},
  ): Promise<T> {
    return this.post<T>("/agentic", payload, options);
  }

  /**
   * POST to one of the endpoints an authored action may name.
   *
   * `dataTable` was the only public poster, and a flow's `post` step names an
   * endpoint: two flows in the corpus use `/registerFileKey` rather than
   * `/dataTable` (`actions/schema.ts`, `EndpointSchema`).
   *
   * **The allowlist stays in the schema and is not repeated here.** The schema narrows
   * the endpoint to two values *in the document type*, so a `.ua.json` naming
   * anything else does not parse and never reaches this method — and the Go
   * validator enforces the same enum at save time. A second list here would be a
   * second place to update and the one more likely to be forgotten, which is the
   * failure mode the Flutter app's migrated-flow list is a standing example of.
   *
   * `agentic` above is the same shape for a fixed path; the two do not merge,
   * because that one names its endpoint and this one is handed one.
   */
  async endpoint<T = Record<string, unknown>>(
    path: string,
    payload: Record<string, unknown>,
    options: RequestOptions = {},
  ): Promise<T> {
    return this.post<T>(path, payload, options);
  }

  /**
   * POST to /docsSession, which sets the cookie the documentation site under
   * `/docs/` requires (jets/apiserver/static_docs.go, `docsSession`). The token
   * lives in memory only, so a new tab has no other way to prove who it is.
   *
   * The server answers 204 with no body, which `post` reads as `{}`; failures
   * throw as every other post does.
   */
  async openDocsSession(): Promise<void> {
    await this.post("/docsSession", {});
  }

  /**
   * POST `{"action": "status"}` to /pipelineHold: whether pipeline starts are
   * held, by whom, since when, and how many start requests wait as `pending`.
   * Any signed-in user may ask. Read by the top bar's indicator
   * (`shell/pipelineHold.tsx`), every 30 seconds, so as a background request.
   */
  async pipelineHoldStatus(options: RequestOptions = {}): Promise<PipelineHoldStatus> {
    return pipelineHoldStatusOf(
      await this.post(PIPELINE_HOLD_ENDPOINT, { action: "status" }, options),
    );
  }

  /**
   * Refresh the token when it is more than `TOKEN_REFRESH_AGE_MS` old, by the
   * server's `refresh_token` action; called on the user's key presses and clicks
   * (`shell/useActivityRefresh.ts`). Does nothing when signed out, when the token
   * is younger, or while a refresh is on its way. Never throws: a dead token
   * signs the shell out as any 401 does, and any other failure is left to the
   * user's next request.
   */
  refreshIfAged(): Promise<void> {
    if (this.token === null) return Promise.resolve();
    if (this.refreshing !== null) return this.refreshing;
    if (Date.now() - this.tokenAt < TOKEN_REFRESH_AGE_MS) return Promise.resolve();
    this.refreshing = this.post("/dataTable", { action: "refresh_token" })
      .then(
        () => undefined,
        () => undefined,
      )
      .finally(() => {
        this.refreshing = null;
      });
    return this.refreshing;
  }

  private setToken(token: string): void {
    this.token = token;
    this.tokenAt = Date.now();
  }

  /**
   * POST `{"action": "set", ...}` to /pipelineHold, and return the status after
   * the change. The server requires the `pipeline_hold` capability and answers
   * 403 without it, which throws `PermissionDeniedError` as every refusal does.
   * `startPending` means something only when `held` is false: the server then
   * starts the pending tasks now rather than at its next periodic check.
   */
  async setPipelineHold(change: PipelineHoldChange): Promise<PipelineHoldStatus> {
    return pipelineHoldStatusOf(
      await this.post(PIPELINE_HOLD_ENDPOINT, {
        action: "set",
        held: change.held,
        reason: change.reason,
        start_pending: change.startPending,
      }),
    );
  }

  private async post<T>(
    path: string,
    payload: Record<string, unknown>,
    options: RequestOptions = {},
  ): Promise<T> {
    if (!this.token) throw new SessionExpiredError();
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
      Authorization: `Bearer ${this.token}`,
    };
    if (options.background === true) headers[BACKGROUND_REQUEST_HEADER] = "true";
    const res = await this.fetchImpl(`${this.baseUrl}${path}`, {
      method: "POST",
      headers,
      body: JSON.stringify(payload),
    });

    if (res.status === 401) {
      this.logout();
      throw new SessionExpiredError();
    }

    const body = await this.readJson(res);
    // Consume the refreshed token before anything else looks at the body, and
    // remove it: the rest of the app has no business holding a credential, and
    // this body is rendered in places a user can read and copy.
    const refreshed = this.takeToken(body);
    if (refreshed) this.setToken(refreshed);

    // Before the generic branch, because a refusal is not a rejection: the session
    // survives it and the caller is meant to be able to tell. `PermissionDeniedError`
    // is an `ApiError`, so a caller that only catches the base class is unaffected.
    if (res.status === 403) {
      throw new PermissionDeniedError(
        this.errorText(body, "You do not have permission to do that."),
      );
    }

    if (!res.ok) {
      throw new ApiError(this.errorText(body, "The server rejected the request."), res.status);
    }
    return body as T;
  }

  private takeToken(body: unknown): string | null {
    if (!body || typeof body !== "object") return null;
    const record = body as Record<string, unknown>;
    const token = record["token"];
    if (typeof token !== "string" || token === "") return null;
    delete record["token"];
    return token;
  }

  private async readJson(res: Response): Promise<unknown> {
    const text = await res.text();
    if (text === "") return {};
    try {
      return JSON.parse(text);
    } catch {
      // The server answers errors as json, but a proxy or a panic can produce
      // html or a bare string; surface it rather than a parse error.
      return { error: nonJsonErrorText(res.status, text) };
    }
  }

  private errorText(body: unknown, fallback: string): string {
    if (body && typeof body === "object") {
      const record = body as Record<string, unknown>;
      for (const key of ["error", "message"]) {
        const v = record[key];
        if (typeof v === "string" && v !== "") return v;
      }
    }
    return fallback;
  }
}
