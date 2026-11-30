/**
 * The Session Registry tab's *Preview Purge*: the scheduled purge's dry run, run
 * by the server on demand. Added 2026-11-30.
 *
 * ## What the server does
 *
 * `preview_purge` (`jets/apiserver`, `previewPurge`) runs the purge Lambda's dry
 * run in the apiserver, with the Lambda's settings, and answers with the lines
 * that run would log. **It never deletes**: it is a dry run whatever
 * `PURGE_DRY_RUN` says, and it records nothing. It answers 422 when
 * `RETENTION_DAYS` is unset or a setting does not read, naming the variable, 409
 * while another preview runs on the same server, and 403 without
 * `delete_session`.
 *
 * ## Why an escape that only opens a dialog
 *
 * The button is a `doAction` on the table's bar, like every button there, and
 * its action is this escape. A `post` step keeps the status and drops the body,
 * and the body is the whole of this — the report — so the request and its
 * rendering are the dialog's (`components/PurgePreviewDialog.tsx`), which the
 * host opens through `showPurgePreview`. What the server's answer means is read
 * here, in one place.
 */

import type { EscapeContext, EscapeHost } from "./escapes";

/** The request: the action alone. */
export const PURGE_PREVIEW_REQUEST = { action: "preview_purge" } as const;

/** The preview as the server answers it. */
export interface PurgePreview {
  lines: string[];
  retentionDays: number;
  tableDataDays: number;
  tableDataCapped: boolean;
  /** 0 when `AGENT_AUDIT_RETENTION_DAYS` is unset: the audit trail is kept. */
  auditRetentionDays: number;
  startedAt: string;
  purgeFrom: string;
  tableDataFrom: string;
  elapsedMs: number;
}

const numberOf = (value: unknown): number => (typeof value === "number" ? value : Number(value ?? 0) || 0);
const textOf = (value: unknown): string => (typeof value === "string" ? value : "");

/** Reads the server's answer; null when it is not one. */
export function purgePreviewOf(raw: unknown): PurgePreview | null {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return null;
  const body = raw as Record<string, unknown>;
  if (!Array.isArray(body["lines"])) return null;
  return {
    lines: (body["lines"] as unknown[]).map((line) => (typeof line === "string" ? line : String(line))),
    retentionDays: numberOf(body["retention_days"]),
    tableDataDays: numberOf(body["table_data_days"]),
    tableDataCapped: body["table_data_capped"] === true,
    auditRetentionDays: numberOf(body["audit_retention_days"]),
    startedAt: textOf(body["started_at"]),
    purgeFrom: textOf(body["purge_from"]),
    tableDataFrom: textOf(body["table_data_from"]),
    elapsedMs: numberOf(body["elapsed_ms"]),
  };
}

/** A timestamp as the server sends it (RFC 3339, UTC), to the minute. */
const minute = (iso: string): string => (iso.length >= 16 ? `${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC` : iso);

/**
 * The settings the preview ran with, one line each: both clocks and the audit
 * trail's, then when it ran. The dialog shows them above the report.
 */
export function purgePreviewSettings(p: PurgePreview): string[] {
  const days = (n: number): string => `${n} day${n === 1 ? "" : "s"}`;
  const tableData =
    p.tableDataDays === p.retentionDays
      ? `Table data: kept as long as its session (DOMAIN_TABLES_RETENTION_DAYS ${p.tableDataCapped ? "capped to" : "is"} ${days(p.tableDataDays)}).`
      : `Table data: of sessions registered before ${minute(p.tableDataFrom)} (DOMAIN_TABLES_RETENTION_DAYS ${days(p.tableDataDays)}).`;
  const audit =
    p.auditRetentionDays > 0
      ? `Agent audit trail: rows older than ${days(p.auditRetentionDays)} (AGENT_AUDIT_RETENTION_DAYS).`
      : "Agent audit trail: kept (AGENT_AUDIT_RETENTION_DAYS is not set).";
  return [
    `Sessions: registered before ${minute(p.purgeFrom)} (RETENTION_DAYS ${days(p.retentionDays)}).`,
    tableData,
    audit,
    `Run at ${minute(p.startedAt)}, in ${(p.elapsedMs / 1000).toFixed(1)} s.`,
  ];
}

/**
 * What the dialog says when the server refused. The server's own text names
 * the variable (422) or says a preview is already running (409); the prefix
 * says what did not happen.
 */
export function purgePreviewRefusal(status: number, message: string): string {
  switch (status) {
    case 422:
      return `The preview cannot run: ${message.replace(/^the purge preview cannot run: /, "")}`;
    case 409:
      return message;
    case 403:
      return `You need delete_session to preview the purge: ${message}`;
    default:
      return `The preview failed: ${message}`;
  }
}

/** The action escape: opens the preview, which runs it. */
export async function previewPurge(_context: EscapeContext, host: EscapeHost): Promise<string | null> {
  if (host.showPurgePreview === undefined) {
    return "Preview Purge opens from the Session Registry tab of the Home screen";
  }
  host.showPurgePreview();
  return null;
}
