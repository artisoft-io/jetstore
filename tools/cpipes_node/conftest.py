"""Shared fixtures, and the two paths every test in this package resolves.

The Go tree is found by walking up from this file rather than by an env
variable, because four tests read Go source as their oracle — the struct tags,
the config query, the argument struct — and a test whose oracle is optional is
a test that passes when the oracle is missing.
"""

from __future__ import annotations

import json
from pathlib import Path, PurePosixPath
from typing import Any

import pytest

HERE = Path(__file__).resolve().parent
#: tools/cpipes_node -> tools -> the jetstore module root.
JETSTORE_ROOT = HERE.parent.parent


def _superproject() -> Path:
    """The checkout holding `workspaces/`, found by walking up.

    Not `JETSTORE_ROOT.parent`: in a git worktree the submodule's root sits
    four directories below the superproject rather than one, and a relative
    hop that is right in one layout and wrong in the other produces an empty
    corpus — which every test over it would then pass on.
    """
    for candidate in (JETSTORE_ROOT, *JETSTORE_ROOT.parents):
        if any((candidate / "workspaces").glob("*/pipes_config")):
            return candidate
    raise AssertionError(
        f"no workspaces/*/pipes_config above {JETSTORE_ROOT}; the corpus every "
        "contract test reads is not reachable from this checkout"
    )


SUPERPROJECT = _superproject()


def go_source(relative: str) -> str:
    path = JETSTORE_ROOT / relative
    assert path.is_file(), f"the Go oracle is missing: {path}"
    return path.read_text()


def pipes_config_corpus(root: Path | None = None) -> tuple[Path, ...]:
    """Every `.pc.json` directly under a workspace's `pipes_config/`, sorted.

    This includes the configs installed into a workspace (see `installed_assets`),
    which run and so must validate like any other; the authored ones are
    this minus those. `root` is the directory holding `workspaces/`, the
    superproject unless a test hands it a fixture of its own.
    """
    base = SUPERPROJECT if root is None else root
    return tuple(sorted((base / "workspaces").glob("*/pipes_config/*.pc.json")))


def authored_configs(corpus: tuple[Path, ...]) -> list[Path]:
    """The corpus less what was installed into it (`installed_assets`)."""
    return [p for p in corpus if p.name not in installed_assets(p.parent)]


def installed_assets(pipes_config: Path) -> frozenset[str]:
    """The names of the files installed into this `pipes_config/`, from the manifests
    the installer writes: `jets_assets_manifest.json` beside them for JetStore's own,
    and one per asset package in the workspace's `asset_packages/`, by path.

    They are copies: JetStore's own are git-ignored, present or not according to
    whether the workspace's assets were installed in this checkout, and a package's
    are also in the workspace that publishes it. So a count of the corpus that
    includes them is not a count of what the workspaces authored.
    """
    names: set[str] = set()
    manifest = pipes_config / "jets_assets_manifest.json"
    if manifest.is_file():
        names.update(json.loads(manifest.read_text()).get("assets", {}))
    for package in pipes_config.parent.glob("asset_packages/*.manifest.json"):
        paths = map(PurePosixPath, json.loads(package.read_text()).get("assets", {}))
        names.update(p.name for p in paths if str(p.parent) == pipes_config.name)
    return frozenset(names)


MEMORY_CHANNEL = {"name": "out", "type": "memory", "channel_spec_name": "out"}

#: The generator's record width, and the columns a channel declaring
#: `same_columns_as_input` takes. `LoadMainInput` sends
#: `make([]any, len(mainInput.InputColumns))` per generated row, so a document
#: with no main-input columns generates rows of no width — which is why both
#: fixtures below carry it and why `graph._main_input_columns` refuses its
#: absence rather than defaulting it.
MAIN_INPUT_COLUMNS = ["a"]

#: The channel spec the generator's own input channel takes its shape from. Its
#: columns are `MAIN_INPUT_COLUMNS` deliberately: a generator step whose channel
#: declares more columns than the main input hands every downstream reader a
#: record shorter than its own column map.
GENERATOR_CHANNEL_SPEC = {"name": "in", "columns": MAIN_INPUT_COLUMNS}

_SOURCES_CONFIG = {"main_input": {"input_columns": MAIN_INPUT_COLUMNS}}


