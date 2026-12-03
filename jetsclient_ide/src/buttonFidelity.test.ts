/**
 * Every button the ported flows draw, against the Dart it was transcribed
 * from (eleven flows at first; the six in `FLOW_DOCUMENTS` since 2026-10-01).
 *
 * **What was unverified was fidelity, not function.** The flows are ported, they run
 * under test, and nothing here suggested they were broken. What was recorded is
 * narrower and exact: **the one artefact that could have checked button fidelity did
 * not contain buttons.** `allFields` walked the three *field* containers a
 * `FormConfig` may use and `FormConfig.actions` is a fourth, so `form_fields.json`
 * reported **zero** of the flows' 143 action-bar buttons until jetstore#2022 —
 * and `form_fields.json` is what the flow port's form work was sized against. The port
 * transcribed from the Dart rather than from the corpus, which is why it worked, and
 * which is also why nothing checked it.
 *
 * **This file is the check that was infeasible before that commit and is a file
 * comparison after it.** It makes no causal claim and asserts no history; it reads
 * two generated corpora and the authored documents in `FLOW_DOCUMENTS` (eleven at
 * first) and compares them button by
 * button.
 *
 * ## The result, stated as a measurement
 *
 * **147 of 147 buttons match**, across 51 forms in 11 documents: the same key, the
 * same label, the same style, the same capability and the same enablement. The
 * assertions below are that measurement rather than a summary of it — if a number
 * moves, a person reads this file. **145 of 145 across 50 forms in 10 since
 * 2026-10-01**, when `registerFileKeyUF` was retired; see `FLOW_DOCUMENTS`.
 *
 * Three things the comparison had to get right, and each is encoded rather than
 * assumed:
 *
 * 1. **Two corpora, not one.** The obvious corpus is `form_fields.json`, and one of the
 *    flow documents carries a form that is not in it: `homeFiltersUF` holds
 *    `showFailureDetailsDialog`, which lives in `screen_configs.json` because it is a
 *    non-flow screen's dialog. A check reading only the flows' corpus would have
 *    reported it as a document form with no Dart counterpart and been wrong.
 * 2. **Three action names were deliberately renamed**, and `RENAMED_BY_THE_RUNTIME`
 *    below carries the reason for each. They are not transcription drift.
 * 3. **A button can sit among the fields rather than in the action bar**, on both
 *    sides — `FormActionConfig` among a Dart form's fields, `field: "button"` among a
 *    document's rows. Three of the 147 do. The two containers are compared
 *    separately, because a button in the bar and a button in the layout are placed by
 *    different widgets and swapping one for the other would be a real difference.
 *
 * ## What this does not establish
 *
 * It compares **declarations**. A button that is present, correctly named, correctly
 * styled and correctly gated can still run the wrong action — that is failures 2
 * through 5 of `docs/src/content/docs/developer/testing/web-app/action-documents.md`, and none of them is visible from here.
 * `checkActions` (`userflow/documentSet.ts`) already refuses a button naming an
 * action the document does not define, so the two checks are complementary and
 * neither subsumes the other.
 *
 * It also dies with the Flutter app, for `corpusFixtures.test.ts`'s reason: retiring it
 * deletes `jetsclient/`, and these fixtures stop being a mirror of a running app.
 */

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const here = fileURLToPath(new URL("./", import.meta.url));

/** One button as a Dart corpus reports it (`corpus_support.dart`, `formActionsOf`). */
interface DartButton {
  key: string;
  label: string;
  buttonStyle: string;
  capability?: string;
  enableOnlyWhenFormValid?: boolean;
  enableOnlyWhenFormNotValid?: boolean;
}

interface DartField {
  type: string;
  [k: string]: unknown;
}

interface DartForm {
  actions?: DartButton[];
  fields?: DartField[];
}

/** One button as a `.form.json` declares it (`userflow/form.ts`, `FormActionSchema`). */
interface DocButton {
  action: string;
  label: string;
  style?: string;
  capability?: string;
  enableOnlyWhenFormValid?: boolean;
  enableOnlyWhenFormNotValid?: boolean;
}

