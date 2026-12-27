"""Checks on the fragment extraction and the corpus it reads. `python -m pytest tests_fragments.py`.

These need no workspace: each one walks a value written here against the committed
schema, reads the committed library, or reads a corpus laid out in a temporary directory.
"""

import json
import os
import shutil
import subprocess
from collections import Counter
from pathlib import Path
from types import SimpleNamespace

import pytest

from cpipes_contract import aliases, corpus
from cpipes_contract.main import main
from cpipes_contract.fragments import ROOT, Extractor, free_text_properties, tag_defaults

HERE = Path(__file__).parent
SCHEMA = json.loads((HERE / "cpipes_schema.json").read_text())
DEFS = SCHEMA["$defs"]
DEFAULTS = tag_defaults(HERE / "cpipes_model.py")
FILE = "workspaces/x_ws/pipes_config/x.pc.json"


def _walk(value, node):
    ex = Extractor(SCHEMA)
    ex.walk(value, node, "workspaces/x_ws/pipes_config/x.pc.json", "")
    return ex, Counter(p.defs_name for p in ex.parts.values())


def test_a_site_operator_binds_to_the_complement_branch():
    # The type names no built-in operator, so the union's mapping has no entry for
    # it; the schema's `oneOf` carries the branch that admits any other type.
    apply = DEFS["PipeSpecFanOut"]["properties"]["apply"]["anyOf"][0]["items"]
    value = {
        "type": "a_site_operator",
        "output_channel": {"type": "memory", "name": "out"},
        "site_config": {"config": {"k": "v"}},
    }
    ex, bound = _walk(value, apply)
    assert ex.unresolved == []
    assert bound["TransformationSpecSite"] == 1
    assert bound["SiteOperatorSpec"] == 1


def test_a_built_in_type_still_binds_by_its_tag():
    apply = DEFS["PipeSpecFanOut"]["properties"]["apply"]["anyOf"][0]["items"]
    ex, bound = _walk({"type": "sort", "output_channel": {"type": "memory", "name": "out"}}, apply)
    assert ex.unresolved == []
    assert bound["TransformationSpecSort"] == 1
    assert bound["TransformationSpecSite"] == 0


def test_an_untagged_element_binds_by_which_keys_it_has():
    element = {"anyOf": [{"$ref": "#/$defs/ElementParagraph"}, {"$ref": "#/$defs/ElementGroup"}]}
    _, bound = _walk({"text": "a"}, element)
    assert bound == Counter({"ElementParagraph": 1})
    _, bound = _walk({"elements": [{"text": "a"}, {"text": "b"}]}, element)
    assert bound == Counter({"ElementGroup": 1, "ElementParagraph": 2})
    # A value that fits neither member, or both, binds to nothing rather than to a guess.
    _, bound = _walk({"text": "a", "elements": []}, element)
    assert bound == Counter()


def test_installed_jetstore_assets_are_not_corpus(tmp_path, monkeypatch):
    # `x_ws` is no workspace an alias file maps, so the walk takes it only without one.
    monkeypatch.delenv(aliases.ENV, raising=False)
    assets = corpus.jetstore_assets()
    assert assets, f"no .pc.json under {corpus.JETSTORE_ASSETS}"
    installed = sorted(assets)[0]
    live_dir = tmp_path / "workspaces" / "x_ws" / "pipes_config"
    live_dir.mkdir(parents=True)
    (live_dir / installed).write_text("{}")
    (live_dir / "own.pc.json").write_text("{}")
    # The same name below `pipes_config/` is the workspace's own file, not an install.
    (live_dir / "test").mkdir()
    (live_dir / "test" / installed).write_text("{}")
    live, retired = corpus.config_files(tmp_path)
    assert [p.relative_to(live_dir).as_posix() for p in live] == ["own.pc.json", f"test/{installed}"]
    assert retired == []


