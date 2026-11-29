/**
 * Builds the `/dataTable` request body from a table configuration and the state
 * around it.
 *
 * **This is a port, not a redesign.** It reproduces
 * `jetsclient/lib/components/data_table_source.dart` — `_addOrWith` (`:294`),
 * `_makeWhereClause` (`:301`) and `_makeQuery` (`:428`) — branch for branch,
 * including the parts that look accidental, because the Go server on the other
 * end (`DataTableAction`, `jets/datatable/data_table_action.go`) has been reading exactly this
 * shape for years and a "tidier" payload is a different payload. Where the Dart
 * does something surprising, the comment says so rather than fixing it.
 *
 * It is deliberately free of React, the DOM and any transport: the whole point
 * of splitting the query builder out of the widget is that this half has a checkable contract
 * and can be tested without either.
 */

import type {
  DataTableAction,
  QueryContext,
  TableConfig,
  WhereClause,
  WhereClausePayload,
} from "./types";

/**
 * The three form-state keys the query tool's two forms pass a statement through.
 * Values from `jetsclient/lib/utils/constants.dart` (`FSK.rawQueryReady`,
 * `FSK.rawDdlQueryReady`, `FSK.queryReady`).
 *
 * **The third is a gate rather than a value.** The result table's only where
 * clause names it and names no column, so it contributes nothing to any request
 * and its whole effect is that `hasBlockingFilter` stops the table querying until
 * a statement has been submitted (`binding.ts`, `hasBlockingFilter`). It is the
 * one clause of the corpus's fifty shaped that way.
 */
export const RAW_QUERY_KEYS = {
  /** The statement, when the user pressed Submit Query. */
  query: "raw_query.ready",
  /** The statement, when they pressed Submit DDL. */
  ddl: "raw_query.ddl.ready",
  /** Set by both, and the key the result table's blocking clause reads. */
  gate: "query.ready",
} as const;

/** The `/dataTable` body of a raw-statement request — three fields, not fourteen. */
export interface RawQueryAction {
  action: string;
  /** `DataTableAction.RawQuery`, `json:"query"`. Sent verbatim to the database. */
  query: string;
  requestColumnDef?: true;
}

/**
 * Whether this table's rows come from a statement rather than from a structure.
 *
 * `fetchData` branches on `apiAction.startsWith('raw_query')`
 * (`jetsclient/lib/components/data_table_source.dart`, `fetchData`), which is
 * exactly one configuration in either corpus — `queryToolResultSetTable`, with
 * `raw_query_tool`. The prefix test is kept rather than an equality test because
 * it is the Dart's, and because `exec_ddl` below is reached *through* it.
 */
export function isRawStatementTable(config: TableConfig): boolean {
  return config.apiAction.startsWith("raw_query");
}

/**
 * The request a raw-statement table sends.
 *
 * **Three divergences from `fetchData`, all of them stated rather than silent.**
 *
 * *It does not reset the three keys.* The Dart nulls them after the rows arrive
 * (`data_table_source.dart`, the end of `getModelData`), which in an imperative
 * widget stops a re-build re-running the statement. Here the payload *is* the
 * refetch key — `useDataTable` fetches when the serialised body changes — so
 * clearing the statement would blank the payload, re-arm the blocking clause and
 * throw the results away. Re-running the same statement is `requestRefresh`'s
 * job, which is the channel the action bar already uses.
 *
 * *It does not read `TableConfig.sqlQuery`.* That fallback exists in the Dart and
 * **no configuration sets the field** — `sqlQuery:` appears at no site under
 * `jetsclient/lib/modules/`, and the only mentions are the model's declaration
 * and the two reads in `data_table_source.dart`. A dead branch ported is a
 * feature nobody asked for with no test that could fail.
 *
 * *It sends no `offset` or `limit`.* Neither does the Dart, and the consequence is
 * that the whole result set comes back at once: `execQuery` uses `Limit` for a
 * slice capacity and not for a bound (`jets/datatable/data_table_action.go`,
 * `execQuery`). So this table has no server-side paging, which is why the screen
 * renders it without a footer.
 */
