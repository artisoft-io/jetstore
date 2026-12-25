/**
 * Tests for the table configuration document.
 *
 * Four things, and they are not the same thing.
 *
 * 1. **The emitted JSON Schema matches the committed artifact**, which is what
 *    Go embeds and enforces at save time. Regenerate with `UPDATE_SCHEMA=1`.
 * 2. **All 37 shipping configurations translate and validate.** The rule the
 *    flow translation set: a real config that fails means the schema is wrong, not the config.
 * 3. **The translation loses nothing.** Round-tripping every configuration back
 *    through `fromDocument` must reproduce it exactly. A forward-only check
 *    cannot see a dropped field — every document would validate and the
 *    behaviour would be quietly gone.
 * 4. **The schema rejects what it claims to reject.** The rules this document
 *    adds over the Dart are asserted here; the negative suite proper carries the
 *    cases both languages run.
 */

import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

import corpus from "./fixtures/table_configs.json";
import screenCorpus from "../screens/fixtures/screen_configs.json";
import {
  TableConfigDocumentSchema,
  actionNamesOf,
  actionRowsOf,
  emitJsonSchema,
  escapeNamesOf,
  tableEscapeReferences,
  tablePath,
  type TableAction,
  type TableConfigDocument,
} from "./table";
import { validateTableActions } from "../userflow/documentSet";
import { ROWS_PER_PAGE, fromDocument, toDocument, toDocuments,
  CORPUS_CORRECTIONS,
} from "./tableTranslate";
import type { TableConfig } from "./types";
import { availability } from "./actionBarModel";
import { FormState } from "./formState";
import { inAppPath } from "../screens/routes";
import { WorkspaceToolbarDocumentSchema } from "../screens/WorkspaceToolbar";
import toolbarJson from "../screens/documents/workspaceIdeToolbar.json";

const artifactPath = fileURLToPath(new URL("./table.schema.json", import.meta.url));
const tablesDir = fileURLToPath(new URL("./tables/", import.meta.url));

/**
 * The other half of the corpus, since the eleven flows moved to workspace assets
 * (2026-08-26).
 *
 * A table document a JetStore flow draws is installed into a workspace by
 * `install_workspace_assets` and read from there by `FlowStore.loadTables`; a
 * table a *screen* draws is imported into this bundle and never leaves it. So the
 * documents this test checks are committed in two directories, and which one a
 * key belongs to is a property of who reads it rather than of this test.
 */
const assetTablesDir = fileURLToPath(
  new URL("../../../jets/workspace_assets/table_configs/", import.meta.url),
);

const committedIn = (dir: string): Set<string> =>
  new Set(
    readdirSync(dir)
      .filter((f) => f.endsWith(".tc.json"))
      .map((f) => f.slice(0, -".tc.json".length)),
  );

/**
 * Where a key's document is committed, as the tree currently says.
 *
 * **Read off disk rather than derived from the key**, because the rule is about
 * the consumer and this file cannot see one: `pipelineExecStatusTable` is drawn by
 * `homeFiltersUF` *and* by the Home screen, so it is committed in both places and
 * a rule that returned one directory would have deleted the other copy on the
 * next regeneration, while this test still wrote the documents. A key in neither
 * directory is new, and was written where the screens' documents go.
 *
 * **Corrected 2026-10-01: no key is committed
 * in both places any more.** Home stopped keeping its copy at 3dc322d5
 * (2026-08-26) and reads the installed document, and `sharedTableDocuments.test.ts`
 * now asserts the two directories share nothing. The reason for reading the
 * directory off disk survives the example: the rule is still about the consumer.
 * And `pipelineExecStatusTable` is no longer emitted here at all — see
 * `HAND_MAINTAINED_KEYS`.
 */
function dirsFor(key: string): string[] {
  const dirs: string[] = [];
  if (committedIn(assetTablesDir).has(key)) dirs.push(assetTablesDir);
  if (committedIn(tablesDir).has(key)) dirs.push(tablesDir);
  return dirs.length > 0 ? dirs : [tablesDir];
}

const tables = (corpus as { tables: Record<string, unknown> }).tables as Record<string, TableConfig>;

/**
 * The one non-flow configuration this directory carries, and why it is here.
 *
 * **A table shared across the flow and screen corpora, arriving as a file.**
 * `pipelineExecStatusTable` is registered on the non-flow side and *rendered* by
 * `homeFiltersUF`'s last state, so that flow cannot be authored without it — `FlowStore.load` reads a document for every table
 * a form names (`userflow/store.ts`, `loadTables`) and refuses the set when one is
 * missing. It is translated out of `screens/fixtures/screen_configs.json` rather
 * than hand-written, for the same reason the 37 are: a document written by hand is
 * a reading of the Dart and a document translated from the corpus is a
 * measurement of it.
 *
 * **The other 27 non-flow tables stay out of this directory until a screen needs
 * them**, which is each screen's decision to make. What this table owes the
 * screens is the *shape* — the schema fields this one needed and the escape names it
 * introduced — and that is what the assertions below pin down.
 *
 * **The Query Tool's table is the third, and it is the one that widened the
 * schema rather than the list.** `queryToolResultSetTable` is the only configuration in either corpus
 * that asks the server for a *statement* rather than for a structure, and
 * translating it cost three schema changes that no earlier reading of the corpus
 * predicted: a query table may declare no `columns` and no `sortColumn` (four of
 * the non-flow 25 do, and the server describes the result instead), a where clause
 * may name no column (one clause of fifty, and it is a gate rather than a
 * predicate), and `requestColumnDef` comes back. **The seam held for the third
 * time and the schema moved for the second**, which is the honest summary: adding
 * the key is cheap and the document is only as cheap as the corpus is uniform.
 *
 * **The workspace registry is the first screen to widen this list, and it did
 * exactly what widening it was said to be.** `workspaceRegistryTable` is the `/workspaces` screen's
 * only table; adding the key is the whole of adding the document, and what it
 * cost was two schema fields — `apiAction` and `enableWhen` — both of which
 * `table.ts` had already named as fields the non-flow corpus sets. The list is a
 * seam and it held.
 *
 * ## The last two, and the last predicted field
 *
 * `wsDataModelFilesTable` and `wsJetRulesFilesTable` cost **one** schema field,
 * `like`, and `table.ts` had named it as the last of the four the screens bring
 * back, used by two of their clauses. Both of those clauses are these two
 * tables'. So the seam held on the reading that is hardest for it: the field was
 * named, the count was named, and two entries plus one optional property were the
 * whole of the translation.
 *
 * **What that does not mean is that the tabs were cheap**, and the gap between
 * the two claims is the useful part. These are the first tables in this list
 * whose *actions* this app draws — a dialog and a row-gated delete — and none of
 * that is in the table document. It is a form document, an action document, two
 * members of `ServerActionSchema` and a third validation rule. **The seam is
 * about translating a configuration, and a configuration is not a screen.**
 *
 * ## Two more, and the seam behaved as advertised
 *
 * `pipelineExecDetailsTable` and `cpipesExecDetailsTable` are the tables of
 * `/executionStatusDetails/:session_id` and `/executionStatsDetails/:session_id`
 * — one screen behind two routes (see `screens/TableScreen.tsx`). The decision
 * to translate non-flow tables said widening this list is the whole of adding a
 * table, and for the second of
 * the two it was: one entry, and the document appeared. For the first it was one
 * entry plus two schema fields, because `error_message` sets `maxLines` and
 * `columnWidth` and the translation refused both.
 *
 * **That is the seam working rather than failing.** `toDocument` throws by name
 * on anything the schema dropped, so the cost of adding a table is bounded by
 * what it actually sets and is discovered at once rather than as a document that
 * silently means less than the Dart.
 *
 * ~~**What "widening the list is the whole of adding a table" understates is the
 * counters, and there are three.** This file's *40*, `jets/userflow`'s
 * `TestShippingTablesValidate` and `jets/datatable`'s
 * `TestShippingTablesPassTheSaveCheck` each hard-code the directory's size, and
 * all three fail on the next table.~~ **Two, and the third was collapsed when the
 * Query Tool table arrived — corrected 2026-08-26.** `TestShippingTablesPassTheSaveCheck` asserts a
 * *lower bound* now, because what it is really testing is `validatorFor`'s
 * dispatch and it had cost two branches a spurious failure. So the counters are
 * this file's two literals and `jets/userflow`'s one.
 *
 * **That the note said three is worth more than the correction.** It was written
 * as a warning about a cost, and the cost went down without the warning noticing —
 * a paragraph naming a number in another package ages the moment that package
 * changes, and nothing here reads it. The exact count still belongs in
 * `jets/userflow`, where the documents are *named*; the reason it belongs there
 * rather than in both is the one written into the test it collapsed.
 *
 * **That is deliberate and should stay**: the two sides emit and validate
 * independently, so a literal on each side is the only assertion that catches a
 * document emitted and not committed, or committed and not emitted. But it makes
 * the true cost *one entry, two counters, and whatever the configuration sets
 * that the schema dropped*.
 */
const screenTables = (screenCorpus as { tables: Record<string, unknown> }).tables as Record<
  string,
  TableConfig
>;
const NON_FLOW_KEYS = [
  // `pipelineExecStatusTable` was the first entry here until 2026-10-01; it is
  // hand-maintained now. See `HAND_MAINTAINED_KEYS`. So is `workspaceRegistryTable`,
  // since the same evening. And `workspaceChangesTable`, since 2026-10-11.
  "pipelineExecDetailsTable",
  "cpipesExecDetailsTable",
  "queryToolResultSetTable",
  "inputLoaderStatusTable",
  "inputTable",
  "inputFileViewerTable",
  "processErrorsTable",
  "inputRecordsFromProcessErrorTable",
  "reteSessionRdfTypeTable",
  "userTable",
  "userRolesTable",
  "ruleConfigv2Table",
  "wsDomainClassTable",
  "wsDataPropertyTable",
  "wsDomainTableTable",
  "wsRuleTermsTable",
  "wsDataModelFilesTable",
  "wsJetRulesFilesTable",
] as const;

