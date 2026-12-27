"""The corpus: which `.pc.json` count, and how the matrix is measured against them.

**Only `workspaces/*/pipes_config/**` is the corpus.** The `.pc.json` under
`workspaces/*/data/` are notes and reference material for developers — JetStore never
loads them — and they preserve config shapes that have since been retired. Counting them
does not merely add noise, it manufactures contradictions: every apparent disagreement
between the validator and the corpus in the initial seed came from that directory.

The rule that follows is one the design implies and nothing stated before: **the
validator wins.** It runs on every execution, so a shape it rejects cannot be in service.
A config that contradicts it is not evidence against it; it is evidence of its own age.
Corpus evidence is therefore strong for presence and weak for absence, and worth nothing
at all against the validator.

Counting is driven by the matrix rather than by a hand-written traversal: a field row
with a `ref_struct` says where a child of that type is found, and the child's own
discriminator says which row it is. So the matrix measures itself, and the reach of the
walk is exactly the coverage of the matrix — `unreachable` in the report below is the
worklist for the matrix extraction, not a bug.

**And only the workspaces the alias file names are the corpus** (`workspaces` below),
with JetStore's own: a checkout may hold others beside them, and the walk must not
count them or carry their configurations into the fragment library.

**What is counted and what is checked are two lists.** A configuration an install copied
into a workspace is counted where it is written and not again in each copy, so
`config_files` leaves the copies out and the matrix, the fragment library and every
published figure are measured over it. But JetStore runs the copy, and the workspace that
publishes it may not be in the checkout, or may have moved on since the copy was taken. So
the commands that ask whether a configuration is right, `validate` and `bundles`, read
`checked_files`: the counted ones and the installed copies.
"""

from __future__ import annotations

import json
import os
import sys
from collections import Counter, defaultdict
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Iterator

from . import aliases
from .matrix_schema import (
    ANY_TOKEN,
    NONE,
    VIRTUAL_PREFIX,
    Container,
    Matrix,
    TypeRow,
    variant_matches,
)

# `workspaces/<ws>/pipes_config/...`, at any depth below it - some workspaces keep a
# `test/` subdirectory, and those configs do run.
LIVE_PARENT = "pipes_config"

# Within the live corpus, a `test/` directory holds configs that exercise a feature
# rather than run a client's data. They are real configs and they must validate, so they
# stay in the corpus - but a field attested only there is weaker evidence than one a
# production pipeline depends on, and the review is ordered by evidence strength.
TEST_PARENT = "test"


def is_production(path: Path) -> bool:
    return TEST_PARENT not in path.parts

TypeKey = tuple[str, str]


# The pipeline configurations JetStore owns and installs into every workspace's
# `pipes_config/` (`jets/workspace_assets`). A workspace does not commit them - it
# ignores them - so whether a checkout holds a copy depends on whether the installer
# has run there, and each installed copy is the same file once per workspace.
JETSTORE_ASSETS = Path(__file__).resolve().parents[3] / "jets" / "workspace_assets" / LIVE_PARENT


def jetstore_assets() -> frozenset[str]:
    """The names of the `.pc.json` JetStore installs into a workspace's `pipes_config/`."""
    return frozenset(p.name for p in JETSTORE_ASSETS.glob("*.pc.json"))


# The two kinds of manifest `install_workspace_assets` leaves in a workspace, naming what
# it wrote there: JetStore's own, in each directory it installs into and keyed by file
# name, and one per asset package, keyed by workspace-relative path
# (`ManifestName` and `PackageManifestPath`, `jets/workspace_assets`).
JETSTORE_MANIFEST = "jets_assets_manifest.json"
PACKAGE_MANIFESTS = "asset_packages/*.manifest.json"


def _recorded(manifest: Path) -> frozenset[str]:
    """The names a manifest records; none when it is absent or cannot be read, which is
    how the installer reads it (`decodeManifest`, `decodePackageManifest`)."""
    try:
        assets = json.loads(manifest.read_text(encoding="utf-8"))["assets"]
        return frozenset(name for name, digest in assets.items() if digest)
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        return frozenset()


