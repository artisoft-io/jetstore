/**
 * The hub's fleet screen: its spokes, what they run, and what went wrong.
 *
 * **Only on a hub, and only for `hub_view`.** Off a hub the route answers as an
 * unrouted address does (`NotFound`) and the top bar has no entry
 * (`NavItem.hubOnly`), so a stack that is not a hub looks as it did before the
 * hub existed. On a hub, a user without `hub_view` sees the entry disabled, as
 * every gated entry is (`shell/capabilities.tsx`), and the screen says which
 * capability is missing and reads nothing.
 *
 * **The fleet is the alarms' fleet** (`countFleet`, jets/hub/ingest/registry.go):
 * a direct spoke dropped from `JETS_HUB_SPOKES_JSON`, and every stack below it,
 * is left out of every section, and so is a stack below no direct spoke, unless
 * *Show removed spokes* is ticked, which shows them marked. A spoke never seen is
 * *never*, and silent only once the silence time has passed since it was
 * registered, as the `SilentSpokes` alarm counts it.
 *
 * **Read-only.** A spoke's group comes from the hub's deployment setting,
 * `JETS_HUB_SPOKES_JSON`, which the ingestion seeds into `hub_spoke.group_name`;
 * a group edited here would be overwritten by the next cycle, so the screen does
 * not offer to edit one. See `docs/src/content/docs/user/screens/fleet.md`.
 */

import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";

import { SessionExpiredError, type ApiClient } from "../api/client";
import { NotFound } from "../screens/NotFound";
import { useNotifications } from "../shell/notifications";
import "./fleet.css";
import {
  ALL_GROUPS,
  DEFAULT_SILENT_AFTER_MIN,
  FleetApi,
  HUB_VIEW,
  MEMBERSHIP_LABEL,
  RECENT_LIMIT,
  effectiveGroups,
  fleetMembership,
  formatAge,
  formatTime,
  groupsOf,
  isSilent,
  rollout,
  spokeTree,
  type FleetData,
  type FleetStateRow,
  type RolloutLine,
  type SpokeRow,
} from "./api";

export function FleetScreen({ api }: { api: ApiClient }) {
  const user = api.currentUser;
  if (user === null || !user.hub) return <NotFound />;
  if (!api.can(HUB_VIEW)) {
    return (
      <div className="empty">
        <p>You do not hold the {HUB_VIEW} capability.</p>
        <p className="empty-sub">
          The fleet screen shows this hub&apos;s spokes; ask an administrator to grant it.
        </p>
      </div>
    );
  }
  return <Fleet api={api} silentAfterMin={user.hubSilentAfterMin} />;
}