def _installed_corpus(tmp_path):
    """A workspace that publishes an asset package, and one that takes it.

    The taker holds the package's file as published, one of an earlier release, which
    no comparison of contents would recognise, and one under `test/`; an asset of
    JetStore's that only the installer's manifest names, as a retired one is; and its
    own files, one of them under a name the package installs elsewhere.
    """
    ws = tmp_path / "workspaces"
    for rel, text in {
        "publisher_ws/pipes_config/pkg_a.pc.json": "{}",
        "publisher_ws/pipes_config/pkg_b.pc.json": "{}",
        "publisher_ws/pipes_config/test/pkg_c.pc.json": "{}",
        "taker_ws/pipes_config/pkg_a.pc.json": "{}",
        "taker_ws/pipes_config/pkg_b.pc.json": "{ }",
        "taker_ws/pipes_config/test/pkg_c.pc.json": "{}",
        "taker_ws/asset_packages/example_pkg.manifest.json": json.dumps({
            "package": "example_pkg", "version": "1.0.0", "assets": {
                "pipes_config/pkg_a.pc.json": "h1", "pipes_config/pkg_b.pc.json": "h2",
                "pipes_config/test/pkg_c.pc.json": "h3", "reports/r.sql": "h4"}}),
        "taker_ws/pipes_config/retired_asset.pc.json": "{}",
        "taker_ws/pipes_config/jets_assets_manifest.json": json.dumps(
            {"assets": {"retired_asset.pc.json": "h5"}}),
        "taker_ws/pipes_config/own.pc.json": "{}",
        "taker_ws/pipes_config/test/pkg_a.pc.json": "{}",
    }.items():
        path = ws / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
    published = ["pkg_a.pc.json", "pkg_b.pc.json", "test/pkg_c.pc.json"]
    counted = [f"publisher_ws/pipes_config/{n}" for n in published] + [
        "taker_ws/pipes_config/own.pc.json", "taker_ws/pipes_config/test/pkg_a.pc.json"]
    installed = [f"taker_ws/pipes_config/{n}" for n in (*published, "retired_asset.pc.json")]
    return sorted(counted), sorted(installed)


def test_what_an_install_recorded_is_not_corpus(tmp_path, monkeypatch):
    """An asset package's files are counted in the workspace that publishes them and
    not again in each one that takes them, whichever manifest records the copy."""
    from cpipes_contract.matrix_schema import Matrix

    monkeypatch.delenv(aliases.ENV, raising=False)
    counted, installed = _installed_corpus(tmp_path)
    rel = lambda paths: sorted(p.relative_to(tmp_path / "workspaces").as_posix() for p in paths)
    live, retired = corpus.config_files(tmp_path)
    assert rel(live) == counted
    assert retired == []
    assert rel(corpus.installed_files(tmp_path)) == installed
    assert corpus.measure(Matrix.load(HERE / "matrix"), tmp_path).files == len(counted)


@pytest.mark.parametrize("text", ["not json", "[]", '{"assets": ["pipes_config/own.pc.json"]}'])
def test_an_unreadable_manifest_records_nothing(tmp_path, monkeypatch, text):
    """As the installer reads it: absent, rather than a reason to stop or to guess."""
    monkeypatch.delenv(aliases.ENV, raising=False)
    ws = tmp_path / "workspaces" / "x_ws"
    (ws / "pipes_config").mkdir(parents=True)
    (ws / "asset_packages").mkdir()
    (ws / "pipes_config" / "own.pc.json").write_text("{}")
    (ws / "pipes_config" / "jets_assets_manifest.json").write_text(text)
    (ws / "asset_packages" / "p.manifest.json").write_text(text)
    live, _ = corpus.config_files(tmp_path)
    assert [p.name for p in live] == ["own.pc.json"]


def test_what_is_checked_is_what_runs(tmp_path, monkeypatch, capsys):
    """`validate` and `bundles` ask whether a configuration JetStore runs is right, and
    an installed one runs: they check it, though the corpus does not count it. The
    installed copy here is wrong and its published one is not, so only a check that
    opens the copy finds it."""
    from cpipes_contract.bundles import check_corpus

    monkeypatch.delenv(aliases.ENV, raising=False)
    monkeypatch.setattr(corpus, "_reported", set())
    counted, installed = _installed_corpus(tmp_path)
    handed = {
        os.path.normpath(tmp_path / line) for line in corpus.gate_listing(tmp_path, tmp_path).split()
    }
    assert handed == {str(tmp_path / "workspaces" / rel) for rel in (*counted, *installed)}
    assert f"with the {len(installed)} installed copies" in capsys.readouterr().err

    (tmp_path / "workspaces" / "taker_ws" / "pipes_config" / "pkg_b.pc.json").write_text(
        json.dumps({"conditional_pipes_config": [{"pipes_config": [{"apply": [{"type": "sort"}]}]}]})
    )
    checked, findings = check_corpus(SCHEMA, HERE / "matrix", tmp_path)
    assert checked == 1
    assert len(findings) == 1 and "taker_ws/pipes_config/pkg_b.pc.json" in findings[0]


