Two files here, and only one of them had a section until 2026-08-25:
`table_configs.json` and `form_fields.json`.

---

# `table_configs.json` — the user flows' table configurations, as data

~~Generated from the running Flutter app. **Do not edit it by hand.**~~
**Both halves of that stopped being true and they stopped at different times —
corrected 2026-08-27.**

**It cannot be regenerated.** Retiring the Flutter app deleted `jetsclient/`, and with it
`test/table_config_corpus_test.dart` and `jetsclient_ide/src/corpusFixtures.test.ts`
— the generator and the drift check named in the two sections below. Those
sections are kept because they say what this file *is*, and they should be read
as history rather than as a procedure.

~~**So this file is now the authoring surface for a flow table's configuration**,
because the emitter still owns the 63 committed `.tc.json` documents and
`table.test.ts` fails on a hand-edit to one of them.~~ **Nothing is emitted from
this file since 2026-11-14, and it is no authoring surface.** `table.test.ts`
wrote the translated documents under `UPDATE_SCHEMA=1` (`npm run emit-schema`),
which could only rewrite what was committed, overwrite an edit, or delete a new
document it did not know. The committed `.tc.json` is the source. `table.test.ts`
still compares each document nobody has edited with its translation from this
file, so a table edited by hand is listed in `HAND_MAINTAINED_KEYS` in the same
change; editing this file changes no document. The other tests read it as
material: the configurations of a real app, to test the query builder and the
model against. The first configuration in here that has no Dart original was
written on 2026-08-27: `fmInputSourceMappingUF`'s *Load Data* and *Loader Status*
buttons. Everything else is still the
measurement.

**What that leaves open is not settled here** — whether the emitter should be
retired and `jets/workspace_assets/table_configs/` promoted to the source, now
that there is nothing left to measure against. The change that added those
buttons deliberately did not decide it: two buttons is a bad reason to retire the one
guard that keeps 63 documents agreeing with one another.

**An edit here must say it is one.** The corpus `comment` field names the
departure; a reader who does not know which rows are the Dart's and which are
ours has a fixture that measures nothing.

**Three tables left on 2026-10-01**: `client`, `scSourceConfigKey` and
`pcPipelineConfigTable`, which the *Clients & Vendors*, *Source Configuration* and
*Pipeline Configuration* flows now open on. They are maintained by hand in `jets/workspace_assets/table_configs/`
and listed in `../table.test.ts` as `HAND_MAINTAINED_KEYS`; `tableCount` was
recomputed. **The figures in the paragraph below are the Flutter measurement and
are kept as such** — the file held 34 after that, and **31 later the same day**, when
the option tables of the three removed add-or-edit steps were deleted
(`ufClientOrVendorOption`, `scAddOrEditSourceConfigOption`,
`pcAddOrEditPipelineConfigOption`). Those three were retired rather than moved; their
installed copies are on `RetiredAssets` in `jets/workspace_assets/install.go`.

It holds the 37 `TableConfig` objects the nine user flows define — 28 that query
`/dataTable` and 9 static ones — serialised by
`jetsclient/test/table_config_corpus_test.dart`. The React query builder
(`../query.ts`) is tested against it, so the fixtures are the app's own
configuration rather than a transcription of it. That matters more than it
sounds: the configurations run to roughly 2,700 lines of Dart, and the counting
mistakes made while sizing this task all came from reading those files with
`grep` instead of from the constructed objects.

## Regenerating — **not possible since the Flutter app was retired; see above**

The procedure is kept as the record of how the file was made: the test it runs
was deleted with `jetsclient/` on 2026-08-26.

```bash
cd jetsclient
CHROME_EXECUTABLE=/usr/bin/google-chrome \
  flutter test --platform chrome test/table_config_corpus_test.dart
```

The test prints the corpus between `===BEGIN TABLE CONFIG CORPUS===` and
`===END TABLE CONFIG CORPUS===`, and prints its checksum. Copy the JSON between
the markers into this file, and put the new checksum into `expectedChecksum` in
that test. **Both, together.**

**~~the checksum is what makes a stale fixture fail rather than pass quietly~~ —
corrected 2026-08-25.** The Dart assertion compares the app's configuration
against the Dart constant, and the fixture is in neither operand; bumping the
constant while leaving the fixture alone was green on both sides, which is what
happened to the two screen fixtures. ~~It is enforced now, by
`jetsclient_ide/src/corpusFixtures.test.ts`.~~ **It was enforced from 2026-08-25
to 2026-08-26** by `jetsclient_ide/src/corpusFixtures.test.ts`, which hashed each
of the five fixtures and asserted it against the `expectedChecksum` its corpus
test declared. It was deleted with `jetsclient/`, because the constants it
compared against were in the Dart tests deleted with it. Nothing checks this
file against a checksum now; what keeps a document honest is `table.test.ts`
(see above).

Two things about that command are not incidental:

- **`--platform chrome` is required.** `flutter test` defaults to the Dart VM,
  where `package:web` 1.1.1 — a direct dependency at `jetsclient/pubspec.yaml:52`
  — fails to compile and takes every test in the package with it. This predates
  the corpus test; `test/form_button_test.dart` fails to load the same way.