interface DocField {
  field: string;
  [k: string]: unknown;
}

interface DocForm {
  rows?: DocField[][];
  actions?: DocButton[];
}

function readJson<T>(relative: string): T {
  return JSON.parse(readFileSync(here + relative, "utf8")) as T;
}

/**
 * The Dart side: both corpora, merged by form key.
 *
 * The flows' corpus wins a collision, and there are none — the 50 keys and the 28 are
 * disjoint, which the test below asserts rather than trusts.
 */
function dartForms(): Record<string, DartForm> {
  const flows = readJson<{ forms: Record<string, DartForm> }>(
    "datatable/fixtures/form_fields.json",
  ).forms;
  const screens = readJson<{ forms: Record<string, DartForm> }>(
    "screens/fixtures/screen_configs.json",
  ).forms;
  return { ...screens, ...flows };
}

/**
 * **Ten since 2026-10-01**: `registerFileKeyUF` was retired,
 * its schema event now submitted
 * from the Pipeline Status table's *Put Schema Event* dialog. Its one form,
 * `rfkSubmitSchemaEvent`, carried two buttons, which is the whole of the drop from
 * 147 to 145 and from 51 forms to 50 below. Its Dart record stays in
 * `form_fields.json`, which is a measurement of the deleted app and not a list of
 * what ships.
 */
/**
 * **Seven the same day**: `clientRegistryUF`, `pipelineConfigUF` and
 * `sourceConfigUF` left this comparison when they were made to open on their table.
 * Their add-or-edit forms are gone, the
 * table pages offer *Close* and *Edit* rather than *Previous*, *Cancel* and *Next*,
 * *Cancel* in their wizards returns to the table, and the last page saves with
 * `ufNext` — so they are no longer a measurement of the Dart, and keeping them here
 * would make this test record the divergence rather than catch drift. They are
 * hand-authored now (`userflow/schema.test.ts`, `HAND_AUTHORED`). Their Dart forms
 * stay in `form_fields.json`, for the reason given above.
 *
 * **Six the same day again**: `fileMappingUF` left on the same terms,
 * when the Dart's *Done* (`ufCompleted`) was
 * removed from its mapping page, leaving *Previous* back to the source table. Its
 * three forms and seven buttons as compared until then are the whole of the drop
 * from 21 and 60 below.
 */
const FLOW_DOCUMENTS = [
  "homeFiltersUF",
  "loadConfigUF",
  "loadFilesUF",
  "mapFileUF",
  "startPipelineUF",
  "workspacePullUF",
] as const;

/**
 * Forms a flow document carries that **no Dart form was ever transcribed from**,
 * as `<document>/<form>`, each with the reason. Excluded from every comparison
 * below, because there is nothing to compare them with — and listed rather than
 * inferred, so that a transcription which lost its Dart counterpart still fails.
 *
 * `homeFiltersUF/putSchemaEventDialog`: added
 * 2026-10-01. `pipelineExecStatusTable`'s first row opens it, and every
 * flow that draws that table must carry the forms its buttons open
 * (`validateTableActions`). The Flutter app's nearest relative is
 * `rfkSubmitSchemaEvent`, which had a file-key field and a different capability;
 * this is a new dialog, not a port of that one.
 *
 * `loadConfigUF/wpCheckDomainKeysUF`: added 2026-12-03. The page a load goes to
 * when a file registration's domain keys are not its source configuration's,
 * with *Close* and *Repair*. The Flutter app had no such check.
 */
const NO_DART_ORIGINAL = new Set([
  "homeFiltersUF/putSchemaEventDialog",
  "loadConfigUF/wpCheckDomainKeysUF",
]);

function documentForms(): Array<{ document: string; form: string; config: DocForm }> {
  const out: Array<{ document: string; form: string; config: DocForm }> = [];
  for (const name of FLOW_DOCUMENTS) {
    const doc = readJson<{ forms: Record<string, DocForm> }>(
      `../../jets/workspace_assets/user_flows/${name}.form.json`,
    );
    for (const [form, config] of Object.entries(doc.forms)) {
      if (NO_DART_ORIGINAL.has(`${name}/${form}`)) continue;
      out.push({ document: name, form, config });
    }
  }
  return out;
}

