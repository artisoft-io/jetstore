import { describe, expect, it } from "vitest";

import { FormState } from "../datatable/formState";
import type { EscapeHost } from "./escapes";
import { previewPurge, purgePreviewOf, purgePreviewRefusal, purgePreviewSettings } from "./purgePreview";

const answer = {
  lines: ["a", "b"],
  retention_days: 30,
  table_data_days: 30,
  table_data_capped: true,
  audit_retention_days: 400,
  started_at: "2026-11-30T07:00:00Z",
  purge_from: "2026-10-31T07:00:00Z",
  table_data_from: "2026-10-31T07:00:00Z",
  elapsed_ms: 50,
};

describe("purgePreviewOf", () => {
  it("reads the server's answer", () => {
    expect(purgePreviewOf(answer)).toEqual({
      lines: ["a", "b"],
      retentionDays: 30,
      tableDataDays: 30,
      tableDataCapped: true,
      auditRetentionDays: 400,
      startedAt: "2026-11-30T07:00:00Z",
      purgeFrom: "2026-10-31T07:00:00Z",
      tableDataFrom: "2026-10-31T07:00:00Z",
      elapsedMs: 50,
    });
  });

  it("refuses an answer with no lines", () => {
    expect(purgePreviewOf({ retention_days: 30 })).toBeNull();
    expect(purgePreviewOf(null)).toBeNull();
    expect(purgePreviewOf([])).toBeNull();
  });
});

describe("purgePreviewSettings", () => {
  it("names both clocks, the audit trail's, and when it ran", () => {
    expect(purgePreviewSettings(purgePreviewOf(answer)!)).toEqual([
      "Sessions: registered before 2026-10-31 07:00 UTC (RETENTION_DAYS 30 days).",
      "Table data: kept as long as its session (DOMAIN_TABLES_RETENTION_DAYS capped to 30 days).",
      "Agent audit trail: rows older than 400 days (AGENT_AUDIT_RETENTION_DAYS).",
      "Run at 2026-11-30 07:00 UTC, in 0.1 s.",
    ]);
  });
});

describe("purgePreviewRefusal", () => {
  it("says what did not happen, in the server's words", () => {
    expect(purgePreviewRefusal(422, "the purge preview cannot run: RETENTION_DAYS is not set")).toBe(
      "The preview cannot run: RETENTION_DAYS is not set",
    );
    expect(purgePreviewRefusal(409, "a purge preview is already running")).toBe("a purge preview is already running");
    expect(purgePreviewRefusal(500, "boom")).toBe("The preview failed: boom");
  });
});

describe("previewPurge", () => {
  const context = { formState: new FormState(), group: 0, flowKey: "homeScreen" };

  it("opens the host's preview and posts nothing itself", async () => {
    let opened = 0;
    const host = { showPurgePreview: () => (opened += 1) } as unknown as EscapeHost;
    expect(await previewPurge(context, host)).toBeNull();
    expect(opened).toBe(1);
  });

  it("says where it opens from on a host without it", async () => {
    expect(await previewPurge(context, {} as EscapeHost)).toMatch(/Session Registry tab/);
  });
});
