---
title: Run the contract checks
description: Install the compute pipes contract tooling and run its coherence, citation, model, corpus and harness checks, the review stamp, and its test suite.
kind: how-to
sidebar:
  order: 7
---

The commands run from `tools/cpipes_contract`. The relative paths below assume the `jetstore`
checkout sits beside a `workspaces/` folder holding the workspaces the corpus is drawn from: `../..`
is the JetStore repository root (`--code`), and `../../..` is the folder holding `workspaces/`
(`--corpus`).

## Install

```bash
python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'
```

The `dev` extra brings `pytest`, which the test suite needs; `pip install -e .` alone installs the
commands without it. With `uv`, `uv venv .venv && uv pip install --python .venv/bin/python -e '.[dev]'`
does the same.

The install puts the command `cpipes-contract` in `.venv/bin/`: `pyproject.toml`'s
`[project.scripts]` names it as `cpipes_contract.main:main`. The commands on this page run it as
`.venv/bin/cpipes-contract`, which needs no activated environment. Two other forms run the same
function with the same arguments and exit status:

```bash
source .venv/bin/activate && cpipes-contract check   # the command on the activated PATH
.venv/bin/python -m cpipes_contract check            # the package's __main__.py
```

`python -m cpipes_contract` works with any interpreter that can import the package, so it is the
form to use from an environment installed elsewhere. Until 2026-12-20 the package had no
`__main__.py`, and that form, which the code's own comments and some pages here write, stopped
with *No module named cpipes_contract.__main__*.

## Name the corpus's workspaces

The matrix, the fragment and repair libraries and the templates name the corpus's
workspaces by neutral names, `org1_ws`, `org2_ws` and so on, and so do the class prefixes,
environment variables and file names drawn from them. The workspaces on disk keep their own
names. `CPIPES_CONTRACT_ALIASES` names a JSON file, kept outside this repository, that maps
each real token to its neutral one:

```json
{"acme_ws": "org1_ws", "acme": "org1", "ACME": "ORG1"}
```

```bash
export CPIPES_CONTRACT_ALIASES=/path/to/aliases.json
```

A token matches as a whole word only, so `_`, `:`, `-`, `.` and `/` separate it from its
neighbours, and the longer of two tokens wins. Everything read out of the corpus and recorded
or compared (fragments and their citations, repair cases, the configurations the template
tests reproduce) is read under the neutral names, and a recorded path is opened under the
real ones. Where two real tokens share a neutral one, the first listed is the one a path
resolves to. A repair case's diagnosis is commit text, so a ticket number in it is a token
like any other: list it before committing the case.

Without the file nothing resolves to a workspace on disk: `check --code` sets those citations
aside as it does for a workspace that is not checked out, `check --corpus` reports each
exemplar it cannot open, and the tests that read a named workspace's configuration skip.

## Check the matrix

```bash
.venv/bin/cpipes-contract check                        # coherence, while the matrix is partial
.venv/bin/cpipes-contract check --code ../..           # every citation resolves and names its field
.venv/bin/cpipes-contract check --corpus ../../..      # every exemplar resolves, and is a live config
.venv/bin/cpipes-contract check --strict --code ../.. --corpus ../../..
```

`--strict` adds the checks that only hold once extraction is complete, and its failures are the
worklist: every `ref_struct` with no `types.csv` row is a type the extraction has yet to reach.

**`--code` requires the cited line itself to name the field**, by its Go name or its json key. It
exists because line numbers inferred from the shape of a file, rather than read, were mostly a line
or two off, pointing at the neighbouring field's declaration, which a reader would take at face value.
Compute a citation by locating the field in the source rather than typing it. A citation that a
program cannot follow is one nobody will follow either.

**A name counts only as a whole identifier, spelt exactly.** `spec.DistinctOn`, `DistinctOn:` and
`"distinct_on"` name `DistinctOn`; `hasDistinctOn(`, a local `distinctOn` and `errorChannelConfig`
name nothing. A constraint's member counts by its json key, by the key in Go spelling
(`group_by_name` as `GroupByName`), or by the Go name of the field rows that carry that key. A json
key that is also a Go keyword (`type`) counts only inside a string, a tag or a comment, so
`type PipeSpec struct {` does not name the `type` field. Until 2026-11-28 the rule was a
case-insensitive substring with underscores removed, and a review of 369 relocated citations found
46 on the wrong line that it had passed.

**A `builder` or `validator` citation must be a line of code**: not a comment, and not a struct
field's declaration. A declaration says a field exists and a doc comment says what it is for, which
is evidence for a `comment` row and for nothing else. A composite literal is code
(`PipesConfig: pipeConfig,`), so the test is the block the line sits in, not its indentation.