export function makeRawQuery(ctx: QueryContext): RawQueryAction {
  const config = ctx.config;
  const group = ctx.formField ? ctx.formField.group : 0;
  const read = (key: string): string | null => {
    const value = ctx.formState?.getValue(group, key);
    return typeof value === "string" && value !== "" ? value : null;
  };

  // The precedence is the Dart's: a plain statement wins, and the DDL key is only
  // consulted when there is none — which is why the screen clears the other key
  // rather than leaving both set.
  let action = config.apiAction;
  let query = read(RAW_QUERY_KEYS.query);
  if (query === null) {
    query = read(RAW_QUERY_KEYS.ddl);
    // **The action the document names is not the action a DDL press sends.**
    // `exec_ddl` reaches `ExecDataManagementStatement`, which runs the statement
    // through `dbpool.Exec` and returns a one-cell result rather than rows
    // (`jets/datatable/data_table_action.go`, `execDDL`). It is gated on the same
    // capability as `raw_query_tool`, so this is a difference in what comes back
    // rather than in what is permitted.
    if (query !== null) action = "exec_ddl";
  }

  return {
    action,
    query: query ?? "",
    ...(config.requestColumnDef ? { requestColumnDef: true as const } : {}),
  };
}

/**
 * Form-state and table keys the builder special-cases.
 *
 * Every one of these is a hard-coded key inside otherwise generic code, and that
 * is a defect of the configuration (it embeds code) rather than a design: three
 * of the four make the builder behave differently for one named table. They are
 * gathered here so the port carries them visibly, and so they can move into the flow
 * configuration where they belong. Values from `jetsclient/lib/utils/constants.dart`.
 */
export const KEYS = {
  client: "client", // FSK.client
  tableName: "table_name", // FSK.tableName
  workspaceName: "workspace_name", // FSK.wsName
  pipelineExecStatusTable: "pipelineExecStatusTable", // DTKeys
  inputRegistryTable: "inputRegistryTable", // DTKeys
  mainInputRegistryKey: "main_input_registry_key", // FSK
  mergedInputRegistryKeys: "merged_input_registry_keys", // FSK
  // No Dart original: the Home tabs the session registry added (2026-11-08).
  pipelineArchiveTable: "pipelineArchiveTable",
  sessionRegistryTable: "sessionRegistryTable",
} as const;

/**
 * Which filter list a table receives, by its field key, and the table name its
 * clauses are rewritten to. 2026-11-08.
 *
 * **One table where `makeQuery` had a branch per list.** It said
 * `if (field.key === pipelineExecStatusTable)` for the home filters and an
 * `if` over three keys for the data-registry filters — the Dart's two blocks,
 * ported as written. The session registry added two tables: *Archived Pipelines*, which takes
 * the home filters, and *Session Registry*, which takes a list of its own. Two
 * more branches would have made four places that know a table key; this is one.
 *
 * **`rewrite` is the archive's, and it is why the archive does not alias its
 * `FROM`.** The home filters name `pipeline_execution_status` as their table
 * (`homeFilters.ts`, `EXEC_STATUS`), and the server qualifies the column with it
 * (`visitWhereClause`). Aliasing the archive as `pipeline_execution_status` in
 * its document would have made those clauses resolve, and would also have made
 * the client filter — which names the real first table — refer to a name the
 * query no longer has. So the clauses are rewritten to the archive's real name
 * here, and the document names its table as it is.
 */
interface FilterSource {
  filters: (ctx: QueryContext) => WhereClause[] | null | undefined;
  rewrite?: { from: string; to: string };
}

const homeFiltersOf = (ctx: QueryContext) => ctx.homeFilters;
const dataRegistryFiltersOf = (ctx: QueryContext) => ctx.dataRegistryFilters;

