/**
 * The hub's requests screen: what it sends to `/hubRequest`
 * (`jets/apiserver/api_hub_request.go`) and the model it reads back.
 *
 * **This directory is the requests screen's**, on the terms `src/fleet/` holds:
 * self-contained, its own stylesheet, and nothing of the application's touched
 * but one nav entry, one route in `App.tsx`, one help topic and one title.
 *
 * A request asks a direct spoke to run one of its runbooks
 * (`jets/hub/control`). The spoke decides: it starts only a runbook on its
 * workspace's `hub/allowed_requests.json`, and a person there releases the
 * result, which carries each step's counts and checks, and its rows only when
 * that person chose to send them. Counts arrive as text and may read `1-10`;
 * they are shown as they arrived.
 */

import type { ApiClient } from "../api/client";

/** The capability the screen needs (`jets/jets_init_db.sql`). */
export const HUB_REQUEST = "hub_request";

export const HUB_REQUEST_ENDPOINT = "/hubRequest";

/** How many of the most recent requests the screen reads. */
export const REQUEST_LIMIT = 100;

export interface Spoke {
  stack_id: string;
  group?: string;
}

export interface Ack {
  outcome: string;
  refusal_class?: string | null;
  run_key?: number | null;
  acked_at?: string | null;
}

/** One step of a released result (`contract.ResultStep`). */
export interface ResultStep {
  step_id: string;
  iteration?: number;
  type: string;
  status: string;
  row_count?: string | number | null;
  assert_outcome?: string | null;
  rows?: Record<string, unknown>[] | null;
}

export interface Result {
  status: string;
  started_at?: string | null;
  finished_at?: string | null;
  released_at?: string | null;
  released_by_role?: string | null;
  steps?: ResultStep[] | null;
}

export interface HubRequest {
  request_id: string;
  stack_id: string;
  request_kind: string;
  runbook?: string | null;
  parameters?: Record<string, unknown> | null;
  requested_by: string;
  requested_at: string;
  status: string;
  ack?: Ack | null;
  result?: Result | null;
}

/** A runbook's name, as the hub's Propose checks it. */
export const RUNBOOK_NAME = /^[a-z][a-z0-9_]{0,62}$/;

/**
 * The parameters typed in the form, as JSON: an object of scalars, or empty.
 * Returns the object, or an error message.
 */
export function parseParameters(text: string): Record<string, unknown> | string {
  if (text.trim() === "") return {};
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return "The parameters are not JSON.";
  }
  if (v === null || typeof v !== "object" || Array.isArray(v)) return "The parameters are a JSON object.";
  for (const [k, x] of Object.entries(v as Record<string, unknown>)) {
    if (x !== null && typeof x === "object") return `Parameter ${k} is not a single value.`;
  }
  return v as Record<string, unknown>;
}

/** The ack as one line: accepted with its run, or refused with its class. */
export function ackText(ack: Ack | null | undefined): string {
  if (!ack) return "none yet";
  if (ack.outcome === "accepted") return ack.run_key != null ? `accepted, run ${ack.run_key}` : "accepted";
  return ack.refusal_class ? `${ack.outcome}: ${ack.refusal_class}` : ack.outcome;
}

/** A count as it arrived: a number, or the suppressed `1-10`. */
export function countText(c: string | number | null | undefined): string {
  return c === null || c === undefined ? "" : String(c);
}

export class HubRequestsApi {
  constructor(private readonly api: ApiClient) {}

  private call<T>(payload: Record<string, unknown>): Promise<T> {
    return this.api.endpoint<T>(HUB_REQUEST_ENDPOINT, payload);
  }

  async listSpokes(): Promise<Spoke[]> {
    const body = await this.call<{ spokes?: Spoke[] | null }>({ action: "list_spokes" });
    return body.spokes ?? [];
  }

  async listRequests(limit = REQUEST_LIMIT): Promise<HubRequest[]> {
    const body = await this.call<{ requests?: HubRequest[] | null }>({ action: "list_requests", limit });
    return body.requests ?? [];
  }

  async propose(stackID: string, runbook: string, parameters: Record<string, unknown>): Promise<string> {
    const body = await this.call<{ request_id?: string }>({
      action: "propose",
      stack_id: stackID,
      runbook,
      parameters,
    });
    return body.request_id ?? "";
  }
}