def _gate_corpus(tmp_path):
    """A mapped workspace holding its own config, one under `test/`, and an installed
    copy of a JetStore asset; and an unmapped workspace. `corpus` counts two files, and
    three run."""
    installed = sorted(corpus.jetstore_assets())[0]
    live_dir = tmp_path / "workspaces" / "acme_ws" / "pipes_config"
    (live_dir / "test").mkdir(parents=True)
    (live_dir / installed).write_text("{}")
    (live_dir / "own.pc.json").write_text("{}")
    (live_dir / "test" / installed).write_text("{}")
    other = tmp_path / "workspaces" / "other_ws" / "pipes_config"
    other.mkdir(parents=True)
    (other / "other.pc.json").write_text("{}")
    alias_file = tmp_path / "aliases.json"
    alias_file.write_text(json.dumps({"acme_ws": "org1_ws", "acme": "org1"}))
    return alias_file


def test_validate_hands_the_gate_what_runs(tmp_path, monkeypatch):
    """One definition of the corpus: `validate` passes `checked_files`' list to the Go
    gate rather than letting the gate walk the workspaces by a rule of its own."""
    monkeypatch.setenv(aliases.ENV, str(_gate_corpus(tmp_path / "root")))
    code = tmp_path / "code"
    code.mkdir()
    calls = []

    def run(cmd, **kw):
        calls.append((cmd, kw))
        return SimpleNamespace(returncode=0)

    monkeypatch.setattr(subprocess, "run", run)
    assert main(["validate", "--code", str(code), "--corpus", "../root"]) == 0
    (cmd, kw), = calls
    assert cmd[-2:] == ["-files", "-"] and "-workspaces" not in cmd and "-corpus" not in cmd
    live, _ = corpus.config_files(tmp_path / "root")
    checked = corpus.checked_files(tmp_path / "root")
    assert len(live) == 2 and len(checked) == 3 and set(live) < set(checked)
    handed = kw["input"].splitlines()
    assert [os.path.normpath(code / p) for p in handed] == [os.path.normpath(p) for p in checked]


@pytest.mark.skipif(shutil.which("go") is None, reason="needs the go toolchain")
def test_the_go_gate_validates_the_files_it_is_handed(tmp_path, monkeypatch, capfd):
    """The gate itself, run: its count is `checked_files`', the installed copy included."""
    monkeypatch.setenv(aliases.ENV, str(_gate_corpus(tmp_path)))
    checked = corpus.checked_files(tmp_path)
    capfd.readouterr()
    main(["validate", "--code", str(HERE.parent.parent), "--corpus", str(tmp_path)])
    out = capfd.readouterr().out
    assert f"/{len(checked)} validate under" in out, out


def _two_workspace_corpus(tmp_path):
    """A mapped workspace, an unmapped one, and JetStore's own, each with one live config."""
    for ws in ("acme_ws", "other_ws", *sorted(corpus.PLATFORM_WORKSPACES)):
        live_dir = tmp_path / "workspaces" / ws / "pipes_config"
        live_dir.mkdir(parents=True)
        (live_dir / f"{ws}_own.pc.json").write_text("{}")
    alias_file = tmp_path / "aliases.json"
    alias_file.write_text(json.dumps({"acme_ws": "org1_ws", "acme": "org1"}))
    return alias_file


def _workspaces_of(paths, root):
    return sorted({p.relative_to(root / "workspaces").parts[0] for p in paths})


def test_the_corpus_is_the_workspaces_the_alias_file_maps(tmp_path, monkeypatch, capsys):
    alias_file = _two_workspace_corpus(tmp_path)
    monkeypatch.setenv(aliases.ENV, str(alias_file))
    monkeypatch.setattr(corpus, "_reported", set())
    live, retired = corpus.config_files(tmp_path)
    platform = sorted(corpus.PLATFORM_WORKSPACES)
    assert _workspaces_of(live, tmp_path) == sorted(["acme_ws", *platform])
    assert retired == []
    selection = corpus.workspaces(tmp_path)
    assert selection.skipped == ("other_ws",)
    # The line names what was counted and what was skipped, and is printed once
    # however many times the walk runs.
    corpus.config_files(tmp_path)
    err = capsys.readouterr().err.splitlines()
    assert len(err) == 1
    assert "acme_ws" in err[0] and "skipped, not in the alias file: other_ws" in err[0]