function Fleet({ api, silentAfterMin }: { api: ApiClient; silentAfterMin: number | null }) {
  const fleet = useMemo(() => new FleetApi(api), [api]);
  const { setError } = useNotifications();
  const [registry, setRegistry] = useState<{ spokes: SpokeRow[]; fleetStates: FleetStateRow[] } | null>(null);
  const [records, setRecords] = useState<Omit<FleetData, "spokes" | "fleetStates"> | null>(null);
  const [group, setGroup] = useState<string>(ALL_GROUPS);
  const [showRemoved, setShowRemoved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [nonce, setNonce] = useState(0);

  const silentAfter = silentAfterMin ?? DEFAULT_SILENT_AFTER_MIN;
  // Groups are inherited through every row, a removed parent's included.
  const groups = useMemo(() => effectiveGroups(registry?.spokes ?? []), [registry]);
  const membership = useMemo(() => fleetMembership(registry?.spokes ?? []), [registry]);
  const inView = useCallback(
    (id: string) => showRemoved || membership.get(id) === "fleet",
    [showRemoved, membership],
  );
  const viewSpokes = useMemo(() => (registry?.spokes ?? []).filter((s) => inView(s.stackId)), [registry, inView]);
  const groupList = useMemo(
    () => groupsOf(new Map(viewSpokes.map((s) => [s.stackId, groups.get(s.stackId) ?? ""]))),
    [viewSpokes, groups],
  );
  // The records sections are narrowed on the server to the stacks in view: none
  // when every registered stack is, which is the common case.
  const origins = useMemo(() => {
    const all = registry?.spokes ?? [];
    if (group === ALL_GROUPS && viewSpokes.length === all.length) return null;
    return viewSpokes
      .filter((s) => group === ALL_GROUPS || groups.get(s.stackId) === group)
      .map((s) => s.stackId)
      .sort();
  }, [registry, viewSpokes, groups, group]);
  // The serialised list keys the records read, so a re-read of the registry
  // that leaves the group's spokes as they were does not read them again.
  const originsKey = origins === null ? null : origins.join("\n");

  const fail = useCallback(
    (err: unknown) => {
      if (!(err instanceof SessionExpiredError)) setError(err instanceof Error ? err.message : String(err));
    },
    [setError],
  );

  useEffect(() => {
    let live = true;
    setBusy(true);
    fleet
      .registry()
      .then((r) => live && setRegistry(r))
      .catch(fail)
      .finally(() => live && setBusy(false));
    return () => {
      live = false;
    };
  }, [fleet, fail, nonce]);

  useEffect(() => {
    if (registry === null) return;
    let live = true;
    const list = originsKey === null ? null : originsKey === "" ? [] : originsKey.split("\n");
    fleet
      .records(list)
      .then((r) => live && setRecords(r))
      .catch(fail);
    return () => {
      live = false;
    };
  }, [fleet, fail, registry, originsKey, nonce]);

  // A group that a re-read no longer has is dropped rather than shown empty.
  useEffect(() => {
    if (group !== ALL_GROUPS && registry !== null && !groupList.includes(group)) setGroup(ALL_GROUPS);
  }, [group, groupList, registry]);

  const shownSpokes = useMemo(
    () => viewSpokes.filter((s) => group === ALL_GROUPS || groups.get(s.stackId) === group),
    [viewSpokes, groups, group],
  );
  const stateOf = useMemo(
    () => new Map((registry?.fleetStates ?? []).map((s) => [s.origin, s])),
    [registry],
  );
  const tree = useMemo(() => spokeTree(shownSpokes), [shownSpokes]);
  const lines = useMemo(
    () => rollout(shownSpokes, registry?.fleetStates ?? [], groups, membership),
    [shownSpokes, registry, groups, membership],
  );
  const inFleet = (s: SpokeRow) => membership.get(s.stackId) === "fleet";
  const silentCount = shownSpokes.filter((s) => inFleet(s) && isSilent(s, silentAfter)).length;
  const outCount = shownSpokes.filter((s) => !inFleet(s)).length;
  const groupLabel = (origin: string | null) => (origin === null ? "" : (groups.get(origin) ?? ""));

  return (
    <>
      <div className="screenbar">
        <span className="pill" data-testid="fleet-silent-after">
          {silentAfterMin === null
            ? `Silent after ${DEFAULT_SILENT_AFTER_MIN} minutes, the default: the server did not send its setting`
            : `Silent after ${silentAfterMin} minutes`}
        </span>
        <div className="spacer" />
        {busy && <span className="pill">Working…</span>}
        <label className="ws-picker">
          <span className="sr-only">Group</span>
          <select aria-label="Group" value={group} onChange={(e) => setGroup(e.target.value)}>
            <option value={ALL_GROUPS}>All groups</option>
            {groupList.map((g) => (
              <option key={g} value={g}>
                {g}
              </option>
            ))}
          </select>
        </label>
        <label className="fleet-toggle">
          <input type="checkbox" checked={showRemoved} onChange={(e) => setShowRemoved(e.target.checked)} />
          Show removed spokes
        </label>
        <button type="button" className="btn" onClick={() => setNonce((n) => n + 1)} disabled={busy}>
          Refresh
        </button>
      </div>

      <div className="body">
        <main className="main main-scroll fleet">
          <Section
            id="spokes"
            title={`Spokes (${shownSpokes.length}, ${silentCount} silent${outCount > 0 ? `, ${outCount} out of the fleet` : ""})`}
            empty={registry !== null && shownSpokes.length === 0 ? "No spoke is registered." : null}
          >
            <table className="fleet-table">
              <caption className="sr-only">Spokes, nested under the hub they report through</caption>
              <thead>
                <tr>
                  <th scope="col">Stack</th>
                  <th scope="col">Group</th>
                  <th scope="col">Parent</th>
                  <th scope="col">Last seen</th>
                  <th scope="col">Status</th>
                  <th scope="col">JetStore</th>
                  <th scope="col">Workspace</th>
                  <th scope="col">Version</th>
                </tr>
              </thead>
              <tbody>
                {tree.map(({ spoke, depth }) => {
                  const state = stateOf.get(spoke.stackId);
                  const member = membership.get(spoke.stackId) ?? "fleet";
                  const status =
                    member !== "fleet"
                      ? MEMBERSHIP_LABEL[member]
                      : isSilent(spoke, silentAfter)
                        ? "silent"
                        : spoke.lastSeenAt === null
                          ? "never"
                          : "reporting";
                  return (
                    <tr
                      key={spoke.stackId}
                      data-testid={`spoke-${spoke.stackId}`}
                      data-depth={depth}
                      className={member === "fleet" ? undefined : "fleet-out"}
                    >
                      <th scope="row" style={{ paddingLeft: `${10 + depth * 18}px` }}>
                        {depth > 0 && <span aria-hidden="true">↳ </span>}
                        {spoke.stackId}
                      </th>
                      <td>
                        {groups.get(spoke.stackId)}
                        {spoke.groupName === null && spoke.parent !== null && (
                          <span className="empty-sub"> (its parent&apos;s)</span>
                        )}
                      </td>
                      <td>{spoke.parent ?? ""}</td>
                      <td>
                        {spoke.lastSeenAt === null ? (
                          <span className="empty-sub">never</span>
                        ) : (
                          <>
                            {formatTime(spoke.lastSeenAt)}
                            {spoke.ageSec !== null && <div className="empty-sub">{formatAge(spoke.ageSec)} ago</div>}
                          </>
                        )}
                      </td>
                      <td>
                        <span className={`pill fleet-${status.replace(/ /g, "-")}`}>{status}</span>
                        {member === "removed" && spoke.removedAt !== null && (
                          <div className="empty-sub">{formatTime(spoke.removedAt)}</div>
                        )}
                      </td>
                      <td>{state?.jetstoreVersion ?? ""}</td>
                      <td>{state?.workspaceName ?? ""}</td>
                      <td>{state?.workspaceVersion ?? ""}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </Section>

          <Section
            id="rollout"
            title="Rollout"
            empty={registry !== null && shownSpokes.length === 0 ? "No spoke is registered." : null}
          >
            <div className="fleet-rollout">
              <RolloutTable caption="Spokes by JetStore version" heading="JetStore version" lines={lines.jetstore} />
              <RolloutTable caption="Spokes by workspace version" heading="Workspace and version" lines={lines.workspace} />
            </div>
          </Section>

          <Section
            id="failed-runs"
            title={`Failed runs (the ${RECENT_LIMIT} most recent)`}
            empty={records !== null && records.failedRuns.length === 0 ? "No failed run is recorded." : null}
          >
            <table className="fleet-table">
              <caption className="sr-only">Failed pipeline runs, latest first</caption>
              <thead>
                <tr>
                  <th scope="col">Spoke</th>
                  <th scope="col">Group</th>
                  <th scope="col">Run</th>
                  <th scope="col">Client</th>
                  <th scope="col">Org</th>
                  <th scope="col">Process</th>
                  <th scope="col">Object type</th>
                  <th scope="col">Failure class</th>
                  <th scope="col">Failure source</th>
                  <th scope="col">Started</th>
                  <th scope="col">Last update</th>
                  <th scope="col">Records read</th>
                  <th scope="col">Dropped</th>
                </tr>
              </thead>
              <tbody>
                {(records?.failedRuns ?? []).map((r) => (
                  <tr key={`${r.origin}/${r.runKey}`} data-testid={`run-${r.origin}-${r.runKey}`}>
                    <th scope="row">{r.origin}</th>
                    <td>{groupLabel(r.origin)}</td>
                    <td>{r.runKey}</td>
                    <td>{r.client}</td>
                    <td>{r.org}</td>
                    <td>{r.processName}</td>
                    <td>{r.mainObjectType}</td>
                    <td>{r.failureClass}</td>
                    <td>{r.failureSource}</td>
                    <td>{formatTime(r.startTime)}</td>
                    <td>{formatTime(r.lastUpdate)}</td>
                    {/* Counts are text and may read 1-10: shown as they arrived. */}
                    <td>{r.mainInputRecordsCount}</td>
                    <td>{r.droppedRecordsCount}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Section>

          <Section
            id="alarms"
            title="Firing alarms"
            empty={records !== null && records.alarms.length === 0 ? "No alarm is firing." : null}
          >
            <table className="fleet-table">
              <caption className="sr-only">Alarms in the ALARM state</caption>
              <thead>
                <tr>
                  <th scope="col">Spoke</th>
                  <th scope="col">Group</th>
                  <th scope="col">Alarm</th>
                  <th scope="col">Since</th>
                </tr>
              </thead>
              <tbody>
                {(records?.alarms ?? []).map((a) => (
                  <tr key={`${a.origin}/${a.alarmName}`} data-testid={`alarm-${a.origin}-${a.alarmName}`}>
                    <th scope="row">{a.origin}</th>
                    <td>{groupLabel(a.origin)}</td>
                    <td>{a.alarmName}</td>
                    <td>{formatTime(a.changedAt)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Section>

          <Section
            id="detections"
            title={`Detections (the ${RECENT_LIMIT} most recent)`}
            empty={records !== null && records.detections.length === 0 ? "No detection is recorded." : null}
          >
            <table className="fleet-table">
              <caption className="sr-only">Anomalies and hypotheses, latest first</caption>
              <thead>
                <tr>
                  <th scope="col">Spoke</th>
                  <th scope="col">Group</th>
                  <th scope="col">Kind</th>
                  <th scope="col">Run</th>
                  <th scope="col">Signal or cause</th>
                  <th scope="col">Subject or locus</th>
                  <th scope="col">Observed</th>
                  <th scope="col">Expected</th>
                  <th scope="col">Confidence</th>
                  <th scope="col">Detected</th>
                </tr>
              </thead>
              <tbody>
                {(records?.detections ?? []).map((d, i) => (
                  <tr key={`${d.origin}/${d.detectionKind}/${d.detectedAt}/${i}`}>
                    <th scope="row">{d.origin}</th>
                    <td>{groupLabel(d.origin)}</td>
                    <td>{d.detectionKind}</td>
                    <td>{d.runKey}</td>
                    <td>{d.signalType ?? d.causeCategory}</td>
                    <td>{d.subjectType ?? d.locus}</td>
                    <td>{d.observedValue}</td>
                    <td>
                      {d.expectedMin === null && d.expectedMax === null
                        ? ""
                        : `${d.expectedMin ?? ""} to ${d.expectedMax ?? ""}`}
                    </td>
                    <td>{d.confidence}</td>
                    <td>{formatTime(d.detectedAt)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Section>

          <Section
            id="refusals"
            title={`Refused batches (the ${RECENT_LIMIT} most recent)`}
            empty={records !== null && records.refusals.length === 0 ? "No batch was refused." : null}
          >
            <table className="fleet-table">
              <caption className="sr-only">Batches the ingestion refused, latest first</caption>
              <thead>
                <tr>
                  <th scope="col">Sender</th>
                  <th scope="col">Group</th>
                  <th scope="col">Refusal</th>
                  <th scope="col">Refused</th>
                  <th scope="col">Object</th>
                </tr>
              </thead>
              <tbody>
                {(records?.refusals ?? []).map((r, i) => (
                  <tr key={`${r.batch}/${i}`}>
                    <th scope="row">{r.sender}</th>
                    <td>{groupLabel(r.sender)}</td>
                    <td>{r.refusalClass}</td>
                    <td>{formatTime(r.refusedAt)}</td>
                    <td className="fleet-ref">{r.batch}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Section>
        </main>
      </div>
    </>
  );
}

function Section({
  id,
  title,
  empty,
  children,
}: {
  id: string;
  title: string;
  /** Shown instead of the table, when set. */
  empty: string | null;
  children: ReactNode;
}) {
  return (
    <section className="fleet-section" aria-labelledby={`fleet-${id}`} data-testid={`section-${id}`}>
      <h2 id={`fleet-${id}`} className="fleet-heading">
        {title}
      </h2>
      {empty !== null ? <p className="empty-sub fleet-note">{empty}</p> : <div className="fleet-scroll">{children}</div>}
    </section>
  );
}

function RolloutTable({ caption, heading, lines }: { caption: string; heading: string; lines: RolloutLine[] }) {
  return (
    <table className="fleet-table fleet-rollout-table">
      <caption>{caption}</caption>
      <thead>
        <tr>
          <th scope="col">Group</th>
          <th scope="col">{heading}</th>
          <th scope="col">Spokes</th>
        </tr>
      </thead>
      <tbody>
        {lines.map((l) => (
          <tr key={`${l.group}/${l.value}`}>
            <td>{l.group}</td>
            <th scope="row">{l.value}</th>
            <td>{l.spokes}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
