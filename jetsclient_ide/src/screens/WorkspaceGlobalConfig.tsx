/**
 * The workspace's *Global Configuration* dialog, the first entry of the
 * *JetStore Workspace* menu (`FLOW_MENU` in `App.tsx`).
 *
 * The global configuration is a schema provider, as JSON, at three levels: the
 * workspace (this dialog), a client (the second step of `clientRegistryUF`) and
 * a client organization (the *Global Configuration* button of that flow's vendor
 * table). Every pipeline run starts from it, below each configuration of the run
 * itself (`jets/compute_pipes/global_config.go`).
 *
 * **A dialog over whatever screen is open, not a screen**, so it is opened by the
 * menu rather than routed to, and it looks as *View Failure Details* does: a form
 * document, one large text box, the default dialog size.
 *
 * **The form is a document beside the screen**
 * (`documents/workspaceGlobalConfig.form.json`), as the Infer Server Admin
 * screen's is, and its actions are TypeScript below for the reason that screen
 * gives: no flow runs here, and a write to an update statement is three lines.
 *
 * The workspace is the deployment's active one (`get_workspace_uri`), and its
 * `workspace_registry` row must exist: the apiserver writes it at start. When it
 * does not, the dialog says so and Save stays disabled, since the update would
 * change no row and report success.
 */

import { useCallback, useEffect, useMemo, useState } from "react";

import { ApiError, type ApiClient } from "../api/client";
import { WorkspaceApi } from "../api/workspace";
import { productionRegistry } from "../actions/registry";
import { FormState } from "../datatable/formState";
import type { TableConfig } from "../datatable/types";
import { useNotifications } from "../shell/notifications";
import { DIALOG_CANCEL, FormDialog } from "../userflow/FormDialog";
import type { FormHost } from "../userflow/FormRenderer";
import { FormDocumentSchema, type Form, type FormAction } from "../userflow/form";
import { validateForm, type FieldError } from "../userflow/validateForm";
import document from "./documents/workspaceGlobalConfig.form.json";

const FORM: Form = FormDocumentSchema.parse(document).forms["workspaceGlobalConfigDialog"]!;
const GROUP = 0;

/** The update statement the dialog posts (`jets/datatable/sql_stmts.go`). */
export const WORKSPACE_GLOBAL_CONFIG_STATEMENT = "update/workspace_global_config";
/** The capability its Save declares, and the server requires. */
export const CLIENT_CONFIG = "client_config";
export const SAVE_ACTION = "workspaceGlobalConfig.save";

const WORKSPACE_NAME = "workspace_name";
const SCHEMA_PROVIDER_JSON = "schema_provider_json";

/** The form declares no tables. */
function noTables(key: string): TableConfig {
  throw new Error(`the global configuration dialog declares no tables, and asked for "${key}"`);
}

type Phase = "loading" | "ready" | "unregistered";

export function WorkspaceGlobalConfig({ api, onClose }: { api: ApiClient; onClose(): void }) {
  const formState = useMemo(() => new FormState(1), []);
  const workspaceApi = useMemo(() => new WorkspaceApi(api), [api]);
  const [phase, setPhase] = useState<Phase>("loading");
  const [busy, setBusy] = useState(false);
  const [errors, setErrors] = useState<FieldError[]>([]);
  const { setError, setStatus } = useNotifications();

  // The json rule is re-checked as the user types, so Save is disabled while
  // the text does not parse.
  useEffect(
    () => formState.subscribe(() => setErrors(validateForm(FORM, formState, GROUP))),
    [formState],
  );

  useEffect(() => {
    let live = true;
    void (async () => {
      try {
        const { name } = await workspaceApi.activeWorkspace();
        const body = await api.dataTable<{ rows?: (string | null)[][] }>({
          action: "read",
          fromClauses: [{ schema: "jetsapi", table: "workspace_registry" }],
          whereClauses: [{ table: "workspace_registry", column: WORKSPACE_NAME, values: [name] }],
          columns: [{ column: WORKSPACE_NAME }, { column: SCHEMA_PROVIDER_JSON }],
          sortColumn: WORKSPACE_NAME,
          sortAscending: true,
          offset: 0,
          limit: 1,
        });
        if (!live) return;
        formState.setValue(GROUP, WORKSPACE_NAME, name);
        const row = Array.isArray(body.rows) ? body.rows[0] : undefined;
        if (name === "" || row === undefined) {
          setPhase("unregistered");
          setError(
            name === ""
              ? "This deployment names no active workspace, so it has no global configuration to set."
              : `Workspace ${name} is not registered yet, so its global configuration cannot be saved: ` +
                  "the apiserver registers it at start.",
          );
          return;
        }
        formState.setValue(GROUP, SCHEMA_PROVIDER_JSON, row[1] ?? null);
        setPhase("ready");
      } catch (cause) {
        if (!live) return;
        setError(cause instanceof Error ? cause.message : String(cause));
        onClose();
      }
    })();
    return () => {
      live = false;
    };
    // Once per opening.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const save = useCallback(async () => {
    const found = validateForm(FORM, formState, GROUP);
    setErrors(found);
    if (found.length > 0) return;
    const raw = formState.getValue(GROUP, SCHEMA_PROVIDER_JSON);
    const name = formState.getValue(GROUP, WORKSPACE_NAME);
    setBusy(true);
    try {
      await api.dataTable({
        action: "insert_rows",
        fromClauses: [{ table: WORKSPACE_GLOBAL_CONFIG_STATEMENT }],
        data: [{ workspace_name: name, schema_provider_json: typeof raw === "string" ? raw : "" }],
      });
      setStatus(`The global configuration of workspace ${String(name)} is saved`);
      onClose();
    } catch (cause) {
      // The server's reason, which for a configuration it refuses names the
      // key or the decoding error, shown over the dialog so the text is kept.
      setError(cause instanceof ApiError || cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  }, [api, formState, onClose, setError, setStatus]);

  const onFormAction = useCallback(
    (action: FormAction) => {
      if (action.action === DIALOG_CANCEL) {
        onClose();
        return;
      }
      if (action.action === SAVE_ACTION) {
        setError(null);
        void save();
      }
    },
    [onClose, save, setError],
  );

  const host: FormHost = {
    formState,
    group: GROUP,
    groupCount: 1,
    queryRows: () => undefined,
    queriesLoading: false,
    tableConfig: noTables,
    fetcher: () => {
      throw new Error("the global configuration dialog fetches no tables");
    },
    predicates: productionRegistry.predicates,
    cellFilters: () => ({}),
    onTableAction: () => undefined,
    onFormAction,
    formValid: phase === "ready" && errors.length === 0,
    busy,
  };

  // Drawn once the row is read: a text field reads form state when it mounts,
  // and is not told of a value written after.
  if (phase === "loading") return null;
  return <FormDialog form={FORM} host={host} errors={errors} onDismiss={onClose} />;
}
