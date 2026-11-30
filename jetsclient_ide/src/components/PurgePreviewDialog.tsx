/**
 * The Session Registry tab's *Preview Purge* dialog (2026-11-30): runs the
 * scheduled purge's dry run on the server, with a spinner while it runs, then
 * shows the settings it ran with and the lines it would log, or the server's
 * refusal. What the request and its answer mean is `actions/purgePreview.ts`.
 *
 * Built on `ModalDialog`, as `TextDialog` is, and dismissable by its backdrop:
 * nothing is typed here.
 *
 * **One request per open, StrictMode included.** A development build runs an
 * effect twice, and a second `preview_purge` while the first runs is a 409; the
 * ref keeps it to one.
 */

import { useEffect, useRef, useState, type ReactNode } from "react";

import { ApiError, type ApiClient } from "../api/client";
import {
  PURGE_PREVIEW_REQUEST,
  purgePreviewOf,
  purgePreviewRefusal,
  purgePreviewSettings,
  type PurgePreview,
} from "../actions/purgePreview";
import { ModalDialog } from "../userflow/FormDialog";

export interface PurgePreviewDialogProps {
  api: ApiClient;
  onClose(): void;
}

type State =
  | { kind: "running" }
  | { kind: "done"; preview: PurgePreview }
  | { kind: "refused"; message: string };

const TITLE = "Purge Preview";

export function PurgePreviewDialog({ api, onClose }: PurgePreviewDialogProps): ReactNode {
  const [state, setState] = useState<State>({ kind: "running" });
  const started = useRef(false);

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    void (async () => {
      try {
        const preview = purgePreviewOf(await api.dataTable({ ...PURGE_PREVIEW_REQUEST }));
        setState(
          preview === null
            ? { kind: "refused", message: "The preview failed: the server's answer holds no report" }
            : { kind: "done", preview },
        );
      } catch (error) {
        setState({
          kind: "refused",
          message:
            error instanceof ApiError
              ? purgePreviewRefusal(error.status, error.message)
              : purgePreviewRefusal(0, error instanceof Error ? error.message : String(error)),
        });
      }
    })();
  }, [api]);

  return (
    <ModalDialog label={TITLE} onDismiss={onClose} dismissOnBackdrop size="wide">
      <h2 className="uf-form__title">{TITLE}</h2>
      {state.kind === "running" && (
        <p className="purge-preview__running" role="status" aria-busy="true">
          <span className="purge-preview__spinner" aria-hidden="true" />
          Running the purge&apos;s dry run. Nothing is deleted.
        </p>
      )}
      {state.kind === "refused" && (
        <p className="banner banner-error" role="alert">
          {state.message}
        </p>
      )}
      {state.kind === "done" && (
        <>
          <p className="purge-preview__notice">
            <strong>A preview: nothing was deleted.</strong> These are the lines the scheduled purge&apos;s dry run
            would log now, with the settings below.
          </p>
          <ul className="purge-preview__settings" aria-label="Purge settings">
            {purgePreviewSettings(state.preview).map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
          <pre className="purge-preview__lines" aria-label="Purge preview report" tabIndex={0}>
            {state.preview.lines.join("\n")}
          </pre>
        </>
      )}
      <div className="uf-form__actions">
        <button type="button" className="btn btn-primary" onClick={onClose}>
          Close
        </button>
      </div>
    </ModalDialog>
  );
}