/**
 * The two documents in this directory that are **not** translations.
 *
 * `reteSessionEntityKeyTable` and `reteSessionEntityDetailsTable` name a
 * `modelStateHandler`, which the screen corpus records as
 * `hasModelStateHandler: true` and cannot record further: the handler is a Dart
 * closure (`jetsclient/lib/modules/rete_session/model_handlers.dart`) and no
 * corpus contains a closure. So `toDocument` refuses them, deliberately, and
 * these two are written by hand.
 *
 * **They are the boundary of the decision to translate non-flow tables rather
 * than an exception to it.** The decision says a non-flow table is *translated* because "a hand-written
 * document is a reading of the Dart where this is a measurement of it". That
 * holds wherever the corpus carries what the document needs; it stops holding
 * where the configuration's meaning is in code. Naming the boundary is more
 * useful than either restating the rule or quietly departing from it, because
 * the next reader's question is *which of my tables can I translate* and the
 * answer is now checkable: whichever ones `toDocument` does not refuse.
 *
 * **And the hand-authoring is put back under measurement**, which is the part
 * worth copying. `fromDocument` of each is asserted equal to the corpus
 * configuration in every field the corpus can express — see the last case in this
 * file — so what is trusted to a human here is exactly one field per document and
 * every other field is compared against the Dart.
 */
/**
 * **Two pieces of work reached this idea from opposite sides and they stay two
 * lists, reconciled when they merged.** The Rete session tables name a Dart
 * closure the corpus records as a boolean, so `toDocument` refuses them and keeps
 * refusing them. The lookup tables have **no Dart original at all**, because the `lookups` view
 * was never built in Flutter, so there is nothing for `toDocument` to be given.
 *
 * **The consequence is shared and the premise is not**, which is why this is two
 * constants rather than one: neither kind can be a *measurement* of the Dart — the
 * claim the translation decision actually makes about a translated document —
 * but only the first kind can be checked field-by-field against a corpus entry,
 * and only the second needs `jets/workspace_schema.sql` instead. Collapsing them would put both
 * checks on a list where half the members fail each.
 *
 * **The checkable rule they share is `toDocument`'s: a non-flow table is
 * translatable iff `toDocument` does not refuse it.** The two sessions invented
 * the names `HAND_AUTHORED_KEYS` and `AUTHORED_KEYS` independently, hours apart,
 * for lists in the same file; that they mean different things is luck rather than
 * design, and the distinction above is the one to read them by.
 */
const HAND_AUTHORED_KEYS = ["reteSessionEntityKeyTable", "reteSessionEntityDetailsTable"] as const;

/** The lookup view's two: no Dart original, checked against `jets/workspace_schema.sql`. */
const AUTHORED_KEYS = ["wsLookupTableTable", "wsLookupColumnTable"] as const;

/**
 * Documents that **were** translations and are edited by hand from now on.
 * 2026-10-01.
 *
 * The decision — *we need to move away from the big
 * legacy file* — is that a document this repository edits leaves the emitted set
 * the first time it is touched, rather than being changed by editing a fixture
 * headed *do not edit by hand*. Which way to go was an open question; this is the
 * direction, taken one document at a time.
 *
 * **This is a third list rather than an entry in either of the two above, and the
 * reason is the comment on them.** `HAND_AUTHORED_KEYS` is checked field by field
 * against the Dart and asserts a model-state handler, so a document put there to be
 * *edited* would fail the one check that list exists for, the first time it
 * diverged — and `pipelineExecStatusTable` is about to gain a *Put Schema Event*
 * button and a third row that no Dart configuration ever had.
 * `AUTHORED_KEYS` is checked against `jets/workspace_schema.sql`. **These are
 * checked against neither, deliberately**: they are no longer a measurement of
 * anything, and what guards them is the schema (`all validate against the
 * schema`, below), the Go save-path validator, and the cross-document checks.
 *
 * **Their Dart record is not deleted, and that is a decision.**
 * `pipelineExecStatusTable` was translated from `screens/fixtures/screen_configs.json`,
 * not from `fixtures/table_configs.json`; that file is a measurement of the deleted
 * Flutter app (its `tableCount`, and the counts in the README beside it) that other
 * tests read as such — `configOf(...).fromConfigRowActions` below is the record
 * of what the Dart held. Removing the entry would falsify the measurement without
 * un-pinning anything the move above has not already un-pinned.
 */
/**
 * **Three more on 2026-10-01, and they came from the other fixture.** `client`,
 * `scSourceConfigKey` and `pcPipelineConfigTable` are the tables the *Clients &
 * Vendors*, *Source Configuration* and *Pipeline Configuration* flows now open on
 * (2026-10-01), and each is about to gain a
 * button no Dart configuration had. Unlike `pipelineExecStatusTable` they were
 * translated from `fixtures/table_configs.json`, which is this test's own source
 * and the authoring surface for a flow table — so their entries there **are**
 * deleted: leaving them would keep a second copy that nothing compares and that
 * says the opposite of the document the moment the document is edited.
 */
const HAND_MAINTAINED_KEYS = [
  "pipelineExecStatusTable",
  "client",
  "scSourceConfigKey",
  "pcPipelineConfigTable",
  // Its label repeated the screen title above it (2026-10-01).
  "workspaceRegistryTable",
  // A plain Show/Hide Select Row, and org's + Add (2026-10-02).
  "org",
  "pcViewInjectedProcessInputKeys",
  "pcViewMergedProcessInputKeys",
  // A Refresh, so a save in the Workspace IDE shows without reloading the page
  // (2026-10-11).
  "workspaceChangesTable",
  // 25 rows per page rather than 50, as the flow's first table has, so the
  // Start Pipeline steps page alike (2026-10-15); 20 since 2026-11-25, with
  // that first table and every other paged list.
  "main_input_registry_key",
  // Delete User declares user_admin rather than the Dart's user_profile, the
  // capability delete/users now requires server-side (2026-11-07). Its fixture
  // entry stays as the Flutter record.
  "userTable",
  // 2026-11-11, from defects found while writing the User Guide. Their fixture
  // entries stay as the Flutter record, as `userTable`'s does.
  // Its label repeated the screen title above it, and its two `Domain Key`
  // columns now say which is the run's and which is the row's value.
  "processErrorsTable",
  // Year, Month and Day are the source period, not the date a file was received.
  "inputLoaderStatusTable",
  "inputRegistryTable",
  // Details wraps, so the Update User Profile dialog shows Last Updated.
  "userRolesTable",
  // The confirmation pages' client list asks for the chosen clients only, the
  // status filter offers every status the server writes, and the file list's
  // Year, Month and Day name the source period (2026-11-11, the flows' fixes).
  "hfStatusTableUF",
  "wpClientListRO",
  "lfFileKeyStagingTable",
  // Load Data carries the source config's key, so Load Files' first page opens
  // with the source ticked (2026-11-11).
  "fmInputSourceMappingUF",
  // A File column, the file each rule is written in (`jet_rules.authored_file_key`,
  // 2026-11-13); its main-file column is labelled for what it holds.
  "wsJetRulesTable",
  // Its label was the Rule Terms tab's, carried over from the Dart; it is the
  // Files Relationship tab's own, as the view's other tables are (2026-11-14).
  "wsMainSupportFilesTable",
  // Reads jetsapi.input_registry_live, the live registrations, since a
  // deleted session's registrations are marked rather than deleted
  // (2026-11-27); as do inputRegistryTable, lfFileKeyStagingTable and
  // main_input_registry_key, already listed. Its fixture entry stays as the
  // Flutter record.
  "spSummaryDataSources",
  // 20 rows per page rather than the Dart's 50, so the Rules Configuration
  // screen pages at 20, 40, 100 or 200 (2026-11-25).
  "ruleConfigv2Table",
  // 20 rows per page rather than the Dart's 10 or 50, so every paged list
  // starts at 20 and offers 20, 40, 100 or 200 (2026-11-25). Their fixture
  // entries stay as the Flutter record.
  "pipelineExecDetailsTable",
  "cpipesExecDetailsTable",
  "inputTable",
  "inputRecordsFromProcessErrorTable",
  "wsDataModelFilesTable",
  "wsJetRulesFilesTable",
  // The flow tables, on the same reasoning (2026-11-25).
  "fmFileMappingTableUF",
  "pcInjectedProcessInputKeys",
  "pcMainProcessInputKey",
  "pcMergedProcessInputKeys",
  "wpClientList",
] as const;

/**
 * Documents written for a feature, with no Dart original and none to come.
 * The rules unit test harness, 2026-10-11.
 *
 * **A fourth list, because none of the three above describes them.** They were
 * never translations, so `HAND_MAINTAINED_KEYS`' premise does not hold; nothing in
 * either fixture names them, so `HAND_AUTHORED_KEYS`' field-by-field check has
 * nothing to compare. What they are checked against instead is the schema of the
 * tables they read (`the rules unit test tables`, below), which is the contract
 * that can actually drift: the hub and the check table read `jetsapi` tables
 * defined in `jets/jets_schema.json`.
 */
const FEATURE_KEYS = [
  "rutExecutionTable",
  "rutTestCaseTable",
  "rutCheckTable",
  // **Five since 2026-11-08**: Home's *Session Registry* and *Archived
  // Pipelines* tabs, over
  // `jetsapi.session_registry_view` and `pipeline_execution_status_archive`.
  "sessionRegistryTable",
  "pipelineArchiveTable",
  // **Six since 2026-11-12**: the Session Registry filters' process list,
  // a table of the tab's Set Filters dialog over `jetsapi.process_config`.
  "srProcessTable",
  // **Eight since 2026-12-03**: the domain key check's two tables over
  // `jetsapi.input_registry_domain_key_check`, the Source Configuration flow's
  // (filtered to the saved table) and the Load Client Config flow's (every one).
  "irDomainKeyCheckTable",
  "irDomainKeyCheckAllTable",
] as const;

const flowDocuments = toDocuments(tables);
const translated: Record<string, TableConfigDocument> = {
  ...flowDocuments,
  ...Object.fromEntries(NON_FLOW_KEYS.map((key) => [key, toDocument(screenTables[key]!)])),
};
const readAuthored = (keys: readonly string[]): Record<string, TableConfigDocument> =>
  Object.fromEntries(
    keys.map((key) => [
      key,
      JSON.parse(readFileSync(`${dirsFor(key)[0]}${key}.tc.json`, "utf8")) as TableConfigDocument,
    ]),
  );
const handAuthored = readAuthored(HAND_AUTHORED_KEYS);
const authoredDocuments = readAuthored(AUTHORED_KEYS);
const handMaintained = readAuthored(HAND_MAINTAINED_KEYS);
const featureDocuments = readAuthored(FEATURE_KEYS);
const documents: Record<string, TableConfigDocument> = {
  ...translated,
  ...handAuthored,
  ...authoredDocuments,
  ...handMaintained,
  ...featureDocuments,
};
const configOf = (key: string): TableConfig => tables[key] ?? screenTables[key]!;
/**
 * A corpus configuration as the model restores it: with `thirdRowActions` empty.
 *
 * On 2026-10-01 `TableConfig` gained a third authored
 * row that no Dart configuration had, so the corpus fixtures lack the field and
 * `fromDocument` restores it as `[]`. That is the same fact spelled two ways — no
 * third row — rather than a loss, so the comparisons below add it to the corpus
 * side instead of dropping it from the restored side, which keeps a restore that
 * invented a third row out of nothing a failure.
 */