def test_without_the_alias_file_every_workspace_is_counted_and_named(
    tmp_path, monkeypatch, capsys
):
    _two_workspace_corpus(tmp_path)
    monkeypatch.delenv(aliases.ENV, raising=False)
    monkeypatch.setattr(corpus, "_reported", set())
    live, _ = corpus.config_files(tmp_path)
    everything = sorted(["acme_ws", "other_ws", *corpus.PLATFORM_WORKSPACES])
    assert _workspaces_of(live, tmp_path) == everything
    corpus.config_files(tmp_path)
    err = capsys.readouterr().err.splitlines()
    assert len(err) == 1
    assert all(ws in err[0] for ws in everything) and "skipped" not in err[0]


def test_the_measurement_and_the_library_skip_an_unmapped_workspace(tmp_path, monkeypatch):
    """`measure` and `extract` read the corpus through `config_files`, so an unmapped
    workspace adds nothing to either. Its config is one no mapped workspace has: a
    count or a part from it would show."""
    from cpipes_contract.fragments import extract
    from cpipes_contract.matrix_schema import Matrix

    alias_file = _two_workspace_corpus(tmp_path)
    doc = {
        "cluster_config": {},
        "reducing_pipes_config": [],
        "conditional_pipes_config": [{"pipes_config": [{
            "type": "fan_out", "input": "input_row",
            "apply": [{"type": "sort", "output_channel": {"name": "out"},
                       "sort_config": {"domain_keys": ["k"]}}],
        }]}],
    }
    (tmp_path / "workspaces" / "other_ws" / "pipes_config" / "other_ws_own.pc.json").write_text(
        json.dumps(doc)
    )
    monkeypatch.setenv(aliases.ENV, str(alias_file))
    matrix = Matrix.load(HERE / "matrix")
    assert corpus.measure(matrix, tmp_path).files == 1 + len(corpus.PLATFORM_WORKSPACES)
    parts = extract(SCHEMA, tmp_path).parts.values()
    assert not [p for p in parts if p.defs_name == "TransformationSpecSort"]
    assert all("other_ws" not in c.file for p in parts for c in p.citations)

    # The same corpus without the alias file takes the unmapped workspace's config.
    monkeypatch.delenv(aliases.ENV)
    assert corpus.measure(matrix, tmp_path).files == 2 + len(corpus.PLATFORM_WORKSPACES)
    parts = extract(SCHEMA, tmp_path).parts.values()
    assert [p for p in parts if p.defs_name == "TransformationSpecSort"]


def test_corpus_apply_records_exemplars_under_neutral_names(tmp_path, monkeypatch):
    alias_file = tmp_path / "aliases.json"
    alias_file.write_text(json.dumps({"acme_ws": "org1_ws"}))
    monkeypatch.setenv(aliases.ENV, str(alias_file))
    row = SimpleNamespace(
        go_struct="SortSpec", type_token="*", corpus_instances=0, corpus_prod_instances=0,
        exemplar_file="-", exemplar_path="-",
    )
    measurement = corpus.Measurement()
    key = ("SortSpec", "*")
    measurement.instances[key] = 2
    measurement.prod_instances[key] = 1
    measurement.exemplars[key] = ("workspaces/acme_ws/pipes_config/a.pc.json", "x.0.sort_config")
    corpus.apply(SimpleNamespace(types=[row], fields_=[]), measurement)
    assert (row.corpus_instances, row.corpus_prod_instances) == (2, 1)
    assert row.exemplar_file == "workspaces/org1_ws/pipes_config/a.pc.json"
    assert row.exemplar_path == "x.0.sort_config"


# ---------------------------------------------------------------------------
# Free text does not enter the library
# ---------------------------------------------------------------------------


def _keys(value):
    """Every object key at any depth."""
    if isinstance(value, dict):
        for k, v in value.items():
            yield k
            yield from _keys(v)
    elif isinstance(value, list):
        for v in value:
            yield from _keys(v)


def _library(name):
    text = (HERE / "fragments" / name).read_text()
    return [json.loads(line) for line in text.splitlines() if line.strip()]


def _sort_step(comment=None):
    op = {"type": "sort", "output_channel": {"name": "out"}, "sort_config": {"domain_keys": ["k"]}}
    if comment is not None:
        op["comment"] = comment
        op["output_channel"]["comment"] = comment
    return op


def _config(*ops, comment=None):
    cfg = {
        "cluster_config": {},
        "reducing_pipes_config": [],
        "conditional_pipes_config": [
            {"pipes_config": [{"type": "fan_out", "input": "input_row", "apply": list(ops)}]}
        ],
    }
    if comment is not None:
        cfg["comment"] = comment
    return cfg


