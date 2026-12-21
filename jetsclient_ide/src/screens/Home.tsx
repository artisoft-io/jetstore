/**
 * The home screen — Flutter's `/`, this app's `/home`.
 *
 * ## Three tabs, not three tables
 *
 * The screen-migration sizing recorded this screen as *3 tables, 1 dialog*, and
 * that counts configuration rather than what is on screen at once. Flutter's
 * `FormKeys.home` is an **action-less form** whose `formTabsConfig` holds three
 * `FormTabConfig`s, one data-table field each
 * (`jetsclient/lib/modules/form_config_impl.dart`, `FormKeys.home`). Rendering
 * all three would put three `/dataTable` requests on the application's front
 * door where Flutter issues one, so the tabs are reproduced and only the selected
 * one is mounted.
 *
 * ## The tables are form fields, and the filters depend on it
 *
 * **A screen table can never be filtered by `homeFilters` or
 * `dataRegistryFilters`, it was said when the execution details screens were
 * ported, and that is true of a `ScreenOne` and false here.**
 * `makeQuery` splices both only inside `if (field && field.key === …)`
 * (`datatable/query.ts`, `makeQuery`), and their reading — *a table that is not a
 * form field has no `formField`* — is exactly right. What does not carry is the
 * inference: this screen's tables **are** form fields, because the Dart's are,
 * and the field key it compares is `DTKeys.pipelineExecStatusTable` /
 * `DTKeys.inputRegistryTable` — the table's own key.
 *
 * So each `TableView` below is given `field={{group: 0, key: <the table key>}}`,
 * which is `FormDataTableFieldConfig(key: DTKeys.x, dataTableConfig: DTKeys.x)`.
 * **Without it the filters the whole of `homeFiltersUF` exists to set reach
 * nothing and the screen looks correct**, a failure no test of the rows can see.
 * `Home.test.tsx` mutation-tests the field key for that reason.
 *
 * ## Three sources of filter, and only one of them is this screen's
 *
 * | Filter | Set by | Reaches |
 * |---|---|---|
 * | `homeFilters` | `homeFiltersUF`, through `actions/homeFilters.ts` | `pipelineExecStatusTable` |
 * | `dataRegistryFilters` | the same flow | `inputRegistryTable` |
 * | `selectedClient` | the shell's picker (`shell/selectedClient.ts`) | any table with a `client` column — all three here |
 *
 * None of the three is stored on this screen, and that is a design decision of
 * the port, extended: *there is one build, so there is one set of filters*. The two
 * prompt buttons write `homeFilters` through `setIdFilter`, which is the same
 * module.
 *
 * ## The one table that is not translated from the screen corpus
 *
 * `inputRegistryTable` is one of the flows' 37. It is registered in
 * `jetsclient/lib/modules/user_flows/start_pipeline/data_table_config.dart` and
 * rendered here, which is the reverse of the familiar case of a table
 * registered outside the flows and rendered by one. `pipelineExecStatusTable`
 * arrived with the flows' table documents. So this screen's three tables cost **one** translation.
 *
 * ## Four tabs since the Session Registry (2026-11-08)
 *
 * ***Session Registry*** and ***Archived Pipelines*** follow the two above, and
 * neither has a Dart original: both documents are written for the feature and
 * bundled (`datatable/tables/`). Still only the selected tab is mounted and
 * queried. The filter table above gains two rows:
 *
 * | Filter | Set by | Reaches |
 * |---|---|---|
 * | `homeFilters`, table rewritten | the same flow and prompts | `pipelineArchiveTable` |
 * | `sessionRegistryFilters` | this screen's *Set Filters* dialog and *Set Session Id* | `sessionRegistryTable` |
 *
 * **The selected tab is in the address, `?tab=<table key>`**, because two of
 * the four tabs have a *Set Filters* and one of them opens `homeFiltersUF`, which
 * returns here by `returnTo` — and a remounted screen held its tab in
 * state and came back on the first. The address is what the return carries.
 *
 * ***Session Registry*'s *Set Filters* is a dialog on this screen, not a flow**,
 * for two reasons: a flow is a workspace asset that reaches a deployment only
 * through the asset install, and a dialog leaves the user on the tab whose
 * filters they are setting. Its *Delete* runs `deleteSessions`, whose
 * confirmation lists every session the deletion reaches (`actions/sessionDeletion.ts`).
 *
 * **Its *Preview Purge* (2026-11-30) opens `PurgePreviewDialog`**, which asks
 * the server for the scheduled purge's dry run and shows the report; the
 * button's action is an escape that only opens it, through the host's
 * `showPurgePreview` (`actions/purgePreview.ts`).
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";

import { ApiError, type ApiClient } from "../api/client";
import { WorkspaceApi } from "../api/workspace";
import { runAction, type ActionHost, type ActionResult, type PostResult } from "../actions/interpret";
import { productionRegistry } from "../actions/registry";
import { KEEPS_SELECTION } from "../actions/sessionResubmit";
import {
  currentDataRegistryFilters,
  currentHomeFilters,
  currentSessionRegistryFilters,
  savedSessionRegistryFilterState,
  setIdFilter,
  setSessionRegistryIdFilter,
} from "../actions/homeFilters";
import { ActionDocumentSchema, type Action as ActionDef, type ActionDocument } from "../actions/schema";
import { describeUnresolved, resolveEscapes } from "../actions/escapes";
import type { ActionRequest } from "../datatable/actionDispatch";
import { FormState } from "../datatable/formState";
import { TableView } from "../datatable/TableView";
import { fromDocument } from "../datatable/tableTranslate";
import {
  TableConfigDocumentSchema,
  actionRowsOf,
  tableEscapeReferences,
  tablePath,
  type TableConfigDocument,
} from "../datatable/table";
import type { DataTableFetcher } from "../datatable/useDataTable";
import type { ActionConfig, JetsRow, TableConfig } from "../datatable/types";
import { useNotifications } from "../shell/notifications";
import { usePrompts } from "../shell/prompts";
import { selectedClient, subscribeToClient } from "../shell/selectedClient";
import { FormDialog, isDialogCancel, useFormDialog } from "../userflow/FormDialog";
import { FormDocumentSchema, type Form, type FormAction, type FormDocument } from "../userflow/form";
import { RELOAD_HINT, formEscapeReferences, isUnknownEnumeratedValue } from "../userflow/store";
import { cellFiltersOf } from "../actions/cellFilters";
import { runCustomButton, withCustomButtons } from "../actions/pipelineStatusButtons";
import { browserWriteClipboard, fetchStageFileThrough } from "../actions/stageClipboard";
import { TextDialog } from "../components/TextDialog";
import { PurgePreviewDialog } from "../components/PurgePreviewDialog";
import { validateAllGroups, type FieldError } from "../userflow/validateForm";
import { inAppPath, unservedScreenMessage, withReturnTo } from "./routes";
import { ExecutionPopup, executionPopupFor, type ExecutionPopupRequest } from "./ExecutionPopup";

import actionsJson from "./documents/homeScreen.ua.json";
import formsJson from "./documents/homeScreen.form.json";
import inputRegistryTable from "../datatable/tables/inputRegistryTable.tc.json";
import sessionRegistryTable from "../datatable/tables/sessionRegistryTable.tc.json";
import pipelineArchiveTable from "../datatable/tables/pipelineArchiveTable.tc.json";
import srProcessTable from "../datatable/tables/srProcessTable.tc.json";

/**
 * The three tabs, in the Dart's order, with the Dart's labels.
 *
 * The order is `formTabsConfig`'s and the labels are its `FormTabConfig.label`s —
 * not the tables' own `label`s, which differ: the second tab is *Pipeline
 * Execution Status* and its table's label is the same, while the third is *Data
 * Registry* and its table's is *File and Domain Table Registry*. Two names for
 * one thing, in the Dart, and this reproduces both because the tab strip and the
 * table caption are both visible.
 */
