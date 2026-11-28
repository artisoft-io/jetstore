/**
 * The Archived Pipelines tab shows what Pipelines Status shows. Added
 * 2026-11-28 (JM-425).
 *
 * `pipeline_execution_status_archive` is `pipeline_execution_status` plus
 * `archived_at` and `archive_reason` (`jets/jets_schema.json`), and the user
 * guide says the tab's columns are the Pipelines Status table's and two more
 * (`docs/src/content/docs/user/screens/home.md`, *Archived Pipelines*). The two
 * documents are separate files, one installed into every workspace and one
 * bundled with the client, so a column added to the first reached the second
 * only when somebody remembered: *Skipped Steps* did not, the day it was added.
 * This compares them column by column, so the next one fails here instead.
 *
 * A column that names the live table names the archive in the archive's
 * document; everything else about it is the same.
 */

import { describe, expect, it } from "vitest";

import pipelineExecStatusTable from "../../../jets/workspace_assets/table_configs/pipelineExecStatusTable.tc.json";
import pipelineArchiveTable from "./tables/pipelineArchiveTable.tc.json";

type Column = Record<string, unknown>;

describe("the Archived Pipelines table", () => {
  it("has the Pipelines Status columns, on the archive, then archived_at and archive_reason", () => {
    const status = pipelineExecStatusTable.columns as Column[];
    const archive = pipelineArchiveTable.columns as Column[];
    const expected = status.map((column) =>
      column["table"] === "pipeline_execution_status"
        ? { ...column, table: "pipeline_execution_status_archive" }
        : column,
    );
    expect(archive.slice(0, status.length)).toEqual(expected);
    expect(archive.slice(status.length).map((column) => column["name"])).toEqual([
      "archived_at",
      "archive_reason",
    ]);
  });

  it("shows Skipped Steps", () => {
    const skipped = (pipelineArchiveTable.columns as Column[]).find((c) => c["name"] === "skipped_steps");
    expect(skipped?.["label"]).toBe("Skipped Steps");
    expect(skipped?.["isHidden"]).toBeUndefined();
  });
});