export const FILTERS_BY_FIELD: Readonly<Record<string, FilterSource>> = {
  [KEYS.pipelineExecStatusTable]: { filters: homeFiltersOf },
  [KEYS.pipelineArchiveTable]: {
    filters: homeFiltersOf,
    rewrite: { from: "pipeline_execution_status", to: "pipeline_execution_status_archive" },
  },
  [KEYS.inputRegistryTable]: { filters: dataRegistryFiltersOf },
  [KEYS.mainInputRegistryKey]: { filters: dataRegistryFiltersOf },
  [KEYS.mergedInputRegistryKeys]: { filters: dataRegistryFiltersOf },
  [KEYS.sessionRegistryTable]: { filters: (ctx) => ctx.sessionRegistryFilters },
};

/** A clause, and its `orWith` chain, with one table name replaced. */
function rewriteTable(wc: WhereClause, rewrite: { from: string; to: string }): WhereClause {
  return {
    ...wc,
    ...(wc.table === rewrite.from ? { table: rewrite.to } : {}),
    ...(wc.orWith ? { orWith: rewriteTable(wc.orWith, rewrite) } : {}),
  };
}

/** Mutable bookkeeping that `_makeQuery` and `_makeWhereClause` share. */
interface BuildState {
  addWhereClauseOnClient: boolean;
}

function firstRouteParam(
  ctx: QueryContext,
  key: string,
): string | undefined {
  const value = ctx.routeParams?.[key];
  if (value === undefined || value === null) return undefined;
  return Array.isArray(value) ? value[0] : value;
}

/**
 * `_makeWhereClause` (`data_table_source.dart:301`).
 *
 * Returns `null` when the clause contributes nothing — an unsatisfied predicate,
 * or a form-state key with no value and no default. A null here is how a table
 * ends up querying without a filter it nominally has; the *blocking* behaviour
 * that stops the query outright lives in the form-state binding, not in this function.
 */
export function makeWhereClause(
  wc: WhereClause,
  ctx: QueryContext,
  state: BuildState,
): WhereClausePayload | null {
  const field = ctx.formField;
  const table = wc.table ?? "";

  // The column name may itself come from form state.
  let columnName = wc.column;
  if (wc.lookupColumnInFormState && field) {
    const v = ctx.formState?.getValue(field.group, wc.column);
    // The Dart asserts `v is String`. Asserts are stripped in release builds, so
    // a non-string there produces a malformed column name rather than an error;
    // this throws instead, because a silently wrong column name is worse than a
    // failed request. No user flow exercises this path (0 of 51 clauses).
    if (typeof v !== "string") {
      throw new Error(
        `lookupColumnInFormState: form state key "${wc.column}" is not a string`,
      );
    }
    columnName = v;
  }

  // A clause on `client` replaces the implicit client filter added at the end.
  if (wc.column === KEYS.client) {
    state.addWhereClauseOnClient = false;
  }

  // Value from a navigation parameter — only when there is no form state, or the
  // form is not a dialog and holds nothing under the key. Dialogs are excluded
  // because they inherit a parent form state and the route is the parent's.
  const configGroup = field ? field.group : 0;
  if (wc.formStateKey != null) {
    const fs = ctx.formState;
    if (!fs || (!fs.isDialog && fs.getValue(configGroup, wc.formStateKey) == null)) {
      const value = firstRouteParam(ctx, wc.formStateKey);
      if (value != null) {
        return { table, column: columnName, values: [value] };
      }
    }
  }

  // A predicate gates the whole clause: unsatisfied, the clause disappears.
  if (field && wc.predicate) {
    const value = ctx.formState?.getValue(field.group, wc.predicate.formStateKey);
    if (wc.predicate.formStateKey === KEYS.client) {
      state.addWhereClauseOnClient = false;
    }
    // Deliberately `!==` against a possibly-undefined expectedValue, matching
    // Dart's `!=` on a nullable String.
    if ((value ?? null) !== (wc.predicate.expectedValue ?? null)) {
      return null;
    }
  }

  if (wc.like != null) return { table, column: columnName, like: wc.like };
  if (wc.ge != null) return { table, column: columnName, ge: wc.ge };
  if (wc.le != null) return { table, column: columnName, le: wc.le };

  if (!field || wc.formStateKey == null) {
    // No form to read from: the clause is whatever it declares statically.
    if (wc.defaultValue.length > 0) {
      return { table, column: columnName, values: wc.defaultValue };
    }
    if (wc.joinWith != null) {
      return { table, column: columnName, joinWith: wc.joinWith };
    }
  } else {
    const values = ctx.formState?.getValue(field.group, wc.formStateKey);
    if (values != null) {
      if (typeof values === "string") {
        return { table, column: columnName, values: [values] };
      }
      if (!Array.isArray(values)) {
        throw new Error(
          `form state key "${wc.formStateKey}" holds neither a string nor a list`,
        );
      }
      // An empty list falls through to null: the clause is dropped rather than
      // becoming `IN ()`. This is what makes a cleared selection widen the query
      // instead of emptying it, and it is load-bearing.
      if (values.length > 0) {
        return { table, column: columnName, values };
      }
    } else if (wc.defaultValue.length > 0) {
      return { table, column: columnName, values: wc.defaultValue };
    }
  }

  return null;
}

