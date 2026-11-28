/**
 * A run's execution details, process errors or execution stats, in a pop-up over
 * the screen that drew the run. Added 2026-11-28.
 *
 * ## Why a pop-up rather than the screen
 *
 * *View Execution Details*, *View Process Errors* and *View Execution Stats* on
 * `pipelineExecStatusTable` are `showScreen` buttons, and until this change each
 * one navigated to its screen. Coming back meant the browser's *Back*, and *Back*
 * re-mounts Home: the selected run, and the page and sort the user had reached
 * to find it, were gone. *View Failure Details* on the same row never had the
 * problem, because it is a `showDialog`. So the three now open the way it does,
 * and Home is left exactly as it was underneath.
 *
 * ## Decided by the screen, not by the document
 *
 * The buttons are configured in the workspace's copy of
 * `pipelineExecStatusTable.tc.json`, which an installation may override and which
 * a workspace built before this change still carries as `showScreen`. So the
 * screen that hosts the table recognises the three `configScreenPath` templates
 * and opens this instead of navigating (`executionPopupFor`). Every copy of the
 * document, old or overridden, gets the pop-up, and the document needs no new
 * action kind.
 *
 * **The three routes stay.** `/executionStatusDetails/:session_id`,
 * `/executionStatsDetails/:session_id` and `/processErrors/:session_id` are still
 * served (`App.tsx`): a bookmark or a link pasted into a ticket still opens the
 * page, and a `configScreenPath` naming one from any other table still
 * navigates. The pop-up renders the same components, given the session as a
 * parameter instead of reading it from the url.
 *
 * ## What the pop-up keeps of the screen
 *
 * The tables are the screens' own components, so paging, sorting and filtering
 * are theirs unchanged, and Process Errors keeps its two dialogs (*View Input
 * Records*, *View Rule Session*), which open over the pop-up. Escape closes the
 * innermost dialog only: `ModalDialog` handles its own `cancel` and nobody
 * else's. Focus returns to the button that opened it.
 */

import { useEffect, useMemo, useState, type ReactNode } from "react";

import type { ApiClient } from "../api/client";
import type { TableConfigDocument } from "../datatable/table";
import { ModalDialog } from "../userflow/FormDialog";
import { PROCESS_ERRORS_TITLE, ProcessErrors } from "./ProcessErrors";
import { TableScreen } from "./TableScreen";

import cpipesExecDetailsTable from "../datatable/tables/cpipesExecDetailsTable.tc.json";
import pipelineExecDetailsTable from "../datatable/tables/pipelineExecDetailsTable.tc.json";

/** What a pop-up shows. */
export type ExecutionView = "executionDetails" | "processErrors" | "executionStats";

/** The Flutter route templates the three buttons name, verbatim as `SERVED_SCREENS` keys them. */
export const EXECUTION_POPUP_SCREENS: Readonly<Record<string, ExecutionView>> = {
  "/executionStatusDetails/:session_id": "executionDetails",
  "/processErrors/:session_id": "processErrors",
  "/executionStatsDetails/:session_id": "executionStats",
};

/** A pop-up to open: which view, for which run's session. */
export interface ExecutionPopupRequest {
  view: ExecutionView;
  sessionId: string;
}

/**
 * The pop-up a `showScreen` action opens instead of navigating, or null when it
 * navigates as before.
 *
 * **Takes the template, not the resolved path**, for the reason `inAppPath`
 * does: the request's `path` has the session already substituted. A template
 * whose `session_id` did not resolve is not a pop-up — the table gates the
 * buttons on a selected row, so this is a configuration that names another
 * column, and navigating says so where an empty pop-up would not.
 */
export function executionPopupFor(
  template: string | undefined,
  params: Readonly<Record<string, string>>,
): ExecutionPopupRequest | null {
  if (template === undefined) return null;
  const view = EXECUTION_POPUP_SCREENS[template];
  const sessionId = params["session_id"];
  if (view === undefined || sessionId === undefined || sessionId === "") return null;
  return { view, sessionId };
}

/** A table view: its key, its document, and the pop-up's title from the document's own label. */
const TABLES: Readonly<
  Record<Exclude<ExecutionView, "processErrors">, { key: string; document: TableConfigDocument }>
> = {
  executionDetails: {
    key: "pipelineExecDetailsTable",
    document: pipelineExecDetailsTable as TableConfigDocument,
  },
  executionStats: {
    key: "cpipesExecDetailsTable",
    document: cpipesExecDetailsTable as TableConfigDocument,
  },
};

/** The pop-up's title: the heading its screen shows. */
export function executionPopupTitle(view: ExecutionView): string {
  return view === "processErrors" ? PROCESS_ERRORS_TITLE : (TABLES[view].document.label ?? "");
}

export interface ExecutionPopupProps {
  api: ApiClient;
  request: ExecutionPopupRequest;
  onClose(): void;
}

export function ExecutionPopup({ api, request, onClose }: ExecutionPopupProps): ReactNode {
  const title = executionPopupTitle(request.view);
  // Stable for the pop-up's life: the tables key their fetch on the context.
  const params = useMemo(() => ({ session_id: request.sessionId }), [request.sessionId]);

  // The button that opened it, read on the first render — before `showModal`
  // moves focus into the dialog. A browser returns focus there when a modal
  // dialog closes; this covers the cases it does not (the dialog is removed
  // rather than closed, and jsdom, which has no `showModal`).
  const [opener] = useState(() => (typeof document === "undefined" ? null : document.activeElement));
  useEffect(
    () => () => {
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
    },
    [opener],
  );

  return (
    <ModalDialog label={title} onDismiss={onClose} size="wide">
      <div className="exec-popup__bar">
        <h2 className="uf-form__title">{title}</h2>
        <span className="exec-popup__session">Session {request.sessionId}</span>
        <button type="button" className="btn btn-primary" onClick={onClose}>
          Close
        </button>
      </div>
      {request.view === "processErrors" ? (
        <ProcessErrors api={api} params={params} embedded />
      ) : (
        <TableScreen
          api={api}
          tableKey={TABLES[request.view].key}
          document={TABLES[request.view].document}
          params={params}
          embedded
          // The bar carries the label; the table repeating it under the bar
          // would put the same words on the pop-up twice.
          caption=""
        />
      )}
    </ModalDialog>
  );
}