const asRestored = (config: TableConfig): TableConfig => ({
  ...config,
  thirdRowActions: (config.thirdRowActions as TableConfig["thirdRowActions"] | undefined) ?? [],
});
const documentOf = (key: string) => `${JSON.stringify(documents[key], null, 2)}\n`;

describe("the emitted JSON Schema", () => {
  it("matches the committed artifact", () => {
    const emitted = `${JSON.stringify(emitJsonSchema(), null, 2)}\n`;
    if (process.env.UPDATE_SCHEMA === "1") writeFileSync(artifactPath, emitted);
    expect(readFileSync(artifactPath, "utf8")).toBe(emitted);
  });

  // **61 since 2026-10-01**: the three add-or-edit option tables were retired,
  // not moved, with the add-or-edit steps that used them. **64 since
  // 2026-10-11**, the three rules unit test tables (`FEATURE_KEYS`).
  // **61 since 2026-10-15 (Release 4.0.4)**: `startPipelineUF` stopped choosing
  // merged and historical sources, and its three tables were retired.
  // **63 since 2026-11-08**: Home's two new tabs (`FEATURE_KEYS`). **64 since
  // 2026-11-12**: the Session Registry filters' process list (`FEATURE_KEYS`).
  // **66 since 2026-12-03**: the domain key check's two tables (`FEATURE_KEYS`).
  //
  // **Nothing writes these documents from the corpus any more** (2026-11-14).
  // This case emitted the translated ones under `UPDATE_SCHEMA=1`, and deleted
  // any document it did not know, from fixtures the deleted Flutter app generated
  // and nothing can regenerate. So a run could only rewrite what is committed,
  // overwrite an edit, or delete a new document not yet listed here — and it ran
  // with every `npm run emit-schema`, which the JSON Schemas above still need.
  // The committed document is the source; the comparison below says which ones
  // are still the Dart's, and a table edited by hand goes on
  // `HAND_MAINTAINED_KEYS`.
  it("has the 66 configurations committed beside it, for the Go check", () => {
    // `jets/userflow/table_schema_test.go` reads this directory and the emitted
    // schema and asserts the same documents pass the Go validator that enforces
    // them at save time — two languages against one artifact rather than two
    // readings of it.
    const onDisk = [...committedIn(tablesDir), ...committedIn(assetTablesDir)];
    expect([...new Set(onDisk)].sort()).toEqual(Object.keys(documents).sort());
    for (const key of Object.keys(translated)) {
      for (const dir of dirsFor(key)) {
        expect(
          readFileSync(`${dir}${key}.tc.json`, "utf8"),
          `${key}.tc.json differs from its translation from the Flutter corpus: a table edited by ` +
            "hand is listed in HAND_MAINTAINED_KEYS",
        ).toBe(documentOf(key));
      }
    }
  });

  it("is draft 2020-12, which is what santhosh-tekuri/jsonschema/v6 reads", () => {
    expect((emitJsonSchema() as Record<string, unknown>)["$schema"]).toBe(
      "https://json-schema.org/draft/2020-12/schema",
    );
  });

  it("closes every object", () => {
    // The flow schema has one deliberate exception, `states`, whose property
    // names are the state keys. This document has none: every object in it has a
    // fixed key set, so an unclosed one would be a hole rather than a design.
    // The two open maps it does carry — `navigationParams` and
    // `stateFormNavigationParams` — are `additionalProperties: {…}` with a
    // `propertyNames` constraint, which is a schema, not `true`.
    const open: string[] = [];
    const walk = (node: unknown, path: string): void => {
      if (node === null || typeof node !== "object") return;
      const obj = node as Record<string, unknown>;
      if (obj["type"] === "object") {
        const extra = obj["additionalProperties"];
        if (extra !== false && typeof extra !== "object") open.push(path);
      }
      for (const [key, value] of Object.entries(obj)) walk(value, `${path}.${key}`);
    };
    walk(emitJsonSchema(), "$");
    expect(open).toEqual([]);
  });
});

describe("the 28 configurations still translated from the flow fixture", () => {
  it("all translate, and with the authored ones make 66", () => {
    // 37 flow tables, then the non-flow ones as each screen arrived — Pipeline
    // Status one, the workspace registry one, the Query Tool one, the execution
    // details two, the file loader screens three, the process errors and Rete
    // session five, then two, one, the Workspace IDE's compiled views six, the
    // lookup view two, its file lists two, and the workspace home's one — of which
    // four are authored rather than translated. The
    // three counts are asserted separately because
    // "how many documents are there" and "how many were measured rather than
    // written" are different questions and only the second can regress quietly.
    // **59 translated since 2026-10-01**, when `pipelineExecStatusTable` left the
    // emitted set for `HAND_MAINTAINED_KEYS`;
    // the total is unchanged because the document did not go anywhere.
    // **34 flow documents and 56 translated since the same day**, when `client`,
    // `scSourceConfigKey` and `pcPipelineConfigTable` followed it;
    // the total is unchanged again, for the same reason. **31, 53 and 61 later
    // the same day**, when `ufClientOrVendorOption`,
    // `scAddOrEditSourceConfigOption` and `pcAddOrEditPipelineConfigOption` were
    // retired with the add-or-edit steps that were removed — the first documents to leave this set
    // by going nowhere. **52 and 5 the same evening**, when `workspaceRegistryTable`
    // left too, to drop a label that repeated its screen title. **51 on
    // 2026-10-11**, when `workspaceChangesTable` left to gain a Refresh.
    // **28, 48 and 61 on 2026-10-15 (Release 4.0.4)**, when `startPipelineUF`
    // stopped choosing merged and historical sources and
    // `mergeProcessInputTable`, `merged_input_registry_keys` and
    // `spInjectedProcessInput` were retired with their fixture entries.
    expect(Object.keys(flowDocuments).length).toBe(28);
    // **47 on 2026-11-13**, when `wsJetRulesTable` left to gain a File column.
    // **46 on 2026-11-14**, when `wsMainSupportFilesTable` left to be relabelled.
    expect(Object.keys(translated).length).toBe(46);
    expect(Object.keys(handAuthored).length).toBe(2);
    // **8 since 2026-10-02**: `org` and the two `pcView*` tables, which keep
    // their fixture entry as the Flutter record other tests use as material —
    // the on-disk document overrides the translation in `documents`, so the total
    // stays 61 (a plain Show/Hide Select Row and org's + Add).
    // **9 on 2026-10-11**, with `workspaceChangesTable`; the total is unchanged.
    // **10 on 2026-10-15**, with `main_input_registry_key` (25 rows per page).
    // **11 on 2026-11-07**, with `userTable` (Delete User on `user_admin`).
    // **15 on 2026-11-11**, with four tables corrected for defects found while
    // writing the User Guide; the total is unchanged.
    // **18 the same day**, with `hfStatusTableUF`, `wpClientListRO` and
    // `lfFileKeyStagingTable` from the flows' fixes, and **19** with
    // `fmInputSourceMappingUF`; the total is unchanged.
    // **20 on 2026-11-13**, with `wsJetRulesTable`; the total is unchanged.
    // **21 on 2026-11-14**, with `wsMainSupportFilesTable`; the total is unchanged.
    // **22 on 2026-11-25**, with `ruleConfigv2Table` (20 rows per page); the
    // total is unchanged.
    // **33 the same day**, with eleven more tables that start at 20 rows per
    // page, six screen tables and five flow tables; the total is unchanged.
    // **34 on 2026-11-27**, with `spSummaryDataSources`, which reads the view
    // of the live registrations; the total is unchanged.
    expect(Object.keys(handMaintained).length).toBe(34);
    // **64 since 2026-10-11**: the three rules unit test tables
    // of the rules unit test harness, written rather than translated.
    // **5 and 63 since 2026-11-08**: *Session Registry* and *Archived
    // Pipelines*, Home's third and fourth tabs.
    // **6 and 64 since 2026-11-12**: the Session Registry filters' process list.
    // **8 and 66 since 2026-12-03**: the domain key check's two tables.
    expect(Object.keys(featureDocuments).length).toBe(8);
    expect(Object.keys(documents).length).toBe(66);
  });

  it("all validate against the schema", () => {
    const failures: string[] = [];
    for (const [key, doc] of Object.entries(documents)) {
      const parsed = TableConfigDocumentSchema.safeParse(doc);
      if (!parsed.success) failures.push(`${key}: ${parsed.error.issues.map((i) => i.message).join("; ")}`);
    }
    expect(failures).toEqual([]);
  });

  it("round-trip back to the corpus with nothing lost", () => {
    // The check the schema's cuts have to survive. Each cut in `table.ts` was
    // made because no configuration sets the field; if one does, this fails
    // rather than the document quietly meaning less than the Dart.
    // Hand-maintained documents are compared with nothing: the three that keep a
    // fixture entry (2026-10-02) would otherwise be held to the Dart they left.
    const maintained: readonly string[] = HAND_MAINTAINED_KEYS;
    for (const key of Object.keys({ ...translated, ...handAuthored }).filter((k) => !maintained.includes(k))) {
      // **`modelSource` is dropped before comparing, and it is the one field in
      // `TableConfig` with no corpus counterpart.** The Dart spells a
      // form-state table's row source as two fields — `modelStateFormKey` and a
      // function pointer — and the document spells it as one construct; the
      // restore sets *both* the corpus field and this one, so the corpus half is
      // still compared and this half is what the corpus cannot hold. It is an
      // addition rather than a loss, which is what this case is guarding against.
      const { modelSource, ...restored } = fromDocument(key, documents[key]!);
      void modelSource;
      // **`rowsPerPage` is compared against the diverged value, not the Dart's**,
      // for the two tables `ROWS_PER_PAGE` overrides. The claim this test
      // makes is that the *schema* loses nothing — every field the Dart sets has
      // somewhere to live and comes back — and a deliberate, listed, one-field
      // divergence is not a loss. Applying the same map here rather than
      // excusing the two keys keeps every other field of both still compared;
      // skipping them would have retired 2 of the 64 configurations from the
      // check to record a change to one field.
      // **And `label` for the one key `CORPUS_CORRECTIONS` corrects**, on exactly
      // the reasoning above and by the same device. The corpus says the workspace
      // *changes* table is labelled "Workspace Registry"; the Dart said so, and the
      // corpus is a faithful record of a deleted app rather than a claim about what
      // should ship. Listing the divergence here keeps every other field of that
      // configuration compared, which excusing the key would not.
      const expected = {
        ...asRestored(configOf(key)),
        ...(key in ROWS_PER_PAGE ? { rowsPerPage: ROWS_PER_PAGE[key]! } : {}),
        ...(CORPUS_CORRECTIONS[key] ?? {}),
      };
      expect({ [key]: restored }).toEqual({ [key]: expected });
    }
  });

  /**
   * The two hand-authored documents, checked against the Dart.
   *
   * **This is what keeps `HAND_AUTHORED_KEYS` from being an escape hatch.** The
   * case above proves the *translated* documents lose nothing by restoring them
   * and comparing to the corpus; these two were never translated, so the same
   * comparison is the only thing standing between "authored from the Dart" and
   * "authored from memory". Everything the corpus can express is compared;
   * `modelSource` is not, for the reason above, and `hasModelStateHandler` is not,
   * because it is the one bit the corpus holds *instead of* the handler.
   */
  it("hand-authors the two handler-backed tables faithfully, field by field", () => {
    for (const key of HAND_AUTHORED_KEYS) {
      const { modelSource, hasModelStateHandler, ...restored } = fromDocument(key, documents[key]!);
      expect({ key, hasModelStateHandler }).toEqual({ key, hasModelStateHandler: true });
      expect(modelSource).toEqual({
        from: "map",
        key: expect.stringMatching(/^rete_session\./) as unknown as string,
        indexBy: expect.any(String) as unknown as string,
      });
      const { hasModelStateHandler: corpusFlag, ...corpus } = screenTables[key]!;
      expect({ key, corpusFlag }).toEqual({ key, corpusFlag: true });
      expect({ [key]: restored }).toEqual({ [key]: asRestored(corpus as TableConfig) });
    }
  });

  // **28 query until 2026-10-01**: the three tables moved out that day are all
  // query tables.
  // **Nine static until the same day's retirement of three option tables.**
  // **22 query since 2026-10-15**: the three tables Release 4.0.4 retired all query.
  it("split six static and 22 query, as the corpus does", () => {
    // Derived from the documents; checked against a count taken from the corpus
    // a different way — `apiPath` being empty is how the Dart says "static", and
    // the discriminant is this schema's invention.
    const byKind = Object.values(flowDocuments).reduce<Record<string, number>>(
      (acc, d) => ({ ...acc, [d.source]: (acc[d.source] ?? 0) + 1 }),
      {},
    );
    const fromCorpus = Object.values(tables).filter((t) => t.apiPath === "").length;
    expect(byKind).toEqual({ static: 6, query: 22 });
    expect(fromCorpus).toBe(6);
  });

  it("carry the corpus's 203 columns, 22 actions and 37 where clauses", () => {
    /*
      **25 once, and the two gained since are the first configuration in this
      corpus with no Dart original** — `fmInputSourceMappingUF`'s *Load Data* and
      *Loader Status*. The count is still a measurement of the fixture; what
      changed is that the fixture stopped being only a measurement of the Flutter
      app, because the generator that produced it was deleted with the app.
      See `fixtures/README.md`.
    */
    const count = (f: (d: TableConfigDocument) => number) =>
      Object.values(flowDocuments).reduce((n, d) => n + f(d), 0);
    expect({
      columns: count((d) => d.columns.length),
      actions: count((d) => (d.source === "query" ? (d.actions ?? []).length : 0)),
      where: count((d) => (d.source === "query" ? (d.where ?? []).length : 0)),
      // **275, 27 and 49 until 2026-10-01**, when `client` (3
      // columns, 1 action), `scSourceConfigKey` (15, 2) and `pcPipelineConfigTable`
      // (16, 1, and the one where clause, its join) moved out of the fixture; 232
      // after three static option tables of three columns each were retired.
      // **203, 22 and 37 since 2026-10-15**, when Release 4.0.4 retired
      // `mergeProcessInputTable` (10 columns, 1 where clause),
      // `merged_input_registry_keys` (14, its *Clear Filters*, 9) and
      // `spInjectedProcessInput` (5, 1).
    }).toEqual({ columns: 203, actions: 22, where: 37 });
  });

  it("name two escapes between them, not six", () => {
    // Six closures in the corpus — three `cellFilter`, three `isEnabledFnc` —
    // and reading them showed two bodies written three times each. Naming them
    // is what collapses the duplication; this asserts the collapse rather than
    // leaving it in a comment.
    const names = new Set(Object.values(flowDocuments).flatMap((d) => escapeNamesOf(d)));
    expect([...names].sort()).toEqual(["fileKeyLabel", "hasDataRegistryFilters"]);
  });

  // **Eleven until 2026-10-01**: `deleteClientAction`, `dropTable`,
  // `deleteSourceConfig` and `deletePipelineConfig` are named by the three tables
  // moved out of the fixture that day.
  it("name seven action-document entries", () => {
    const names = new Set(Object.values(flowDocuments).flatMap((d) => actionNamesOf(d)));
    expect(names.size).toBe(7);
  });

  it("put every table configuration under table_configs/", () => {
    expect(tablePath("lfSourceConfigTable")).toBe("table_configs/lfSourceConfigTable.tc.json");
  });
});