/** `_addOrWith` (`data_table_source.dart:294`). */
function addOrWith(
  wc: WhereClause,
  data: WhereClausePayload | null,
  ctx: QueryContext,
  state: BuildState,
): WhereClausePayload | null {
  if (wc.orWith && data) {
    data.orWith = makeWhereClause(wc.orWith, ctx, state);
  }
  return data;
}

/**
 * Whether a table's own selection writes `key` into form state: the key it is
 * bound under, or one of the row's other columns (`publishSelection`).
 */
export function publishesKey(
  config: TableConfig,
  field: { group: number; key: string },
  key: string,
): boolean {
  if (field.key === key) return true;
  return config.formStateConfig?.otherColumns.some((c) => c.stateKey === key) ?? false;
}

/**
 * `_makeQuery` (`data_table_source.dart:428`).
 *
 * Key insertion order follows the Dart, so a serialised payload compares equal
 * as text and not merely as a structure.
 */
export function makeQuery(ctx: QueryContext): DataTableAction {
  const config = ctx.config;
  const field = ctx.formField;
  const columns = config.columns;
  const state: BuildState = { addWhereClauseOnClient: true };

  if (ctx.selectedClient == null) {
    state.addWhereClauseOnClient = false;
  }

  let hasClientColumn = false;
  const selectColumns = columns.map((c) => ({
    table: c.table ?? "",
    column: c.name,
    calculatedAs: c.calculatedAs ?? "",
  }));
  for (const col of columns) {
    if (col.name === KEYS.client) hasClientColumn = true;
  }
  if (!hasClientColumn) {
    state.addWhereClauseOnClient = false;
  }

  const msg: DataTableAction = {
    action: config.apiAction,
    withClauses: [],
    fromClauses: [],
    offset: 0,
    limit: 0,
    columns: [],
    sortColumn: "",
    sortColumnTable: "",
    sortAscending: false,
  };

  // WITH clauses, with `{stateVariable}` substitution.
  msg.withClauses = config.withClauses.map((wc) => {
    let stmt = wc.asStatement;
    for (const k of wc.stateVariables) {
      const v = field ? ctx.formState?.getValue(field.group, k) : undefined;
      // The Dart uses RegExp('{$k}') and interpolates the value with `?? 'NULL'`,
      // then strips the quotes off 'NULL' — so an absent variable becomes a bare
      // SQL NULL. Reproduced, quirk included.
      stmt = stmt.split(`{${k}}`).join(typeof v === "string" ? v : "NULL");
    }
    stmt = stmt.split("'NULL'").join("NULL");
    return { name: wc.withName, stmt };
  });

  // FROM clauses. An empty tableName is resolved from form state or the route.
  msg.fromClauses = config.fromClauses.map((fc) => {
    let table = fc.tableName;
    if (table === "") {
      const fromState = field
        ? ctx.formState?.getValue(field.group, KEYS.tableName)
        : undefined;
      const v =
        typeof fromState === "string"
          ? fromState
          : firstRouteParam(ctx, KEYS.tableName);
      if (v != null) {
        table = v;
      }
      // The Dart prints "Error: Don't have a table_name!" and carries on with an
      // empty table, producing a query the server rejects. Left as-is: turning it
      // into a throw is a behaviour change, and the table widget is where the user-visible
      // error belongs.
    }
    return fc.asTableName !== ""
      ? { schema: fc.schemaName, table, asTable: fc.asTableName }
      : { schema: fc.schemaName, table };
  });

  if (config.distinctOnClauses.length > 0) {
    msg.distinctOnClauses = config.distinctOnClauses;
  }

  const whereClauses: WhereClausePayload[] = [];
  for (const wc of config.whereClauses) {
    const value = addOrWith(wc, makeWhereClause(wc, ctx, state), ctx, state);
    if (value != null) whereClauses.push(value);
  }

  // The filter lists that apply to named tables only, by field key — see
  // `FILTERS_BY_FIELD` above, which is the one place generic code knows them.
  const source = field && Object.hasOwn(FILTERS_BY_FIELD, field.key) ? FILTERS_BY_FIELD[field.key] : undefined;
  const filters = source?.filters(ctx);
  if (source && filters) {
    for (const original of filters) {
      const wc = source.rewrite ? rewriteTable(original, source.rewrite) : original;
      const value = addOrWith(wc, makeWhereClause(wc, ctx, state), ctx, state);
      if (value != null) whereClauses.push(value);
    }
  }

  // The implicit client filter, added last so an explicit clause on `client`
  // (which cleared the flag above) wins.
  //
  // The Dart indexes `fromClauses[0]` unguarded and would throw on a table with
  // none. All 28 querying tables in the corpus declare at least one — the nine
  // that declare none are the static ones, which never reach this function — so
  // the fallback below is unreachable rather than a behaviour change.
  const firstFromTable = config.fromClauses[0]?.tableName ?? "";
  if (state.addWhereClauseOnClient) {
    whereClauses.push({
      table: firstFromTable,
      column: KEYS.client,
      values: [ctx.selectedClient as string],
    });
  } else if (hasClientColumn) {
    if (field && field.key === KEYS.inputRegistryTable) {
      whereClauses.push({
        table: firstFromTable,
        column: KEYS.client,
        not_in_values: ["Any"],
      });
    }
  }

  if (whereClauses.length > 0) {
    msg.whereClauses = whereClauses;
  }

  msg.offset = ctx.indexOffset;
  msg.limit = ctx.rowsPerPage;

  if (columns.length > 0) {
    msg.columns = selectColumns;
    msg.sortColumn = ctx.sortColumnName;
    msg.sortColumnTable = ctx.sortColumnTableName;
  } else if (ctx.columnNameMaps && ctx.columnNameMaps.length > 0) {
    msg.columns = ctx.columnNameMaps;
    msg.sortColumn = ctx.sortColumnName;
    msg.sortColumnTable = ctx.sortColumnTableName;
  } else {
    // A table that declares no columns learns them from the reply's `columnDef`,
    // and a heading press then names one of those. It is sent, so the server can
    // order by it; before the first reply the name is empty, which asks the
    // server for its default (the table's first column).
    msg.columns = [];
    msg.sortColumn = ctx.sortColumnName;
    msg.sortColumnTable = ctx.sortColumnTableName;
  }

  msg.sortAscending = ctx.sortAscending;

  // **Not from form state when this table's own selection writes the key.** The
  // workspace registry publishes its selected row's `workspace_name`, so reading
  // it back here made a tick change the table's own request: `useDataTable`
  // fetches whenever the request changes, the reply cleared the selection, and
  // the restore put it back a moment later, so the box flickered off and on.
  // The name of a selected row is not a parameter of the query that lists the
  // rows (the server ignores it for the registry, a `jetsapi` table), and no
  // other table publishes the key. The route still supplies it.
  const fromState =
    field && !publishesKey(config, field, KEYS.workspaceName)
      ? ctx.formState?.getValue(field.group, KEYS.workspaceName)
      : undefined;
  const workspaceName =
    fromState != null ? fromState : ctx.routeParams?.[KEYS.workspaceName];
  if (workspaceName != null) {
    msg.workspaceName = Array.isArray(workspaceName)
      ? (workspaceName[0] as string)
      : workspaceName;
  }

  return msg;
}