/**
 * The three renames, each with why it is not drift.
 *
 * **The schema did not force any of them.** `Identifier` (`userflow/schema.ts`) is
 * `/^[A-Za-z0-9_.-]+$/` and accepts a dot, so `dialog.cancelAction` would have parsed.
 * That is worth saying plainly, because "the grammar made me" would be the easy
 * reading and it is false.
 *
 *  - `dialog.cancelAction` → `dialogCancel`: **the runtime owns this name.**
 *    `DIALOG_CANCEL` (`userflow/FormDialog.tsx`) is a constant of the dialog host, not
 *    a transcription of anything — a document has to spell it the host's way for the
 *    dialog to close.
 *  - `mapper.ok` → `mapperOk`, `mapper.draft` → `mapperDraft`: a naming choice, made
 *    when these three moved into `mapFileUF.ua.json`
 *    (`actions/flowActions.test.ts`). Both are defined there and both are referenced
 *    from the form document, and `checkActions` refuses a button naming an action the
 *    document does not define — so the pair cannot drift apart even though the rename
 *    itself is recorded nowhere but here.
 */
const RENAMED_BY_THE_RUNTIME: Record<string, string> = {
  "dialog.cancelAction": "dialogCancel",
  "mapper.ok": "mapperOk",
  "mapper.draft": "mapperDraft",
};

/**
 * Buttons that run a different action than the Dart's, keyed
 * `<document>/<form>/<Dart button key>`, with the action the document names.
 *
 *  - `loadConfigUF/wpConfirmLoadConfigUF/ufCompleted` → `wpLoadConfigOkUF`
 *    (2026-12-03). *Confirm* ran `ufCompleted`, which runs the state's action,
 *    `wpLoadConfigOkUF`, and leaves the flow. Since the domain key check the load
 *    may go on to the check page, so the button runs the action itself, which
 *    closes the flow or goes to that page. The label, capability and enablement
 *    are still the Dart's.
 */
const REWIRED_SINCE_THE_DART: Record<string, string> = {
  "loadConfigUF/wpConfirmLoadConfigUF/ufCompleted": "wpLoadConfigOkUF",
};

/**
 * The labels the documents correct rather than copy, keyed
 * `<document>/<form>/<Dart button key>`, each with the Dart's label and the
 * document's.
 *
 * **The Dart fixture keeps the Dart's spelling**: `datatable/fixtures/form_fields.json`
 * records what Flutter shipped, and a correction made there would hide that a
 * document differs from it. So a correction is a named exception here, and the
 * test below fails if an entry stops describing both sides.
 *
 *  - *Comfirm* → *Confirm*, on the confirmation step of the two flows that end
 *    in one: 2026-10-27.
 */
const CORRECTED_FROM_THE_DART: Record<string, { dart: string; document: string }> = {
  "loadConfigUF/wpConfirmLoadConfigUF/ufCompleted": { dart: "Comfirm", document: "Confirm" },
  "workspacePullUF/wpConfirmPullWorkspaceUF/ufCompleted": { dart: "Comfirm", document: "Confirm" },
};

/**
 * Dart button styles against document styles.
 *
 * **This map is a reading, and the test below checks it is the only consistent one
 * rather than asking to be believed.** The Dart has five styles across these forms
 * and the document has three; nothing in either repository states the
 * correspondence, so asserting `style` against a hand-written table would be
 * asserting my own transcription. What the test does instead is derive the relation
 * from the data and require it to be a *function* — no Dart style mapping to two
 * document styles — and then require it to equal this table. A disagreement is then
 * either a real difference or a rule this table has got wrong, and both are worth a
 * person.
 */
const STYLE: Record<string, string> = {
  ufPrimary: "primary",
  ufSecondary: "secondary",
  dialogOk: "primary",
  dialogCancel: "secondary",
  predominentInForm: "primary",
};

function dartBar(f: DartForm): DartButton[] {
  return f.actions ?? [];
}

