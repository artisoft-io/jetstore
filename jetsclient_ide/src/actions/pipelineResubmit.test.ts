/**
 * Pipeline Status's *Resubmit* escape (`pipelineResubmit.ts`), without a
 * screen. `screens/Home.test.tsx` drives it through the Pipelines Status tab.
 */

import { describe, expect, it } from "vitest";

import { FormState } from "../datatable/formState";
import type { EndpointRequest, EndpointResult, EscapeHost } from "./escapes";
import { pipelineResubmitWarning, resubmitPipeline } from "./pipelineResubmit";

const remap = (run: number, from: number, to: number) => ({
  session_id: "sess-1",
  new_session_id: "9010",
  run,
  pipeline_config_key: from,
  replaced_by: to,
});

function hostAnswering(result: EndpointResult, withWarn = true) {
  const seen = { posts: [] as EndpointRequest[], notes: [] as [string, string][] };
  const host: EscapeHost = {
    post: async (request) => {
      seen.posts.push(request);
      return result;
    },
    read: async () => [],
    notify: (level, message) => seen.notes.push([level, message]),
    setBusy: () => {},
    close: () => {},
    userEmail: () => "u@example.com",
    download: () => {},
    ...(withWarn ? { warn: (message: string) => seen.notes.push(["warn", message]) } : {}),
  };
  return { host, seen };
}

/** The group as the document's `set` leaves it: `session_id` unpacked, beside the table's other keys. */
function selecting() {
  const formState = new FormState();
  formState.setValue(0, "session_id", "sess-1");
  formState.setValue(0, "pipeline_execution_key", ["7"]);
  let refreshes = 0;
  formState.onRefreshRequested(() => {
    refreshes += 1;
  });
  return { context: { formState, group: 0, flowKey: "homeScreen" }, refreshes: () => refreshes };
}

describe("Pipeline Status's Resubmit", () => {
  it("posts the whole group as the post step did, refreshes, and shows nothing when no run was remapped", async () => {
    const { host, seen } = hostAnswering({
      statusCode: 200,
      body: { session_id: "9010", pipeline_config_keys: [1], remapped: [] },
    });
    const s = selecting();
    expect(await resubmitPipeline(s.context, host)).toBeNull();
    expect(seen.posts).toEqual([
      {
        endpoint: "/dataTable",
        body: {
          action: "resubmit_pipeline",
          data: [{ session_id: "sess-1", pipeline_execution_key: ["7"] }],
        },
      },
    ]);
    expect(seen.notes).toEqual([]);
    expect(s.refreshes()).toBe(1);
  });

  it("shows nothing when the host passes no answer on", async () => {
    const { host, seen } = hostAnswering({ statusCode: 200 });
    expect(await resubmitPipeline(selecting().context, host)).toBeNull();
    expect(seen.notes).toEqual([]);
  });

  it("names the old and the new pipeline configuration in the warn tone, or as info where the host has none", async () => {
    const body = { session_id: "9010", pipeline_config_keys: [11, 12], remapped: [remap(41, 1, 11), remap(42, 3, 12)] };
    const warned = hostAnswering({ statusCode: 200, body });
    expect(await resubmitPipeline(selecting().context, warned.host)).toBeNull();
    expect(warned.seen.notes).toEqual([
      [
        "warn",
        "Resubmitted as session 9010. 2 runs copied with the pipeline configuration that replaced their own: " +
          "run 41: pipeline 1 → 11, run 42: pipeline 3 → 12.",
      ],
    ]);
    const plain = hostAnswering({ statusCode: 200, body }, false);
    await resubmitPipeline(selecting().context, plain.host);
    expect(plain.seen.notes.map(([level]) => level)).toEqual(["info"]);
  });

  it("stops with the server's text when it refuses, and refreshes nothing", async () => {
    const refusal = "error: run 41 of session_id sess-1 names pipeline configuration 1, which no longer exists";
    const { host, seen } = hostAnswering({ statusCode: 400, error: refusal });
    const s = selecting();
    expect(await resubmitPipeline(s.context, host)).toBe(refusal);
    expect(seen.notes).toEqual([["error", refusal]]);
    expect(s.refreshes()).toBe(0);
  });

  it("words the warning without a session when the answer names none", () => {
    expect(pipelineResubmitWarning("", [{ sessionId: "s", newSessionId: "", run: 5, from: 2, to: 9 }])).toBe(
      "Resubmitted. 1 run copied with the pipeline configuration that replaced its own: run 5: pipeline 2 → 9.",
    );
  });
});