/**
 * The decisions the home screen inherits from the home-filters flow.
 *
 * **The flow and the screen both want `pipelineExecStatusTable` and the flow came
 * first**, so these are set here rather than read from the screen. They are asserted
 * rather than described because a decision recorded only in prose is a decision
 * the next task can contradict without anything failing.
 */
describe("pipelineExecStatusTable, the table a flow and a screen share", () => {
  const doc = documents["pipelineExecStatusTable"]!;

  it("is a query table with two from clauses and the source_period join", () => {
    expect(doc.source).toBe("query");
    if (doc.source !== "query") return;
    expect(doc.from).toEqual([
      { schema: "jetsapi", table: "pipeline_execution_status" },
      { schema: "jetsapi", table: "source_period" },
    ]);
    expect(doc.where).toEqual([{ column: "source_period_key", joinWith: "source_period.key" }]);
  });

  it("keeps the eight action-bar buttons in order and the five row buttons apart", () => {
    if (doc.source !== "query") return;
    // **Seven since 2026-10-01**: `putSchemaEvent` is appended after
    // `clearHomeFilters`, which is "right of Clear Filters" in the report's words
    // (2026-10-01). The document is hand-maintained since the same day, so this is
    // an edit rather than a translation.
    // **Eight since 2026-11-05**: *Check Pending* follows *Put Schema Event*
    // (2026-11-05).
    expect((doc.actions ?? []).map((a) => [a.key, a.action])).toEqual([
      ["startPipeline", "showScreen"],
      ["refreshTable", "refreshTable"],
      ["setHomeFilters", "showScreen"],
      ["setSessionIdFilters", "setSessionIdFilter"],
      ["setRequestIdFilters", "setRequestIdFilter"],
      ["clearHomeFilters", "clearHomeFilters"],
      ["putSchemaEvent", "showDialog"],
      ["checkPendingTasks", "doAction"],
    ]);
    expect((doc.secondRowActions ?? []).map((a) => a.key)).toEqual([
      "viewStatusDetails",
      "viewProcessErrors",
      "viewFailureDetails",
      "viewExecStatsDetails",
      "viewIncident",
      "resubmitPipeline",
    ]);
  });

  it("names the three closures apart, which the blanket mapping did not", () => {
    // The correction this table forced. `translateAction` sent every `hasIsEnabledFnc` to
    // `hasDataRegistryFilters`, which is true of the 37 and false of all three
    // here — `clearHomeFilters` reads `homeFilters` and the two prompt buttons
    // are `(state) => true`.
    if (doc.source !== "query") return;
    expect((doc.actions ?? []).filter((a) => a.isEnabled).map((a) => [a.key, a.isEnabled])).toEqual([
      ["setSessionIdFilters", "alwaysEnabled"],
      ["setRequestIdFilters", "alwaysEnabled"],
      ["clearHomeFilters", "hasHomeFilters"],
    ]);
    expect(escapeNamesOf(doc)).toEqual(["alwaysEnabled", "fileKeyLabel", "hasHomeFilters"]);
  });

  it("carries the second row's cross-document references, so validateTableActions sees them", () => {
    // `resubmitPipeline` is the flow's only table-run action and
    // `showFailureDetailsDialog` its only table-opened form, and **both are on the
    // second row**. Before this table `actionNamesOf` and `validateTableActions` walked
    // the first row alone, so this table would have reported no references at all.
    //
    // **Three since 2026-10-01**: the third row's *Get Run Manifest* and *Get
    // Schema Event* run actions too, and `actionNamesOf` reads them through
    // `actionRowsOf`.
    //
    // **Four since 2026-11-05**, and the fourth is the first on the *first* row:
    // *Check Pending* runs `checkPendingTasks`.
    expect(actionNamesOf(doc)).toEqual(["checkPendingTasks", "getRunManifest", "getSchemaEvent", "resubmitPipeline"]);
    if (doc.source !== "query") return;
    expect((doc.secondRowActions ?? []).find((a) => a.action === "showDialog")?.configForm).toBe(
      "showFailureDetailsDialog",
    );
  });

  it("authors the one calculated column and drops nothing else", () => {
    const calculated = doc.columns.filter((c) => c.calculatedAs);
    expect(calculated.map((c) => [c.name, c.calculatedAs])).toEqual([
      ["run_duration", "AGE(last_update, start_time)"],
    ]);
    expect(doc.columns.filter((c) => c.cellFilter).map((c) => c.name)).toEqual([
      "main_input_file_key",
    ]);
  });

  it("has no fromConfigRowActions in its document, and that is a decision rather than an omission", () => {
    // `AppConfig.getConfigurableActionConfig()` builds them from `BUTTON_CFG_JSON`,
    // a `String.fromEnvironment` constant (`jetsclient/lib/button_config.dart`,
    // `buttonsConfigJson`). They are per-deployment buttons, not table
    // configuration, so they must not become authorable content — a workspace file
    // naming one would be a second way to configure a deployment. The corpus
    // records the list empty because the corpus was generated without the variable
    // set, which is the same reason it cannot be measured from here.
    //
    // **Reworded 2026-10-01, not reversed.** The
    // buttons are back, and still not here: `JETS_CUSTOM_BUTTONS_CONFIG_JSON` is
    // a deployment variable the CDK puts in the apiserver's environment and the
    // apiserver serves at login, and the React app fills `fromConfigRowActions` at
    // run time. What this pins is the half of the original objection that
    // survives — the *document* never names them, and the schema refuses a
    // document that tries (`the schema rejects`, below). The *model's* field is
    // empty after translation because translation reads only the document.
    expect(configOf("pipelineExecStatusTable").fromConfigRowActions).toEqual([]);
    expect(Object.keys(doc)).not.toContain("fromConfigRowActions");
    expect(fromDocument("pipelineExecStatusTable", doc).fromConfigRowActions).toEqual([]);
  });
});

