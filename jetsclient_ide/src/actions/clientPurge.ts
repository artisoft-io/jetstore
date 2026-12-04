/**
 * The Clients & Vendors screen's *Purge Client* and *Purge Organization*: the
 * escapes that list what purging the selected client, or the selected org of
 * it, deletes. Added 2026-12-04, when *Purge Client* replaced *Delete Client*,
 * which deleted the `client_registry` row alone and left the client's orgs,
 * configuration and data behind; *Purge Organization* replaced *Delete
 * Organization*, which did the same to the `client_org_registry` row, the same
 * day. Both purges drop the staging tables of the source configurations they
 * delete.
 *
 * *Purge Organization* is `purgeOrgAction`, the same three steps over
 * `previewOrgPurge`, `preview_org_purge` and `purge_org`, with `org` beside
 * `client` in every request and its own two keys. An org named `""` is an org.
 * The source configuration screen's *Purge* (`deleteSourceConfig` in
 * `sourceConfigUF.ua.json`, which kept its name) is the same again over
 * `previewSourceConfigPurge`, naming the selected row by its key.
 *
 * *Purge Client* is the action `purgeClientAction` in
 * `clientRegistryUF.ua.json`: this escape, then `confirm`, then `post
 * purge_client`. It is `sessionDeletion.ts`' arrangement, for the same reason:
 * **a `post` step keeps the status and drops the body**, and the preview's body
 * is what the user must see before answering. So this writes the preview into
 * form state and the document's `confirm` shows it by `detailFromKey`.
 *
 * ## What the confirmation is checked against
 *
 * The preview's session ids are written to `client_purge_expected`, and the
 * `post` sends them back as `expected`. The server recomputes the client's
 * sessions and answers 409 when they differ (a file loaded or a run started
 * since the preview), so what is purged is what was confirmed or nothing.
 *
 * ## Blockers stop it here
 *
 * The server also lists what would make it refuse: a pending or submitted run
 * of the client's, a session of another client reading one of this client's,
 * or another client's pipeline reading one of this client's process inputs.
 * When there is one, the escape stops the action with the list rather than
 * asking a question whose only answer the server would refuse.
 *
 * ## The server's shapes, in one place
 *
 * `purgeRequest` and `planOf` below are the only code that knows
 * `preview_client_purge`' request and response (`jets/datatable`,
 * `client_purge.go`), and `purgeClientAction` the only document that knows
 * `purge_client`'s:
 *
 *  - the preview takes one `data` row, `{client}`, and answers `{rows:
 *    [plan]}`, one row: `{client, sessions: [Dependent...], tables: [{table,
 *    rows}...], staging_tables: [dropped...], blockers: [...], script}`; 404 when the
 *    client has nothing to purge, 403 without `client_config`; without
 *    `delete_session`, sessions to delete are one of the blockers;
 *  - `purge_client` takes one `data` row, `{client, expected: [ids]}`, and
 *    answers `{queued, sessions, deleted, dropped, script}`, or 409;
 *  - `preview_org_purge` and `purge_org` are the same with `org` beside
 *    `client`, and the plan carries `org`;
 *  - `preview_source_config_purge` and `purge_source_config` take `key`, the
 *    source configuration's, in place of `client`, and the plan carries `org`
 *    and `object_type`.
 */

import type { FormState } from "../datatable/formState";
import type { EndpointRequest, EscapeContext, EscapeHost } from "./escapes";
import { previewLine, previewRowOf, type PreviewRow } from "./sessionDeletion";

/** The form-state key the client table binds the selected client to. */
export const CLIENT_KEY = "client";
/** The form-state key the org table binds the selected org to. */
export const ORG_KEY = "org";
/** The session ids the preview listed, which `purge_client` sends back as `expected`. */
export const EXPECTED_KEY = "client_purge_expected";
/** The preview as text, which `confirm` shows. */
export const PREVIEW_KEY = "client_purge_preview";
/** `EXPECTED_KEY` and `PREVIEW_KEY` of *Purge Organization*. */
export const ORG_EXPECTED_KEY = "org_purge_expected";
export const ORG_PREVIEW_KEY = "org_purge_preview";
/** The form-state key the source configuration table binds the selected row's `source_config.key` to. */
export const SOURCE_KEY = "key";
/** `EXPECTED_KEY` and `PREVIEW_KEY` of the source configuration's *Purge*. */
export const SC_EXPECTED_KEY = "sc_purge_expected";
export const SC_PREVIEW_KEY = "sc_purge_preview";
/** How many sessions the confirmation lists by name; the rest are counted. */
export const LISTED_SESSIONS = 25;