const TABS = [
  /*
    **First and default**, and relabelled *Pipelines
    Status*: the tab strip's label is the tab's, not the table's, which is why
    this line changes and the document does not.

    **`caption: ""` is the rest of that request and it is here rather than in the
    document.** The report asks for the table's own caption to be emptied, and
    an earlier change tried that in `pipelineExecStatusTable.tc.json` and backed out:
    `homeFiltersUF` renders the same document out of the workspace, so emptying
    its `label` takes the caption off the flow too. The tab strip above names
    this table and the caption repeats it; nothing names it in the flow. So the
    suppression is a property of *this screen's* render of the document, which is
    what a per-tab field says and what a shared document cannot.
  */
  { key: "pipelineExecStatusTable", label: "Pipelines Status", document: null, caption: "" },
  /*
    **The first tab's document is not bundled**, and it is the only table in
    either corpus with two kinds of consumer: `homeFiltersUF` draws it from the
    workspace and this screen draws it here. It was committed twice for a day —
    once under `jets/workspace_assets/table_configs/` and once beside its
    neighbours — with a test asserting the copies agreed, which is a guard rather
    than a fix. One copy, read from where the flow reads it.

    ~~**Leaving, but not yet.**~~ **Gone.** *File Loader Status* sat between
    these two until its destination existed; it is now `/fileLoaderStatus` and is
    reached from `fileMappingUF`'s *Loader Status* button (`FileLoaderStatus.tsx`).
    Two tabs rather than three, and the screen's own comment about issuing one
    query rather than three is now one rather than two.
  */
  { key: "inputRegistryTable", label: "Data Registry", document: inputRegistryTable, caption: null },
  /*
    **Third and fourth, the Session Registry (2026-11-08).** Each tab's
    caption is emptied as *Pipelines Status*'s is, and for its reason: the tab
    strip names the table. Unlike that one, these documents are this screen's
    alone, so the label could have been left out of them — it is kept, because a
    document's label is what a reader of the document sees first.
  */
  { key: "sessionRegistryTable", label: "Session Registry", document: sessionRegistryTable, caption: "" },
  { key: "pipelineArchiveTable", label: "Archived Pipelines", document: pipelineArchiveTable, caption: "" },
] as const;