def installed_paths(workspace: Path) -> frozenset[str]:
    """The workspace-relative paths an install wrote configurations at, in `workspace`.

    JetStore's own by name, so that a copy with no manifest beside it is still known,
    and everything either kind of manifest records.
    """
    names = jetstore_assets() | _recorded(workspace / LIVE_PARENT / JETSTORE_MANIFEST)
    paths = {f"{LIVE_PARENT}/{name}" for name in names}
    for manifest in workspace.glob(PACKAGE_MANIFESTS):
        paths |= _recorded(manifest)
    return frozenset(paths)


# The workspaces that are JetStore's own rather than a deployment's. Their names are
# public, so the committed data names them as they are on disk
# (`test_the_committed_data_names_only_neutral_workspaces` in `tests_aliases.py`), the
# alias file has no entry for them, and they are counted whenever they are present.
PLATFORM_WORKSPACES = frozenset({"jets_ws"})


@dataclass(frozen=True)
class Selection:
    """Which workspace directories below a root are the corpus, and which are not."""

    counted: tuple[str, ...]
    skipped: tuple[str, ...]
    # True when the alias file chose `counted`; False when every workspace was taken.
    by_aliases: bool

    def describe(self) -> str:
        counted = ", ".join(self.counted) or "none"
        if not self.by_aliases:
            return (
                f"corpus: {aliases.ENV} is unset, so every workspace present is counted: "
                f"{counted}"
            )
        line = f"corpus: counted the workspaces the alias file maps: {counted}"
        if self.skipped:
            line += f"; skipped, not in the alias file: {', '.join(self.skipped)}"
        return line


def workspaces(root: Path) -> Selection:
    """The workspace directories under `root/workspaces` that the corpus is drawn from.

    **The corpus is the workspaces the alias file names**, together with JetStore's own
    (`PLATFORM_WORKSPACES`). A checkout may hold other workspaces beside them, whose
    content is not part of the measured corpus or must not be published with this
    package: walking every directory below the root would count them into the matrix
    and record their configurations in the fragment library. Each directory the alias
    file does not map is skipped, and `describe` names it.

    Without the alias file there is nothing to choose by, so every workspace present is
    counted, and `describe` names them all, so a reader sees what went in.
    """
    base = root / "workspaces"
    present = (
        sorted(d.name for d in base.iterdir() if d.is_dir() and not d.name.startswith("."))
        if base.is_dir()
        else []
    )
    names = aliases.load()
    if not names:
        return Selection(tuple(present), (), False)
    counted = [w for w in present if w in names.forward or w in PLATFORM_WORKSPACES]
    skipped = [w for w in present if w not in counted]
    return Selection(tuple(counted), tuple(skipped), True)


# The lines `report` and `checked_files` have printed: one command reads the corpus more
# than once (`corpus`, then `measure`), and what went in is worth saying once.
_reported: set[str] = set()


def report(selection: Selection) -> None:
    """Print, once per process, which workspaces went into the corpus."""
    line = selection.describe()
    if line not in _reported:
        _reported.add(line)
        print(line, file=sys.stderr)


def _classify(root: Path) -> tuple[list[Path], list[Path], list[Path]]:
    """The corpus workspaces' `.pc.json`, as (counted, installed copies, retired)."""
    live: list[Path] = []
    installed: list[Path] = []
    retired: list[Path] = []
    selection = workspaces(root)
    report(selection)
    for ws in selection.counted:
        workspace = root / "workspaces" / ws
        copies = installed_paths(workspace)
        for path in workspace.rglob("*.pc.json"):
            rel = path.relative_to(workspace)
            if rel.as_posix() in copies:
                installed.append(path)
            elif LIVE_PARENT in rel.parts:
                live.append(path)
            else:
                retired.append(path)
    return sorted(live), sorted(installed), sorted(retired)


def config_files(root: Path) -> tuple[list[Path], list[Path]]:
    """Split the corpus workspaces' `.pc.json` into (live, retired).

    The workspaces are `workspaces(root)`'s, and which they were is printed once.

    A copy an install wrote (`installed_files`) is neither: it is not the workspace's
    material. A copy of a JetStore-owned configuration would make the corpus depend on
    whether the asset installer has run in the checkout being measured, and a copy of an
    asset package's would count each of its files once for every workspace that takes it.
    """
    live, _, retired = _classify(root)
    return live, retired


