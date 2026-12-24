/**
 * The hub's fleet screen: what it reads, and the model it builds from it.
 *
 * **This directory is the fleet screen's**, on the terms `src/detection/` and
 * `src/incidents/` hold: self-contained, its own stylesheet, and nothing of the
 * application's touched but one nav entry, one route in `App.tsx` and one help
 * topic.
 *
 * ## What it reads
 *
 * The hub's tables, `jetsapi.hub_*`, declared in `jets/jets_schema.json` from
 * `jets/hub/contract` (`KindTable`, `TableColumns`, and the registry's
 * `SpokeTable` and `IngestRefusalTable`), through the `/dataTable` `read`
 * action every other screen reads with. The reads are not gated on `hub_view`
 * server-side: the hub's tables are readable under `jetstore_read`, like every
 * `jetsapi` table, and hold no PHI by construction. `hub_view` gates the screen.
 *
 * ## Counts are text, and are never summed
 *
 * A count a spoke sends may be suppressed at the source, and then reads `1-10`
 * (`contract.SuppressedMarker`). The tables keep counts as `text` so that a sum
 * over them fails rather than quietly undoing the suppression, and this screen
 * shows each as it arrived. The rollout counts below are counts of *spokes*,
 * which the hub knows exactly, not of anything a spoke reported.
 */

import type { ApiClient } from "../api/client";

/** The capability the screen needs (`jets/jets_init_db.sql`). */
export const HUB_VIEW = "hub_view";

/** `transport.DefaultSilentAfter`, in minutes: what the hub takes when `JETS_HUB_SILENT_AFTER_MIN` is unset. */
export const DEFAULT_SILENT_AFTER_MIN = 180;

/** How many of the most recent rows each record section reads. */
export const RECENT_LIMIT = 100;

/** How many spokes, fleet states and firing alarms the screen reads at most. */
export const FLEET_LIMIT = 1000;

/** A pipeline run's status when it failed (`pipeline_execution_status.status`). */
export const FAILED_STATUS = "failed";

/** An alarm's state when it fires (`contract` registry, `vocabAlarmStates`). */
export const ALARM_STATE = "ALARM";

/** The group filter's value for every group. */
export const ALL_GROUPS = "";

/** The label of the spokes whose group is unset, themselves and up their parents. */
export const NO_GROUP = "(no group)";

type Cell = string | null;

/** One column a read selects, by its name in the table. */
interface ReadColumn {
  column: string;
  /** SQL the server selects in its place, `AS column`. */
  calculatedAs?: string;
}

/** A `whereClauses` entry of the `read` action (`datatable.WhereClause`). */
export interface ReadWhere {
  table: string;
  column: string;
  values: string[];
}

/** The `/dataTable` read the screen sends for one table. Exported for the tests. */
export function readPayload(
  table: string,
  columns: ReadColumn[],
  opts: { where?: ReadWhere[]; sortColumn: string; sortAscending: boolean; limit: number },
): Record<string, unknown> {
  return {
    action: "read",
    fromClauses: [{ schema: "jetsapi", table }],
    withClauses: [],
    distinctOnClauses: [],
    whereClauses: opts.where ?? [],
    columns: columns.map((c) => ({ table, column: c.column, calculatedAs: c.calculatedAs ?? "" })),
    offset: 0,
    limit: opts.limit,
    sortColumn: opts.sortColumn,
    sortColumnTable: table,
    sortAscending: opts.sortAscending,
  };
}

// ---------------------------------------------------------------------------
// The rows, one interface per table, in the order the columns are read.

/** `jetsapi.hub_spoke`, the registry, with the time since its last batch and its registration. */
export interface SpokeRow {
  stackId: string;
  account: Cell;
  groupName: Cell;
  parent: Cell;
  firstSeenAt: Cell;
  lastSeenAt: Cell;
  /** When the registry first wrote the row; null on a row written before the column. */
  registeredAt: Cell;
  /** When the ingestion found a direct spoke no longer listed; null while it is listed. */
  removedAt: Cell;
  /** Seconds from `last_seen_at` to the server's now; null when never seen. */
  ageSec: number | null;
  /** Seconds from `registered_at` to the server's now; null when it has none. */
  registeredAgeSec: number | null;
}

