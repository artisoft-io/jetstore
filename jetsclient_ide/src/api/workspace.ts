/**
 * Typed wrappers over the workspace actions of /dataTable.
 *
 * The wire shapes here are not invented; they mirror the Go side:
 *   - the tree node is `wsfile.WorkspaceNode` (jets/datatable/wsfile/visitor.go)
 *   - the actions are the `workspace_*` arms of the switch in
 *     jets/apiserver/api_tables.go
 *   - `file_name` is **url-escaped by the server** when it builds the tree and
 *     url-unescaped again when it reads the file, so it is passed back exactly as
 *     received and never decoded on the way through.
 *
 * Note what is deliberately absent: a size limit. The Flutter client refused to
 * open anything at or above 250,000 bytes because its editor laid the whole
 * document out per frame. CodeMirror virtualises by viewport, so the limit has no
 * reason to exist here and the largest rule file in the corpus (1.18 MB) is
 * unremarkable.
 */

import type { ApiClient } from "./client";

/** Mirrors wsfile.WorkspaceNode. */
export interface WorkspaceNode {
  key: string;
  pageMatchKey: string;
  /** "dir" | "file" | "section" */
  type: string;
  size: number;
  label: string;
  /**
   * The view of `workspace.db` this section's heading shows, absent when there
   * is none. Set on `section` nodes only, and only for the sections whose files
   * the compiler reads — `wsfile.WorkspaceSections` is where the predicate and
   * the three current values live.
   *
   * **Read by `screens/sectionContract.ts` since 2026-08-25**, which is what this
   * paragraph was waiting for. The Workspace IDE shows a workspace from both
   * sides of the compiler: the nodes below a heading are the source files, and
   * the heading itself is a view of the compiled artifact. This app rendered only
   * the first half until 2026-08-25; it now renders `data_model` and `jet_rules`,
   * and `lookups`.
   *
   * **The field was mirrored here before anything read it, and that turned out to
   * be worth it** — the value of a mirror that omits nothing is that the next
   * reader does not have to re-derive the field, and `sectionContract.ts` was that reader. What it
   * does *not* say is whether this app renders a view for the value: the server
   * answers *does this section have one*, `sectionContract.ts` answers *do we draw
   * it*, and an earlier change removed the Flutter client's conflation of the two.
   */
  compiled_view?: string;
  /**
   * Set on a file the IDE shows and does not save, absent otherwise
   * (`wsfile.ReadOnlySuffixes`; a workspace's READMEs, 2026-10-27). The server
   * refuses a save of one too, so this is what keeps the editor from offering it.
   */
  read_only?: boolean;
  /**
   * Set on a file JetStore installs into every workspace, absent otherwise
   * (`wsfile.markInstalledAssets`, 2026-11-27). Such a file is editable: a save
   * is a local override. `installed_note` says what the install does to it and
   * what a save becomes, and the IDE shows it in the tree and when the file
   * opens. The server writes the note, so the wording has one home.
   */
  installed?: boolean;
  installed_note?: string;
  route_path: string;
  route_params: Record<string, string> | null;
  children: WorkspaceNode[] | null;
}

export interface WorkspaceSummary {
  name: string;
  uri: string;
  branch: string;
}

/**
 * The workspace this apiserver is *running*, as opposed to the ones it can edit.
 *
 * `listWorkspaces` reads `jetsapi.workspace_registry` — every workspace a user may
 * open in the IDE. That is the wrong question for a flow: a flow's documents live
 * in the deployment's active workspace, which is the `WORKSPACE` environment
 * variable and is answered by the `get_workspace_uri` action
 * (`DoDataTableAction`, `jets/apiserver/api_tables.go`).
 *
 * `fileKeyLabelRe` comes back in the same response and is the pattern the
 * `fileKeyLabel` cell filter uses (`actions/registry.ts`). The Flutter app reads
 * it here too, at sign-in (`modules/actions/user_delegates.dart:107`,
 * `globalWorkspaceFileKeyLabelRe`); this app had no equivalent until the flow runner needed
 * the workspace name from the same call.
 */
