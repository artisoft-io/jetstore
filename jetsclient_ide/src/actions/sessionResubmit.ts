/**
 * The Session Registry tab's *Resubmit as Pending*, and the notification that
 * says what it did. Added 2026-12-20.
 *
 * ## Why an escape
 *
 * Until 2026-12-20 the action was `confirm`, `post resubmit_sessions_as_pending`
 * and a fixed `notify`, which said the runs wait on Pipelines Status whatever the
 * server did. **A `post` step keeps the status and drops the body**
 * (`interpret.ts`, the `post` arm), and the body is what the user needs here:
 * how many sessions were resubmitted, which had no run or were already
 * pending, and which runs were copied with the pipeline configuration that
 * replaced their own (`ResubmitSessionsAsPending`, `jets/datatable`).
 *
 * **An escape rather than an interpreter feature, because it is the smaller of
 * the two and needs no change to the action schema.** A `post` that stored its
 * answer in form state would be a new member of the `post` step, emitted into
 * `action.schema.json` and the server's copy of it, and the answer would still
 * need a body to turn its lists into a sentence, since no value form reads a
 * list of objects. So the `post` and the `notify` are this one body, and the
 * question stays the document's `confirm`. The answer reaches it through
 * `EndpointResult.body`, which a host fills when it can (Home's does).
 *
 * ## The selection
 *
 * The `post` step said `refresh: false`, so the sessions stayed selected, ready
 * for *Delete* (2026-11-12). An escape posts nothing a screen can see, so
 * `KEEPS_SELECTION` names this one for Home's `keepsSelection`.
 */

import type { EscapeContext, EscapeHost } from "./escapes";
import { selectedSessions } from "./sessionDeletion";

/** The action escapes whose writes change no row on screen: Home keeps the selection. */
export const KEEPS_SELECTION: ReadonlySet<string> = new Set(["resubmitSessionsAsPending"]);

/** One run copied with the configuration that replaced its own (`RemappedRun`). */
export interface RemappedRun {
  sessionId: string;
  newSessionId: string;
  run: number;
  from: number;
  to: number;
}

/** The server's answer to `resubmit_sessions_as_pending`. */
export interface ResubmitAnswer {
  resubmitted: number;
  sessions: string[];
  noRun: string[];
  alreadyPending: string[];
  remapped: RemappedRun[];
}

const listOf = (value: unknown): string[] =>
  Array.isArray(value) ? value.map((v) => (typeof v === "string" ? v : String(v))) : [];
const numberOf = (value: unknown): number => (typeof value === "number" ? value : Number(value ?? 0) || 0);

/** Reads the answer; null when it is not one. */
export function resubmitAnswerOf(raw: unknown): ResubmitAnswer | null {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return null;
  const body = raw as Record<string, unknown>;
  if (body["resubmitted"] === undefined) return null;
  return {
    resubmitted: numberOf(body["resubmitted"]),
    sessions: listOf(body["sessions"]),
    noRun: listOf(body["no_run"]),
    alreadyPending: listOf(body["already_pending"]),
    remapped: remappedRunsOf(body["remapped"]),
  };
}

/**
 * Reads an answer's `remapped` list; empty when it is absent or not a list.
 * Both resubmissions answer one (`ResubmitSessionsAsPending`, `ResubmitPipeline`).
 */
export function remappedRunsOf(raw: unknown): RemappedRun[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((r): r is Record<string, unknown> => r !== null && typeof r === "object" && !Array.isArray(r))
    .map((r) => ({
      sessionId: String(r["session_id"] ?? ""),
      newSessionId: String(r["new_session_id"] ?? ""),
      run: numberOf(r["run"]),
      from: numberOf(r["pipeline_config_key"]),
      to: numberOf(r["replaced_by"]),
    }));
}

const sessions = (n: number): string => `${n} session${n === 1 ? "" : "s"}`;

/** The remaps, as `run N: pipeline A → B`. */
export function remapLines(remapped: RemappedRun[]): string[] {
  return remapped.map((r) => `run ${r.run}: pipeline ${r.from} → ${r.to}`);
}

/** The sentence naming each remap, without its full stop; empty for none. */
export function remapSentence(remapped: RemappedRun[]): string {
  const n = remapped.length;
  if (n === 0) return "";
  return `${n} run${n === 1 ? "" : "s"} copied with the pipeline configuration that replaced ${n === 1 ? "its own" : "their own"}: ${remapLines(remapped).join(", ")}`;
}

/**
 * The notification: what was resubmitted, then what was skipped and why, then
 * each run copied with another pipeline configuration. The counts name their
 * sessions, since a user reads them against the selection.
 */
export function resubmitSummary(answer: ResubmitAnswer): string {
  const parts: string[] = [
    answer.resubmitted > 0
      ? `Resubmitted as pending: ${sessions(answer.resubmitted)}, whose runs wait on Pipelines Status until Check Pending starts them`
      : "Nothing was resubmitted as pending",
  ];
  if (answer.noRun.length > 0) {
    parts.push(`${sessions(answer.noRun.length)} with no run, skipped (${answer.noRun.join(", ")})`);
  }
  if (answer.alreadyPending.length > 0) {
    parts.push(`${sessions(answer.alreadyPending.length)} already pending, skipped (${answer.alreadyPending.join(", ")})`);
  }
  if (answer.remapped.length > 0) parts.push(remapSentence(answer.remapped));
  return parts.join(". ") + ".";
}

/** Shown when the host does not pass the answer on: what the fixed text said. */
export const RESUBMITTED_WITHOUT_ANSWER =
  "Resubmitted as pending: the runs wait on Pipelines Status until Check Pending starts them";

/**
 * Posts `resubmit_sessions_as_pending` for the selected sessions and says what
 * the server did. The action escape, after the document's `confirm`.
 *
 * The request is the one the `post` step sent: one data row,
 * `{session_id: [ids]}`. A refusal stops the action with the server's text,
 * as a `post` step does. A remap is shown in the `warn` tone where the host has
 * one, because the copy runs another configuration than the run it copies.
 */
export async function resubmitSessionsAsPending(
  context: EscapeContext,
  host: EscapeHost,
): Promise<string | null> {
  const ids = selectedSessions(context.formState, context.group);
  if (ids.length === 0) return "Select the sessions to resubmit first";
  host.setBusy(true);
  let result;
  try {
    result = await host.post({
      endpoint: "/dataTable",
      body: { action: "resubmit_sessions_as_pending", data: [{ session_id: ids }] },
    });
  } finally {
    host.setBusy(false);
  }
  if (result.statusCode !== 200) {
    const message = result.error ?? "Something went wrong. Please try again.";
    host.notify("error", message);
    return message;
  }
  const answer = resubmitAnswerOf(result.body);
  if (answer === null) {
    host.notify("info", RESUBMITTED_WITHOUT_ANSWER);
    return null;
  }
  const summary = resubmitSummary(answer);
  if (answer.remapped.length > 0 && host.warn !== undefined) host.warn(summary);
  else host.notify("info", summary);
  return null;
}
