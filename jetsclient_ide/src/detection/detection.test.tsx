/**
 * @vitest-environment jsdom
 *
 * The Detection screen against a scripted `/agentic`, in the
 * shape of `incidents/incidents.test.tsx`: a real `ApiClient` over a fetch that
 * answers by action name, so what is asserted is what the screen sends and how
 * it renders the answer.
 */

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiClient } from "../api/client";
import { ApiProvider } from "../shell/capabilities";
import { NotificationsProvider, useNotifications } from "../shell/notifications";
import { DetectionScreen } from "./DetectionScreen";
import { groupByTask, inFlight, type DetectionRunRow } from "./api";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

type Reply = { status?: number; body: unknown };

async function clientWith(
  script: Record<string, Reply | ((req: Record<string, unknown>) => Reply)>,
  capabilities: string[] = ["agent_supervision"],
) {
  const sent: Record<string, unknown>[] = [];
  // Whether each request in `sent` was a background one (`X-Jets-Background`).
  const background: boolean[] = [];
  const fetchImpl = vi.fn(async (url: string, init?: RequestInit) => {
    if (String(url).endsWith("/login")) {
      return new Response(
        JSON.stringify({
          token: "t0",
          name: "Supervisor",
          user_email: "supervisor@example.com",
          is_admin: false,
          capabilities,
        }),
        { status: 200 },
      );
    }
    const req = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
    sent.push(req);
    background.push(new Headers(init?.headers).has("X-Jets-Background"));
    const entry = script[String(req["action"])];
    const reply = typeof entry === "function" ? entry(req) : entry;
    if (!reply)
      return new Response(JSON.stringify({ error: "no script" }), {
        status: 500,
      });
    return new Response(JSON.stringify({ token: "t1", ...(reply.body as object) }), {
      status: reply.status ?? 200,
    });
  }) as unknown as typeof fetch;
  const api = new ApiClient("", fetchImpl);
  await api.login("supervisor@example.com", "pw");
  return { api, sent, background };
}

function NotificationProbe() {
  const { error, status } = useNotifications();
  return <div data-testid="banner">{error ?? status ?? ""}</div>;
}

function renderScreen(api: ApiClient) {
  return render(
    <ApiProvider api={api}>
      <NotificationsProvider>
        <NotificationProbe />
        <MemoryRouter initialEntries={["/detection"]}>
          <Routes>
            <Route path="/detection" element={<DetectionScreen api={api} />} />
          </Routes>
        </MemoryRouter>
      </NotificationsProvider>
    </ApiProvider>,
  );
}

function row(over: Partial<DetectionRunRow>): DetectionRunRow {
  return {
    key: 1,
    taskRef: "arn:aws:ecs:us-east-1:1:task/c/aaa",
    command: "anomaly_detect",
    trigger: "schedule",
    requestedBy: "",
    status: "ok",
    since: "26h",
    requestedAt: "",
    startedAt: "2026-10-13T08:00:05Z",
    finishedAt: "2026-10-13T08:00:09Z",
    summary: null,
    errorMessage: "",
    ...over,
  };
}

const scheduled = [
  row({
    key: 1,
    summary: {
      workerRows: 40,
      anomaliesFound: 1,
      anomaliesWritten: 1,
      anomaliesAlreadyRecorded: 0,
      baselineRead: true,
    },
  }),
  row({
    key: 2,
    command: "shadow_triage",
    startedAt: "2026-10-13T08:00:12Z",
    finishedAt: "2026-10-13T08:00:15Z",
    summary: {
      runsClassified: 3,
      incidentsWritten: 1,
      hypothesesWritten: 4,
      alreadyRaised: 0,
      attestationRead: true,
      attestationHeld: true,
      census: {
        rows_lost_silently: { present: 1, absent: 2, notEvaluable: 0 },
      },
      attestation: "shadow-mode attestation: holds",
    },
  }),
];