const SPOKE_COLUMNS: ReadColumn[] = [
  { column: "stack_id" },
  { column: "account" },
  { column: "group_name" },
  { column: "parent" },
  { column: "first_seen_at" },
  { column: "last_seen_at" },
  { column: "registered_at" },
  { column: "removed_at" },
  // The server's clock, the one that wrote last_seen_at and that the alarm
  // counts by (`countFleet`, jets/hub/ingest/registry.go), rather than the
  // browser's, so a skewed workstation does not call a spoke silent. Seconds
  // with their fraction, so the comparison with the setting is the alarm's.
  { column: "age_sec", calculatedAs: "(extract(epoch from (now() - hub_spoke.last_seen_at)))::text" },
  { column: "registered_age_sec", calculatedAs: "(extract(epoch from (now() - hub_spoke.registered_at)))::text" },
];

/** `jetsapi.hub_fleet_state`: one row per origin, its latest versions. */
export interface FleetStateRow {
  origin: string;
  jetstoreVersion: Cell;
  workspaceName: Cell;
  workspaceVersion: Cell;
  observedAt: Cell;
}

const FLEET_STATE_COLUMNS: ReadColumn[] = [
  { column: "origin" },
  { column: "jetstore_version" },
  { column: "workspace_name" },
  { column: "workspace_version" },
  { column: "observed_at" },
];

/** `jetsapi.hub_pipeline_run`, read for its failed runs. */
export interface PipelineRunRow {
  origin: string;
  runKey: Cell;
  client: Cell;
  org: Cell;
  processName: Cell;
  mainObjectType: Cell;
  status: Cell;
  failureClass: Cell;
  failureSource: Cell;
  startTime: Cell;
  lastUpdate: Cell;
  /** Text, and may read `1-10`. */
  mainInputRecordsCount: Cell;
  /** Text, and may read `1-10`. */
  droppedRecordsCount: Cell;
}

const PIPELINE_RUN_COLUMNS: ReadColumn[] = [
  { column: "origin" },
  { column: "run_key" },
  { column: "client" },
  { column: "org" },
  { column: "process_name" },
  { column: "main_object_type" },
  { column: "status" },
  { column: "failure_class" },
  { column: "failure_source" },
  { column: "start_time" },
  { column: "last_update" },
  { column: "main_input_records_count" },
  { column: "dropped_records_count" },
];

/** `jetsapi.hub_alarm_state`, read for the alarms in `ALARM`. */
export interface AlarmRow {
  origin: string;
  alarmName: Cell;
  state: Cell;
  changedAt: Cell;
}

const ALARM_COLUMNS: ReadColumn[] = [
  { column: "origin" },
  { column: "alarm_name" },
  { column: "state" },
  { column: "changed_at" },
];

/** `jetsapi.hub_detection`: anomalies and causal hypotheses. */
export interface DetectionRow {
  origin: string;
  detectionKind: Cell;
  runKey: Cell;
  signalType: Cell;
  subjectType: Cell;
  observedValue: Cell;
  expectedMin: Cell;
  expectedMax: Cell;
  causeCategory: Cell;
  locus: Cell;
  confidence: Cell;
  detectedAt: Cell;
}

const DETECTION_COLUMNS: ReadColumn[] = [
  { column: "origin" },
  { column: "detection_kind" },
  { column: "run_key" },
  { column: "signal_type" },
  { column: "subject_type" },
  { column: "observed_value" },
  { column: "expected_min" },
  { column: "expected_max" },
  { column: "cause_category" },
  { column: "locus" },
  { column: "confidence" },
  { column: "detected_at" },
];

/** `jetsapi.hub_ingest_refusal`: what was refused, never its content. */
export interface RefusalRow {
  batch: Cell;
  sender: Cell;
  refusedAt: Cell;
  refusalClass: Cell;
}

const REFUSAL_COLUMNS: ReadColumn[] = [
  { column: "batch" },
  { column: "sender" },
  { column: "refused_at" },
  { column: "refusal_class" },
];

/** Everything the screen shows, as read. */
export interface FleetData {
  spokes: SpokeRow[];
  fleetStates: FleetStateRow[];
  failedRuns: PipelineRunRow[];
  alarms: AlarmRow[];
  detections: DetectionRow[];
  refusals: RefusalRow[];
}

/** The rows of a read, each a list of strings or nulls in the order selected. */
function rowsOf(res: unknown): Cell[][] {
  const rows = (res as { rows?: unknown } | null)?.rows;
  return Array.isArray(rows) ? (rows as Cell[][]) : [];
}

function numberOrNull(v: Cell): number | null {
  if (v === null || v === "") return null;
  const n = Number(v);
  return Number.isFinite(n) ? n : null;
}

/** The reads behind the screen. */
export class FleetApi {
  constructor(private readonly api: ApiClient) {}