def installed_files(root: Path) -> list[Path]:
    """The `.pc.json` an install wrote into the corpus workspaces, JetStore's own and
    those of each asset package. They run, and they are not counted."""
    return _classify(root)[1]


def checked_files(root: Path) -> list[Path]:
    """The configurations of the corpus workspaces that run: the counted ones and the
    installed copies. For a check of whether what runs is right, never for a count."""
    live, installed, _ = _classify(root)
    line = f"checked: the {len(live)} configurations `corpus` counts"
    if installed:
        line += f", with the {len(installed)} installed copies it leaves out"
    if line not in _reported:
        _reported.add(line)
        print(line, file=sys.stderr)
    return sorted([*live, *installed])


def gate_listing(root: Path, cwd: Path) -> str:
    """The configurations below `root` that run, one path per line, as the Go gate reads it.

    `cpipes-contract validate` hands this to `tools/cpipes_contract/validate` as its
    `-files`, so the gate does not walk the workspaces by a rule of its own, as it did
    until 2026-12-20. It is `checked_files`' list: from that day to 2026-12-27 it was
    `config_files`', and an installed copy, which runs, was validated only where the
    workspace that publishes it was counted, and then at the publisher's version.
    The paths are relative to `cwd`, the directory the gate runs in.
    """
    return "".join(f"{os.path.relpath(path, cwd)}\n" for path in checked_files(root))


@dataclass
class Measurement:
    """What the corpus says, measured rather than remembered."""

    instances: Counter[TypeKey] = field(default_factory=Counter)
    field_counts: dict[TypeKey, Counter[str]] = field(
        default_factory=lambda: defaultdict(Counter)
    )
    prod_instances: Counter[TypeKey] = field(default_factory=Counter)
    prod_field_counts: dict[TypeKey, Counter[str]] = field(
        default_factory=lambda: defaultdict(Counter)
    )
    exemplars: dict[TypeKey, tuple[str, str]] = field(default_factory=dict)
    # Set when the exemplar comes from a production config; a test one is only kept
    # until a production occurrence turns up.
    exemplar_is_prod: dict[TypeKey, bool] = field(default_factory=dict)
    # Keys seen on a typed node that no field row accounts for: candidates for a missing
    # row, or - once the matrix is complete - dead keys, which is the dead-key audit.
    unknown_keys: dict[TypeKey, Counter[str]] = field(
        default_factory=lambda: defaultdict(Counter)
    )
    # (ref_struct, discriminator value) pairs the matrix cannot resolve: the worklist.
    unreachable: Counter[tuple[str, str]] = field(default_factory=Counter)
    files: int = 0


