/**
 * The pipeline hold, in the top bar: a dot left of *Home* that says whether
 * pipelines start, and the dialog that holds or releases them (December 2026).
 *
 * While the hold is on, no pipeline starts: a start request waits as `pending`,
 * and the pending requests start when it is released, at once if the releaser
 * asks for that and at the server's next periodic check otherwise. The server
 * is `/pipelineHold` (`ApiClient.pipelineHoldStatus`, `setPipelineHold`).
 *
 * **The dot is green when pipelines start and amber when they are held**, and
 * it is absent on a deployment with no hold configured (`available` false), so
 * a workstation's top bar is what it was. It is a button, so it is reached by
 * the keyboard, and its accessible name says the state in words: the colour is
 * never the only way to read it.
 *
 * **It reads the status on mount and every 30 seconds.** A read that fails
 * turns the dot grey and says so in its tooltip, and **raises no banner**: a
 * poll that failed every 30 seconds would replace whatever the screen had to
 * say with the same message, twice a minute. A click on the grey dot reads
 * again. A 404 is a server without the endpoint, which is a deployment with no
 * hold, so the dot is hidden rather than grey. A 401 signs the user out, as
 * every call does (`ApiClient`), and the shell unmounts this with the rest.
 *
 * **Who may change it is the server's answer, `can_change`**, and not
 * `ApiClient.can`: the capability is `pipeline_hold`, held by the
 * `designated_admin` role and passed by the admin, and the server is the
 * enforcement point (`capabilities.tsx`). Without it the dialog still opens and
 * shows the state, with its controls disabled and a line saying who can change
 * it, as every gated control is disabled rather than hidden.
 *
 * A failed change is the server's message in the banner, which the shell draws
 * in the open dialog (`notifications.tsx`), and the dialog stays open so the
 * choice is not lost.
 */

import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";

import {
  ApiError,
  SessionExpiredError,
  type ApiClient,
  type PipelineHoldStatus,
} from "../api/client";
import { ModalDialog } from "../userflow/FormDialog";
import { useNotifications } from "./notifications";

/** The capability `set` requires. */
export const PIPELINE_HOLD = "pipeline_hold";

/** How often the dot reads the status, in milliseconds. */
export const PIPELINE_HOLD_POLL_MS = 30_000;

const DIALOG_TITLE = "Pipeline Hold";

/** The answer of a server that has no hold to report. */
const NO_HOLD: PipelineHoldStatus = {
  available: false,
  held: false,
  heldBy: "",
  since: "",
  reason: "",
  pendingCount: 0,
  canChange: false,
};

/** `1 pending task`, `3 pending tasks`, `no pending tasks`. */
export function pendingTasks(count: number): string {
  if (count === 0) return "no pending tasks";
  return count === 1 ? "1 pending task" : `${count} pending tasks`;
}

/** The time the hold was set, in the user's locale; the server's text when it does not parse. */
export function formatSince(since: string): string {
  const at = new Date(since);
  return Number.isNaN(at.getTime()) ? since : at.toLocaleString();
}

/** The state in one sentence, as the dialog opens with it. */
export function holdSentence(status: PipelineHoldStatus): string {
  if (!status.held) {
    const pending = status.pendingCount > 0 ? ` There are ${pendingTasks(status.pendingCount)}.` : "";
    return `Pipeline starts are running normally.${pending}`;
  }
  const since = status.since !== "" ? ` since ${formatSince(status.since)}` : "";
  const by = status.heldBy !== "" ? ` by ${status.heldBy}` : "";
  const reason = status.reason !== "" ? ` Reason: ${status.reason}.` : "";
  const count = status.pendingCount;
  const pending =
    count === 0
      ? " No task is waiting for it."
      : count === 1
        ? " 1 pending task is waiting for it."
        : ` ${count} pending tasks are waiting for it.`;
  return `Pipeline starts are on hold${since}${by}.${reason}${pending}`;
}

/** The dot's accessible name and its tooltip. */
function dotLabel(status: PipelineHoldStatus | null, failure: string | null): { name: string; title: string } {
  if (failure !== null || status === null) {
    const name = "Pipeline starts: status could not be read";
    return { name, title: `${name} (${failure ?? "no answer"}). Click to try again.` };
  }
  if (!status.held) {
    const name = "Pipeline starts: running normally";
    return { name, title: status.pendingCount > 0 ? `${name}\n${pendingTasks(status.pendingCount)}` : name };
  }
  const name = "Pipeline starts: on hold";
  const lines = [name];
  if (status.heldBy !== "" || status.since !== "") {
    lines.push(
      [status.heldBy !== "" ? `Set by ${status.heldBy}` : "Set", status.since !== "" ? `since ${formatSince(status.since)}` : ""]
        .filter((part) => part !== "")
        .join(" "),
    );
  }
  if (status.reason !== "") lines.push(`Reason: ${status.reason}`);
  lines.push(pendingTasks(status.pendingCount));
  return { name, title: lines.join("\n") };
}