export interface ActiveWorkspace {
  name: string;
  uri: string;
  branch: string;
  /** Empty when the deployment sets no `WORKSPACE_FILE_KEY_LABEL_RE`. */
  fileKeyLabelRe: string;
}

/** A file opened for editing. */
export interface WorkspaceFile {
  /** Url-escaped relative path, exactly as the server issued it. */
  fileName: string;
  /** Human-readable path, for tab labels and titles. */
  label: string;
  content: string;
}

export class WorkspaceApi {
  constructor(private readonly api: ApiClient) {}

  /** The workspaces this user may open, from jetsapi.workspace_registry. */
  async listWorkspaces(): Promise<WorkspaceSummary[]> {
    const body = await this.api.dataTable<{ rows?: unknown[][]; columns?: unknown }>({
      action: "raw_query",
      query:
        "SELECT workspace_name, workspace_uri, workspace_branch " +
        "FROM jetsapi.workspace_registry ORDER BY workspace_name ASC LIMIT 200",
    });
    const rows = Array.isArray(body.rows) ? body.rows : [];
    return rows.map((r) => ({
      name: String(r?.[0] ?? ""),
      uri: String(r?.[1] ?? ""),
      branch: String(r?.[2] ?? ""),
    }));
  }

  /** The workspace this deployment runs — see `ActiveWorkspace`. */
  async activeWorkspace(): Promise<ActiveWorkspace> {
    const body = await this.api.dataTable<{
      workspace_uri?: string;
      workspace_name?: string;
      workspace_branch?: string;
      workspace_file_key_label_re?: string;
    }>({ action: "get_workspace_uri" });
    return {
      name: body.workspace_name ?? "",
      uri: body.workspace_uri ?? "",
      branch: body.workspace_branch ?? "",
      fileKeyLabelRe: body.workspace_file_key_label_re ?? "",
    };
  }

  /** The file tree for a workspace. */
  async fileTree(workspaceName: string): Promise<WorkspaceNode[]> {
    const body = await this.api.dataTable<{
      result_type?: string;
      result_data?: WorkspaceNode[];
    }>({
      action: "workspace_query_structure",
      fromClauses: [{ table: "workspace_file_structure" }],
      workspaceName,
      data: [{ workspace_name: workspaceName }],
    });
    if (body.result_type !== "workspace_file_structure" || !Array.isArray(body.result_data)) {
      return [];
    }
    return body.result_data;
  }

  async readFile(workspaceName: string, node: WorkspaceNode): Promise<WorkspaceFile> {
    const fileName = fileNameOf(node);
    if (!fileName) throw new Error(`${node.label} is not a file`);
    const body = await this.api.dataTable<{ file_content?: string }>({
      action: "get_workspace_file_content",
      workspaceName,
      data: [{ ...(node.route_params ?? {}), file_name: fileName }],
    });
    return {
      fileName,
      label: decodeLabel(fileName),
      content: body.file_content ?? "",
    };
  }

  /**
   * Reads a file by its path, without a tree node.
   *
   * **`readFile` above cannot serve a caller that knows the path**, which is not
   * obvious and cost a defect: it takes a `WorkspaceNode` and starts by asking
   * `fileNameOf`, which returns null for anything whose `type` is not `"file"`.
   * `FlowStore.readText` was constructing `{ label, key } as never` and passing
   * it in — a shape with no `type` — so every load through it would have thrown
   * *"…is not a file"* against the real API. Nothing said so because the store's
   * tests stub `WorkspaceApi` and their stub keys off `node.key`.
   *
   * A flow's documents are addressed by path and not by browsing, so the honest
   * fix is this method rather than a synthetic node. The tree is still how the
   * *editor* opens a file; it is not how a runner resolves one.
   *
   * The server url-unescapes what it receives (`GetWorkspaceFileContent`,
   * `jets/datatable/workspace_data_table_action.go`), so the path is escaped
   * on the way out — see `queryEscape`.
   */
  async readWorkspaceFile(workspaceName: string, path: string): Promise<WorkspaceFile> {
    const fileName = queryEscape(path);
    const body = await this.api.dataTable<{ file_content?: string }>({
      action: "get_workspace_file_content",
      workspaceName,
      data: [{ workspace_name: workspaceName, file_name: fileName }],
    });
    return { fileName, label: path, content: body.file_content ?? "" };
  }