class _Walker:
    def __init__(self, matrix: Matrix) -> None:
        self.by_key: dict[TypeKey, TypeRow] = {
            (t.go_struct, t.type_token): t for t in matrix.types
        }
        self.by_struct: dict[str, list[TypeRow]] = defaultdict(list)
        for t in matrix.types:
            self.by_struct[t.go_struct].append(t)
        self.fields: dict[TypeKey, list] = defaultdict(list)
        for f in matrix.fields_:
            self.fields[(f.go_struct, f.type_token)].append(f)
        self.out = Measurement()

    def discriminator_default(self, ref_struct: str, discriminator: str) -> str | None:
        """The default of a struct's discriminator, as recorded on its own field row.

        The rows of one struct must agree on it, since it decides which row an untagged
        node belongs to; disagreement is reported rather than resolved.
        """
        seen = {
            row.default
            for t in self.by_struct.get(ref_struct, [])
            for row in self.fields[(t.go_struct, t.type_token)]
            if row.json_key == discriminator and row.default not in (NONE, None)
        }
        if len(seen) > 1:
            self.out.unreachable[(ref_struct, f"!ambiguous default {sorted(seen)}")] += 1
            return None
        return seen.pop() if seen else None

    def resolve(self, ref_struct: str, node: Any) -> TypeKey | None:
        """Which row is this node? The struct plus, when it discriminates, its token.

        Virtual tokens are tested first, in their row order, before the discriminator
        value is consulted - the same dispatch order as the code they describe
        (eval_expression.go:208 tests `arg`, then `lhs`, then `type`), which is why
        the file order of a struct's virtual rows is significant.
        """
        rows = self.by_struct.get(ref_struct)
        if not rows:
            self.out.unreachable[(ref_struct, "?")] += 1
            return None
        value_rows = [
            t for t in rows if not t.type_token.startswith(VIRTUAL_PREFIX)
        ]
        # The struct's recorded value vocabulary, which `unlisted(k)` is the
        # complement of. Computed before the virtual pass rather than inside it,
        # since that is the pass that needs it.
        value_tokens = {t.type_token for t in value_rows}
        if isinstance(node, dict):
            for t in rows:
                if t.type_token.startswith(VIRTUAL_PREFIX) and variant_matches(
                    t.variant_when, node, value_tokens
                ):
                    return (ref_struct, t.type_token)
        if not value_rows:
            self.out.unreachable[(ref_struct, "!no value token matched")] += 1
            return None
        if len(value_rows) == 1 and value_rows[0].type_token == ANY_TOKEN:
            return (ref_struct, ANY_TOKEN)
        discriminator = value_rows[0].discriminator
        token = node.get(discriminator) if isinstance(node, dict) else None
        if token is None:
            # A discriminator with a default is usually absent from the config: not one of
            # the 90 live splitter_config nodes writes `type`, and all of them mean
            # `standard`. Reading the token off the wire alone would leave them untyped, so
            # fall back to the default the matrix already records on the field row.
            token = self.discriminator_default(ref_struct, discriminator)
        key = (ref_struct, str(token))
        if key not in self.by_key:
            self.out.unreachable[(ref_struct, str(token))] += 1
            return None
        return key

    def visit(self, key: TypeKey, node: Any, rel: str, path: str, prod: bool) -> None:
        if not isinstance(node, dict):
            return
        self.out.instances[key] += 1
        if prod:
            self.out.prod_instances[key] += 1
        # Prefer a production exemplar: the fragment library is a catalogue of parts to
        # imitate, and a test config is a weaker thing to hold up as the example.
        if key not in self.out.exemplars or (prod and not self.out.exemplar_is_prod[key]):
            # An empty path means the node *is* the document, which is the root type's
            # case. It is written as `-`, since a cell is never left empty.
            self.out.exemplars[key] = (rel, path or NONE)
            self.out.exemplar_is_prod[key] = prod

        accounted: set[str] = set()
        for row in self.fields[key]:
            accounted.add(row.json_key)
            if row.json_key not in node:
                continue
            self.out.field_counts[key][row.json_key] += 1
            if prod:
                self.out.prod_field_counts[key][row.json_key] += 1
            if row.ref_struct == NONE:
                continue
            value = node[row.json_key]
            for child, child_path in self._children(row.container, value, row.json_key):
                child_key = self.resolve(row.ref_struct, child)
                if child_key is not None:
                    # `path` is empty at the document root, where a dotted join would
                    # produce a leading dot that resolves against nothing.
                    below = f"{path}.{child_path}" if path else child_path
                    self.visit(child_key, child, rel, below, prod)
        for seen in node:
            if seen not in accounted:
                self.out.unknown_keys[key][seen] += 1

    @staticmethod
    def _children(
        container: Container, value: Any, key: str
    ) -> Iterator[tuple[Any, str]]:
        if container is Container.OBJECT:
            yield value, key
        elif container is Container.ARRAY:
            for i, item in enumerate(value or []):
                yield item, f"{key}.{i}"
        elif container is Container.ARRAY2:
            for i, group in enumerate(value or []):
                for j, item in enumerate(group or []):
                    yield item, f"{key}.{i}.{j}"
        elif container is Container.MAP:
            for name, item in (value or {}).items():
                yield item, f"{key}.{name}"


def measure(matrix: Matrix, root: Path) -> Measurement:
    """Walk the live corpus, counting what the matrix can reach.

    The walk starts at the document root, `ComputePipesConfig/*`, and descends
    wherever the matrix's own field rows point — so the root sections
    (`channels`, `lookup_tables`, `schema_providers`, ...) are measured with the
    same machinery as the pipes, and a key the root rows do not account for
    shows up in `unknown_keys` like any other. Earlier revisions hard-coded the
    three pipe-carrying roots because `ComputePipesConfig` had no row yet."""
    walker = _Walker(matrix)
    live, _ = config_files(root)
    walker.out.files = len(live)
    for path in live:
        rel = path.relative_to(root).as_posix()
        prod = is_production(path)
        doc = json.loads(path.read_text(encoding="utf-8"))
        key = walker.resolve("ComputePipesConfig", doc)
        if key is not None:
            walker.visit(key, doc, rel, "", prod)
    return walker.out


