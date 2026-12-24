/**
 * *Resubmit as Pending*'s escape and its notification (`sessionResubmit.ts`),
 * without a screen. `screens/Home.test.tsx` drives it through the Session
 * Registry tab.
 */

import { describe, expect, it } from "vitest";

import { FormState } from "../datatable/formState";
import type { EndpointRequest, EndpointResult, EscapeHost } from "./escapes";
import { SESSION_REGISTRY_TABLE } from "./sessionDeletion";
import {
  RESUBMITTED_WITHOUT_ANSWER,
  resubmitAnswerOf,
  resubmitSessionsAsPending,
  resubmitSummary,
} from "./sessionResubmit";

const remap = (run: number, from: number, to: number) => ({
  session_id: "s",
  new_session_id: "n",
  run,
  pipeline_config_key: from,
  replaced_by: to,
});

interface Recorded {
  posts: EndpointRequest[];
  notes: [string, string][];
  busy: boolean[];
}

function hostAnswering(result: EndpointResult, withWarn = true): { host: EscapeHost; seen: Recorded } {
  const seen: Recorded = { posts: [], notes: [], busy: [] };
  const host: EscapeHost = {
    post: async (request) => {
      seen.posts.push(request);
      return result;
    },
    read: async () => [],
    notify: (level, message) => seen.notes.push([level, message]),
    setBusy: (busy) => seen.busy.push(busy),
    close: () => {},
    userEmail: () => "u@example.com",
    download: () => {},
    ...(withWarn ? { warn: (message: string) => seen.notes.push(["warn", message]) } : {}),
  };
  return { host, seen };
}

const selecting = (...ids: string[]) => {
  const formState = new FormState();
  formState.setValue(0, SESSION_REGISTRY_TABLE, ids);
  return { formState, group: 0, flowKey: "homeScreen" };
};

describe("Resubmit as Pending's answer", () => {
  it("reads the server's answer, and refuses what is not one", () => {
    expect(
      resubmitAnswerOf({
        resubmitted: 2,
        sessions: ["9", "10"],
        no_run: ["f1"],
        already_pending: ["m2"],
        remapped: [remap(41, 1, 11)],
      }),
    ).toEqual({
      resubmitted: 2,
      sessions: ["9", "10"],
      noRun: ["f1"],
      alreadyPending: ["m2"],
      remapped: [{ sessionId: "s", newSessionId: "n", run: 41, from: 1, to: 11 }],
    });
    expect(resubmitAnswerOf(undefined)).toBeNull();
    expect(resubmitAnswerOf([])).toBeNull();
    expect(resubmitAnswerOf({ rows: [] })).toBeNull();
  });

  it("summarises the counts, the skipped sessions and each remap", () => {
    const answer = resubmitAnswerOf({
      resubmitted: 2,
      sessions: ["9", "10"],
      no_run: ["f1", "f2"],
      already_pending: ["m2"],
      remapped: [remap(41, 1, 11), remap(42, 3, 12)],
    })!;
    expect(resubmitSummary(answer)).toBe(
      "Resubmitted as pending: 2 sessions, whose runs wait on Pipelines Status until Check Pending starts them. " +
        "2 sessions with no run, skipped (f1, f2). " +
        "1 session already pending, skipped (m2). " +
        "2 runs copied with the pipeline configuration that replaced their own: " +
        "run 41: pipeline 1 → 11, run 42: pipeline 3 → 12.",
    );
  });

  it("says so when nothing was resubmitted", () => {
    const answer = resubmitAnswerOf({ resubmitted: 0, sessions: [], no_run: [], already_pending: ["m1"], remapped: [] })!;
    expect(resubmitSummary(answer)).toBe("Nothing was resubmitted as pending. 1 session already pending, skipped (m1).");
  });
});

describe("Resubmit as Pending's escape", () => {
  it("posts the selected sessions in one row, as the post step did, and shows the summary", async () => {
    const { host, seen } = hostAnswering({
      statusCode: 200,
      body: { resubmitted: 1, sessions: ["9"], no_run: [], already_pending: [], remapped: [] },
    });
    expect(await resubmitSessionsAsPending(selecting("2002", "3003"), host)).toBeNull();
    expect(seen.posts).toEqual([
      {
        endpoint: "/dataTable",
        body: { action: "resubmit_sessions_as_pending", data: [{ session_id: ["2002", "3003"] }] },
      },
    ]);
    expect(seen.notes).toEqual([
      ["info", "Resubmitted as pending: 1 session, whose runs wait on Pipelines Status until Check Pending starts them."],
    ]);
    expect(seen.busy).toEqual([true, false]);
  });

  it("shows a remap in the warn tone, or as info where the host has none", async () => {
    const body = { resubmitted: 1, sessions: ["9"], no_run: [], already_pending: [], remapped: [remap(41, 1, 11)] };
    const warned = hostAnswering({ statusCode: 200, body });
    await resubmitSessionsAsPending(selecting("2002"), warned.host);
    expect(warned.seen.notes.map(([level]) => level)).toEqual(["warn"]);
    expect(warned.seen.notes[0]![1]).toContain("run 41: pipeline 1 → 11");
    const plain = hostAnswering({ statusCode: 200, body }, false);
    await resubmitSessionsAsPending(selecting("2002"), plain.host);
    expect(plain.seen.notes.map(([level]) => level)).toEqual(["info"]);
  });

  it("stops with the server's text when it refuses", async () => {
    const refusal = "error: run 41 of session_id 2002 names pipeline configuration 1, which no longer exists";
    const { host, seen } = hostAnswering({ statusCode: 400, error: refusal });
    expect(await resubmitSessionsAsPending(selecting("2002"), host)).toBe(refusal);
    expect(seen.notes).toEqual([["error", refusal]]);
  });

  it("falls back to the fixed text when the host passes no answer on", async () => {
    const { host, seen } = hostAnswering({ statusCode: 200 });
    expect(await resubmitSessionsAsPending(selecting("2002"), host)).toBeNull();
    expect(seen.notes).toEqual([["info", RESUBMITTED_WITHOUT_ANSWER]]);
  });

  it("posts nothing with no session selected", async () => {
    const { host, seen } = hostAnswering({ statusCode: 200 });
    expect(await resubmitSessionsAsPending(selecting(), host)).toMatch(/^Select the sessions/);
    expect(seen.posts).toHaveLength(0);
  });
});