  private async read(
    table: string,
    columns: ReadColumn[],
    opts: { where?: ReadWhere[]; sortColumn: string; sortAscending: boolean; limit: number },
  ): Promise<Cell[][]> {
    return rowsOf(await this.api.dataTable(readPayload(table, columns, opts)));
  }

  /** The registry and the versions: everything the group filter is computed from. */
  async registry(): Promise<{ spokes: SpokeRow[]; fleetStates: FleetStateRow[] }> {
    const [spokes, states] = await Promise.all([
      this.read("hub_spoke", SPOKE_COLUMNS, { sortColumn: "stack_id", sortAscending: true, limit: FLEET_LIMIT }),
      this.read("hub_fleet_state", FLEET_STATE_COLUMNS, {
        sortColumn: "origin",
        sortAscending: true,
        limit: FLEET_LIMIT,
      }),
    ]);
    return {
      spokes: spokes.map((r) => ({
        stackId: r[0] ?? "",
        account: r[1] ?? null,
        groupName: r[2] ?? null,
        parent: r[3] ?? null,
        firstSeenAt: r[4] ?? null,
        lastSeenAt: r[5] ?? null,
        registeredAt: r[6] ?? null,
        removedAt: r[7] ?? null,
        ageSec: numberOrNull(r[8] ?? null),
        registeredAgeSec: numberOrNull(r[9] ?? null),
      })),
      fleetStates: states.map((r) => ({
        origin: r[0] ?? "",
        jetstoreVersion: r[1] ?? null,
        workspaceName: r[2] ?? null,
        workspaceVersion: r[3] ?? null,
        observedAt: r[4] ?? null,
      })),
    };
  }

  /**
   * The record sections, narrowed to `origins` when a group is chosen, or all
   * of them when `origins` is null. Narrowed on the server, so a group's rows
   * are its most recent ones and not what is left of everyone's.
   */
  async records(origins: string[] | null): Promise<Omit<FleetData, "spokes" | "fleetStates">> {
    if (origins !== null && origins.length === 0) {
      // A clause with no value is not one the server can write.
      return { failedRuns: [], alarms: [], detections: [], refusals: [] };
    }
    const by = (table: string, column: string): ReadWhere[] =>
      origins === null ? [] : [{ table, column, values: origins }];
    const [runs, alarms, detections, refusals] = await Promise.all([
      this.read("hub_pipeline_run", PIPELINE_RUN_COLUMNS, {
        where: [{ table: "hub_pipeline_run", column: "status", values: [FAILED_STATUS] }, ...by("hub_pipeline_run", "origin")],
        sortColumn: "last_update",
        sortAscending: false,
        limit: RECENT_LIMIT,
      }),
      this.read("hub_alarm_state", ALARM_COLUMNS, {
        where: [{ table: "hub_alarm_state", column: "state", values: [ALARM_STATE] }, ...by("hub_alarm_state", "origin")],
        sortColumn: "changed_at",
        sortAscending: false,
        limit: FLEET_LIMIT,
      }),
      this.read("hub_detection", DETECTION_COLUMNS, {
        where: by("hub_detection", "origin"),
        sortColumn: "detected_at",
        sortAscending: false,
        limit: RECENT_LIMIT,
      }),
      // A refusal has no origin: it was refused before any record was read. Its
      // sender is the prefix it was written under.
      this.read("hub_ingest_refusal", REFUSAL_COLUMNS, {
        where: by("hub_ingest_refusal", "sender"),
        sortColumn: "refused_at",
        sortAscending: false,
        limit: RECENT_LIMIT,
      }),
    ]);
    return {
      failedRuns: runs.map((r) => ({
        origin: r[0] ?? "",
        runKey: r[1] ?? null,
        client: r[2] ?? null,
        org: r[3] ?? null,
        processName: r[4] ?? null,
        mainObjectType: r[5] ?? null,
        status: r[6] ?? null,
        failureClass: r[7] ?? null,
        failureSource: r[8] ?? null,
        startTime: r[9] ?? null,
        lastUpdate: r[10] ?? null,
        mainInputRecordsCount: r[11] ?? null,
        droppedRecordsCount: r[12] ?? null,
      })),
      alarms: alarms.map((r) => ({
        origin: r[0] ?? "",
        alarmName: r[1] ?? null,
        state: r[2] ?? null,
        changedAt: r[3] ?? null,
      })),
      detections: detections.map((r) => ({
        origin: r[0] ?? "",
        detectionKind: r[1] ?? null,
        runKey: r[2] ?? null,
        signalType: r[3] ?? null,
        subjectType: r[4] ?? null,
        observedValue: r[5] ?? null,
        expectedMin: r[6] ?? null,
        expectedMax: r[7] ?? null,
        causeCategory: r[8] ?? null,
        locus: r[9] ?? null,
        confidence: r[10] ?? null,
        detectedAt: r[11] ?? null,
      })),
      refusals: refusals.map((r) => ({
        batch: r[0] ?? null,
        sender: r[1] ?? null,
        refusedAt: r[2] ?? null,
        refusalClass: r[3] ?? null,
      })),
    };
  }
}