/**
 * The two fields `workspaceRegistryTable` brought back.
 *
 * Asserted here for the reason the Pipeline Status table's decisions are, and one
 * more of its own: **`enableWhen` is the
 * first field in this document whose spelling differs from the corpus's in a way
 * a round trip alone cannot check.** The round trip proves index → name → index
 * is exact; it cannot prove the *name* is the right one, because it reads the
 * same `columns` array in both directions. So the column name is pinned by hand.
 */
describe("workspaceRegistryTable, the /workspaces screen's table", () => {
  const doc = documents["workspaceRegistryTable"]!;
  const config = configOf("workspaceRegistryTable");
  /**
   * The registry's actions wherever they are drawn. **From 2026-10-11 to
   * 2026-10-15 the ten that act on a workspace were the Workspace IDE's toolbar**
   * (`screens/documents/workspaceIdeToolbar.json`), in this table's action format.
   * **They came back to this table on 2026-10-15**, on request: a compile
   * started from the IDE showed no progress, because the compile's status is on
   * this table. The toolbar keeps only Refresh. The claims below are still
   * asserted over both documents, so a button that moves again is still counted,
   * and where each button lives is asserted once.
   */
  const toolbar = WorkspaceToolbarDocumentSchema.parse(toolbarJson).rows;
  const registryActions = doc.source === "query" ? [...(doc.actions ?? []), ...(doc.secondRowActions ?? [])] : [];
  const allActions = [...registryActions, ...toolbar.flat()];

  it("accounts for every apiAction either corpus holds, which is what makes the enum closed", () => {
    // **The membership argument, asserted rather than described.** `table.ts`
    // carried these counts in a comment for about four hours; a fixture
    // regeneration then took `read` from 17 to 14 by removing three dead
    // configurations. The argument for a three-member enum is unaffected by that
    // and the sentence would have been wrong anyway, which is the case for putting
    // a count where something re-derives it.
    //
    // A fifth value appearing here is not a test to relax: it is a table asking
    // the apiserver for an authority no authored document has been allowed to
    // name, and the enum is the decision about whether it may.
    const byAction = Object.values(screenTables).reduce<Record<string, number>>(
      (acc, t) => ({ ...acc, [t.apiAction]: (acc[t.apiAction] ?? 0) + 1 }),
      {},
    );
    // The message is on the assertion rather than only in the comment above,
    // because "expected 4, got 5" teaches nobody and this is not a number to
    // update. A fifth key is a table asking the apiserver for an authority no
    // authored document has been allowed to name; whether it may is a decision,
    // and `ApiActionSchema` is where it is taken.
    expect(
      Object.keys(byAction).sort(),
      "a value here that ApiActionSchema does not carry is a table reaching an authority no authored document may name — widen the enum deliberately or not at all",
    ).toEqual(["preview_file", "raw_query_tool", "read", "workspace_read"]);
    // The three exceptions are counted and `read` is not: the enum is about which
    // authorities exist, and how many tables take the default is not a fact it
    // rests on — it is the fact the regeneration moved.
    expect(byAction["workspace_read"]).toBe(9);
    expect(byAction["preview_file"]).toBe(1);
    expect(byAction["raw_query_tool"]).toBe(1);
    // All 37 flow tables read, which is why the document could first answer the
    // confused-deputy question with no field at all.
    expect([...new Set(Object.values(tables).map((t) => t.apiAction))]).toEqual(["read"]);
  });

  it("names workspace_read, which the 37 flow tables had no way to say", () => {
    if (doc.source !== "query") return;
    expect(doc.apiAction).toBe("workspace_read");
    // The round trip's own claim, stated separately because it is the one that
    // would have failed before this table: `fromDocument` restored a constant `read`.
    expect(fromDocument("workspaceRegistryTable", doc).apiAction).toBe("workspace_read");
  });

  it("leaves apiAction off a table that reads, so the 37 are untouched", () => {
    const flow = flowDocuments["lfSourceConfigTable"]!;
    expect(Object.keys(flow)).not.toContain("apiAction");
    expect(fromDocument("lfSourceConfigTable", flow).apiAction).toBe("read");
  });

  it("gates six buttons on the selected row's status, by column name", () => {
    if (doc.source !== "query") return;
    const gated = allActions.filter((a) => a.enableWhen !== undefined);
    // **Nine since 2026-10-11**: *Rules Unit Tests* takes `Open`'s gate. The Flutter corpus still has eight, which is
    // why `actionBar.test.tsx`, reading that corpus, still counts eight.
    // **Six since the same evening**: *Commit & Push*, *Push Only* and *Pull*
    // lost their gates on the IDE's toolbar (always enabled), and kept
    // them off when they came back to this table on 2026-10-15. The table's two
    // rows in order, as on the Flutter screen; the toolbar adds none.
    expect(gated.map((a) => a.key)).toEqual([
      "openWorkspace",
      "exportWorkspaceClientConfig",
      "loadWorkspaceConfig",
      "deleteWorkspace",
      "compileWorkspace",
      "rulesUnitTests",
    ]);
    // Every criterion in either corpus tests this one column. The Dart says `6`;
    // that this is the column at index 6 is what the translation had to know.
    const columns = new Set(gated.flatMap((a) => a.enableWhen!.flat().map((c) => c.column)));
    expect([...columns]).toEqual(["status"]);
    expect(doc.columns[6]?.name).toBe("status");
  });

  it("enables Rules Unit Tests exactly as it enables Open, and sends it to the flow", () => {
    // 2026-10-11, with the rules unit test harness.
    // **Asserted on behaviour as well as on the three fields**: equal JSON would
    // pass with a gate the model reads differently on a `showScreen` than on a
    // `doAction`, and the claim is about what the user sees enabled.
    const model = fromDocument("workspaceRegistryTable", doc);
    const open = model.actions.find((a) => a.key === "openWorkspace")!;
    // On the IDE's toolbar from 2026-10-11 to 2026-10-15; this table's second
    // row again since.
    const tests = model.secondRowActions.find((a) => a.key === "rulesUnitTests")!;
    expect(tests.label).toBe("Rules Unit Tests");
    expect(tests.style).toBe("primary");
    expect(tests.capability).toBe("workspace_ide");
    expect(tests.isVisibleWhenCheckboxVisible).toBe(open.isVisibleWhenCheckboxVisible);
    expect(tests.isEnabledWhenHavingSelectedRows).toBe(open.isEnabledWhenHavingSelectedRows);
    expect(tests.actionEnableCriterias).toEqual(open.actionEnableCriterias);

    const row = (status: string | null): (string | null)[] => [
      "1", "acme", "main", "feature", "git@x", "a workspace", status, null, "u@x", "now",
    ];
    for (const checkboxVisible of [true, false]) {
      for (const selectedRowCount of [0, 1]) {
        for (const status of [null, "", "active", "modified", "Compile in progress", "removed"]) {
          const context = {
            tableKey: "workspaceRegistryTable",
            selectedRowCount,
            checkboxVisible,
            whereClauseSatisfied: true,
            formState: new FormState(),
            predicates: {},
            ...(selectedRowCount > 0 ? { selectedRow: row(status) } : {}),
          };
          const label = `checkbox ${checkboxVisible}, ${selectedRowCount} selected, status ${status}`;
          expect(availability(tests, context).enabled, label).toBe(availability(open, context).enabled);
          expect(availability(tests, context).visible, label).toBe(availability(open, context).visible);
        }
      }
    }

    // The row's `workspace_name` is column 1, as `loadWorkspaceConfig` reads it,
    // and the template resolves to the flow through `FLOW_ROUTES`.
    expect(tests.actionType).toBe("showScreen");
    expect(tests.navigationParams).toEqual({ workspace_name: 1 });
    expect(inAppPath(tests.configScreenPath, { workspace_name: "jets_ws" })).toBe(
      "/flow/rulesUnitTestUF?workspace_name=jets_ws",
    );
  });

  it("keeps the disjunction of conjunctions rather than flattening it", () => {
    if (doc.source !== "query") return;
    // Export uses the inner list, and a flattened `enableWhen` would have
    // turned "neither removed nor in progress" into "either", which is the
    // difference between refusing a mid-compile export and permitting one.
    // **`local workspace removed` since 2026-10-11**: a bare `removed` also
    // matched `active, feature branch missing or removed`, the active workspace
    // on its base branch, and refused Export there.
    const exportAction = allActions.find((a) => a.key === "exportWorkspaceClientConfig");
    expect(exportAction?.enableWhen).toEqual([
      [
        { column: "status", is: "doesNotContain", value: "local workspace removed" },
        { column: "status", is: "doesNotContain", value: "in progress" },
      ],
    ]);
    for (const key of ["commitWorkspace", "pushOnlyWorkspace", "pullWorkspace"]) {
      expect(allActions.find((a) => a.key === key)?.enableWhen).toBeUndefined();
    }
  });

  it("draws the workspace actions in its two rows again, and leaves the IDE only Refresh", () => {
    if (doc.source !== "query") return;
    // The pre-2026-10-11 layout, restored on 2026-10-15. Each table
    // button is gated on a selected row; the toolbar's Refresh needs none.
    expect((doc.actions ?? []).map((a) => a.key)).toEqual([
      "addWorkspace",
      "openWorkspace",
      "exportWorkspaceClientConfig",
      "loadWorkspaceConfig",
      "deleteWorkspace",
    ]);
    expect((doc.secondRowActions ?? []).map((a) => a.key)).toEqual([
      "compileWorkspace",
      "rulesUnitTests",
      "commitWorkspace",
      "pushOnlyWorkspace",
      "pullWorkspace",
      "doGitStatus",
      "doGitCommand",
      "viewGitLogWorkspace",
      "refreshTable",
    ]);
    expect(toolbar.map((row) => row.map((a) => a.key))).toEqual([["refreshTable"]]);
  });

  it("is the second table with a second action row, and the Flutter corpus has no third", () => {
    // The frozen corpus carries the registry's two rows, and so does the
    // document again since 2026-10-15.
    const withSecondRow = Object.entries(screenTables)
      .filter(([, t]) => t.secondRowActions.length > 0)
      .map(([key]) => key);
    expect(withSecondRow.sort()).toEqual(["pipelineExecStatusTable", "workspaceRegistryTable"]);
  });

  it("names no escape, so this screen needs no predicate registered", () => {
    // All six gates are row criteria, which are data; `hasIsEnabledFnc` is
    // false on every action of this table. The two mechanisms look alike and are
    // not the same one — see `tableTranslate.ts`.
    expect(escapeNamesOf(doc)).toEqual([]);
    expect([...config.actions, ...config.secondRowActions].some((a) => a.hasIsEnabledFnc)).toBe(false);
    expect(toolbar.flat().some((a) => a.isEnabled !== undefined)).toBe(false);
  });

  it("names three action-document entries and five dialog forms on the second row", () => {
    // `compileWorkspace` is the table's again since 2026-10-15, and the
    // toolbar's Refresh names no entry, so the two lists agree.
    expect(actionNamesOf(doc)).toEqual(["compileWorkspace", "deleteWorkspace", "openWorkspace"]);
    expect(
      [...registryActions, ...toolbar.flat()]
        .filter((a) => a.action === "doAction")
        .map((a) => a.actionName)
        .sort(),
    ).toEqual(["compileWorkspace", "deleteWorkspace", "openWorkspace"]);
    if (doc.source !== "query") return;
    expect(
      (doc.secondRowActions ?? []).filter((a) => a.action === "showDialog").map((a) => a.configForm),
    ).toEqual([
      "commitWorkspaceDialog",
      "pushOnlyWorkspaceDialog",
      "doGitStatusWorkspaceDialog",
      "doGitCommandWorkspaceDialog",
      "viewGitLogWorkspaceDialog",
    ]);
  });
});