/** The top bar's dot, and the dialog it opens. */
export function PipelineHoldIndicator({ api }: { api: ApiClient }): ReactNode {
  const [status, setStatus] = useState<PipelineHoldStatus | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  // Each read takes a number, and only the latest may write: a slow poll that
  // returns after a change must not put the state from before it back.
  const latest = useRef(0);
  const live = useRef(true);

  const read = useCallback(async () => {
    const mine = ++latest.current;
    try {
      // A background request: a poll on every screen must not keep an idle
      // session alive (`api/client.ts`).
      const answer = await api.pipelineHoldStatus({ background: true });
      if (!live.current || mine !== latest.current) return;
      setStatus(answer);
      setFailure(null);
    } catch (cause) {
      if (!live.current || mine !== latest.current) return;
      // The shell is already on its way to the sign-in screen.
      if (cause instanceof SessionExpiredError) return;
      if (cause instanceof ApiError && cause.status === 404) {
        setStatus(NO_HOLD);
        setFailure(null);
        return;
      }
      // Deliberately not the banner. See the module header.
      setFailure(cause instanceof Error ? cause.message : String(cause));
    }
  }, [api]);

  useEffect(() => {
    live.current = true;
    void read();
    const timer = setInterval(() => void read(), PIPELINE_HOLD_POLL_MS);
    return () => {
      live.current = false;
      clearInterval(timer);
    };
  }, [read]);

  const applied = useCallback((answer: PipelineHoldStatus) => {
    ++latest.current;
    setStatus(answer);
    setFailure(null);
    setOpen(false);
  }, []);

  // Nothing until the first answer, so a deployment with no hold never shows
  // a dot, not even for the length of a request.
  if (status === null && failure === null) return null;
  if (status !== null && !status.available) return null;

  const state = failure !== null || status === null ? "unknown" : status.held ? "held" : "running";
  const { name, title } = dotLabel(status, failure);
  return (
    <>
      <button
        type="button"
        className="pipeline-hold"
        data-state={state}
        aria-label={name}
        title={title}
        aria-haspopup={state === "unknown" ? undefined : "dialog"}
        onClick={() => {
          if (state === "unknown") void read();
          else setOpen(true);
        }}
      >
        <span className="pipeline-hold__dot" aria-hidden="true" />
      </button>
      {open && status !== null && (
        <PipelineHoldDialog api={api} status={status} onClose={() => setOpen(false)} onApplied={applied} />
      )}
    </>
  );
}

export interface PipelineHoldDialogProps {
  api: ApiClient;
  /** The status the dialog describes; the dot's latest read. */
  status: PipelineHoldStatus;
  onClose(): void;
  /** Called with the server's status after a change it accepted. */
  onApplied(status: PipelineHoldStatus): void;
}

/**
 * Holds or releases pipeline starts.
 *
 * The toggle starts at the current state, and *Apply* is enabled only once it
 * differs. Turning the hold on offers a reason; turning it off offers *Start
 * pending tasks now*, checked, because a release is usually meant to let the
 * waiting work go. No backdrop dismissal: a stray click would lose a typed
 * reason, as a form dialog's would.
 */
export function PipelineHoldDialog({ api, status, onClose, onApplied }: PipelineHoldDialogProps): ReactNode {
  const { setError, setStatus } = useNotifications();
  const [held, setHeld] = useState(status.held);
  const [startPending, setStartPending] = useState(true);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const reasonId = useId();
  const hintId = useId();
  const deniedId = useId();

  const turningOn = held && !status.held;
  const turningOff = !held && status.held;
  const locked = !status.canChange;
  // The wording `permissionFor` gives every control a capability disables.
  const lockedTitle = locked ? { title: `Requires the ${PIPELINE_HOLD} capability` } : {};
  const describedByDenied = locked ? { "aria-describedby": deniedId } : {};

  const apply = async () => {
    setError(null);
    setBusy(true);
    try {
      const answer = await api.setPipelineHold({
        held,
        reason: turningOn ? reason.trim() : "",
        startPending: turningOff && startPending,
      });
      setStatus(
        answer.held
          ? "Pipeline starts are on hold"
          : turningOff && startPending
            ? "The pipeline hold is released, and the pending tasks are starting"
            : "The pipeline hold is released; pending tasks start at the server's next check",
      );
      onApplied(answer);
    } catch (cause) {
      // The server's reason, over the dialog, which stays open.
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  return (
    <ModalDialog label={DIALOG_TITLE} onDismiss={onClose}>
      <h2 className="uf-form__title">{DIALOG_TITLE}</h2>
      <p className="pipeline-hold__state">{holdSentence(status)}</p>

      <label className="pipeline-hold__check" {...lockedTitle}>
        <input
          type="checkbox"
          checked={held}
          disabled={locked || busy}
          onChange={(event) => setHeld(event.target.checked)}
          {...describedByDenied}
        />
        Hold pipeline starts
      </label>

      {turningOff && (
        <>
          <label className="pipeline-hold__check pipeline-hold__check--nested" {...lockedTitle}>
            <input
              type="checkbox"
              checked={startPending}
              disabled={locked || busy}
              aria-describedby={hintId}
              onChange={(event) => setStartPending(event.target.checked)}
            />
            Start pending tasks now
          </label>
          <p id={hintId} className="pipeline-hold__hint">
            Unchecked, the pending tasks start at the server&apos;s next periodic check.
          </p>
        </>
      )}

      {turningOn && (
        <div className="field">
          <label htmlFor={reasonId}>Reason (optional)</label>
          <input
            id={reasonId}
            type="text"
            value={reason}
            disabled={locked || busy}
            maxLength={200}
            onChange={(event) => setReason(event.target.value)}
          />
        </div>
      )}

      {locked && (
        <p id={deniedId} className="pipeline-hold__denied">
          Only the designated_admin role can change the pipeline hold: it requires the {PIPELINE_HOLD} capability.
        </p>
      )}

      <div className="uf-form__actions">
        <button
          type="button"
          className="btn btn-primary"
          disabled={locked || busy || held === status.held}
          onClick={() => void apply()}
          {...lockedTitle}
        >
          Apply
        </button>
        <button type="button" className="btn" onClick={onClose}>
          Cancel
        </button>
      </div>
    </ModalDialog>
  );
}