def test_the_schema_names_comment_and_only_comment_as_free_text():
    # The strip is keyed on the schema's own words for a free-text property. If they
    # change, this finds nothing, and the strip would silently strip nothing.
    found = free_text_properties(SCHEMA)
    assert "ComputePipesConfig" in found
    assert len(found) > 100
    assert {p for props in found.values() for p in props} == {"comment"}
    assert not any("comment" in DEFS[name].get("required", []) for name in found)


def test_a_comment_in_the_corpus_reaches_no_part():
    config = _config(_sort_step("a note for a colleague"), comment="what this pipeline is for")
    before = json.dumps(config, sort_keys=True)
    ex = Extractor(SCHEMA, DEFAULTS)
    ex.add(config, FILE)
    assert ex.unresolved == []
    names = Counter(p.defs_name for p in ex.parts.values())
    # The comment sat on the root, on an operator and on an untagged output channel,
    # which binds only through the union's default; all three are gone, at every depth.
    assert {"ComputePipesConfig", "TransformationSpecSort", "OutputChannelConfigMemory"} <= set(names)
    assert all("comment" not in set(_keys(p.value)) for p in ex.parts.values())
    assert ex.stripped == {"comment": 3}
    assert json.dumps(config, sort_keys=True) == before, "the strip must not change its input"


def test_parts_that_differ_only_by_a_comment_are_one_part():
    ex = Extractor(SCHEMA, DEFAULTS)
    ex.add(_config(_sort_step("first author's note")), FILE)
    ex.add(_config(_sort_step("second author's note")), "workspaces/y_ws/pipes_config/y.pc.json")
    ex.add(_config(_sort_step()), "workspaces/z_ws/pipes_config/z.pc.json")
    sorts = [p for p in ex.parts.values() if p.defs_name == "TransformationSpecSort"]
    assert len(sorts) == 1
    assert sorts[0].instances == 3


def test_a_comment_key_in_data_the_schema_does_not_describe_is_kept():
    # A site operator's own config is carried verbatim and has no schema, so a key
    # named `comment` in it is the site's data, not prose the schema declares.
    op = {
        "type": "a_site_operator",
        "output_channel": {"type": "memory", "name": "out"},
        "site_config": {"comment": "dropped", "config": {"comment": "kept"}},
    }
    ex = Extractor(SCHEMA, DEFAULTS)
    ex.add(_config(op), FILE)
    (site,) = [p for p in ex.parts.values() if p.defs_name == "SiteOperatorSpec"]
    assert site.value == {"config": {"comment": "kept"}}


def test_the_committed_libraries_carry_no_free_text():
    # The guard on the published files: stripping a part that is already stripped
    # changes nothing, for every part of both libraries, at every depth.
    ex = Extractor(SCHEMA, DEFAULTS)
    for name in ("library.jsonl", "library.curated.jsonl"):
        for part in _library(name):
            ref = {"$ref": f"#/$defs/{part['defs_name']}"}
            assert ex.strip(part["value"], ref) == part["value"], f"{name}: {part['defs_name']}"
    assert dict(ex.stripped) == {}


# Bundles whose curated parts carried a workspace author's comment before the strip,
# so the two consumer tests below fail on the library as it was.
WITNESSES = ["FilterPipe", "InferPipe", "RenderPipe"]


def test_the_authoring_prompt_shows_examples_without_free_text():
    from cpipes_contract.authoring import instruction_for
    from cpipes_contract.template import Hole

    curated = _library("library.curated.jsonl")
    for ref in WITNESSES:
        hole = Hole(name="op", schema_ref=ref, prompt="Configure this operator.")
        prompt = instruction_for(hole, SCHEMA, HERE / "matrix", curated)
        # Examples are still shown, each under its type's schema-derived line, and
        # none of them carries a comment for the model to copy.
        assert "real examples from existing JetStore configurations" in prompt, ref
        block = prompt.split("```json\n", 1)[1].split("```", 1)[0]
        assert block.startswith("// "), ref
        assert '"comment"' not in block, ref


def test_an_expansion_from_the_library_carries_no_free_text():
    from cpipes_contract.expand import from_library
    from cpipes_contract.template import Hole

    fill = from_library(_library("library.curated.jsonl"), HERE / "matrix")
    for ref in WITNESSES:
        value = fill(Hole(name="h", schema_ref=ref, prompt="-"), {})
        assert isinstance(value, dict), ref
        assert "comment" not in set(_keys(value)), ref