function dartInField(f: DartForm): DartButton[] {
  return (f.fields ?? [])
    .filter((x) => x.type === "FormActionConfig")
    .map((x) => x as unknown as DartButton);
}

function docBar(f: DocForm): DocButton[] {
  return f.actions ?? [];
}

function docInField(f: DocForm): DocButton[] {
  return (f.rows ?? []).flat().filter((x) => x.field === "button") as unknown as DocButton[];
}

function renamed(key: string): string {
  return RENAMED_BY_THE_RUNTIME[key] ?? key;
}

// The titles said "the eleven flows" and "the eleven documents" until 2026-10-27.
describe("the ported flows' buttons against the Dart", () => {
  it("has a Dart form for every form the compared documents declare", () => {
    const dart = dartForms();
    const missing = documentForms()
      .filter(({ form }) => !(form in dart))
      .map(({ document, form }) => `${document}/${form}`);
    expect(missing).toEqual([]);
  });

  it("excludes only forms that exist and have no Dart counterpart", () => {
    // The exclusion list cannot go stale silently in either direction: an entry
    // naming a form that is gone, or one that turns out to have a Dart original,
    // fails here rather than quietly shrinking the comparison.
    const dart = dartForms();
    for (const entry of NO_DART_ORIGINAL) {
      const [document, form] = entry.split("/") as [string, string];
      const doc = readJson<{ forms: Record<string, DocForm> }>(
        `../../jets/workspace_assets/user_flows/${document}.form.json`,
      );
      expect({ entry, inDocument: form in doc.forms, inDart: form in dart }).toEqual({
        entry,
        inDocument: true,
        inDart: false,
      });
    }
  });

  it("corrects only labels that still differ as CORRECTED_FROM_THE_DART says", () => {
    // Like the exclusion list above, the corrections cannot go stale silently: an
    // entry whose Dart label changed, or whose document label no longer carries
    // the correction, fails here rather than excusing a difference nobody made.
    const dart = dartForms();
    const docs = new Map(documentForms().map((x) => [`${x.document}/${x.form}`, x.config]));
    for (const [entry, { dart: dartLabel, document: docLabel }] of Object.entries(
      CORRECTED_FROM_THE_DART,
    )) {
      const [document, form, key] = entry.split("/") as [string, string, string];
      const d = dart[form] ?? {};
      const config = docs.get(`${document}/${form}`) ?? {};
      const pair = [
        ...zip(dartBar(d), docBar(config)),
        ...zip(dartInField(d), docInField(config)),
      ].find(([a]) => a.key === key);
      expect({ entry, dart: pair?.[0].label, document: pair?.[1].label }).toEqual({
        entry,
        dart: dartLabel,
        document: docLabel,
      });
    }
  });

  it("draws the two corpora from disjoint form keys, so merging them loses nothing", () => {
    const flows = Object.keys(
      readJson<{ forms: Record<string, DartForm> }>("datatable/fixtures/form_fields.json").forms,
    );
    const screens = Object.keys(
      readJson<{ forms: Record<string, DartForm> }>("screens/fixtures/screen_configs.json").forms,
    );
    expect(flows.filter((k) => screens.includes(k))).toEqual([]);
  });

  // The measurement. It is an equality rather than a lower bound so that adding a
  // form or a button brings somebody back to this file — which is the whole value of
  // a fidelity check that has already passed.
  it("compares 50 buttons across 17 forms in 6 documents", () => {
    const dart = dartForms();
    let forms = 0;
    let buttons = 0;
    for (const { form, config } of documentForms()) {
      forms += 1;
      buttons += docBar(config).length + docInField(config).length;
      const d = dart[form] ?? {};
      expect(dartBar(d).length + dartInField(d).length).toBe(
        docBar(config).length + docInField(config).length,
      );
    }
    // 51 and 147 until `registerFileKeyUF` was retired, 2026-10-01; 50 and 145
    // until the same day's changes took three flows out of the
    // comparison (see `FLOW_DOCUMENTS`); 21 and 60 until `fileMappingUF` followed
    // them; 18 and 53 until Release 4.0.4
    // removed `startPipelineUF`'s merged-sources form and its three buttons
    // (2026-10-15).
    expect(forms).toBe(17);
    expect(buttons).toBe(50);
  });

  it("declares the same buttons, in the same container, in the same order", () => {
    const dart = dartForms();
    const differences: string[] = [];
    for (const { document, form, config } of documentForms()) {
      const d = dart[form] ?? {};
      for (const [where, a, b] of [
        ["action bar", dartBar(d), docBar(config)],
        ["in-field", dartInField(d), docInField(config)],
      ] as Array<[string, DartButton[], DocButton[]]>) {
        const want = a.map(
          (x) => REWIRED_SINCE_THE_DART[`${document}/${form}/${x.key}`] ?? renamed(x.key),
        );
        const got = b.map((x) => x.action);
        if (want.join(",") !== got.join(",")) {
          differences.push(`${document}/${form} ${where}: dart ${want} vs document ${got}`);
        }
      }
    }
    expect(differences).toEqual([]);
  });

  it("gives every button the Dart's label, capability and enablement", () => {
    const dart = dartForms();
    const differences: string[] = [];
    for (const { document, form, config } of documentForms()) {
      const d = dart[form] ?? {};
      for (const [a, b] of [
        ...zip(dartBar(d), docBar(config)),
        ...zip(dartInField(d), docInField(config)),
      ]) {
        const at = `${document}/${form}/${a.key}`;
        const corrected = CORRECTED_FROM_THE_DART[at];
        const label = corrected && corrected.dart === a.label ? corrected.document : a.label;
        if (label !== b.label) differences.push(`${at} label: ${a.label} vs ${b.label}`);
        // **The capability is the field to check hardest.** 20 capability claims on a
        // button were invisible to every corpus until jetstore#2022, 7 of them the flows'.
        // A button that lost its capability in transcription is a control offered to
        // someone the Dart hides it from — and the server refuses either way, so the
        // failure is a user pressing a button that cannot work, **not** a privilege
        // escalation. All 7 are present; this line is what keeps that true.
        if ((a.capability ?? null) !== (b.capability ?? null)) {
          differences.push(`${at} capability: ${a.capability} vs ${b.capability}`);
        }
        for (const flag of ["enableOnlyWhenFormValid", "enableOnlyWhenFormNotValid"] as const) {
          if (Boolean(a[flag]) !== Boolean(b[flag])) {
            differences.push(`${at} ${flag}: ${Boolean(a[flag])} vs ${Boolean(b[flag])}`);
          }
        }
      }
    }
    expect(differences).toEqual([]);
  });

  // Two assertions rather than one, because the second is what makes the first mean
  // anything: the observed relation is a function, *and* it is this table.
  it("maps each Dart button style onto exactly one document style, as STYLE says", () => {
    const dart = dartForms();
    const observed = new Map<string, Set<string>>();
    for (const { form, config } of documentForms()) {
      const d = dart[form] ?? {};
      for (const [a, b] of [
        ...zip(dartBar(d), docBar(config)),
        ...zip(dartInField(d), docInField(config)),
      ]) {
        const seen = observed.get(a.buttonStyle) ?? new Set<string>();
        seen.add(b.style ?? "(none)");
        observed.set(a.buttonStyle, seen);
      }
    }
    const ambiguous = [...observed].filter(([, v]) => v.size > 1);
    expect(ambiguous.map(([k, v]) => `${k} -> ${[...v]}`)).toEqual([]);
    const asTable = Object.fromEntries([...observed].map(([k, v]) => [k, [...v][0]]));
    // **`predominentInForm` is no longer observed, since 2026-10-01**: its only
    // buttons were `pipelineConfigUF`'s two inline *Add Data Source* buttons, and
    // that flow left this comparison. The mapping is kept in `STYLE`
    // because it is still what the Dart meant; what changed is that nothing here
    // measures it.
    const { predominentInForm, ...measured } = STYLE;
    void predominentInForm;
    expect(asTable).toEqual(measured);
  });
});

function zip<A, B>(a: A[], b: B[]): Array<[A, B]> {
  return a.slice(0, Math.min(a.length, b.length)).map((x, i) => [x, b[i]!]);
}