  /**
   * Reads one flow or table document, for the running app rather than the IDE.
   *
   * **Same content as `readWorkspaceFile`, a different capability, and that is
   * the whole reason it exists.** `get_workspace_file_content` gates on
   * `workspace_ide`, which `jets_init_db.sql` grants to `knowledge_engineer`
   * alone. Once the eleven flows became workspace assets (2026-08-26), the runner read its
   * documents at run time — so opening a flow required the IDE's capability, and
   * `ops_user` and `client_advocate`, the roles the flows are *for*, were refused.
   *
   * `get_workspace_document` serves `user_flows/` and `table_configs/` only, and
   * only the document suffixes each holds, at `jetstore_read`. The server refuses
   * any other path with 403 rather than reporting whether it exists
   * (`documentPathOK`, `jets/datatable/workspace_data_table_action.go`).
   *
   * **Use this for anything the app reads to run.** `readWorkspaceFile` stays the
   * editor's read: it opens any file in the workspace and is right to want the
   * IDE's capability for that.
   */
  async readWorkspaceDocument(workspaceName: string, path: string): Promise<WorkspaceFile> {
    const fileName = queryEscape(path);
    const body = await this.api.dataTable<{ file_content?: string }>({
      action: "get_workspace_document",
      workspaceName,
      data: [{ workspace_name: workspaceName, file_name: fileName }],
    });
    return { fileName, label: path, content: body.file_content ?? "" };
  }

  /**
   * Save. The server validates any `.json` file before writing (it refuses to
   * persist one that will not parse), so a 400 here is frequently a real syntax
   * error in the buffer rather than a transport problem — worth surfacing verbatim.
   *
   * A save the server accepts may still carry **warnings**: findings of the
   * file's validator that do not refuse it, such as a pipeline configuration
   * key the run ignores (`checkWorkspaceFile`,
   * `jets/datatable/workspace_file_validators.go`). The response gained the
   * field in November 2026; a server without it answers no warnings.
   */
  async saveFile(workspaceName: string, fileName: string, content: string): Promise<SaveResult> {
    const body = await this.api.dataTable<{ warnings?: unknown }>({
      action: "save_workspace_file_content",
      workspaceName,
      data: [{ file_name: fileName, file_content: content }],
    });
    return { warnings: Array.isArray(body?.warnings) ? (body.warnings as SaveFinding[]) : [] };
  }

  /**
   * What adding `files` would do, with nothing written: for each file, in the
   * order given, whether it is new, replaces a file, is one the IDE does not
   * list, or is refused and why, and the warnings its save would carry
   * (`check_workspace_files`, `jets/datatable/workspace_add_files.go`). The
   * files are checked together, as an add checks them.
   */
  async checkFiles(workspaceName: string, files: AddedFile[]): Promise<AddedFileResult[]> {
    return addedFileResults(
      await this.api.dataTable<{ files?: unknown }>({
        action: "check_workspace_files",
        workspaceName,
        data: files.map(addedFileRow),
      }),
    );
  }

  /**
   * Add `files` to the workspace, each as an override, exactly as a save writes
   * one (`add_workspace_files`). **All or nothing**: the server refuses the
   * request when any file is refused, or is there and its `replace` is not set,
   * with one line per such file, and writes nothing.
   */
  async addFiles(workspaceName: string, files: AddedFile[]): Promise<AddedFileResult[]> {
    return addedFileResults(
      await this.api.dataTable<{ files?: unknown }>({
        action: "add_workspace_files",
        workspaceName,
        data: files.map(addedFileRow),
      }),
    );
  }
}

/** A file to add: its path in the workspace, its text, and whether it may replace one. */
export interface AddedFile {
  path: string;
  content: string;
  replace?: boolean;
}