/**
 * The tables a dialog of this screen draws, which are no tab's: the Session
 * Registry filters' process list (2026-11-12). They are parsed and
 * configured with the tabs' so a `dataTable` field finds its configuration.
 */
const DIALOG_TABLES = [{ key: "srProcessTable", document: srProcessTable }] as const;

/** The tab the address names, or the first: an unknown key is not an error. */
const tabIndexOf = (key: string | null): number => {
  const index = TABS.findIndex((t) => t.key === key);
  return index < 0 ? 0 : index;
};

/** The Session Registry filter dialog, which this screen seeds from the last answers. */
const SESSION_REGISTRY_FILTERS_DIALOG = "sessionRegistryFiltersDialog";

/** What *Set Session Id* asks on Session Registry, which also takes a range. */
const SESSION_REGISTRY_ID_PROMPT =
  "Enter session IDs comma separated, or a range from..to (either end may be empty, as 1000.. or ..2000)";

/** The tab whose document comes from the workspace. */
const WORKSPACE_TABLE = "pipelineExecStatusTable";

/** One group, shared with the dialog — the workspace registry's decision, and the Dart's. */
const GROUP = 0;

/**
 * Whether an action leaves the tables as they are, and their selection with
 * them: it writes, and every write says `refresh: false`. An escape's writes
 * are a `post` step's for this when the escape is one `KEEPS_SELECTION` names
 * (*Resubmit as Pending*, 2026-12-20); any other escape still refreshes.
 */
const keepsSelection = (action: ActionDef | undefined): boolean => {
  const writes = action?.steps.filter((step) => step.do === "post" || step.do === "escape") ?? [];
  return (
    writes.length > 0 &&
    writes.every(
      (step) =>
        (step.do === "post" && step.refresh === false) ||
        (step.do === "escape" && KEEPS_SELECTION.has(step.name)),
    )
  );
};

/** The screen key, which names its documents and its action-document scope. */
const SCREEN_KEY = "homeScreen";

/**
 * The five documents, parsed once at module load.
 *
 * Parsed rather than cast, for the workspace registry's stated reason: a document that does not
 * satisfy its schema fails in every test that imports this module rather than
 * when a user presses a button.
 */
const parsed = {
  forms: FormDocumentSchema.safeParse(formsJson),
  actions: ActionDocumentSchema.safeParse(actionsJson),
  tables: [...TABS.filter((tab) => tab.document !== null), ...DIALOG_TABLES].map((tab) => ({
    key: tab.key,
    result: TableConfigDocumentSchema.safeParse(tab.document),
  })),
};

/** Findings from parsing and from resolving escape names, for the banner. */
/**
 * One parsed table, as `parsed.tables` holds them, so a workspace-loaded document
 * can join the bundled ones for every check below.
 */
type ParsedTable = { key: string; result: ReturnType<typeof TableConfigDocumentSchema.safeParse> };

/**
 * The bundled tables, plus the workspace one when it has arrived.
 *
 * **Every check in `documentFindings` needs all three and two of them are only
 * meaningful on the third.** `pipelineExecStatusTable` is the only table on this
 * screen whose actions include a `doAction` — `resubmitPipeline` — so a findings
 * pass that ran over the two bundled documents would resolve nothing and report
 * nothing, which reads exactly like a pass. That is why the parameter is
 * threaded through rather than the check being left at module scope.
 */
const tablesWith = (workspaceTable: TableConfigDocument | null): ParsedTable[] =>
  workspaceTable === null
    ? parsed.tables
    : [
        ...parsed.tables,
        { key: WORKSPACE_TABLE, result: TableConfigDocumentSchema.safeParse(workspaceTable) },
      ];