// ---------------------------------------------------------------------------
// The model.

/**
 * Each spoke's group: its own `group_name`, or else its nearest ancestor's.
 *
 * A spoke seen through another hub is not in `JETS_HUB_SPOKES_JSON`, so nothing
 * seeds its group; it belongs where the hub it reports through belongs. A spoke
 * with no group up to the top of the tree is in `NO_GROUP`. A loop in `parent`
 * stops at the first repeat.
 */
export function effectiveGroups(spokes: SpokeRow[]): Map<string, string> {
  const byId = new Map(spokes.map((s) => [s.stackId, s]));
  const out = new Map<string, string>();
  for (const s of spokes) {
    const seen = new Set<string>();
    let at: SpokeRow | undefined = s;
    let group = NO_GROUP;
    while (at !== undefined && !seen.has(at.stackId)) {
      seen.add(at.stackId);
      if (at.groupName !== null && at.groupName !== "") {
        group = at.groupName;
        break;
      }
      at = at.parent === null ? undefined : byId.get(at.parent);
    }
    out.set(s.stackId, group);
  }
  return out;
}

/** The groups for the filter, sorted, with `NO_GROUP` last when any spoke is in it. */
export function groupsOf(groups: Map<string, string>): string[] {
  const named = [...new Set(groups.values())].filter((g) => g !== NO_GROUP).sort();
  return [...groups.values()].includes(NO_GROUP) ? [...named, NO_GROUP] : named;
}

/** A spoke placed in the tree: its depth under the nearest shown ancestor. */
export interface PlacedSpoke {
  spoke: SpokeRow;
  depth: number;
}

/**
 * The spokes in tree order: each direct spoke, then the spokes it reports for,
 * nested under it, depth first, siblings by stack_id.
 *
 * A spoke whose parent is not among `spokes` is placed at the top, so a group
 * filter that keeps a child and not its parent still shows the child. A loop in
 * `parent` places each of its members once, at the top.
 */
export function spokeTree(spokes: SpokeRow[]): PlacedSpoke[] {
  const ids = new Set(spokes.map((s) => s.stackId));
  const children = new Map<string, SpokeRow[]>();
  const roots: SpokeRow[] = [];
  for (const s of spokes) {
    if (s.parent !== null && s.parent !== s.stackId && ids.has(s.parent)) {
      const list = children.get(s.parent) ?? [];
      list.push(s);
      children.set(s.parent, list);
    } else {
      roots.push(s);
    }
  }
  const byId = (a: SpokeRow, b: SpokeRow) => a.stackId.localeCompare(b.stackId);
  const out: PlacedSpoke[] = [];
  const placed = new Set<string>();
  const visit = (s: SpokeRow, depth: number) => {
    if (placed.has(s.stackId)) return;
    placed.add(s.stackId);
    out.push({ spoke: s, depth });
    for (const c of (children.get(s.stackId) ?? []).sort(byId)) visit(c, depth + 1);
  };
  for (const r of roots.sort(byId)) visit(r, 0);
  // Members of a loop have a parent among the spokes and so are no root.
  for (const s of [...spokes].sort(byId)) visit(s, 0);
  return out;
}

/**
 * Whether a spoke is silent, by the rule of the hub's `SilentSpokes` alarm
 * (`countFleet`, jets/hub/ingest/registry.go): its last batch is older than the
 * setting, or it has never sent one and was registered longer ago than the
 * setting. A spoke never seen within that grace is not silent yet, so a hub
 * deployed before its spokes does not show them all silent. Whether the spoke
 * is in the fleet at all is `fleetMembership`'s question.
 */
export function isSilent(spoke: SpokeRow, silentAfterMin: number): boolean {
  const limit = silentAfterMin * 60;
  if (spoke.lastSeenAt === null) return spoke.registeredAgeSec !== null && spoke.registeredAgeSec > limit;
  return spoke.ageSec !== null && spoke.ageSec > limit;
}

/** Where a stack stands in the fleet. */
export type Membership =
  /** A direct spoke still listed, or a stack below one. */
  | "fleet"
  /** A direct spoke no longer in `JETS_HUB_SPOKES_JSON`, or a stack below one. */
  | "removed"
  /** Below no direct spoke: its parent is not in the registry, or its parents loop. */
  | "outside";