const deployedList = (runs: DetectionRunRow[], taskStates = {}) => ({
  body: {
    deployed: true,
    scheduleHourUtc: "8",
    defaultSince: "26h",
    runs,
    taskStates,
  },
});

describe("groupByTask", () => {
  it("puts a task's two commands on one row, newest task first", () => {
    const older = row({
      key: 3,
      taskRef: "arn:old",
      startedAt: "2026-10-12T08:00:00Z",
    });
    const tasks = groupByTask([older, ...scheduled]);
    expect(tasks.map((t) => t.taskRef)).toEqual(["arn:aws:ecs:us-east-1:1:task/c/aaa", "arn:old"]);
    expect(tasks[0]?.detect?.key).toBe(1);
    expect(tasks[0]?.triage?.key).toBe(2);
    expect(tasks[0]?.at).toBe("2026-10-13T08:00:05Z");
  });

  it("puts the feed checks on the task's row, and keeps the task in flight while they run", () => {
    const tasks = groupByTask([
      row({ key: 1, trigger: "manual", status: "ok" }),
      row({ key: 2, command: "feed_detect", trigger: "manual", status: "running" }),
      row({ key: 3, command: "shadow_triage", trigger: "manual", status: "ok" }),
    ]);
    expect(tasks).toHaveLength(1);
    expect(tasks[0]?.feed?.key).toBe(2);
    expect(inFlight(tasks[0]!)).toBe(true);
  });

  it("names the requester and the manual trigger even from a row the command wrote", () => {
    const tasks = groupByTask([
      row({ trigger: "command", requestedBy: "" }),
      row({
        command: "shadow_triage",
        trigger: "manual",
        requestedBy: "kim@example.com",
        status: "requested",
      }),
    ]);
    expect(tasks[0]?.trigger).toBe("manual");
    expect(tasks[0]?.requestedBy).toBe("kim@example.com");
    expect(inFlight(tasks[0]!)).toBe(true);
  });
});