export function documentFindings(workspaceTable: TableConfigDocument | null = null): string[] {
  const tables = tablesWith(workspaceTable);
  const findings: string[] = [];
  for (const [name, result] of [["forms", parsed.forms], ["actions", parsed.actions]] as const) {
    if (!result.success) {
      for (const issue of result.error.issues) {
        findings.push(`${name}: ${issue.path.join("/")} — ${issue.message}`);
      }
    }
  }
  for (const table of tables) {
    if (!table.result.success) {
      for (const issue of table.result.error.issues) {
        findings.push(`${table.key}: ${issue.path.join("/")} — ${issue.message}`);
      }
    }
  }
  if (findings.length > 0) return findings;

  const references = [
    ...formEscapeReferences(parsed.forms.data as FormDocument, SCREEN_KEY),
    ...tables.flatMap((table) =>
      tableEscapeReferences(table.result.data as TableConfigDocument).map((r) => ({
        ...r,
        at: `${table.key}.tc.json${r.at}`,
      })),
    ),
  ];
  for (const [name, action] of Object.entries((parsed.actions.data as ActionDocument).actions)) {
    action.steps.forEach((step, index) => {
      if (step.do === "escape") {
        references.push({ kind: "actions", name: step.name, at: `/actions/${name}/steps/${index}` });
      }
      if (step.do === "query") {
        references.push({ kind: "queries", name: step.name, at: `/actions/${name}/steps/${index}` });
      }
    });
  }

  /**
   * **The check a document-level check cannot make**, and it is the one that
   * would have caught the cell-filter mistranslation had it existed sooner: every
   * `doAction` on any of the three tables must name an entry in *this screen's*
   * action document. `tableEscapeReferences` reports escape names; an
   * `actionName` is a reference into a different document and nothing resolved
   * it. `pipelineExecStatusTable`'s `resubmitPipeline` is the only one.
   */
  const declared = new Set(Object.keys((parsed.actions.data as ActionDocument).actions));
  for (const table of tables) {
    const document = table.result.data as TableConfigDocument;
    if (document.source !== "query") continue;
    // Every row, the third included — `actionRowsOf`.
    for (const [row, actions] of actionRowsOf(document)) {
      actions.forEach((action, index) => {
        if (action.action === "doAction" && !declared.has(action.actionName ?? "")) {
          findings.push(
            `${table.key}.tc.json/${row}/${index}: "${action.actionName}" is in no action of ${SCREEN_KEY}.ua.json`,
          );
        }
      });
    }
  }

  const message = describeUnresolved(resolveEscapes(references, productionRegistry));
  if (message !== null) findings.push(message);
  return findings;
}