/**
 * Each stack's membership, by the alarms' rule (`countFleet`): the fleet is
 * every direct spoke (no `parent`) not removed, and every stack reached from one
 * through `parent`. A stack below a removed spoke is removed with it; a stack
 * below no direct spoke is outside the fleet, which the alarm does not count
 * either.
 */
export function fleetMembership(spokes: SpokeRow[]): Map<string, Membership> {
  const byId = new Map(spokes.map((s) => [s.stackId, s]));
  const out = new Map<string, Membership>();
  for (const s of spokes) {
    const seen = new Set<string>();
    let at: SpokeRow | undefined = s;
    let m: Membership = "outside";
    while (at !== undefined && !seen.has(at.stackId)) {
      seen.add(at.stackId);
      if (at.parent === null) {
        m = at.removedAt === null ? "fleet" : "removed";
        break;
      }
      at = byId.get(at.parent);
    }
    out.set(s.stackId, m);
  }
  return out;
}

/** One line of the rollout: how many spokes of a group run one version. */
export interface RolloutLine {
  group: string;
  value: string;
  spokes: number;
}

/** How a stack out of the fleet is marked. */
export const MEMBERSHIP_LABEL: Readonly<Record<Membership, string>> = {
  fleet: "",
  removed: "removed",
  outside: "not in the fleet",
};

/** What a spoke that has sent no fleet state runs, as the rollout says it. */
export const NOT_REPORTED = "not reported";

/**
 * How many spokes of each group run each JetStore version and each workspace
 * version, from the latest fleet state of each. Counts of spokes, which the hub
 * knows exactly. Sorted by group, then by value.
 */
export function rollout(
  spokes: SpokeRow[],
  states: FleetStateRow[],
  groups: Map<string, string>,
  membership: Map<string, Membership> = new Map(),
): { jetstore: RolloutLine[]; workspace: RolloutLine[] } {
  const stateOf = new Map(states.map((s) => [s.origin, s]));
  const tally = (valueOf: (s: FleetStateRow | undefined) => string): RolloutLine[] => {
    const counts = new Map<string, RolloutLine>();
    for (const sp of spokes) {
      const m = membership.get(sp.stackId) ?? "fleet";
      // A stack out of the fleet is counted apart, when it is shown at all.
      const group = `${groups.get(sp.stackId) ?? NO_GROUP}${m === "fleet" ? "" : ` (${MEMBERSHIP_LABEL[m]})`}`;
      const value = valueOf(stateOf.get(sp.stackId));
      const key = `${group}\u0000${value}`;
      const line = counts.get(key) ?? { group, value, spokes: 0 };
      line.spokes += 1;
      counts.set(key, line);
    }
    return [...counts.values()].sort(
      (a, b) => a.group.localeCompare(b.group) || a.value.localeCompare(b.value),
    );
  };
  return {
    jetstore: tally((s) => s?.jetstoreVersion || NOT_REPORTED),
    workspace: tally((s) =>
      s === undefined || (!s.workspaceName && !s.workspaceVersion)
        ? NOT_REPORTED
        : `${s.workspaceName ?? "?"} ${s.workspaceVersion ?? "?"}`,
    ),
  };
}

/**
 * A timestamp as PostgreSQL prints a `timestamptz` cast to text
 * (`2026-12-20 14:03:07.123+00`), shown as `2026-12-20 14:03 UTC`. A value of
 * another shape is shown as it came.
 */
export function formatTime(value: Cell): string {
  if (value === null || value === "") return "";
  const m = /^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2}:\d{2})(\.\d+)?([+-]\d{2})(:?\d{2})?$/.exec(value);
  if (!m) return value;
  const offset = `${m[4]}:${(m[5] ?? "00").replace(":", "")}`;
  const d = new Date(`${m[1]}T${m[2]}${m[3] ?? ""}${offset}`);
  if (Number.isNaN(d.getTime())) return value;
  return `${d.toISOString().slice(0, 16).replace("T", " ")} UTC`;
}

/** Seconds as the spokes table says them, in whole minutes: `45 min`, `3 h 5 min`, `2 d 4 h`. */
export function formatAge(seconds: number | null): string {
  if (seconds === null) return "";
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${Math.max(0, minutes)} min`;
  const h = Math.floor(minutes / 60);
  if (h < 48) return `${h} h ${minutes % 60} min`;
  return `${Math.floor(h / 24)} d ${h % 24} h`;
}