/** One table of the purge's configuration rows. */
export interface PlanTable {
  table: string;
  rows: number;
}

/** What purging a client or an org does, as the preview answers it. */
export interface PurgePlan {
  client: string;
  /** The org purged; null for a client's purge. */
  org: string | null;
  /** The object type of the source configuration purged; null otherwise. */
  objectType: string | null;
  sessions: PreviewRow[];
  tables: PlanTable[];
  stagingTables: string[];
  blockers: string[];
  script: string;
}

/** The selected value of key, or null when none is. `""` is a value: an org may be named so. */
function selected(formState: FormState, group: number, key: string): string | null {
  const value = formState.getValue(group, key);
  const first = Array.isArray(value) ? value[0] : value;
  return typeof first === "string" ? first : null;
}

/**
 * The preview request: one data row naming the client, and the org for an
 * org's purge.
 */
export function purgeRequest(client: string, org: string | null = null): EndpointRequest {
  return org === null
    ? { endpoint: "/dataTable", body: { action: "preview_client_purge", data: [{ client }] } }
    : { endpoint: "/dataTable", body: { action: "preview_org_purge", data: [{ client, org }] } };
}

/** The source configuration's preview request: one data row naming its key. */
export function sourcePurgeRequest(key: string): EndpointRequest {
  return { endpoint: "/dataTable", body: { action: "preview_source_config_purge", data: [{ key }] } };
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === "string" && v !== "") : [];
}

/**
 * The plan, from the preview's one row, read by its snake_case names. Null when
 * the row is not an object or names no client.
 */
export function planOf(raw: unknown): PurgePlan | null {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return null;
  const row = raw as Record<string, unknown>;
  const client = typeof row["client"] === "string" ? row["client"] : "";
  if (client === "") return null;
  const sessions = (Array.isArray(row["sessions"]) ? row["sessions"] : [])
    .map(previewRowOf)
    .filter((r): r is PreviewRow => r !== null);
  const tables = (Array.isArray(row["tables"]) ? row["tables"] : []).flatMap((t): PlanTable[] => {
    if (t === null || typeof t !== "object") return [];
    const { table, rows } = t as Record<string, unknown>;
    return typeof table === "string" ? [{ table, rows: typeof rows === "number" ? rows : Number(rows) || 0 }] : [];
  });
  return {
    client,
    org: typeof row["org"] === "string" ? row["org"] : null,
    objectType: typeof row["object_type"] === "string" ? row["object_type"] : null,
    sessions,
    tables,
    stagingTables: strings(row["staging_tables"]),
    blockers: strings(row["blockers"]),
    script: typeof row["script"] === "string" ? row["script"] : "",
  };
}

/**
 * The confirmation's detail: the sessions, by name up to `LISTED_SESSIONS`;
 * the configuration rows by table, the empty ones left out; what is kept.
 */
export function planText(plan: PurgePlan): string {
  const lines: string[] = [];
  const n = plan.sessions.length;
  if (n === 0) {
    lines.push("No session.");
  } else {
    lines.push(`${n} session${n === 1 ? "" : "s"}, deleted from the database:`);
    lines.push(...plan.sessions.slice(0, LISTED_SESSIONS).map(previewLine));
    if (n > LISTED_SESSIONS) lines.push(`... and ${n - LISTED_SESSIONS} more`);
  }
  const tables = plan.tables.filter((t) => t.rows > 0);
  lines.push("");
  lines.push(tables.length === 0 ? "No configuration row." : "Configuration rows deleted:");
  lines.push(...tables.map((t) => `${t.table}: ${t.rows}`));
  if (plan.stagingTables.length > 0) {
    lines.push("");
    lines.push(`Staging tables dropped: ${plan.stagingTables.join(", ")}`);
  }
  lines.push("");
  lines.push(plan.org === null ? "Kept: the files on S3." : "Kept: the files on S3, and the client's rule configurations.");
  if (plan.script !== "") {
    const whose = plan.objectType !== null ? "file configuration's" : "org's";
    lines.push(
      plan.org === null
        ? `Delete ${plan.script} from the workspace, if it is there, or a reset will load the client again.`
        : `Remove the ${whose} rows from ${plan.script} in the workspace, if it is there, or a reset will load them again.`,
    );
  }
  return lines.join("\n");
}

