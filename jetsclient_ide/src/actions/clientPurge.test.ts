import { describe, expect, it } from "vitest";

import { FormState } from "../datatable/formState";
import {
  ORG_EXPECTED_KEY,
  ORG_PREVIEW_KEY,
  planOf,
  planText,
  previewOrgPurge,
  previewSourceConfigPurge,
  purgeRequest,
  SC_EXPECTED_KEY,
  SC_PREVIEW_KEY,
  sourcePurgeRequest,
} from "./clientPurge";
import type { EndpointRequest, EscapeHost } from "./escapes";

/** A host whose read answers rows, and records what it was asked. */
function hostAnswering(rows: unknown[] | null) {
  const reads: EndpointRequest[] = [];
  const host = {
    read: async (request: EndpointRequest) => {
      reads.push(request);
      return rows;
    },
    setBusy: () => undefined,
  } as unknown as EscapeHost;
  return { host, reads };
}

const orgPlan = {
  client: "ACME",
  org: "",
  sessions: [{ session_id: "s1", client: "ACME", reads_session: "", object_type: "claim", active: false }],
  tables: [
    { table: "source_config", rows: 1 },
    { table: "file_key_staging", rows: 0 },
  ],
  staging_tables: ["acme_claim"],
  blockers: [],
  script: "process_config/acme_workspace_init_db.sql",
};

describe("Purge Organization's preview (2026-12-04)", () => {
  it("asks preview_org_purge for the client and the org, and the client's purge for the client alone", () => {
    expect(purgeRequest("ACME", "")).toEqual({
      endpoint: "/dataTable",
      body: { action: "preview_org_purge", data: [{ client: "ACME", org: "" }] },
    });
    expect(purgeRequest("ACME").body).toEqual({ action: "preview_client_purge", data: [{ client: "ACME" }] });
  });

  it("treats the org named \"\" as an org, and writes the expected sessions and the text", async () => {
    const formState = new FormState();
    formState.setValue(0, "client", "ACME");
    formState.setValue(0, "org", [""]);
    const { host, reads } = hostAnswering([orgPlan]);
    expect(await previewOrgPurge({ formState, group: 0, flowKey: "clientRegistryUF" }, host)).toBeNull();
    expect(reads[0]!.body).toEqual({ action: "preview_org_purge", data: [{ client: "ACME", org: "" }] });
    expect(formState.getValue(0, ORG_EXPECTED_KEY)).toEqual(["s1"]);
    const text = formState.getValue(0, ORG_PREVIEW_KEY) as string;
    expect(text).toContain("Staging tables dropped: acme_claim");
    expect(text).toContain("source_config: 1");
    expect(text).not.toContain("file_key_staging");
    expect(text).toContain("the client's rule configurations");
    expect(text).toContain("Remove the org's rows from process_config/acme_workspace_init_db.sql");
  });

  it("stops with a message when no org is selected, and reads nothing", async () => {
    const formState = new FormState();
    formState.setValue(0, "client", "ACME");
    const { host, reads } = hostAnswering([orgPlan]);
    expect(await previewOrgPurge({ formState, group: 0, flowKey: "clientRegistryUF" }, host)).toBe(
      "Select the organization to purge first",
    );
    expect(reads).toEqual([]);
  });

  it("stops with the blockers, leaving nothing for the confirmation", async () => {
    const formState = new FormState();
    formState.setValue(0, "client", "ACME");
    formState.setValue(0, "org", ["EAST"]);
    const { host } = hostAnswering([{ ...orgPlan, org: "EAST", blockers: ["c2 pipeline 9 (proc) reads a process input of this org"] }]);
    const message = await previewOrgPurge({ formState, group: 0, flowKey: "clientRegistryUF" }, host);
    expect(message).toBe("org EAST of ACME cannot be purged now:\nc2 pipeline 9 (proc) reads a process input of this org");
    expect(formState.getValue(0, ORG_PREVIEW_KEY)).toBeUndefined();
  });

  it("says a client's purge drops its staging tables and keeps only the files", () => {
    const text = planText(planOf({ ...orgPlan, org: undefined })!);
    expect(text).toContain("Staging tables dropped: acme_claim");
    expect(text).toContain("Kept: the files on S3.");
    expect(text).toContain("Delete process_config/acme_workspace_init_db.sql from the workspace");
  });
});

describe("the source configuration's Purge (2026-12-04)", () => {
  it("asks by the selected row's key, and names the file configuration's rows of the script", async () => {
    const formState = new FormState();
    formState.setValue(0, "key", ["42"]);
    formState.setValue(0, "table_name", ["acme_claim"]);
    const { host, reads } = hostAnswering([{ ...orgPlan, org: "EAST", object_type: "claim" }]);
    expect(await previewSourceConfigPurge({ formState, group: 0, flowKey: "sourceConfigUF" }, host)).toBeNull();
    expect(reads[0]).toEqual(sourcePurgeRequest("42"));
    expect(reads[0]!.body).toEqual({ action: "preview_source_config_purge", data: [{ key: "42" }] });
    expect(formState.getValue(0, SC_EXPECTED_KEY)).toEqual(["s1"]);
    const text = formState.getValue(0, SC_PREVIEW_KEY) as string;
    expect(text).toContain("Staging tables dropped: acme_claim");
    expect(text).toContain("Remove the file configuration's rows from process_config/acme_workspace_init_db.sql");
  });

  it("stops with a message naming the table when the purge is blocked", async () => {
    const formState = new FormState();
    formState.setValue(0, "key", ["42"]);
    formState.setValue(0, "table_name", ["acme_claim"]);
    const { host } = hostAnswering([{ ...orgPlan, blockers: ["session s9 has a pending or submitted run"] }]);
    expect(await previewSourceConfigPurge({ formState, group: 0, flowKey: "sourceConfigUF" }, host)).toBe(
      "file configuration acme_claim cannot be purged now:\nsession s9 has a pending or submitted run",
    );
  });

  it("stops with a message when nothing is selected", async () => {
    const { host, reads } = hostAnswering([orgPlan]);
    expect(await previewSourceConfigPurge({ formState: new FormState(), group: 0, flowKey: "sourceConfigUF" }, host)).toBe(
      "Select the file configuration to purge first",
    );
    expect(reads).toEqual([]);
  });
});
