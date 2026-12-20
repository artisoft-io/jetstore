/**
 * The hub's requests screen: propose a runbook run to a direct spoke, and follow
 * each request to its acknowledgement and its released result.
 *
 * **Only on a hub, and only for `hub_request`.** Off a hub the route answers as
 * an unrouted address does (`NotFound`) and the top bar has no entry
 * (`NavItem.hubOnly`). On a hub, a user without `hub_request` sees the entry
 * disabled, as every gated entry is, and the screen says which capability is
 * missing and sends nothing. See `docs/src/content/docs/user/how-to/hub-requests.md`.
 */

import { useCallback, useEffect, useMemo, useState } from "react";

import { SessionExpiredError, type ApiClient } from "../api/client";
import { NotFound } from "../screens/NotFound";
import { useNotifications } from "../shell/notifications";
import "./hubrequests.css";
import {
  HUB_REQUEST,
  HubRequestsApi,
  RUNBOOK_NAME,
  ackText,
  countText,
  parseParameters,
  type HubRequest,
  type Result,
  type Spoke,
} from "./api";

export function HubRequestsScreen({ api }: { api: ApiClient }) {
  const user = api.currentUser;
  if (user === null || !user.hub) return <NotFound />;
  if (!api.can(HUB_REQUEST)) {
    return (
      <div className="empty">
        <p>You do not hold the {HUB_REQUEST} capability.</p>
        <p className="empty-sub">
          The requests screen asks this hub&apos;s spokes to run a runbook; ask an administrator to grant it.
        </p>
      </div>
    );
  }
  return <Requests api={api} />;
}

function Requests({ api }: { api: ApiClient }) {
  const hub = useMemo(() => new HubRequestsApi(api), [api]);
  const { setError, setStatus } = useNotifications();
  const [spokes, setSpokes] = useState<Spoke[]>([]);
  const [requests, setRequests] = useState<HubRequest[] | null>(null);
  const [stackID, setStackID] = useState("");
  const [runbook, setRunbook] = useState("");
  const [params, setParams] = useState("");
  const [busy, setBusy] = useState(false);
  const [nonce, setNonce] = useState(0);

  const fail = useCallback(
    (err: unknown) => {
      if (!(err instanceof SessionExpiredError)) setError(err instanceof Error ? err.message : String(err));
    },
    [setError],
  );

  useEffect(() => {
    let live = true;
    Promise.all([hub.listSpokes(), hub.listRequests()])
      .then(([s, r]) => {
        if (!live) return;
        setSpokes(s);
        setRequests(r);
        setStackID((cur) => (cur === "" && s.length > 0 ? s[0]!.stack_id : cur));
      })
      .catch(fail);
    return () => {
      live = false;
    };
  }, [hub, fail, nonce]);

  const parsed = parseParameters(params);
  const problem =
    stackID === ""
      ? "Choose a spoke."
      : !RUNBOOK_NAME.test(runbook)
        ? "A runbook's name is lower case letters, digits and underscores."
        : typeof parsed === "string"
          ? parsed
          : null;

  const propose = useCallback(async () => {
    if (problem !== null || typeof parsed === "string") return;
    setBusy(true);
    try {
      const id = await hub.propose(stackID, runbook, parsed);
      setStatus(`Request ${id} sent to ${stackID}.`);
      setRunbook("");
      setParams("");
      setNonce((n) => n + 1);
    } catch (err) {
      fail(err);
    } finally {
      setBusy(false);
    }
  }, [hub, stackID, runbook, parsed, problem, setStatus, fail]);

  return (
    <>
      <section className="hubreq-section" aria-labelledby="hubreq-propose">
        <h2 className="hubreq-heading" id="hubreq-propose">
          Propose a run
        </h2>
        <form
          className="hubreq-form"
          onSubmit={(e) => {
            e.preventDefault();
            void propose();
          }}
        >
          <label>
            Spoke
            <select value={stackID} onChange={(e) => setStackID(e.target.value)} disabled={busy}>
              {spokes.length === 0 && <option value="">no spokes</option>}
              {spokes.map((s) => (
                <option key={s.stack_id} value={s.stack_id}>
                  {s.group ? `${s.stack_id} (${s.group})` : s.stack_id}
                </option>
              ))}
            </select>
          </label>
          <label>
            Runbook
            <input value={runbook} onChange={(e) => setRunbook(e.target.value)} disabled={busy} />
          </label>
          <label>
            Parameters (JSON)
            <input value={params} onChange={(e) => setParams(e.target.value)} disabled={busy} placeholder="{}" />
          </label>
          <button type="submit" className="btn btn-primary" disabled={busy || problem !== null}>
            Send request
          </button>
          <button type="button" className="btn" disabled={busy} onClick={() => setNonce((n) => n + 1)}>
            Refresh
          </button>
        </form>
        {problem !== null && runbook !== "" && <p className="empty-sub">{problem}</p>}
      </section>
      <section className="hubreq-section" aria-labelledby="hubreq-list">
        <h2 className="hubreq-heading" id="hubreq-list">
          Requests
        </h2>
        {requests === null ? null : requests.length === 0 ? (
          <p className="empty-sub">No request yet.</p>
        ) : (
          <table className="hubreq-table" data-testid="hubreq-table">
            <thead>
              <tr>
                <th>Requested</th>
                <th>Spoke</th>
                <th>Runbook</th>
                <th>Status</th>
                <th>Ack</th>
                <th>Result</th>
              </tr>
            </thead>
            <tbody>
              {requests.map((r) => (
                <tr key={r.request_id} data-testid={`request-${r.request_id}`}>
                  <td>
                    {r.requested_at}
                    <br />
                    <span className="empty-sub">{r.requested_by}</span>
                  </td>
                  <td>{r.stack_id}</td>
                  <td>
                    {r.runbook ?? r.request_kind}
                    {r.parameters && Object.keys(r.parameters).length > 0 && (
                      <div className="empty-sub">{JSON.stringify(r.parameters)}</div>
                    )}
                  </td>
                  <td>{r.status}</td>
                  <td>{ackText(r.ack)}</td>
                  <td>{r.result ? <ResultCell result={r.result} /> : "none yet"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </>
  );
}

function ResultCell({ result }: { result: Result }) {
  return (
    <div>
      <div>
        {result.status}
        {result.released_by_role ? `, released by ${result.released_by_role}` : ""}
      </div>
      <ul className="hubreq-steps">
        {(result.steps ?? []).map((s) => (
          <li key={`${s.step_id}-${s.iteration ?? 0}`}>
            {s.step_id} ({s.type}): {s.status}
            {s.row_count !== undefined && s.row_count !== null ? `, ${countText(s.row_count)} rows` : ""}
            {s.assert_outcome ? `, check ${s.assert_outcome}` : ""}
            {s.rows && s.rows.length > 0 && (
              <table className="hubreq-table">
                <thead>
                  <tr>
                    {Object.keys(s.rows[0]!).map((c) => (
                      <th key={c}>{c}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {s.rows.map((row, i) => (
                    <tr key={i}>
                      {Object.keys(s.rows![0]!).map((c) => (
                        <td key={c}>{row[c] === null || row[c] === undefined ? "" : String(row[c])}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