/**
 * What an added file is, or would be (`AddedNew` and the rest in
 * `workspace_add_files.go`): `new`, `replaces`, `exists` (is there, and the
 * request did not replace it), `not_listed` (the IDE's tree would not list it)
 * or `refused`.
 */
export type AddedFileStatus = "new" | "replaces" | "exists" | "not_listed" | "refused";

/** Mirrors `AddedFileResult` in `jets/datatable/workspace_add_files.go`. */
export interface AddedFileResult {
  file_name: string;
  path: string;
  status: AddedFileStatus;
  message?: string;
  warnings: SaveFinding[];
}

function addedFileRow(file: AddedFile): Record<string, unknown> {
  return {
    file_name: queryEscape(file.path),
    file_content: file.content,
    replace: file.replace === true,
  };
}

function addedFileResults(body: { files?: unknown } | null | undefined): AddedFileResult[] {
  if (!Array.isArray(body?.files)) return [];
  return (body.files as AddedFileResult[]).map((r) => ({
    ...r,
    warnings: Array.isArray(r.warnings) ? r.warnings : [],
  }));
}

/**
 * Mirrors wsvalidate.Finding (jets/wsvalidate/wsvalidate.go): `path` is a JSON
 * Pointer into the document and `line` a 1-based line, each present only where
 * the finding has one.
 */
export interface SaveFinding {
  severity: "error" | "warning";
  code: string;
  message: string;
  path?: string;
  line?: number;
}

/** What a successful save answers. */
export interface SaveResult {
  warnings: SaveFinding[];
}

/**
 * The text a save's warnings are shown with: a first line naming the file, then
 * one line per warning, its coordinate first where it has one, in the form the
 * server writes a refusal's (`describeFindings`, same file as
 * `checkWorkspaceFile`): `/a/b: message`, `line 12: message`, `/a/b:12: message`.
 */
export function describeSaveWarnings(label: string, warnings: SaveFinding[]): string {
  const lines = warnings.map((w) => {
    let where = w.path ?? "";
    if (w.line && w.line > 0) where = where !== "" ? `${where}:${w.line}` : `line ${w.line}`;
    return where !== "" ? `  ${where}: ${w.message}` : `  ${w.message}`;
  });
  const count = warnings.length === 1 ? "1 warning" : `${warnings.length} warnings`;
  return [`Saved ${label}, with ${count}:`, ...lines].join("\n");
}

/** The escaped relative path for a file node, or null for anything else. */
export function fileNameOf(node: WorkspaceNode): string | null {
  if (node.type !== "file") return null;
  const fromParams = node.route_params?.["file_name"];
  if (typeof fromParams === "string" && fromParams !== "") return fromParams;
  return node.pageMatchKey !== "" ? node.pageMatchKey : null;
}

/**
 * Go's `url.QueryEscape`, which is what the server's tree walk emits and what its
 * read and save paths unescape (`net/url`, and `wsfile/visitor.go`'s
 * `relativeFileName`).
 *
 * `encodeURIComponent` is close and not the same on two characters that matter
 * here: it leaves `/` alone where Go writes `%2F`, and it leaves `+` alone where
 * Go writes `%2B` — and Go's *unescape* reads a bare `+` as a space. A path with
 * a `+` in it would therefore come back naming a different file. Neither
 * character appears in a flow key, which is exactly why this would have been
 * found late rather than never.
 */
export function queryEscape(value: string): string {
  return encodeURIComponent(value)
    .replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)
    .replace(/\//g, "%2F")
    .replace(/%20/g, "+");
}

/** Turn the escaped wire path back into something readable for a tab label. */
export function decodeLabel(escaped: string): string {
  try {
    return decodeURIComponent(escaped.replace(/\+/g, " "));
  } catch {
    return escaped;
  }
}

/** Depth-first walk, used by the tree filter and by the tests. */
export function* walk(nodes: WorkspaceNode[]): Generator<WorkspaceNode> {
  for (const n of nodes) {
    yield n;
    if (n.children) yield* walk(n.children);
  }
}