/**
 * The two execution-detail tables.
 *
 * They are asserted together because the interesting claim is about the *pair*:
 * two routes, one screen, and the only differences between the documents are the
 * ones a screen is parameterised by.
 */
describe("the two execution-detail tables, which are one screen behind two routes", () => {
  const status = documents["pipelineExecDetailsTable"]!;
  const stats = documents["cpipesExecDetailsTable"]!;

  it("both filter on session_id out of the route, and on nothing else", () => {
    // The mechanism of both screens. `formStateKey` is what `makeWhereClause`
    // looks up in `routeParams` when there is no form state — which is what a
    // `ScreenOne` table has (`datatable/query.ts`, `firstRouteParam`).
    for (const doc of [status, stats]) {
      if (doc.source !== "query") throw new Error("both are query tables");
      expect(doc.where).toEqual([{ column: "session_id", formStateKey: "session_id" }]);
    }
  });

  it("neither offers an action or a dialog, on either row", () => {
    // What makes the screen a table and nothing else: no action bar, so no
    // `actionDispatch`, no escape registry and no dialog host.
    for (const doc of [status, stats]) {
      if (doc.source !== "query") throw new Error("both are query tables");
      expect(doc.actions).toBeUndefined();
      expect(doc.secondRowActions).toBeUndefined();
      expect(escapeNamesOf(doc)).toEqual([]);
      expect(actionNamesOf(doc)).toEqual([]);
    }
  });

  it("differ only in the four things a screen is parameterised by", () => {
    // Read the failure of this as "the pair stopped being one screen", which is
    // the claim `TableScreen` rests on.
    if (status.source !== "query" || stats.source !== "query") throw new Error("query");
    expect(status.from).toEqual([{ schema: "jetsapi", table: "pipeline_execution_details" }]);
    expect(stats.from).toEqual([{ schema: "jetsapi", table: "cpipes_execution_status_details" }]);
    expect([status.sortColumn, status.sortAscending]).toEqual(["shard_id", true]);
    expect([stats.sortColumn, stats.sortAscending]).toEqual(["total_input_files_size_mb", undefined]);
    // 13 and 8 since 2026-11-28: both tables gained Step Index (cpipes_step_index).
    // 15 since 2026-12-24: the execution details gained Errors Count and Rejected Records Count.
    expect([status.columns.length, stats.columns.length]).toEqual([15, 8]);
    expect([status.rowsPerPage, stats.rowsPerPage]).toEqual([20, 20]);
  });

  it("carries the second and last calculatedAs in the corpus, which stays a fragment", () => {
    // **The home screen was expected to bring this in and it is this screen's**:
    // the home screen's three tables are `inputLoaderStatusTable`, `inputRegistryTable` and
    // `pipelineExecStatusTable`, and `pipelineExecDetailsTable` is named by
    // `/executionStatusDetails/:session_id` and by nothing else
    // (`screens/fixtures/screen_reachability.json`).
    //
    // Two sites, one expression, and the decision is to leave it authored — see
    // the `calculatedAs` note in `table.ts` for why the server is what settles it.
    //
    // **Sorted since 2026-10-01**: the order was `documents`' insertion order, which
    // is which list a key is on rather than anything this case asserts, and it
    // moved when `pipelineExecStatusTable` became hand-maintained.
    const sites = Object.entries(documents)
      .flatMap(([key, doc]) =>
        doc.columns.filter((c) => c.calculatedAs).map((c) => [key, c.name, c.calculatedAs]),
      )
      .sort((a, b) => String(a[0]).localeCompare(String(b[0])));
    // **Three since 2026-11-08**, and the third is a copy rather than a new
    // site: *Archived Pipelines* shows *Pipelines Status*'s columns over the
    // archive, which has the same two columns.
    // **Four since 2026-11-13**, and the fourth is the first new expression and
    // the first over `workspace.db`: the Jet Rules tab's *File*, the name of the
    // file each rule is written in, as a scalar subquery so that a rule with no
    // `authored_file_key` keeps its row (the case below).
    expect(sites).toEqual([
      ["pipelineArchiveTable", "run_duration", "AGE(last_update, start_time)"],
      ["pipelineExecDetailsTable", "run_duration", "AGE(last_update, start_time)"],
      ["pipelineExecStatusTable", "run_duration", "AGE(last_update, start_time)"],
      [
        "wsJetRulesTable",
        "authored_file_name",
        "(SELECT authored_file.source_file_name FROM workspace_control AS authored_file " +
          "WHERE authored_file.key = jet_rules.authored_file_key)",
      ],
    ]);
  });

  it("brings back maxLines and columnWidth, which the prediction did not name", () => {
    // The whole of what the 38th and 39th tables cost the schema. `error_message`
    // is a stack trace in a cell, and it is the only column in either document
    // that sets either field.
    const clamped = status.columns.filter((c) => c.maxLines !== undefined || c.columnWidth !== undefined);
    expect(clamped.map((c) => [c.name, c.maxLines, c.columnWidth])).toEqual([
      ["error_message", 3, 600],
    ]);
    expect(stats.columns.some((c) => c.maxLines ?? c.columnWidth)).toBe(false);
  });

  it("is what the non-flow corpus sets that the flow corpus does not — the whole list", () => {
    // `table.ts` predicted nine fields the screens would restore and the
    // list is short by four; this derives it rather than restating it, so a
    // fifth one cannot hide the way these two did. Fields already in the schema
    // are excluded: what is left is what a screen still has to pay for.
    const inSchema = new Set(["calculatedAs", "secondRowActions", "maxLines", "columnWidth"]);
    const owed = new Set<string>();
    for (const config of Object.values(screenTables)) {
      if (config.withClauses.length > 0) owed.add("withClauses");
      if (config.secondRowActions.length > 0) owed.add("secondRowActions");
      if (config.modelStateFormKey) owed.add("modelStateFormKey");
      if (config.hasModelStateHandler) owed.add("hasModelStateHandler");
      if (config.requestColumnDef) owed.add("requestColumnDef");
      if (config.sortColumnTableName) owed.add("sortColumnTableName");
      if (config.dataRowMinHeight !== undefined) owed.add("dataRowMinHeight");
      if (config.dataRowMaxHeight !== undefined) owed.add("dataRowMaxHeight");
      if (config.apiAction !== "read") owed.add("apiAction");
      for (const column of config.columns) {
        if (column.calculatedAs) owed.add("calculatedAs");
        if (column.maxLines) owed.add("maxLines");
        if (column.columnWidth) owed.add("columnWidth");
      }
      const walk = (where: (typeof config.whereClauses)[number]): void => {
        if (where.lookupColumnInFormState) owed.add("lookupColumnInFormState");
        if (where.like) owed.add("like");
        if (where.ge ?? where.le) owed.add("ge/le");
        if (where.orWith) walk(where.orWith);
      };
      for (const where of config.whereClauses) walk(where);
      for (const action of [...config.actions, ...config.secondRowActions]) {
        if (action.stateGroup !== 0) owed.add("stateGroup");
        if (action.hasActionDelegate) owed.add("actionDelegate");
        if (action.actionEnableCriterias?.length) owed.add("actionEnableCriterias");
      }
    }
    expect([...owed].filter((f) => !inSchema.has(f)).sort()).toEqual([
      "actionEnableCriterias",
      "apiAction",
      "dataRowMaxHeight",
      "dataRowMinHeight",
      "hasModelStateHandler",
      "like",
      "lookupColumnInFormState",
      "modelStateFormKey",
      "requestColumnDef",
      "sortColumnTableName",
      "withClauses",
    ]);
  });
});

describe("queryToolResultSetTable, the /queryTool screen's result table", () => {
  const doc = documents["queryToolResultSetTable"]!;
  const config = configOf("queryToolResultSetTable");

  it("declares no columns, and it is not alone in that", () => {
    if (doc.source !== "query") return;
    expect(doc.columns).toEqual([]);
    expect(doc.sortColumn).toBeUndefined();
    // **Four of the non-flow corpus, not one.** The other three are the process
    // errors' input records, the input table and the file viewer, and they get their columns by the other mechanism — a `read`
    // request that names none is already the request for a `columnDef`
    // (`jets/datatable/data_table_action.go`, `DoReadAction`). Asserted here
    // rather than described in `table.ts`, for the reason the enum count is.
    const columnless = Object.entries(screenTables)
      .filter(([, t]) => t.columns.length === 0)
      .map(([key]) => key)
      .sort();
    expect(columnless).toEqual([
      "inputFileViewerTable",
      "inputRecordsFromProcessErrorTable",
      "inputTable",
      "queryToolResultSetTable",
    ]);
    // The same four, arrived at from the other field. Two independently derived
    // lists agreeing is the check a single measurement cannot give itself.
    const unsorted = Object.entries(screenTables)
      .filter(([, t]) => t.sortColumnName === "")
      .map(([key]) => key)
      .sort();
    expect(unsorted).toEqual(columnless);
    // And none of the 37 flow tables is like either, which is why the schema
    // could require both until now.
    expect(Object.values(tables).filter((t) => t.columns.length === 0)).toEqual([]);
  });

  it("is the only configuration that asks the server to describe the result", () => {
    if (doc.source !== "query") return;
    expect(doc.requestColumnDef).toBe(true);
    expect(doc.apiAction).toBe("raw_query_tool");
    const asking = Object.entries({ ...tables, ...screenTables })
      .filter(([, t]) => t.requestColumnDef)
      .map(([key]) => key);
    expect(asking).toEqual(["queryToolResultSetTable"]);
  });

  it("carries a where clause that names no column, which is a gate", () => {
    if (doc.source !== "query") return;
    expect(doc.where).toEqual([{ formStateKey: "query.ready" }]);
    // One clause of the two corpora, asserted so that a second one is a decision
    // rather than an accident: a column-less clause contributes nothing to a
    // request and only blocks the table (`datatable/binding.ts`).
    const gates = Object.entries({ ...tables, ...screenTables }).flatMap(([key, t]) =>
      t.whereClauses.filter((w) => w.column === "").map(() => key),
    );
    expect(gates).toEqual(["queryToolResultSetTable"]);
  });

  it("round-trips the three sentinels the Dart spells as empty strings", () => {
    // The round trip covers this with the other 39, and it is asserted again on
    // its own because this document is the one where *absence* carries three
    // separate meanings — no columns, no sort column, no filtered column — and a
    // restore that got any of them wrong would still produce a valid document.
    const restored = fromDocument("queryToolResultSetTable", doc);
    expect(restored.columns).toEqual([]);
    expect(restored.sortColumnName).toBe("");
    expect(restored.whereClauses[0]!.column).toBe("");
    expect(restored.requestColumnDef).toBe(true);
    expect(restored).toEqual(asRestored(config));
  });
});

