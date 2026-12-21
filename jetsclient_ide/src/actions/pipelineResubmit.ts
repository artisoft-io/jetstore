/**
 * Pipeline Status's *Resubmit*, and the notification it shows when a run was
 * copied with another pipeline configuration. Added 2026-12-20.
 *
 * ## Why an escape
 *
 * Until 2026-12-20 the action was a `set` and a `post resubmit_pipeline`, and
 * the screen said nothing of the answer. Since the same day the server copies a
 * run whose pipeline configuration no longer exists with the one that replaced
 * it, and lists each such run in the answer's `remapped`
 * (`ResubmitPipeline`, `jets/datatable`). **A `post` step keeps the status and
 * drops the body** (`interpret.ts`, the `post` arm), so the reason is *Resubmit
 * as Pending*'s (`sessionResubmit.ts`), whose reading of `remapped` and wording
 * of each remap this reuses.
 *
 * **With `remapped` empty it does what the `post` step did and shows nothing**:
 * the same request (the document's `set` unpacks `session_id`, and the row is
 * the whole group, as `wholeState` sends it), the server's text on a refusal,
 * and a refresh of the tables on screen.
 */

import type { EscapeContext, EscapeHost } from "./escapes";
import { remappedRunsOf, remapSentence, type RemappedRun } from "./sessionResubmit";

/** The notification for runs copied with the configuration that replaced their own. */
export function pipelineResubmitWarning(sessionId: string, remapped: RemappedRun[]): string {
  const resubmitted = sessionId === "" ? "Resubmitted" : `Resubmitted as session ${sessionId}`;
  return `${resubmitted}. ${remapSentence(remapped)}.`;
}

const fieldOf = (body: unknown, key: string): unknown =>
  body !== null && typeof body === "object" && !Array.isArray(body)
    ? (body as Record<string, unknown>)[key]
    : undefined;

/**
 * Posts `resubmit_pipeline` for the selected run and, when the server copied a
 * run with another pipeline configuration, says so in the `warn` tone where the
 * host has one. The action escape, after the document's `set`.
 */
export async function resubmitPipeline(context: EscapeContext, host: EscapeHost): Promise<string | null> {
  const row: Record<string, unknown> = { ...context.formState.snapshot(context.group) };
  const result = await host.post({
    endpoint: "/dataTable",
    body: { action: "resubmit_pipeline", data: [row] },
  });
  if (result.statusCode !== 200) {
    const message = result.error ?? "Something went wrong. Please try again.";
    host.notify("error", message);
    return message;
  }
  // As the `post` step did: the tables on screen re-read after a write.
  context.formState.requestRefresh();
  const remapped = remappedRunsOf(fieldOf(result.body, "remapped"));
  if (remapped.length === 0) return null;
  const sessionId = fieldOf(result.body, "session_id");
  const message = pipelineResubmitWarning(typeof sessionId === "string" ? sessionId : "", remapped);
  if (host.warn !== undefined) host.warn(message);
  else host.notify("info", message);
  return null;
}