export function Home({ api }: { api: ApiClient }) {
  const routeParams = useParams();
  const navigate = useNavigate();
  /** Where a flow opened from this screen should return to. */
  const location = useLocation();
  const here = `${location.pathname}${location.search}`;
  const { setError, setStatus } = useNotifications();
  const prompts = usePrompts();

  const [search, setSearch] = useSearchParams();
  const tab = tabIndexOf(search.get("tab"));
  const setTab = useCallback(
    (index: number) =>
      setSearch(
        (previous) => {
          const next = new URLSearchParams(previous);
          if (index === 0) next.delete("tab");
          else next.set("tab", TABS[index]!.key);
          return next;
        },
        { replace: true },
      ),
    [setSearch],
  );
  const [busy, setBusy] = useState(false);
  const [errors, setErrors] = useState<FieldError[]>([]);
  const [stateVersion, setStateVersion] = useState(0);

  const formState = useMemo(() => new FormState(), []);
  const dialog = useFormDialog();
  /**
   * The open dialog's own form state, or null when none is open.
   *
   * **A new one on every open, since 2026-11-05.**
   * Until then the dialog wrote into `formState`, the group the tables publish
   * their selections to, and nothing cleared its keys on close. So *Put Schema
   * Event* reopened holding the json of the previous open, after Save as after
   * Cancel, and a second Save put the same event again. This is the shape
   * `FlowRunner`, `RuleConfig`, `UserAdmin` and `ProcessErrors` already use: the
   * dialog is seeded from its resolved `navigationParams` and nothing else, and
   * is discarded when it closes. `useFormDialog` deliberately does not own form
   * state (see `FormDialog.tsx`), which is why this is the screen's to do.
   */
  const [dialogState, setDialogState] = useState<FormState | null>(null);
  /** The state a dialog's fields and actions read: the dialog's while one is open. */
  const activeState = dialogState ?? formState;
  /**
   * The text a refused clipboard write fell back to, or null. The
   * clipboard buttons hand it to the host's `showText`; `TextDialog` shows it.
   */
  const [shownText, setShownText] = useState<{ title: string; text: string } | null>(null);
  /** Whether Session Registry's *Preview Purge* dialog is open; it runs the preview. */
  const [purgePreviewOpen, setPurgePreviewOpen] = useState(false);
  /**
   * The run's execution details, process errors or stats on screen, or null.
   * A pop-up since 2026-11-28 rather than a navigation, so the selected run,
   * the page and the sort are still here when it closes (`ExecutionPopup.tsx`).
   */
  const [executionPopup, setExecutionPopup] = useState<ExecutionPopupRequest | null>(null);
  /** The deployment's custom buttons, from sign-in. */
  const customButtons = api.currentUser?.customButtons ?? [];

  /**
   * The one table this screen reads from the workspace, and its failure.
   *
   * `null` while it is in flight, which is why the tab renders a placeholder
   * rather than an empty table: an empty `TableConfig` would draw a table with no
   * columns and say nothing, and this screen is the app's front door.
   */
  const [workspaceTable, setWorkspaceTable] = useState<TableConfigDocument | null>(null);
  const [workspaceFinding, setWorkspaceFinding] = useState<string | null>(null);

  const workspaceApi = useMemo(() => new WorkspaceApi(api), [api]);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        // The deployment's workspace, not the IDE's picker — `FlowRunner` reads
        // the same table under the same rule, and the two must agree about which
        // workspace they mean or they are not sharing a document at all.
        const active = await workspaceApi.activeWorkspace();
        const file = await workspaceApi.readWorkspaceDocument(
          active.name,
          tablePath(WORKSPACE_TABLE),
        );
        const parsedTable = TableConfigDocumentSchema.safeParse(JSON.parse(file.content));
        if (cancelled) return;
        if (!parsedTable.success) {
          // The one document here that is read at run time rather than bundled,
          // so the only one that can be newer than this page's schemas: a
          // refusal of a value it does not know says to reload, as a flow's does.
          const { issues } = parsedTable.error;
          const hint = issues.some(isUnknownEnumeratedValue) ? `. ${RELOAD_HINT}` : "";
          setWorkspaceFinding(
            `${WORKSPACE_TABLE}.tc.json: ${issues
              .map((i) => `${i.path.join("/")} — ${i.message}`)
              .join("; ")}${hint}`,
          );
          return;
        }
        setWorkspaceTable(parsedTable.data as TableConfigDocument);
      } catch (error) {
        if (cancelled) return;
        // Reported rather than thrown, and with the path in it: the likely causes
        // are a workspace built before these became assets and a deployment whose
        // install did not run, and both are answered by naming the file.
        setWorkspaceFinding(
          `Cannot read ${tablePath(WORKSPACE_TABLE)}: ${
            error instanceof ApiError ? error.message : (error as Error).message
          }`,
        );
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [workspaceApi]);

  const findings = useMemo(
    () => [...documentFindings(workspaceTable), ...(workspaceFinding === null ? [] : [workspaceFinding])],
    [workspaceTable, workspaceFinding],
  );
  const forms = parsed.forms.success ? parsed.forms.data.forms : {};
  const actions = parsed.actions.success ? parsed.actions.data.actions : {};
  /**
   * The tables this screen draws, with this screen's caption where it has one.
   *
   * **The override is in the memo rather than in the JSX**, which is not style:
   * `useDataTable` seeds its label state from `config.label` and keys its fetch
   * effect on the serialised payload, so a `config` object rebuilt every render
   * would be a new identity inside both. Memoised on the one input that can move
   * it, exactly as `TableScreen` does for the same reason.
   *
   * A `caption` of `""` empties it; `null` means the document's own label stands.
   * The server can still replace a label in a `/dataTable` response, which no
   * query on this screen does — the two sites that set one are the raw-query and
   * file-preview paths (`jets/datatable/data_table_action.go`).
   */
  const configs = useMemo(
    () =>
      tablesWith(workspaceTable).reduce<Record<string, TableConfig>>((acc, table) => {
        if (!table.result.success) return acc;
        const caption = TABS.find((t) => t.key === table.key)?.caption ?? null;
        // The custom buttons, on Pipeline Status only; the document cannot carry
        // them. `FlowRunner` does the same through the same helper,
        // so every screen drawing that table draws them.
        const config = withCustomButtons(fromDocument(table.key, table.result.data), customButtons);
        return { ...acc, [table.key]: caption === null ? config : { ...config, label: caption } };
      }, {}),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [workspaceTable, JSON.stringify(customButtons)],
  );

  useEffect(() => formState.subscribe(() => setStateVersion((n) => n + 1)), [formState]);
  useEffect(
    () => (dialogState === null ? undefined : dialogState.subscribe(() => setStateVersion((n) => n + 1))),
    [dialogState],
  );

  /**
   * Re-render when the shell's client picker moves.
   *
   * The picker writes a module store the query builder reads, so nothing else
   * tells this screen that its tables' queries changed. Bumping the same counter
   * the form state bumps is deliberate: both feed `contextKey` below, and one
   * signal for "something the query depends on moved" is easier to reason about
   * than two.
   */
  useEffect(() => subscribeToClient(() => setStateVersion((n) => n + 1)), []);

  const fetcher: DataTableFetcher = useCallback((payload) => api.dataTable(payload), [api]);
  const queryPost = useCallback(
    (payload: Record<string, unknown>) =>
      api.dataTable<{ result_map?: Record<string, unknown> }>(payload),
    [api],
  );

  /**
   * The query context all three tables are built with.
   *
   * **Keyed on the contents rather than on `stateVersion`.** The workspace registry found
   * that rebuilding this object on every form-state change refetches on every
   * *selection* — the rows come back identical, the restore is guarded on the row
   * set having changed and does not run, and the selection is lost, so every
   * row-gated button stays dead. This screen has five such buttons on one table
   * and would have met it immediately.
   *
   * `stateVersion` is still read, because the values below are pulled out of
   * module stores that only notify through it; what is keyed is the serialised
   * result.
   */
  const client = selectedClient();
  const homeFilters = currentHomeFilters();
  const dataRegistryFilters = currentDataRegistryFilters();
  const sessionRegistryFilters = currentSessionRegistryFilters();
  void stateVersion;
  const contextKey = JSON.stringify([
    routeParams,
    client,
    homeFilters,
    dataRegistryFilters,
    sessionRegistryFilters,
  ]);
  const tableContext = useMemo(
    () => ({
      routeParams: routeParams as Record<string, string | undefined>,
      selectedClient: client,
      homeFilters,
      dataRegistryFilters,
      sessionRegistryFilters,
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [contextKey],
  );

  const currentForm: Form | null =
    dialog.request === null ? null : (forms[dialog.request.form] ?? null);

  const host: ActionHost = useMemo(
    () => ({
      // No step of this screen's one action queries, and `documentFindings`
      // refuses the screen if one appears without a registered statement — so
      // this throws rather than reporting an empty result, as `FlowRunner` does.
      query: async (name: string) => {
        throw new Error(`named query "${name}" is not registered in this build`);
      },
      validate: () => {
        if (currentForm === null) return true;
        // The form's named validator as well as its rules, since the Session
        // Registry filter dialog (2026-11-08) is the first form here to name one.
        const validator =
          currentForm.validator === undefined
            ? undefined
            : productionRegistry.validators[currentForm.validator];
        const found = validateAllGroups(
          currentForm,
          activeState,
          GROUP,
          validator === undefined ? undefined : { validate: validator, flowKey: SCREEN_KEY },
        );
        setErrors(found);
        return found.length === 0;
      },
      // The detail is a confirmation's computed list — *Delete*'s sessions.
      confirm: (message: string, detail?: string) => prompts.confirm(message, detail),
      post: async (request): Promise<PostResult> => {
        try {
          // The body for an escape whose message is the answer (*Resubmit as
          // Pending*'s); a `post` step drops it.
          const body = await api.endpoint<unknown>(request.endpoint, request.body);
          return { statusCode: 200, body };
        } catch (error) {
          if (error instanceof ApiError) return { statusCode: error.status, error: error.message };
          return { statusCode: 500, error: error instanceof Error ? error.message : String(error) };
        }
      },
      read: async (request, onRefused) => {
        try {
          const body = await api.endpoint<{ rows?: unknown }>(request.endpoint, request.body);
          return Array.isArray(body.rows) ? (body.rows as JetsRow[]) : [];
        } catch (error) {
          // The server's text, for an escape that can show it (the session
          // deletion preview's 404 names the session no longer registered).
          onRefused?.(error instanceof Error ? error.message : String(error));
          return null;
        }
      },
      // The clipboard buttons: the file comes back through the
      // API client because `post` above keeps only the status.
      fetchStageFile: fetchStageFileThrough(api),
      writeClipboard: browserWriteClipboard,
      showText: (title, text) => setShownText({ title, text }),
      showPurgePreview: () => setPurgePreviewOpen(true),
      download: (fileName, content) => {
        const url = URL.createObjectURL(new Blob([content], { type: "text/csv" }));
        const anchor = document.createElement("a");
        anchor.href = url;
        anchor.download = fileName;
        anchor.click();
        URL.revokeObjectURL(url);
      },
      notify: (level, message) => (level === "error" ? setError(message) : setStatus(message)),
      // *Resubmit as Pending*'s notification when a run was copied with another
      // pipeline configuration, as FlowRunner shows a save with warnings.
      warn: (message) => setStatus(message, "warn"),
      setBusy,
      // A screen has no states and nothing to close but its dialog — the registry's two
      // inert seams, for the same reason.
      goToState: () => {},
      close: () => dialog.close("ok"),
      userEmail: () => api.currentUser?.email ?? "",
      now: () => Date.now(),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [api, currentForm, activeState, queryPost, setError, setStatus, dialog.close, prompts],
  );

  /**
   * **The whole `ActionResult`, not only its message, since 2026-10-01**
   * Until then this screen's one
   * dialog was a viewer, and `message === null` could only mean the action ran.
   * *Put Schema Event* opens with a `validate` step, and a failed validation also
   * returns a null message — with `completed: false`. Reading the message alone
   * closed the dialog over the field errors it had just drawn, the defect
   * `WorkspaceRegistry.tsx` met first; that screen remembers the halt in a ref, and
   * this one can read it off the result because the result is in hand.
   */
  const runNamedAction = useCallback(
    async (name: string): Promise<ActionResult> => {
      const action = actions[name];
      if (action === undefined) {
        throw new Error(`action "${name}" is not in this screen's action document`);
      }
      // The dialog's state while one is open, so *Put Schema Event*'s Save reads
      // the json typed into this open and no other; the screen's otherwise.
      return runAction({
        action,
        host,
        formState: activeState,
        field: { group: GROUP, key: name },
        registry: productionRegistry,
        flowKey: SCREEN_KEY,
      });
    },
    [actions, host, activeState],
  );

  const onTableAction = useCallback(
    (request: ActionRequest, action: ActionConfig) => {
      void (async () => {
        setError(null);
        try {
          // A deployment's custom button names no entry in this screen's action
          // document — it is not authored anywhere — so it runs the clipboard
          // mechanism directly with its own spec.
          const custom = runCustomButton(
            customButtons,
            action,
            { formState, group: GROUP, flowKey: SCREEN_KEY },
            host,
          );
          if (custom !== undefined) {
            setBusy(true);
            const outcome = await custom;
            if (outcome !== null) setError(outcome);
            return;
          }
          switch (request.kind) {
            case "runAction": {
              setBusy(true);
              const outcome = (await runNamedAction(request.name)).message;
              if (outcome !== null) setError(outcome);
              // A refresh clears the selection, so an action whose writes change
              // no row on screen keeps it: *Resubmit as Pending*, whose sessions
              // are often the next ones to delete (2026-11-12).
              if (!keepsSelection(actions[request.name])) formState.requestRefresh();
              return;
            }
            case "navigate": {
              /**
               * **In-app when this app serves the screen, and into Flutter when
               * it does not.** `configScreenPath` is a Flutter route template;
               * five of them are React routes now, and `screens/routes.ts` is
               * the one place that says which. Sending them all to Flutter is
               * what every screen did until this one, and it is what would have
               * left the execution details screens unreachable — they are entered from
               * this table and from nothing else.
               */
              // *View Execution Details*, *View Process Errors* and *View
              // Execution Stats* open over this screen rather than leaving it
              // (2026-11-28): coming back with *Back* re-mounted Home and lost the
              // selected run. See `ExecutionPopup.tsx`.
              const popup = executionPopupFor(action.configScreenPath, request.params);
              if (popup !== null) {
                setExecutionPopup(popup);
                return;
              }
              const internal = inAppPath(action.configScreenPath, request.params);
              // A flow this button opens comes back here rather than to
              // the Workspace IDE. A no-op for the screens, which do not read it.
              if (internal !== null) void navigate(withReturnTo(internal, here));
              // The `else` was a hand-off to Flutter until Flutter was retired. This
              // screen's `startPipeline` and `setHomeFilters` buttons name flow
              // routes, which is what the second lookup above is for.
              else setError(unservedScreenMessage(action.label, request.path));
              return;
            }
            case "openDialog": {
              // The resolved `navigationParams` are seeded into a *new* state
              // for this open, because the dialog's fields read them by key —
              // that is what makes a column index mean anything. They were
              // seeded into the shared group until 2026-11-05, which
              // is what let a dialog's own fields survive its close.
              const seeded = new FormState();
              for (const [key, value] of Object.entries(request.params)) {
                seeded.setValue(GROUP, key, value);
              }
              // The Session Registry filters reopen with the answers that set
              // them, as `homeFiltersUF` does through its initializer.
              if (request.form === SESSION_REGISTRY_FILTERS_DIALOG) {
                for (const [key, value] of Object.entries(savedSessionRegistryFilterState())) {
                  seeded.setValue(GROUP, key, value);
                }
              }
              setDialogState(seeded);
              setErrors([]);
              setBusy(false);
              const outcome = await dialog.open({ form: request.form, params: request.params });
              setDialogState(null);
              // **A refresh on `ok`, since 2026-11-05.** `showFailureDetailsDialog`
              // is a viewer that only ever closes with `cancel`. *Put Schema
              // Event*'s `post` step still requests a refresh on a 200, but it
              // now requests it of the dialog's state, which no table watches —
              // so the screen asks its own.
              if (outcome === "ok") formState.requestRefresh();
              return;
            }
            case "runActionThenDialog":
              // No configuration on this screen is of this kind; reaching it
              // would be a document this screen does not have.
              setError(`"${action.label}" runs an action and opens a dialog, which this screen does not configure`);
              return;
            case "escape": {
              const escape = productionRegistry.actions[request.name];
              if (escape === undefined) {
                setError(`"${action.label}" needs the ${request.name} escape, which is not in this build`);
                return;
              }
              setBusy(true);
              await escape({ formState, group: GROUP, flowKey: SCREEN_KEY }, host);
              formState.requestRefresh();
              return;
            }
            case "promptFilter": {
              // ~~**`window.prompt`, which is what the Dart's `showGetInputDialog`
              // is**~~ — one `TextField` with CANCEL and OK
              // (`jetsclient/lib/components/dialogs.dart`, `showGetInputDialog`).
              // A design decision of the port: these are a request kind rather than a dialog,
              // and they were never blocked on the dialog host.
              // **Corrected 2026-10-02: the app's
              // own prompt, not the browser's**, which the embedded browser pane
              // never displays — `window.prompt` returned null there and the
              // button did nothing. Same contract: null is Cancel.
              /*
                **Session Registry's *Set Session Id* is its own**: it filters
                that tab's list and takes a range, and a range it
                refuses is said rather than sent (`setSessionRegistryIdFilter`).
                The request does not name its table, so the open tab does —
                the one tab mounted is the one whose bar was pressed.
              */
              const onSessionRegistry =
                TABS[tab]!.key === "sessionRegistryTable" && request.column === "session_id";
              const answer = await prompts.prompt(
                onSessionRegistry ? SESSION_REGISTRY_ID_PROMPT : request.prompt,
              );
              if (answer === null) return;
              if (onSessionRegistry) {
                const refusal = setSessionRegistryIdFilter(answer);
                if (refusal !== null) {
                  setError(refusal);
                  return;
                }
              } else {
                setIdFilter(request.column, answer);
              }
              formState.notifyListeners();
              formState.requestRefresh();
              return;
            }
          }
        } catch (error) {
          setError(error instanceof Error ? error.message : String(error));
        } finally {
          setBusy(false);
        }
      })();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [dialog, formState, host, navigate, prompts, runNamedAction, setError, tab, JSON.stringify(customButtons)],
  );

  const onFormAction = useCallback(
    (action: FormAction) => {
      // Every button of this screen's one dialog is the standard Close, whose
      // key is `dialogCancel` — the dialog's, not the action document's.
      // **Two dialogs since 2026-10-01**: *Put Schema Event*'s Save runs
      // `putSchemaEvent` from the action document, and its Cancel is the same
      // `dialogCancel`.
      if (isDialogCancel(action)) {
        dialog.close("cancel");
        return;
      }
      void (async () => {
        setBusy(true);
        try {
          const { message: outcome, completed } = await runNamedAction(action.action);
          if (outcome !== null) {
            setError(outcome);
            dialog.close("failed");
            return;
          }
          // Stopped by the user — a failed `validate` — so the form and its field
          // errors stay on screen to be corrected. See `runNamedAction`.
          if (!completed) return;
          dialog.close("ok");
        } catch (error) {
          setError(error instanceof Error ? error.message : String(error));
          dialog.close("failed");
        } finally {
          setBusy(false);
        }
      })();
    },
    [dialog, runNamedAction, setError],
  );

  if (findings.length > 0) {
    return (
      <main className="screen">
        <h1>JetStore Workspace</h1>
        <div className="banner banner-error" role="alert">
          <div>
            <p>This screen&apos;s documents cannot be loaded.</p>
            <ul>
              {findings.map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
          </div>
        </div>
      </main>
    );
  }

  const active = TABS[tab]!;

  return (
    <main className="screen">
      {/*
        `ScreenConfig(key: ScreenKeys.home)` sets `appBarLabel: 'JetStore
        Workspace'` and `title: ''`, so the Flutter screen shows no title row and
        the tab strip is the top of the page. The heading here is the app bar's
        label, which this shell's brand does not repeat per screen.
      */}
      <h1>JetStore Workspace</h1>

      <div className="tabstrip" role="tablist" aria-label="Home">
        {TABS.map((entry, index) => (
          <button
            key={entry.key}
            type="button"
            role="tab"
            id={`tab-${entry.key}`}
            aria-selected={index === tab}
            aria-controls={`panel-${entry.key}`}
            className={`tab${index === tab ? " is-active" : ""}`}
            onClick={() => setTab(index)}
          >
            {entry.label}
          </button>
        ))}
      </div>

      {/*
        **Only the selected tab is mounted**, which is what keeps the front door
        at one request. Keyed by the table so a tab change remounts rather than
        reconciling — two tabs' subtrees are structurally identical, which is the
        reconciliation trap `FlowRunner` documents at its `FormRenderer`.
      */}
      <div
        className="tabpanel"
        role="tabpanel"
        id={`panel-${active.key}`}
        aria-labelledby={`tab-${active.key}`}
      >
        {configs[active.key] === undefined ? (
          /*
            **Only reachable for the workspace-loaded tab, and only before it
            arrives.** The two bundled tabs have a config at module load; this one
            has one when the read returns. A failure is not here — it is a finding,
            and the banner above returns early.
          */
          <p className="muted" role="status">
            Loading {active.label}…
          </p>
        ) : (
          <TableView
            key={active.key}
            config={configs[active.key]!}
            field={{ group: GROUP, key: active.key }}
            formState={formState}
            fetcher={fetcher}
            context={tableContext}
            predicates={productionRegistry.predicates}
            cellFilters={cellFiltersOf(
              tablesWith(workspaceTable).find((t) => t.key === active.key)!.result.data!,
            )}
            onAction={onTableAction}
          />
        )}
      </div>

      {shownText !== null && (
        <TextDialog title={shownText.title} text={shownText.text} onClose={() => setShownText(null)} />
      )}

      {purgePreviewOpen && <PurgePreviewDialog api={api} onClose={() => setPurgePreviewOpen(false)} />}

      {executionPopup !== null && (
        <ExecutionPopup api={api} request={executionPopup} onClose={() => setExecutionPopup(null)} />
      )}

      {currentForm !== null && (
        <FormDialog
          form={currentForm}
          errors={errors}
          onDismiss={() => dialog.close("cancel")}
          host={{
            formState: activeState,
            group: GROUP,
            queryRows: () => undefined,
            queriesLoading: false,
            tableConfig: (key: string) => configs[key]!,
            fetcher,
            tableContext,
            predicates: productionRegistry.predicates,
            cellFilters: () => ({}),
            onTableAction,
            onFormAction,
            formValid: true,
            groupCount: 1,
            busy,
          }}
        />
      )}
    </main>
  );
}