/**
 * Lists what purging the selected client deletes. The action escape of *Purge
 * Client*.
 *
 * Writes `client_purge_expected` and `client_purge_preview`, or stops the action
 * with a message: no client selected, a preview the server refused, a plan the
 * escape cannot read, or a plan with blockers. **Both keys are cleared first**,
 * so a refused preview can never leave the previous one for `confirm` to show.
 */
export async function previewClientPurge(context: EscapeContext, host: EscapeHost): Promise<string | null> {
  const { formState, group } = context;
  formState.setValue(group, EXPECTED_KEY, null);
  formState.setValue(group, PREVIEW_KEY, null);
  const client = selected(formState, group, CLIENT_KEY) ?? "";
  if (client === "") return "Select the client to purge first";
  return preview(context, host, purgeRequest(client), client, EXPECTED_KEY, PREVIEW_KEY);
}

/**
 * Lists what purging the selected org of the selected client deletes. The
 * action escape of *Purge Organization*, as `previewClientPurge` is of *Purge
 * Client*, over `org_purge_expected` and `org_purge_preview`.
 */
export async function previewOrgPurge(context: EscapeContext, host: EscapeHost): Promise<string | null> {
  const { formState, group } = context;
  formState.setValue(group, ORG_EXPECTED_KEY, null);
  formState.setValue(group, ORG_PREVIEW_KEY, null);
  const client = selected(formState, group, CLIENT_KEY) ?? "";
  const org = selected(formState, group, ORG_KEY);
  if (client === "" || org === null) return "Select the organization to purge first";
  const name = org === "" ? `the unnamed org of ${client}` : `org ${org} of ${client}`;
  return preview(context, host, purgeRequest(client, org), name, ORG_EXPECTED_KEY, ORG_PREVIEW_KEY);
}

/**
 * Lists what purging the selected source configuration deletes. The action
 * escape of the source configuration screen's *Purge* (2026-12-04), which
 * replaced its *Delete*, over `sc_purge_expected` and `sc_purge_preview`. The
 * selection is read by its `source_config.key`; the server reads the rest.
 */
export async function previewSourceConfigPurge(context: EscapeContext, host: EscapeHost): Promise<string | null> {
  const { formState, group } = context;
  formState.setValue(group, SC_EXPECTED_KEY, null);
  formState.setValue(group, SC_PREVIEW_KEY, null);
  const value = formState.getValue(group, SOURCE_KEY);
  const first = Array.isArray(value) ? value[0] : value;
  const key = typeof first === "number" ? String(first) : typeof first === "string" ? first : "";
  if (key === "") return "Select the file configuration to purge first";
  const tableName = selected(formState, group, "table_name");
  const name = tableName !== null && tableName !== "" ? `file configuration ${tableName}` : "the file configuration";
  return preview(context, host, sourcePurgeRequest(key), name, SC_EXPECTED_KEY, SC_PREVIEW_KEY);
}

async function preview(
  context: EscapeContext,
  host: EscapeHost,
  request: EndpointRequest,
  name: string,
  expectedKey: string,
  previewKey: string,
): Promise<string | null> {
  const { formState, group } = context;
  host.setBusy(true);
  let raw: unknown[] | null;
  const refused = { message: "" };
  try {
    raw = await host.read(request, (message) => {
      refused.message = message;
    });
  } finally {
    host.setBusy(false);
  }
  if (raw === null) {
    return refused.message !== ""
      ? `Could not list what purging ${name} deletes: ${refused.message}`
      : `Could not list what purging ${name} deletes: the server refused the preview. You need client_config.`;
  }
  const plan = raw.length === 1 ? planOf(raw[0]) : null;
  if (plan === null) return `Could not read what purging ${name} deletes`;
  if (plan.blockers.length > 0) {
    return [`${name} cannot be purged now:`, ...plan.blockers].join("\n");
  }

  formState.setValue(group, expectedKey, plan.sessions.map((s) => s.sessionId));
  formState.setValue(group, previewKey, planText(plan));
  return null;
}