- **The browser has no filesystem**, which is why the corpus is printed and
  copied rather than written, and why drift is caught by a checksum rather than
  by the test comparing itself to this file.

## What is in it, and what cannot be

Each table carries its columns, from/where/with clauses, form-state bindings,
actions, sorting and paging — everything `makeQuery` reads.

What it cannot carry is the closures. `cellFilter`, `isEnabledFnc`,
`modelStateHandler` and `actionDelegate` are Dart function pointers, and they
appear here as `hasCellFilter`, `hasIsEnabledFnc` and so on. Every `true` is a
place the React port needs an answer this file cannot give it. Currently three
columns set a `cellFilter` (all of them `file_key`) and three actions set an
`isEnabledFnc`; no table sets `modelStateHandler` and no action sets
`actionDelegate`.

That is the port's central finding — configuration is not data, it embeds Dart
closures — reduced to a checklist of six.

---

# `form_fields.json` — the user flows' forms, field by field

Generated from the running Flutter app by
`jetsclient/test/form_field_corpus_test.dart`, deleted with `jetsclient/` on
2026-08-26. **It cannot be regenerated, and it is not edited**: it is the record
of the forms the Dart defined, and has not changed since 2026-08-25. Two tests
read it as that record: `src/buttonFidelity.test.ts`, which holds every button
the ported flows draw against the Dart form it was transcribed from, and
`src/widgets/widgets.test.tsx`.

**This section did not exist until 2026-08-25**, and the fixture had been in the
repository since the corpus was built. Its Dart test said "update only together
with the fixture — see the README beside it", and the README beside it described
only `table_configs.json`. Written now because the traversal repair below adds
data this file had never carried and there was nowhere to say what that data is.

It holds the 50 form configurations the eleven user flows defined when it was
generated (the Flutter app was deleted on 2026-08-26), their fields
across the three field containers, and — since 2026-08-25 — the buttons they
declare in `FormConfig.actions`.

## What it establishes

| Quantity | |
|---|---:|
| Form configurations | **50** |
| Buttons in `actions`, the form's action bar | **143** |
| Buttons among the fields | **3** |
| Buttons carrying a `capability` | **7** |
| Forms using `inputFieldsV2` row structure | **8** |

The three among the fields are `wpLoadConfigUF`'s "Load All Clients Config" and
`pcViewMergeProcessInputsUF` / `pcViewInjectedProcessInputsUF`'s two "add"
buttons; `src/userflow/form.ts` explains why each is a button in a row rather
than a layout preference.

**All 143 of the action-bar buttons were in no corpus at all until 2026-08-25.**
See the note below, which is the same repair on both form corpora.

## The traversal that never saw them

`allFields` (`jetsclient/test/corpus_support.dart`) walks the three field
containers a `FormConfig` may use — `inputFields`, `inputFieldsV2` and
`formTabsConfig`. **`FormConfig.actions` is a fourth container of a different
kind**, holding the buttons the action bar renders rather than the layout, and
both form corpora built their output from `allFields` alone. Neither traversal
was wrong about the question it was written for; the container simply belonged to
no traversal.

**Three losses, repaired together:**

1. **`actions` was not walked**, so 143 buttons here and 30 in
   `../../screens/fixtures/screen_configs.json` were absent — and with them 20 of
   the 27 `capability` claims the two surfaces make on a button.
2. **`fieldToJson` had no `FormActionConfig` branch**, so the ten buttons that
   *do* sit among the fields arrived as bare `type`/`key`/`group`/`flex`. Seven of
   those ten carry `capability: "infer_server_admin"` and two carry an
   `isEnabledEval` closure, and the corpus said nothing about either.
3. **`inputFieldsV2`'s rows were flattened.** `allFields` does
   `expand((row) => row.rowConfig)` and discards `FormFieldRowConfig`, whose
   `flex` is the entire reason a form chooses V2. The corpus now emits `rows`
   beside `fields` for the 9 forms that use it.

**Item 3 was argued rather than assumed, and the argument is worth keeping.** A
corpus answering *which widgets must the port support* is entitled to drop
layout, and on that reasoning item 3 could have been left. What settled it was
that a consumer had arrived: the infer server admin screen ports `inferServerAdminForm`, whose own doc
comment says it uses V2 *specifically* so its rows can carry their own flex.
**The rule against building for no consumer is not a rule for declining one that
turned up.** The next traversal question will not have a consumer standing there;
this is the precedent for what to do then.

## Regenerating — **not possible since the Flutter app was retired**

The procedure is kept as the record of how the file was made.

```bash
cd jetsclient
CHROME_EXECUTABLE=/usr/bin/google-chrome \
  flutter test --platform chrome test/form_field_corpus_test.dart
```

Copy the JSON printed between `===BEGIN FORM FIELD CORPUS===` and
`===END FORM FIELD CORPUS===` into this file, and put the printed checksum into
`expectedChecksum` in that test. **Both, together** — enforced, from 2026-08-25
until it was deleted the next day, by `jetsclient_ide/src/corpusFixtures.test.ts`.