`--code` also resolves every `file:line` written in the `notes` and `description` columns: the
file, given as a path from the repository root or as a bare name that names one file (or the one
beside the row's own citation), exists, and the line, or both ends of a range such as
`pipe_transformation_merge.go:261-262`, is inside it. A line number with no file in front of it
(`(:258)`) is refused, because nothing can follow it. A line of a named commit, written
`62467b89:jets/compute_pipes/pipe_transformation_jetrules.go:92` as `git show` reads it, is a
snapshot kept on purpose and is not checked.

A citation into `workspaces/` (generator evidence, which lives in a deployment's own code) resolves
against the folder holding `workspaces/`: `--corpus` when it is given, otherwise the folder holding
the `--code` root. Where that workspace is not in the checkout, the citation is not checked and
`check` prints how many it set aside, so a JetStore-only checkout reports the same problems as a
full one. The test suite runs the same rule over every citation into the JetStore repository, so a
change that moves a cited line fails `pytest` as well.

## Check that the matrix still emits the model

```bash
.venv/bin/cpipes-contract reflect --check     # the model's claims are the matrix's
.venv/bin/cpipes-contract generate --check    # the matrix emits the committed model
```

`cpipes_model.py` is where the contract is edited, and `reflect` writes an edit's claims into
`fields.csv`. `generate` is the other direction: it emits the model from the matrix, and
`--check` compares instead of writing, prints the diff, and exits non-zero when they differ.
`tests_generate.py` makes the same comparison, so drift fails `pytest` too. Together the two
checks say the model and the matrix carry the same contract, each recoverable from the other.

Code the matrix has no column for is marked in the model as a **hand-written region**:

```python
# >>> hand-written: before TableSpec
OUTPUT_TABLE_RDF_TYPES = (...)
# <<< hand-written
```

The anchor says where `generate` puts the region back: `before <Name>` (above `class <Name>(` or
`<Name> = `), `field <Class>.<key>` (in place of that field's line) or `end`. `generate` refuses a
region whose anchor it does not emit, rather than dropping it. Everything outside the regions comes
from the matrix, so an edit there that `reflect` does not carry (a type's docstring is `types.csv`'s
`description`; class and field order is the emitter's sorted order) makes `--check` fail until the
matrix says the same.

Until 2026-11-27 nothing checked this direction, and the committed model had drifted from what the
matrix emitted in class order, in three type descriptions, and by three blocks of code that a
regeneration deleted. The emitter's own output did not vary: it is sorted throughout, and the
test suite asserts it is identical under two hash seeds.

After a change that `generate` writes, regenerate the schema as well:

```bash
.venv/bin/cpipes-contract generate && .venv/bin/cpipes-contract schema
```

## Carry citations whose lines moved

```bash
.venv/bin/cpipes-contract relocate --code ../..             # what would move, and what cannot
.venv/bin/cpipes-contract relocate --code ../.. --apply     # write the carried citations
.venv/bin/cpipes-contract relocate --code ../.. --all       # also check the citations --code accepts
```

A line added above a cited declaration moves every citation below it. `relocate` takes each
citation `--code` rejects and finds, in the matrix's own git history, the commit that wrote it.
The cited line must name what it cites in the file at that commit, and when it is a struct
field's declaration, a field of the struct the row is about. `relocate` then follows that line
forward through every later version of the file, one diff at a time. Where the line itself
changed, it looks for the field's declaration inside the struct or function that held the line,
and takes it only when exactly one line there declares it. It keeps the result only when the
carried line names what it cites inside a declaration of the same name. A citation that was
wrong when it was written is followed from the one it replaced, when that one was right. A
citation that cannot be carried is left for a reader and makes the command exit non-zero.

**`--code` cannot tell a field from its namesake**: a `Comment` citation that has drifted onto
the next struct's `Comment`, or onto a doc comment that mentions the field, passes it. `--all`
follows every citation, not only the rejected ones, and reports as `MISPLACED` each one that is
not where its history says it went. With `--apply` it carries them, and it exits non-zero while
any remain. The test suite runs the same check over the matrix
(`test_every_citation_is_where_its_history_says`) when the checkout has its full history.

**A citation whose line the code corrected is followed from the code commit that corrected it.**
When the cited line does not name what it cites at the commit that wrote the citation, but a later
version of the file names it on that line (the code was written after the citation, or a code
change moved the right line onto it rather than a matrix change moving the citation), `relocate`
follows the line from the first such version, and every check above applies from there. A carry
says so, `anchored at <commit>`. Until 2026-11-28 such a citation was reported by `--all` as one
whose history could not be followed, on every run, although `--code` accepted it.

A `builder` or `validator` citation is carried only onto a line of code. When the cited code
moves into a new function and the old one keeps only a comment or a declaration naming the field,
the citation is left for a reader rather than carried onto that line, which until 2026-11-28 it
was, and reported as carried.

`relocate` follows the `file:line` references in `notes` and `description` the same way, from
the commit that wrote each one, and with `--apply` rewrites them in place. A line of prose names
no identifier the carried line can be asked to hold, so the carry is the diff's alone: a line
edited where it stands keeps its place, and one a diff deletes or moves inside a changed block is
left for a reader. The suite runs this too, in `test_every_citation_is_where_its_history_says`.

**`notes` is outside the review stamp and `description` is inside it.** The columns the stamp
leaves out are `harness`, `review`, `reviewed_hash` and `notes` (`_UNSTAMPED` in
`cpipes_contract/matrix_schema.py`), so a reference carried in `notes` re-approves nothing, while
one carried in the `description` of a reviewed `fields.csv` row makes that row read "changed since
it was reviewed", as a moved `evidence_ref` does. `types.csv` carries no stamp, so a reference
carried in its `description` is an ordinary edit. Until 2026-12-11 this page said that all prose
was outside the stamp; `description` has been inside it since the stamp was introduced.
`relocate`'s summary says so, and its last line counts the reviewed rows the carries change in a
stamped column, each row once, whether by a moved `evidence_ref` or by a reference carried in its
`description`. Until 2026-12-13 the summary said all prose was outside the stamp and counted
moved `evidence_ref`s only, so it undercounted the rows an `--apply` would lapse.

`relocate` never touches `review` or `reviewed_hash`, so a reviewed row whose citation moved reads
"changed since it was reviewed" until it is re-approved with `stamp --restamp`.

Until 2026-11-27 `relocate` started from the newest version of the cited file in which the cited
line number named the field. For 41 of 407 citations that was a neighbouring line that merely
mentioned the name, and the citation was carried onto it.

## Measure the corpus

```bash
.venv/bin/cpipes-contract corpus --corpus ../../..           # recorded counts vs measured
.venv/bin/cpipes-contract corpus --corpus ../../.. --apply   # write the measured ones back
.venv/bin/cpipes-contract corpus --corpus ../../.. --unknown # keys no field row accounts for
```

`corpus` without `--apply` is the drift check and exits non-zero, so a corpus that moves under the
matrix is caught rather than assumed.

**A configuration an install copied into a workspace is not counted there.** The installer's
manifests name the copies: `pipes_config/jets_assets_manifest.json` for JetStore's own files and
`asset_packages/<name>.manifest.json` for each asset package's. A package's files are counted in the
workspace that publishes it. Until 2026-12-27 only JetStore's own were left out, so with no alias
file set a package's files were counted once more in every workspace that takes it.

## Run the corpus gate

```bash
.venv/bin/cpipes-contract validate --code ../..   # every config that runs against the schema
```

`--corpus` is relative to `--code` here, unlike the commands above, and its default, `..`, is the
directory holding the JetStore checkout and `workspaces/`.

`validate` puts every file `corpus` counts, and the installed copies it leaves out, through the
emitted `cpipes_schema.json` with the Go validator (`santhosh-tekuri/jsonschema/v6`, `tools/cpipes_contract/validate`), then runs the
negative suite (`negative_suite.json`), and exits non-zero when a configuration fails or a
negative case validates. It computes the list with `checked_files` (`cpipes_contract/corpus.py`)
and hands it to the Go gate on standard input (`-files -`), so the gate does not walk the workspaces
by a rule of its own.

**An installed copy is checked although it is not counted, because it runs.** The workspace that
publishes it may not be in the checkout, may not be one the alias file maps, or may have moved on
since the copy was installed, and then nothing else would check the configuration that runs.
`bundles` reads the same list for the same reason. Both print, on stderr, how many of each there were:

```text
checked: the 77 configurations `corpus` counts, with the 36 installed copies it leaves out
```

Between 2026-12-20 and 2026-12-27 `validate` checked only the files `corpus` counts.

Run directly, `go run ./tools/cpipes_contract/validate` without `-files` still walks
`workspaces/*/pipes_config/**` below `-corpus` itself (only the workspaces `-workspaces` names, when
it is set), installed copies included; `-files <path>` takes the list from a file instead.

## Regenerate the fragment library

```bash
.venv/bin/cpipes-contract fragments --corpus ../../..
```

`fragments` writes `fragments/library.jsonl`, every distinct part of the live corpus keyed by its
`$defs` entry with its citations, and `fragments/library.curated.jsonl`, the selection that
authoring prompts and template expansion read. It exits non-zero when a union cannot be resolved,
when a type's count disagrees with `types.csv`, when the curation drops a part of a type with four
or fewer corpus instances, or when a historical source named in `recovered_sources.csv` cannot be
read.

**The corpus is the workspaces the alias file maps, with JetStore's own.** `corpus`, `fragments`,
`bundles` and `validate` all read `workspaces/*/pipes_config/**` below `--corpus`, and with
`CPIPES_CONTRACT_ALIASES` set they read only the workspace directories the alias file has an entry
for, together with `jets_ws`, whose name is public and needs none (`PLATFORM_WORKSPACES` in
`cpipes_contract/corpus.py`). A checkout may hold other workspaces beside the corpus, ones whose
content must not be published with the tooling among them: each one the alias file does not map is
skipped, so it adds nothing to the matrix's counts and none of its configurations reaches the
fragment library. Every command that walks the corpus prints one line on stderr naming the
workspaces it counted and the ones it skipped:

```text
corpus: counted the workspaces the alias file maps: acme_ws, jets_ws; skipped, not in the alias file: other_ws
```

**Without the alias file every workspace present is counted**, as before 2026-12-20, and the line
names them all, so a reader sees what went in. A library regenerated that way cites the workspaces
by their names on disk, which the test suite refuses to accept as committed. Until 2026-12-20 the
walk always counted every workspace below the root, and the way to measure a subset was to stage a
copy of it; that still works, and is still how to measure a set the alias file does not describe
(copies, not links).

The historical source in `recovered_sources.csv` is read with `git show`, so the workspace it names
needs the repository's history: in a staged copy, a `git clone --no-checkout` of it, with its
`.git` moved into the staged directory, is enough.

**The library is regenerated, never edited.** `library.curated.jsonl` is the output of a rule
(`curate` in `cpipes_contract/fragments.py`), not a reviewed selection: deprecated parts are
excluded, a type with four or fewer corpus instances keeps every part, and every other type keeps
at most two parts of each shape. Only the parts recovered from history are chosen by hand, in
`matrix/recovered_sources.csv`. So when the corpus changes, rerun `fragments` rather than removing
stale parts from either file.

**The library carries configuration and no free text.** Every property the schema describes as
free text for the reader (`comment`, which JetStore ignores) is removed from a configuration before
its parts are recorded, at every depth, so a workspace author's prose reaches neither the library,
nor the examples an authoring prompt shows, nor a configuration expanded from the library. Two parts
that differed only by a comment are one part. A key named `comment` inside data the schema does not
describe, such as a site operator's own `config`, is that data and is kept.

## Run the harness

```bash
.venv/bin/cpipes-contract harness --code ../..               # run the harness; findings on stderr
.venv/bin/cpipes-contract harness --code ../.. --apply       # write results onto the harness columns
.venv/bin/cpipes-contract harness --code ../.. --dump DIR    # also keep each synthesized config
```

`harness` needs a Go toolchain: the runner is `go run ./tools/cpipes_contract/harness` from the
`--code` root. Without `--apply` it exits non-zero when it has findings, which makes it the same kind
of drift check as `corpus`. What it does is described in
[the harness](/docs/developer/tools/cpipes-contract/harness/).

## Certify reviewed rows

```bash
.venv/bin/cpipes-contract stamp                              # certify reviewed rows; clear withdrawn ones
.venv/bin/cpipes-contract stamp --restamp                    # re-approve rows changed since review
```

Mark a row `reviewed` by hand, then run `stamp`. See `review` and `reviewed_hash` in
[the applicability matrix](/docs/developer/tools/cpipes-contract/matrix/#fieldscsv).

## Run the test suite

The test suite is the `tests_*.py` files; `pyproject.toml` declares that pattern, without which
`pytest` collects nothing and exits 0.

```bash
.venv/bin/pytest -q            # in the virtual environment installed above
uv run --extra dev pytest -q   # or let uv build one
```

`tests_citations.py` runs `check --code`'s rule over every citation into the JetStore repository,
so a change that moves a cited line fails it; `relocate` above carries the citations it can.
`tests_generate.py` fails when `cpipes_model.py` is not what the matrix generates, as
`generate --check` above does.
Tests that read a named workspace's configuration skip unless the workspace is checked out beside
`jetstore` and `CPIPES_CONTRACT_ALIASES` names the alias file.

Each check is one command with one exit code: there is no CI service to host them.