/**
 * The two authored documents.
 *
 * **A hand-transcribed document that is wrong is still well formed**, which was
 * found on a dialog whose *Close* button is keyed `dialogCancel` and
 * styled `dialogOk`. These two have no Dart to be wrong about — the `lookups`
 * view was never built — so the risk is not transcription but *invention*: a
 * column that is not a column, a join that does not join. The schema cannot see
 * either, because both are identifiers.
 *
 * So what is asserted here is the pair against **`jets/workspace_schema.sql`**,
 * which is the only thing that knows what `workspace.db` holds. That is the same
 * move the project makes everywhere else — check the claim against the other end
 * rather than against a reading of your own.
 */
describe("the two lookup tables, which are authored rather than translated", () => {
  const columnsOf = (key: string) =>
    authoredDocuments[key]!.columns.map((c) => `${c.table ?? ""}.${c.name}`);

  it("select only columns workspace_schema.sql declares", () => {
    // `lookup_tables` and `lookup_columns` from `jets/workspace_schema.sql`, and
    // `workspace_control.source_file_name`, which every other compiled view joins
    // to the same way.
    const schema: Record<string, string[]> = {
      lookup_tables: [
        "key", "name", "table_name", "csv_file", "lookup_key", "lookup_resources", "source_file_key",
      ],
      lookup_columns: ["lookup_table_key", "name", "type", "as_array"],
      workspace_control: ["key", "source_file_name", "is_main"],
    };
    for (const key of AUTHORED_KEYS) {
      for (const qualified of columnsOf(key)) {
        const [table, column] = qualified.split(".");
        expect(schema[table!], `${key}: ${qualified}`).toBeDefined();
        expect(schema[table!], `${key}: ${qualified}`).toContain(column);
      }
    }
  });

  it("join on the foreign keys that schema declares, and qualify every column", () => {
    const doc = authoredDocuments["wsLookupTableTable"]!;
    expect(doc.source).toBe("query");
    if (doc.source !== "query") return;
    expect(doc.where).toEqual([{ column: "source_file_key", joinWith: "workspace_control.key" }]);

    const columns = authoredDocuments["wsLookupColumnTable"]!;
    expect(columns.source).toBe("query");
    if (columns.source !== "query") return;
    expect(columns.where).toEqual([
      { column: "lookup_table_key", table: "lookup_columns", joinWith: "lookup_tables.key" },
    ]);
    // Every column names its table. Both documents have a two-table `FROM` and
    // `wsLookupColumnTable` selects two columns called `name`, so an unqualified
    // one is ambiguous to the server rather than merely untidy.
    for (const key of AUTHORED_KEYS) {
      for (const c of authoredDocuments[key]!.columns) expect(c.table, key).toBeTruthy();
    }
  });

  it("read the compiled workspace, like the six they sit beside", () => {
    for (const key of AUTHORED_KEYS) {
      const doc = authoredDocuments[key]!;
      expect(doc.source).toBe("query");
      if (doc.source !== "query") return;
      expect(doc.apiAction).toBe("workspace_read");
      for (const from of doc.from) expect(from.schema).toBe("$SCHEMA");
      // The sort has to name its table for the same reason the columns do.
      expect(doc.sortColumnTable).toBeTruthy();
    }
  });
});

describe("the schema rejects", () => {
  const base = () => structuredClone(documents["lfSourceConfigTable"]!) as Record<string, unknown>;
  const staticBase = () => structuredClone(documents["input_format"]!) as Record<string, unknown>;
  const rejects = (doc: unknown) => expect(TableConfigDocumentSchema.safeParse(doc).success).toBe(false);

  it("a document with no source", () => {
    const doc = base();
    delete doc["source"];
    rejects(doc);
  });

  it("a static table that names a schema", () => {
    rejects({ ...staticBase(), from: [{ schema: "jetsapi", table: "client_registry" }] });
  });

  it("a query table that carries rows", () => {
    rejects({ ...base(), rows: [["a"]] });
  });

  it("a query table with no from clause", () => {
    rejects({ ...base(), from: [] });
  });

  it("a static table with no columns", () => {
    // **This case read "a table with no columns" and used a query table until
    // the Query Tool table**, which is the whole of what changed: a query table may declare none
    // and the server describes the result, and a static table's rows are compiled
    // in with nothing to describe them.
    rejects({ ...staticBase(), columns: [] });
  });

  it("a static table with no sortColumn", () => {
    const doc = staticBase();
    delete doc["sortColumn"];
    rejects(doc);
  });

  it("a requestColumnDef of false, rather than absent", () => {
    // `z.literal(true)`: the field is a request, and "do not request" is said by
    // omission. Two spellings for one meaning again, and it is the same
    // shape `apiAction`'s absent `read` takes one field over.
    rejects({ ...base(), requestColumnDef: false });
  });

  it("a requestColumnDef on a static table, which sends nothing", () => {
    rejects({ ...staticBase(), requestColumnDef: true });
  });

  it("an unknown action type", () => {
    // The enum is the point: `actionType` in the Dart is a bare string, and the
    // seven here are the seven the corpus uses.
    rejects({ ...base(), actions: [{ key: "k", label: "L", action: "exec_ddl", style: "primary" }] });
  });

  it("an apiAction outside the three-member enum", () => {
    // **The security cut, narrowed rather than relaxed.** This case read
    // "an apiAction, which this document deliberately has no field for" until the
    // first screen needed `workspace_read`. The property it protects is unchanged:
    // `apiAction` reaches `DataTableAction.Action` and dispatches over the whole
    // switch in `jets/apiserver/api_tables.go` (`DoDataTableAction`), so what must
    // stay impossible is an authored table naming `exec_ddl`. A closed enum of
    // three is a different object from a free string, and
    // `additionalProperties: false` no longer carries this constraint on its own.
    rejects({ ...base(), apiAction: "exec_ddl" });
    rejects({ ...base(), apiAction: "insert_rows" });
    // Not a member either: `read` is said by omission, and two spellings for one
    // meaning is what the three members exist to avoid.
    rejects({ ...base(), apiAction: "read" });
  });

  it("an apiAction on a static table, which sends nothing", () => {
    rejects({ ...staticBase(), apiAction: "workspace_read" });
  });

  const gated = (enableWhen: unknown) => ({
    ...base(),
    actions: [{ key: "k", label: "L", action: "doAction", style: "primary", enableWhen }],
  });

  it("an enableWhen naming an unknown comparison", () => {
    rejects(gated([[{ column: "status", is: "startsWith", value: "x" }]]));
  });

  it("an enableWhen with an empty conjunction, or none at all", () => {
    // An empty inner list is vacuously true and would *enable* the button, which
    // is the opposite of what writing a gate means; an empty outer list disables
    // it forever. Neither is a thing a document should be able to say by
    // accident, and `.min(1)` on both is why it cannot.
    rejects(gated([[]]));
    rejects(gated([]));
  });

  it("an enableWhen criterion with no value", () => {
    // Nullable in the Dart, where it means "a gate that never opens" on
    // `contains` and "test for an empty cell" on `equals`. No configuration wants
    // either, and both deserve their own spelling if one ever does.
    rejects(gated([[{ column: "status", is: "contains", value: "" }]]));
    rejects(gated([[{ column: "status", is: "contains" }]]));
  });

  it("an unknown property anywhere", () => {
    rejects({ ...base(), defaultToAllRows: true });
  });

  it("fromConfigRowActions on any arm, so no document can name a deployment's buttons", () => {
    // The objection to authored deployment buttons, made a property of the
    // schema rather than of a convention: the
    // custom buttons come from `JETS_CUSTOM_BUTTONS_CONFIG_JSON` at run time.
    // `jets/userflow/table_schema_test.go` asserts the same of the Go copy.
    const button = { key: "k", label: "L", action: "doAction", actionName: "a", style: "secondary" };
    rejects({ ...base(), fromConfigRowActions: [button] });
    rejects({ ...staticBase(), fromConfigRowActions: [button] });
  });

  it("an empty thirdRowActions, and one on a static table", () => {
    // Absent is how a document says it has no third row, as for the second.
    rejects({ ...base(), thirdRowActions: [] });
    const button = { key: "k", label: "L", action: "doAction", actionName: "a", style: "secondary" };
    rejects({ ...staticBase(), thirdRowActions: [button] });
  });

  it("a negative keyColumnIdx", () => {
    rejects({ ...base(), formStateBinding: { keyColumnIdx: -1 } });
  });

  it("a schemaVersion other than 1", () => {
    rejects({ ...base(), schemaVersion: 2 });
  });
});

/**
 * The third action row (2026-10-01).
 *
 * No Dart configuration had one, so nothing in the round trip above exercises it;
 * these build one on `pipelineExecStatusTable`, the table that gets it, and follow
 * it through every walk `actionRowsOf` now feeds.
 */