def document(apply: list[dict[str, Any]], channel_type: str = "generator") -> dict:
    """A minimal authored document with one step and one pipe.

    Deliberately minimal: every test that wants a token in a particular place
    builds its own `apply`, and a shared fixture carrying six operators would
    make a test that meant to examine one of them pass on another.

    **Minimal and runnable, which it was not at first.** It grew the
    generator channel's own spec and `common_runtime_args`, because a document
    that stops at the scope gate needs neither and one that runs needs both — and
    a fixture that cannot run is a fixture that can only ever test a refusal.
    """
    return {
        "common_runtime_args": {
            "cpipes_mode": "reducing",
            "session_id": "s1",
            "sources_config": _SOURCES_CONFIG,
        },
        "channels": [GENERATOR_CHANNEL_SPEC, {"name": "out", "columns": ["a"]}],
        "schema_providers": [
            {"type": "default", "key": "main", "source_type": "main_input"}
        ],
        "conditional_pipes_config": [
            {
                "step_name": "s",
                "pipes_config": [
                    {
                        "type": "fan_out",
                        "input_channel": {
                            "name": "in",
                            "type": channel_type,
                            **(
                                {"nbr_nodes": 1, "nbr_rows": 10}
                                if channel_type == "generator"
                                else {}
                            ),
                        },
                        "apply": apply,
                    }
                ],
            }
        ],
    }


def authored_document(apply: list[dict[str, Any]]) -> dict:
    """`document()` minus the one field a *starter* fills in.

    The contract's own `ComputePipesConfig` forbids `common_runtime_args` —
    that is the first of this package's widenings and has nothing to do with
    the second — so a test whose subject is what the authored-document model
    accepts has to hand it an authored document, or it gets a refusal about the
    wrong field and passes for the wrong reason. It carries a `cluster_config`
    for the same reason: the contract requires one of every authored document
    (2026-11-10).
    """
    doc = document(apply)
    doc.pop("common_runtime_args")
    doc.setdefault("cluster_config", {})
    return doc


def runtime_document(apply: list[dict[str, Any]], mode: str = "reducing") -> dict:
    """What a starter writes into `cpipes_execution_status`.

    `common_runtime_args` and a flat `pipes_config`, which is the pair the
    contract's own model does not carry. `sources_config` is inside the first of
    those and is what the generator's record width comes from.
    """
    return {
        "common_runtime_args": {
            "cpipes_mode": mode,
            "session_id": "s1",
            "sources_config": _SOURCES_CONFIG,
        },
        "channels": [GENERATOR_CHANNEL_SPEC, {"name": "out", "columns": ["a"]}],
        "schema_providers": [
            {"type": "default", "key": "main", "source_type": "main_input"}
        ],
        "pipes_config": [
            {
                "type": "fan_out",
                "input_channel": {
                    "name": "in",
                    "type": "generator",
                    "nbr_nodes": 1,
                    "nbr_rows": 10,
                },
                "apply": apply,
            }
        ],
    }


def site_step(token: str) -> dict:
    return {
        "type": token,
        "output_channel": MEMORY_CHANNEL,
        "site_config": {"config": {"anything": True}},
    }


def map_record_step() -> dict:
    return {"type": "map_record", "output_channel": MEMORY_CHANNEL, "columns": []}


def out_of_scope_step() -> dict:
    """A built-in this node does not declare, in its minimally valid form.

    `aggregate` and not `sort`, because a step must satisfy the contract before
    the scope gate ever sees it — a document that does not validate is refused
    by `parse_config` and would test the wrong refusal. Measured: of JetStore's
    nineteen transformation tokens, three validate without an operator-specific
    config block, and `aggregate` is the only one of those three this node does
    not declare.
    """
    return {
        "type": "aggregate",
        "output_channel": MEMORY_CHANNEL,
        "new_record": True,
    }


@pytest.fixture
def declared_and_unbuilt():
    """Make `aggregate` a declaration with no `build`, for the length of one test.

    **Every test of the declared-and-not-implemented refusal named a real token,
    and that stopped working once the transformations were built**: `map_record`, `filter` and
    `partition_writer` all carry a `build` now, and the one declaration still
    without one is `merge_files`, which was still being landed. A test whose subject is
    *which token happens to be unfinished* has a subject that empties as the
    phase progresses — so the subject is a declaration the test makes itself, and
    the refusal stays exercised when the scope is complete.

    `aggregate` is the token because `out_of_scope_step()` already builds a valid
    one: it is the only contract transformation this node does not declare that
    validates with no operator-specific config block, which that function's own
    docstring measured.
    """
    from cpipes_node.scope import _REGISTRY, Operator, TokenKind

    key = (TokenKind.TRANSFORMATION, "aggregate")
    assert key not in _REGISTRY, "aggregate is declared now; pick another token"

    class Unbuilt(Operator):
        kind = TokenKind.TRANSFORMATION
        token = "aggregate"
        owed_by = "a test of the unimplemented refusal"

    try:
        yield Unbuilt
    finally:
        del _REGISTRY[key]


@pytest.fixture
def config_file(tmp_path: Path):
    def write(doc: dict) -> Path:
        path = tmp_path / "pipeline.pc.json"
        path.write_text(json.dumps(doc))
        return path

    return write