describe("DetectionScreen", () => {
  it("shows the schedule and a task's two results side by side", async () => {
    const { api } = await clientWith({
      list_detection_runs: deployedList(scheduled),
    });
    renderScreen(api);
    expect((await screen.findByTestId("detection-schedule")).textContent).toContain(
      "Scheduled daily at 08:00 UTC",
    );
    expect(await screen.findByText(/1 anomaly over 40 worker rows/)).toBeTruthy();
    expect(screen.getByText(/3 runs classified: 1 incident and 4 hypotheses written/)).toBeTruthy();
    expect(screen.getByTestId("attestation").textContent).toContain(
      "Shadow-mode attestation holds",
    );
    expect(screen.getByRole("button", { name: "Run detection now" }).hasAttribute("disabled")).toBe(
      false,
    );
  });

  it("says how many failures on the shared legacy session were skipped, and says nothing when none was", async () => {
    const triage = scheduled[1]!;
    const withSentinel = { ...triage, summary: { ...triage.summary, sentinelSkipped: 2 } };
    const { api } = await clientWith({ list_detection_runs: deployedList([scheduled[0]!, withSentinel]) });
    renderScreen(api);
    expect((await screen.findByTestId("sentinel-skipped")).textContent).toMatch(
      /2 failures on the shared legacy session skipped, not classified/,
    );
    cleanup();

    const none = await clientWith({ list_detection_runs: deployedList(scheduled) });
    renderScreen(none.api);
    await screen.findByText(/3 runs classified/);
    expect(screen.queryByTestId("sentinel-skipped")).toBeNull();
  });

  it("says how many runs and feed sessions were past the limit, and says nothing when none was", async () => {
    const triage = scheduled[1]!;
    const over = async (left: object) => {
      const { api } = await clientWith({
        list_detection_runs: deployedList([
          scheduled[0]!,
          { ...triage, summary: { ...triage.summary, ...left } },
        ]),
      });
      renderScreen(api);
      await screen.findByText(/3 runs classified/);
      const text = screen.queryByTestId("left-out")?.textContent ?? null;
      cleanup();
      return text;
    };
    expect(await over({ runsLeftOut: 12, feedSessionsLeftOut: 1 })).toBe(
      "12 runs and 1 feed session past the limit, not triaged",
    );
    expect(await over({ runsLeftOut: 1, feedSessionsLeftOut: 0 })).toBe(
      "1 run past the limit, not triaged",
    );
    expect(await over({ runsLeftOut: 0, feedSessionsLeftOut: 0 })).toBeNull();
    expect(await over({})).toBeNull();
  });

  it("shows the feed checks, the feeds they did not judge and the feeds they could not read", async () => {
    const { api } = await clientWith({
      list_detection_runs: deployedList([
        ...scheduled,
        row({
          key: 3,
          command: "feed_detect",
          status: "failed",
          startedAt: "2026-10-13T08:00:10Z",
          finishedAt: "2026-10-13T08:00:11Z",
          errorMessage: "1 feed(s) could not be checked",
          summary: {
            mode: "window",
            clients: 2,
            profiledFeeds: 2,
            unprofiledFeeds: 3,
            anomaliesFound: 2,
            anomaliesWritten: 2,
            anomaliesAlreadyRecorded: 0,
            feedErrors: [{ tableName: "claims_feed", error: "SQLSTATE 22007" }],
          },
        }),
      ]),
    });
    renderScreen(api);
    expect(await screen.findByText(/2 anomalies over 2 profiled feeds: 2 written/)).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Feed checks" })).toBeTruthy();
    expect(screen.getByTestId("feed-unprofiled").textContent).toBe(
      "3 feeds have no profile and were not judged.",
    );
    expect(
      screen.getByText(/1 feed could not be checked: claims_feed \(SQLSTATE 22007\)/),
    ).toBeTruthy();
  });

  it("says the feed checks are not recorded on a task that ran without them", async () => {
    const { api } = await clientWith({
      list_detection_runs: deployedList(scheduled),
    });
    renderScreen(api);
    await screen.findByText(/1 anomaly over 40 worker rows/);
    expect(screen.getByText("not recorded")).toBeTruthy();
  });

  it("opens the census and the attestation in a row of their own", async () => {
    const { api } = await clientWith({
      list_detection_runs: deployedList(scheduled),
    });
    renderScreen(api);
    const toggle = await screen.findByRole("button", {
      name: "Show census and attestation",
    });
    expect(screen.queryByText("rows_lost_silently")).toBeNull();
    fireEvent.click(toggle);
    expect(screen.getByText("rows_lost_silently")).toBeTruthy();
    expect(screen.getByText("shadow-mode attestation: holds")).toBeTruthy();
    expect(
      screen
        .getByRole("button", { name: "Hide census and attestation" })
        .getAttribute("aria-expanded"),
    ).toBe("true");
  });

  it("starts the task over the chosen window and reloads", async () => {
    let listed = 0;
    const { api, sent } = await clientWith({
      list_detection_runs: () => {
        listed++;
        return deployedList(scheduled);
      },
      run_detection: {
        body: { taskArn: "arn:aws:ecs:us-east-1:1:task/c/bbb", since: "720h" },
      },
    });
    renderScreen(api);
    await screen.findByText(/1 anomaly over 40 worker rows/);
    fireEvent.change(screen.getByLabelText("Window to judge"), {
      target: { value: "720h" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Run detection now" }));
    await waitFor(() => expect(sent.some((r) => r["action"] === "run_detection")).toBe(true));
    expect(sent.find((r) => r["action"] === "run_detection")?.["since"]).toBe("720h");
    expect((await screen.findByTestId("banner")).textContent).toContain(
      "Detection task started over the last 720h",
    );
    await waitFor(() => expect(listed).toBe(2));
  });

  it("shows what ECS says about a task that has not recorded its end, and does not offer a second run", async () => {
    const requested = [
      row({
        key: 5,
        taskRef: "arn:t9",
        trigger: "manual",
        requestedBy: "kim@example.com",
        status: "requested",
        startedAt: "",
        finishedAt: "",
        requestedAt: "2026-10-13T09:00:00Z",
      }),
      row({
        key: 6,
        taskRef: "arn:t9",
        command: "shadow_triage",
        trigger: "manual",
        requestedBy: "kim@example.com",
        status: "requested",
        startedAt: "",
        finishedAt: "",
        requestedAt: "2026-10-13T09:00:00Z",
      }),
    ];
    const { api } = await clientWith({
      list_detection_runs: deployedList(requested, {
        "arn:t9": {
          lastStatus: "STOPPED",
          stoppedReason: "CannotPullContainerError",
          exitCodes: {},
        },
      }),
    });
    renderScreen(api);
    expect((await screen.findByTestId("ecs-state")).textContent).toContain(
      "ECS: STOPPED — CannotPullContainerError",
    );
    expect(screen.getByText("kim@example.com")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Run detection now" }).hasAttribute("disabled")).toBe(
      true,
    );
  });

  it("says the task is not deployed and offers no run", async () => {
    const { api, sent } = await clientWith({
      list_detection_runs: {
        body: {
          deployed: false,
          scheduleHourUtc: "",
          defaultSince: "26h",
          runs: [],
          taskStates: {},
        },
      },
    });
    renderScreen(api);
    expect((await screen.findByTestId("detection-schedule")).textContent).toContain(
      "Not part of this deployment",
    );
    expect(screen.getByRole("button", { name: "Run detection now" }).hasAttribute("disabled")).toBe(
      true,
    );
    expect(screen.getByText("No detection run is recorded.")).toBeTruthy();
    expect(sent.some((r) => r["action"] === "run_detection")).toBe(false);
  });

  it("renders a failed command with its error", async () => {
    const { api } = await clientWith({
      list_detection_runs: deployedList([
        row({
          status: "failed",
          summary: null,
          errorMessage: "jetsapi.anomaly does not exist in this database",
        }),
      ]),
    });
    renderScreen(api);
    expect(await screen.findByText("jetsapi.anomaly does not exist in this database")).toBeTruthy();
    expect(screen.getByText("failed")).toBeTruthy();
  });

  it("says a failed attestation once, and keeps the error of any other failure", async () => {
    const triage = scheduled[1]!;
    const attestationFailed = {
      ...triage,
      status: "failed",
      errorMessage: "the record does not show that nothing acted",
      summary: { ...triage.summary, attestationHeld: false },
    };
    const { api } = await clientWith({
      list_detection_runs: deployedList([scheduled[0]!, attestationFailed]),
    });
    renderScreen(api);
    expect((await screen.findByTestId("attestation")).textContent).toContain(
      "Shadow-mode attestation does not hold",
    );
    expect(screen.queryByText("the record does not show that nothing acted")).toBeNull();
    cleanup();

    // A failure before the attestation was read is something else, and its
    // message is the only account of it.
    const otherFailure = {
      ...triage,
      status: "failed",
      errorMessage: "jetsapi.incident does not exist in this database",
      summary: { runsClassified: 0, attestationRead: false },
    };
    const again = await clientWith({
      list_detection_runs: deployedList([scheduled[0]!, otherFailure]),
    });
    renderScreen(again.api);
    expect(
      await screen.findByText("jetsapi.incident does not exist in this database"),
    ).toBeTruthy();
    expect(screen.queryByTestId("attestation")).toBeNull();
  });

  it("keeps a bracketed list of the attestation whole, and a wrapped line under its indentation", async () => {
    const report =
      "shadow-mode attestation: DOES NOT HOLD\n" +
      "  no incident ever entered an acting status: 5 transitions into [remediation_proposed awaiting_approval verified closed]\n" +
      "  no incident is at one now:              1\n";
    const triage = scheduled[1]!;
    const { api } = await clientWith({
      list_detection_runs: deployedList([
        scheduled[0]!,
        { ...triage, summary: { ...triage.summary, attestationHeld: false, attestation: report } },
      ]),
    });
    renderScreen(api);
    fireEvent.click(await screen.findByRole("button", { name: "Show census and attestation" }));
    const pre = screen.getByTestId("attestation-report");
    // Nothing is reworded: the text is the command's, line for line.
    expect(pre.textContent).toBe(report);
    const lists = pre.querySelectorAll(".detection-attestation-list");
    expect(Array.from(lists, (l) => l.textContent)).toEqual([
      "[remediation_proposed awaiting_approval verified closed]",
    ]);
    const lines = pre.querySelectorAll<HTMLElement>(".detection-attestation-line");
    expect(lines).toHaveLength(3);
    // A hanging indent past the line's own, so a wrapped line continues under it.
    expect(lines[1]!.style.paddingLeft).toBe("6ch");
    expect(lines[1]!.style.textIndent).toBe("-6ch");
    expect(lines[0]!.style.paddingLeft).toBe("4ch");
  });

  it("sends nothing without the capability", async () => {
    const { api, sent } = await clientWith({}, []);
    renderScreen(api);
    expect(
      await screen.findByText(/You do not hold the agent_supervision capability/),
    ).toBeTruthy();
    expect(sent).toHaveLength(0);
  });
});

// The list pages by task, in memory: a task is up to three command rows, so a
// server page of rows would split one. It reads the server's ceiling of rows.
describe("DetectionScreen paging", () => {
  // 25 daily tasks, each one command row, newest first.
  const tasks = Array.from({ length: 25 }, (_, i) =>
    row({
      key: i + 1,
      taskRef: `arn:aws:ecs:us-east-1:1:task/c/t${String(i).padStart(2, "0")}`,
      startedAt: `2026-10-${String(30 - i).padStart(2, "0")}T08:00:05Z`,
    }),
  );
  const bodyRows = (container: HTMLElement) =>
    container.querySelectorAll(".detection-table > tbody > tr:not(.detection-expansion-row)").length;

  it("starts at 20 tasks, offers 20, 40, 100 and 200, and pages without asking again", async () => {
    const { api, sent } = await clientWith({ list_detection_runs: deployedList(tasks) });
    const { container } = renderScreen(api);
    await screen.findByText("1–20 of 25");
    expect(sent[0]).toMatchObject({ action: "list_detection_runs", limit: 500 });
    expect(bodyRows(container)).toBe(20);
    const size = screen.getByLabelText("Rows per page") as HTMLSelectElement;
    expect([...size.options].map((o) => o.value)).toEqual(["20", "40", "100", "200"]);

    const asked = sent.length;
    fireEvent.click(screen.getByRole("button", { name: "Last page" }));
    await screen.findByText("21–25 of 25");
    expect(bodyRows(container)).toBe(5);
    fireEvent.change(size, { target: { value: "40" } });
    await screen.findByText("1–25 of 25");
    expect(bodyRows(container)).toBe(25);
    expect(sent.length).toBe(asked);
  });
});

describe("the re-read while a task is in flight", () => {
  it("is a background request, and the first read is not", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    const inFlightRow = row({
      key: 7,
      taskRef: "arn:t7",
      trigger: "manual",
      status: "requested",
      startedAt: "",
      finishedAt: "",
      requestedAt: "2026-10-13T09:00:00Z",
    });
    const { api, sent, background } = await clientWith({
      list_detection_runs: deployedList([inFlightRow]),
    });
    renderScreen(api);
    await waitFor(() => expect(sent.length).toBe(1));
    expect(background).toEqual([false]);
    // The poll starts once the first answer has rendered the task in flight: a
    // task in flight offers no second run.
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Run detection now" }).hasAttribute("disabled"),
      ).toBe(true),
    );
    await act(async () => {
      vi.advanceTimersByTime(10_000);
    });
    await waitFor(() => expect(sent.length).toBeGreaterThanOrEqual(2));
    // A poll must not keep an idle session alive (api/client.ts).
    expect(background[0]).toBe(false);
    expect(background.slice(1).every((b) => b)).toBe(true);
  });
});