describe("thirdRowActions", () => {
  const third: TableAction = {
    key: "getRunManifest",
    label: "Get Run Manifest",
    action: "doAction",
    actionName: "getRunManifest",
    style: "secondary",
    isEnabled: "alwaysEnabled",
  } as TableAction;
  const withThird = (): TableConfigDocument =>
    ({ ...structuredClone(documents["pipelineExecStatusTable"]!), thirdRowActions: [third] }) as TableConfigDocument;

  it("is accepted on a query table", () => {
    expect(TableConfigDocumentSchema.safeParse(withThird()).success).toBe(true);
  });

  it("survives the translation to the model and back, in its own row", () => {
    const config = fromDocument("pipelineExecStatusTable", withThird());
    expect(config.thirdRowActions.map((a) => a.key)).toEqual(["getRunManifest"]);
    expect(config.secondRowActions.map((a) => a.key)).not.toContain("getRunManifest");
    const back = toDocument(config);
    expect(back.source === "query" ? back.thirdRowActions?.map((a) => a.key) : undefined).toEqual([
      "getRunManifest",
    ]);
  });

  it("is the third of the rows actionRowsOf names, after the other two", () => {
    expect(actionRowsOf(withThird()).map(([row]) => row)).toEqual([
      "actions",
      "secondRowActions",
      "thirdRowActions",
    ]);
  });

  it("is read by every walk: action names, escape names and escape references", () => {
    const doc = withThird();
    expect(actionNamesOf(doc)).toContain("getRunManifest");
    expect(escapeNamesOf(doc)).toContain("alwaysEnabled");
    expect(tableEscapeReferences(doc)).toContainEqual({
      kind: "predicates",
      name: "alwaysEnabled",
      at: "/thirdRowActions/0/isEnabled",
    });
  });

  it("is checked against the action document, with a pointer into its own row", () => {
    const findings = validateTableActions(
      { schemaVersion: 1, actions: {} } as never,
      { schemaVersion: 1, forms: { showFailureDetailsDialog: {} } } as never,
      { pipelineExecStatusTable: withThird() },
    );
    expect(findings.map((f) => f.path)).toContain("/pipelineExecStatusTable/thirdRowActions/0/actionName");
  });
});

/**
 * The rules unit test tables (2026-10-11).
 *
 * **They are read against the schema of what they read**, because that is the
 * contract between two pieces of work: the server side defined the two `jetsapi` tables in
 * `jets/jets_schema.json`, and a column named here that the table does not have
 * is a query the server refuses, which nothing else in this suite would see.
 */
describe("the rules unit test tables", () => {
  const jetsSchema = JSON.parse(
    readFileSync(fileURLToPath(new URL("../../../jets/jets_schema.json", import.meta.url)), "utf8"),
  ) as { schemaName: string; tableName: string; columns: { columnName: string }[] }[];
  const columnsOf = (table: string): string[] =>
    jetsSchema.find((t) => t.schemaName === "jetsapi" && t.tableName === table)?.columns.map((c) => c.columnName) ?? [];

  it("read only columns the jetsapi tables have", () => {
    for (const key of ["rutExecutionTable", "rutCheckTable"]) {
      const doc = documents[key]!;
      if (doc.source !== "query") throw new Error(`${key} is not a query table`);
      const table = doc.from[0]!.table ?? "";
      const have = columnsOf(table);
      expect(have.length, `${table} is not in jets_schema.json`).toBeGreaterThan(0);
      const named = [...doc.columns.map((c) => c.name), ...(doc.where ?? []).map((w) => w.column ?? "")];
      expect(named.filter((c) => !have.includes(c)), key).toEqual([]);
    }
  });

  it("shows each rule's own file on the Jet Rules tab, from the column the compile writes", () => {
    // `jet_rules.authored_file_key` (2026-11-13): the file a rule is written in,
    // beside `source_file_key`, the main rule file. Nullable, so the name is a
    // scalar subquery rather than a third FROM entry, whose join would drop a
    // rule the compiler had no file name for.
    const sql = readFileSync(fileURLToPath(new URL("../../../jets/workspace_schema.sql", import.meta.url)), "utf8");
    const body = /CREATE TABLE IF NOT EXISTS jet_rules \(([\s\S]*?)\n\);/.exec(sql)?.[1] ?? "";
    expect(body).toMatch(/^\s*authored_file_key\s+INTEGER\b/m);
    const doc = documents["wsJetRulesTable"]!;
    if (doc.source !== "query") throw new Error("wsJetRulesTable is not a query table");
    const names = doc.columns.map((c) => c.name);
    expect(names.indexOf("authored_file_name")).toBe(names.indexOf("source_file_name") + 1);
    const file = doc.columns.find((c) => c.name === "authored_file_name")!;
    expect(file.label).toBe("File");
    expect(file.table).toBeUndefined();
    expect(file.calculatedAs).toBe(
      "(SELECT authored_file.source_file_name FROM workspace_control AS authored_file " +
        "WHERE authored_file.key = jet_rules.authored_file_key)",
    );
  });

  it("reads the test cases from the unit_tests table the compile writes", () => {
    // The compile records each `.tst.json` in `workspace.db`, and
    // `jets/workspace_schema.sql` is the only thing that knows its columns.
    const sql = readFileSync(fileURLToPath(new URL("../../../jets/workspace_schema.sql", import.meta.url)), "utf8");
    const body = /CREATE TABLE IF NOT EXISTS unit_tests \(([\s\S]*?)\n\);/.exec(sql)?.[1] ?? "";
    const declared = body
      .split("\n")
      .map((line) => line.trim().split(/\s+/)[0] ?? "")
      .filter((word) => /^[a-z_]+$/.test(word));
    expect(declared).toEqual(["path", "test_name", "process_name", "legacy_mode", "comment", "findings"]);
    const doc = documents["rutTestCaseTable"]!;
    if (doc.source !== "query") throw new Error("rutTestCaseTable is not a query table");
    expect(doc.from).toEqual([{ schema: "$SCHEMA", table: "unit_tests" }]);
    expect(doc.columns.map((c) => c.name)).toEqual(declared);
    // Multi-select, and what the fanOut posts is the path, which the server reads
    // as `test_path`.
    expect(doc.isCheckboxSingleSelect).toBeUndefined();
    expect(doc.formStateBinding?.otherColumns).toEqual([{ stateKey: "test_path", columnIdx: 0 }]);
  });

  it("sort every query table on a column the table shows", () => {
    // `resolveSortColumn` (`model.ts`) resolves the configured sort column among
    // the *visible* columns and sends an empty one otherwise, so a query table
    // sorted on a hidden column is not sorted at all. `rutExecutionTable` was, on
    // its hidden `key`, until a FlowRunner test read the request it sent
    // (2026-10-11). Asserted over every query document rather than the three,
    // because nothing else checks it: on that day the only tables sorting on a
    // hidden column were six static option tables, whose rows the server never
    // orders.
    const offenders = Object.entries(documents)
      .filter(([, doc]) => doc.source === "query" && doc.sortColumn !== undefined && doc.sortColumn !== "")
      .filter(([, doc]) => !doc.columns.some((c) => c.name === doc.sortColumn && !c.isHidden))
      .map(([key, doc]) => `${key}: ${doc.sortColumn}`);
    expect(offenders).toEqual([]);
  });

  it("qualify a numeric sort column with its table, so PostgreSQL sorts it as a number", () => {
    // Found by a browser pass (2026-10-11): `rutCheckTable` listed
    // checks 10, 11, 12, 8, 9 under "#" ascending. `buildQuery` selects every
    // column as `"col"::text` and orders by the bare sort column when the request
    // names no table, which PostgreSQL resolves to the *text output* column
    // (`jets/datatable/data_table_action.go`, `buildQuery` and
    // `makeSelectColumns`). Naming the table reaches the table column instead.
    //
    // **What reaches the request is the sort column's own `table`, not the
    // document's `sortColumnTable`**: `resolveSortColumn` (`model.ts`) takes
    // `col.table`, and the document field is carried into the model and read by
    // nothing on the request path. So that is what is asserted.
    //
    // Over every query document. Two shipped tables sort on an unqualified
    // numeric column today and are listed rather than fixed here, because they
    // are not the rules unit test harness's (it reports them); a third
    // appearing fails. Timestamps are not checked: their text form sorts in time
    // order, so the cast is harmless for them.
    const KNOWN_UNQUALIFIED = ["cpipesExecDetailsTable", "pipelineExecDetailsTable"];
    const offenders = Object.entries(documents)
      .filter(([, doc]) => doc.source === "query")
      .filter(([, doc]) => {
        const sorted = doc.columns.find((c) => c.name === doc.sortColumn);
        return sorted?.isNumeric === true && !sorted.table;
      })
      .map(([key]) => key)
      .sort();
    expect(offenders).toEqual(KNOWN_UNQUALIFIED);
    for (const key of ["rutExecutionTable", "rutCheckTable"]) {
      const doc = documents[key]!;
      if (doc.source !== "query") throw new Error(`${key} is not a query table`);
      expect(doc.columns.find((c) => c.name === "key")?.table, key).toBe(doc.from[0]!.table);
    }
  });

  it("gate every read on workspace_ide by reading through workspace_read", () => {
    // `DoReadAction` requires `jetstore_read`, which three roles hold;
    // `DoWorkspaceReadAction` requires `workspace_ide`, which only the knowledge
    // engineer holds. The flow is protected exactly as well as its reads are
    // so all three take the second path — the two `jetsapi`
    // tables included, which that handler reads from PostgreSQL.
    // The three of `FEATURE_KEYS` that are this harness's: the Home tabs added to
    // the list on 2026-11-08 read through `read`, gated on `jetstore_read`, as
    // the two tabs beside them do.
    for (const key of ["rutExecutionTable", "rutTestCaseTable", "rutCheckTable"]) {
      const doc = documents[key]!;
      expect(doc.source === "query" && doc.apiAction, key).toBe("workspace_read");
    }
  });

  it("show a run's checks for the run the hub selected, newest run first", () => {
    const hub = documents["rutExecutionTable"]!;
    const checks = documents["rutCheckTable"]!;
    if (hub.source !== "query" || checks.source !== "query") throw new Error("not query tables");
    expect(hub.sortColumn).toBe("key");
    expect(hub.sortAscending).toBe(false);
    expect(hub.isCheckboxSingleSelect).toBe(true);
    expect(hub.where).toEqual([{ column: "workspace_name", formStateKey: "workspace_name" }]);
    expect(checks.where).toEqual([{ column: "execution_key", formStateKey: "rutExecutionTable" }]);
    // The log the *View Log* dialog shows is bound by the column the action names.
    const log = hub.columns.findIndex((c) => c.name === "log");
    expect(hub.formStateBinding?.otherColumns).toContainEqual({ stateKey: "log", columnIdx: log });
    expect(hub.actions?.find((a) => a.key === "rutViewLog")?.navigationParams).toEqual({ log });
  });
});