def drift(matrix: Matrix, measurement: Measurement) -> list[str]:
    """Where the recorded numbers disagree with the measured ones."""
    problems: list[str] = []
    for t in matrix.types:
        key = (t.go_struct, t.type_token)
        measured_prod = measurement.prod_instances.get(key, 0)
        if t.corpus_prod_instances != measured_prod:
            problems.append(
                f"types {t.go_struct}/{t.type_token}: corpus_prod_instances "
                f"{t.corpus_prod_instances}, measured {measured_prod}"
            )
        measured = measurement.instances.get(key, 0)
        if t.corpus_instances != measured:
            problems.append(
                f"types {t.go_struct}/{t.type_token}: corpus_instances "
                f"{t.corpus_instances}, measured {measured}"
            )
        exemplar = measurement.exemplars.get(key)
        if exemplar is not None and LIVE_PARENT not in Path(t.exemplar_file).parts:
            problems.append(
                f"types {t.go_struct}/{t.type_token}: exemplar is not a live config: "
                f"{t.exemplar_file}"
            )
    for f in matrix.fields_:
        key = (f.go_struct, f.type_token)
        if key not in measurement.instances:
            continue  # the walk never reached this type; nothing measured to compare
        # A blank count on a reached type is drift too: the measurement exists and
        # the row does not carry it yet, which --apply resolves.
        measured_prod = measurement.prod_field_counts[key].get(f.json_key, 0)
        if f.corpus_prod_count != measured_prod:
            recorded = "unfilled" if f.corpus_prod_count is None else f.corpus_prod_count
            problems.append(
                f"fields {f.go_struct}/{f.type_token}.{f.json_key}: corpus_prod_count "
                f"{recorded}, measured {measured_prod}"
            )
        measured = measurement.field_counts[key].get(f.json_key, 0)
        if f.corpus_count != measured:
            recorded = "unfilled" if f.corpus_count is None else f.corpus_count
            problems.append(
                f"fields {f.go_struct}/{f.type_token}.{f.json_key}: corpus_count "
                f"{recorded}, measured {measured}"
            )
    return problems


def apply(matrix: Matrix, measurement: Measurement) -> None:
    """Write the measured counts and a live exemplar back onto the rows.

    Counting by hand is how the seed acquired both its bad exemplars and its wrong
    totals. The numbers are measured or they are not written.
    """
    # The walk reads the corpus under its real workspace names; the matrix records
    # them under neutral ones, as every other file in this package does, and
    # `check --corpus` resolves them back through the same alias file.
    names = aliases.load()
    for t in matrix.types:
        key = (t.go_struct, t.type_token)
        t.corpus_instances = measurement.instances.get(key, 0)
        t.corpus_prod_instances = measurement.prod_instances.get(key, 0)
        exemplar = measurement.exemplars.get(key)
        if exemplar is not None:
            t.exemplar_file, t.exemplar_path = names.anonymise(exemplar[0]), exemplar[1]
        # When the walk found none, a hand-proposed exemplar is left standing rather
        # than erased: while extraction is partial the walk cannot reach every type,
        # and the proposal is still verified by `check --corpus`. Once the type
        # becomes reachable the measured exemplar replaces it.
    for f in matrix.fields_:
        key = (f.go_struct, f.type_token)
        if key in measurement.instances:
            f.corpus_count = measurement.field_counts[key].get(f.json_key, 0)
            f.corpus_prod_count = measurement.prod_field_counts[key].get(f.json_key, 0)
        else:
            # The walk cannot reach this type (runtime-injected shapes); stamp the
            # rows so they do not await review forever. A later run that reaches
            # the type replaces the stamp with measured counts via the drift path.
            f.corpus_count = "-"
            f.corpus_prod_count = "-"
