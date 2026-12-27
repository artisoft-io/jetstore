"""The config load, and the four widenings the contract model no longer needs.

Every widening was asserted against the thing that caused it, so that none of
them could outlive its cause: the runtime fields against the Go struct's tags,
the site union against the contract's own refusal, and the set of classes
carrying a transformation list against the model by reflection. Three went the
way that was designed — the guard turned red and named what to delete.

**The fourth did not, and the tests below keep the account rather than tidy it
away.** The runtime-fields guard compared a difference that the repair keeps on
purpose, so it stayed green through its own retirement; it is renamed and given
the assertion about *ownership* it was missing. A guard is only as good as the
cause it names, and a difference is a symptom.
"""

from __future__ import annotations

import json
import re
from pathlib import Path

import pytest
from pydantic import BaseModel, ValidationError

from conftest import (
    MEMORY_CHANNEL,
    authored_configs,
    authored_document,
    document,
    go_source,
    map_record_step,
    out_of_scope_step,
    pipes_config_corpus,
    runtime_document,
    site_step,
)
from cpipes_node import contract
from cpipes_node.config import (
    CONFIG_QUERY,
    ExecutionStatusConfigSource,
    FileConfigSource,
    check_scope,
    parse_config,
)
from cpipes_node.errors import ConfigInvalid, ConfigNotFound, OperatorOutOfScope
from cpipes_node.scope import TokenKind
from cpipes_node.site import Registry

# --- the contract model, and what it does not cover -------------------------


def test_the_contract_model_is_still_not_importable():
    """`cpipes_model.py` is a sibling file of the package, not a module in it.

    When this goes red, `cpipes_model` became importable: delete the path
    fallback in `contract._load_contract_model` and delete this test. Pinned
    rather than worked around silently, because the consequence reaches the
    container image — a wheel of `cpipes_contract` does not carry the
    file at all.
    """
    with pytest.raises(ImportError):
        __import__("cpipes_contract.cpipes_model")


def test_the_runtime_fields_come_from_the_contract_and_not_from_here():
    """What was `..._are_exactly_the_two_widened`, renamed 2026-09-21 and given
    the assertion it was missing.

    **It was a retirement guard that could not see its own retirement.** It
    compared `PipesConfig.model_fields` against `ComputePipesConfig.model_fields`
    and required the difference to be the two runtime fields — and that
    difference is identical whether `PipesConfig` is a subclass declared in
    `contract.py` or an alias for the contract's `ComputePipesRuntimeConfig`.
    So when the runtime projection moved upstream, which is exactly the
    event the guard existed to announce, it stayed green.

    The lesson is narrow and transferable: **a guard written against a symptom
    the repair preserves on purpose cannot fire.** The widening's symptom was
    a two-field difference, and the repair keeps that difference deliberately —
    the authored model must go on refusing a runtime document
    (`negative_suite.json`'s *root pipes_config* runtime-shape case). What
    the repair changed was *who owns the class*, so that is what the last two
    assertions read.
    """
    src = go_source("jets/compute_pipes/pipes_model.go")
    body = re.search(r"type ComputePipesConfig struct \{(.*?)\n\}", src, re.DOTALL)
    assert body is not None
    go_tags = set(re.findall(r'json:"([A-Za-z0-9_]+)', body.group(1)))
    authored = set(contract.ComputePipesConfig.model_fields)
    runtime_only = go_tags - authored
    added = set(contract.PipesConfig.model_fields) - authored
    assert runtime_only == added == {"common_runtime_args", "pipes_config"}
    # And the authored model carries nothing the Go struct does not, so the
    # runtime projection is the whole of the difference in both directions.
    assert authored - go_tags == set()
    # The half the original could not see: the runtime model is the contract's
    # own, and this package declares no subclass of a contract class. When that
    # stops holding, a widening has come back and this names it.
    assert contract.PipesConfig is contract.model.ComputePipesRuntimeConfig
    assert contract.WIDENED_CLASSES == ()


def test_the_contract_model_refuses_the_document_a_node_is_handed():
    # The finding this widening exists for: `cpipes-contract check --corpus`
    # walks authored documents, all of which validate, and a node never sees
    # one of those.
    doc = runtime_document([map_record_step()])
    with pytest.raises(ValidationError):
        contract.ComputePipesConfig.model_validate(doc)
    assert contract.PipesConfig.model_validate(doc).common_runtime_args is not None


def test_the_contract_model_accepts_a_site_operator():
    """The second widening's cause, inverted on 2026-09-19 rather than deleted.

    It read `test_the_contract_model_refuses_a_site_operator` and expected a
    `union_tag_invalid`, with a comment naming the three classes to delete when
    it went red. It went red, they were deleted, and what is left is the claim
    the deletion rests on: the *contract's own* `ComputePipesConfig` — no
    subclass of this package's — validates a document naming a site operator
    and gives back a `TransformationSpecSite`. Inverted rather than removed,
    because a widening retired on an untested premise is a widening that comes
    back.
    """
    doc = authored_document([site_step("example_site_op")])
    config = contract.ComputePipesConfig.model_validate(doc)
    step = config.conditional_pipes_config[0].pipes_config[0].apply[0]
    assert isinstance(step, contract.TransformationSpecSite)
    assert step.type == "example_site_op"


def test_a_site_operator_validates_through_the_widened_model():
    config = contract.PipesConfig.model_validate(document([site_step("hc_corpus")]))
    step = config.conditional_pipes_config[0].pipes_config[0].apply[0]
    assert isinstance(step, contract.TransformationSpecSite)
    assert step.type == "hc_corpus"
    assert contract.spec_kind(step) == "transformation"


def test_every_class_carrying_a_transformation_list_reaches_the_site_branch():
    """Derived from the model, so a new pipe kind is not silently missed.

    This asserted that every `apply` carrier had a subclass here widening it.
    Since the branch joined the alias upstream there is nothing per-carrier to
    widen, and the property worth keeping is the one the widening existed to
    buy: each carrier *accepts* a site operator. Measured through the carrier
    itself rather than through a whole document, so a carrier that gained an
    `apply` list and was missed fails here rather than in whichever document
    happens to exercise it.
    """
    carriers = {
        cls.__name__: cls
        for cls in vars(contract.model).values()
        if isinstance(cls, type)
        and issubclass(cls, BaseModel)
        and any(
            "TransformationSpec" in str(f.annotation)
            and "TransformationColumnSpec" not in str(f.annotation)
            and name == "apply"
            for name, f in cls.model_fields.items()
        )
    }
    assert set(carriers) == {"PipeSpecFanOut", "PipeSpecSplitter"}
    extras = {
        "PipeSpecFanOut": {"type": "fan_out"},
        "PipeSpecSplitter": {
            "type": "splitter",
            "splitter_config": {"column": "a"},
        },
    }
    for name, cls in carriers.items():
        pipe = cls.model_validate(
            {
                "input_channel": {"name": "in", "type": "memory"},
                "apply": [site_step("hc_corpus")],
                **extras[name],
            }
        )
        assert isinstance(pipe.apply[0], contract.TransformationSpecSite), name


def test_a_malformed_builtin_is_reported_against_its_own_branch():
    """A built-in that fails its own branch must not surface as an unknown
    operator — the residual hazard of any ordered union whose last branch keys
    on a bare `str`.

    Closed in the model rather than after it: `TransformationSpecSite.type`
    refuses a built-in token outright, which is `validateSiteOperatorSpec`'s
    rule. So the document fails validation naming the *built-in's own* missing
    field, and `parse_config`'s post-walk refusal — which re-derived that error
    by re-validating the offending node — is deleted.
    """
    doc = document([{"type": "partition_writer", "output_channel": MEMORY_CHANNEL}])
    with pytest.raises(ConfigInvalid) as exc:
        parse_config(json.dumps(doc))
    message = str(exc.value)
    # The built-in's own branch, naming the field it is missing.
    assert "partition_writer.partition_writer_config" in message
    assert "Field required" in message
    # And the site branch refusing it by name rather than accepting it.
    assert "'partition_writer' is a built-in operator" in message


def test_a_builtin_carrying_a_site_config_is_refused():
    # JetStore's `validateSiteOperatorSpec` refuses a `site_config` on a token
    # the dispatch handles itself; the model refuses it twice over — the
    # built-in's branch forbids the extra key and the site branch forbids the
    # built-in token.
    doc = document(
        [{"type": "map_record", "output_channel": MEMORY_CHANNEL, "site_config": {}}]
    )
    with pytest.raises(ConfigInvalid) as exc:
        parse_config(json.dumps(doc))
    message = str(exc.value)
    assert "map_record.site_config" in message
    assert "Extra inputs are not permitted" in message
    assert "'map_record' is a built-in operator" in message


def test_a_site_operator_may_not_take_a_builtin_name():
    # The complement branch's membership, asserted on the branch itself: a
    # `json_schema_extra` `not: enum` is read by the emitted JSON Schema and by
    # nothing in Pydantic, so without `_unlisted` this passes.
    for token in contract.contract_tokens("transformation"):
        with pytest.raises(ValidationError, match="is a built-in operator"):
            contract.TransformationSpecSite.model_validate(
                {"type": token, "output_channel": MEMORY_CHANNEL}
            )


def test_a_site_operator_may_not_be_nameless():
    # `not: enum` admits the empty string and `WithOperators` refuses to
    # register an empty name, so the branch carries `minLength: 1` beside it;
    # this is that half at validation time.
    with pytest.raises(ValidationError, match="cannot be empty"):
        contract.TransformationSpecSite.model_validate(
            {"type": "", "output_channel": MEMORY_CHANNEL}
        )


# --- the corpus -------------------------------------------------------------


#: The fewest authored configurations the corpus has held since its count was
#: first pinned: 42, on 2026-11-29. A floor and not a count, see below.
AUTHORED_CORPUS_FLOOR = 40


def test_the_authored_corpus_validates_through_both_models():
    """Every authored `.pc.json` in `workspaces/` validates through both models.

    **The corpus is not this repository's, so its size is asserted as a floor.**
    The test pinned an exact count from 2026-09 until 2026-12-20, on the argument
    that a corpus that quietly shrank would make it pass over fewer documents. The
    pin went red on every merge in another repository that added or removed a
    configuration (48 -> 50 -> 51 -> 44 -> 42, each move re-derived by hand, and
    108 against 42 when two new workspaces were added), on branches that caused
    none of it, so what it measured was the corpus's history rather than this
    package. The failure it stood guard against is an empty or truncated walk,
    and a floor below the corpus's smallest size since the pin catches that: a
    glob that stopped matching, a superproject resolved to a checkout whose
    workspaces are not initialised. **The exact count is kept, on a fixture this
    repository does control**:
    `test_the_corpus_walk_counts_what_a_workspace_authored`.

    The relation asserted beside it is that the loop validates every document
    the walk found, installed copies included, so a loop that skipped some could
    not pass on the floor alone.
    """
    corpus = pipes_config_corpus()
    authored = authored_configs(corpus)
    assert len(authored) >= AUTHORED_CORPUS_FLOOR, (
        f"{len(authored)} authored configurations, below the floor of "
        f"{AUTHORED_CORPUS_FLOOR}: the walk over workspaces/ found less than the "
        "corpus has held since 2026-11"
    )
    validated = 0
    for path in corpus:
        doc = json.loads(path.read_text())
        contract.ComputePipesConfig.model_validate(doc)
        contract.PipesConfig.model_validate(doc)
        validated += 1
    assert validated == len(corpus)


def test_the_corpus_walk_counts_what_a_workspace_authored(tmp_path):
    """The walk's exact count, on a corpus built here.

    Two workspaces: one with two authored configurations and two installed
    copies, one named by JetStore's manifest and one by an asset package's, one
    with an authored configuration of the same name as the package's copy, a
    configuration one level down (never counted, since the walk reads one level)
    and a file that is not a configuration.
    """
    first = tmp_path / "workspaces" / "first_ws" / "pipes_config"
    second = tmp_path / "workspaces" / "second_ws" / "pipes_config"
    (second / "test").mkdir(parents=True)
    first.mkdir(parents=True)
    for path in (
        first / "a.pc.json",
        first / "b.pc.json",
        first / "installed.pc.json",
        first / "packaged.pc.json",
        second / "packaged.pc.json",
        second / "test" / "nested.pc.json",
    ):
        path.write_text("{}")
    (second / "notes.json").write_text("{}")
    (first / "jets_assets_manifest.json").write_text(
        json.dumps({"assets": {"installed.pc.json": {}}})
    )
    packages = first.parent / "asset_packages"
    packages.mkdir()
    (packages / "example_pkg.manifest.json").write_text(
        json.dumps({"assets": {"pipes_config/packaged.pc.json": "h", "reports/b.pc.json": "h"}})
    )
    corpus = pipes_config_corpus(tmp_path)
    assert [p.name for p in corpus] == [
        "a.pc.json",
        "b.pc.json",
        "installed.pc.json",
        "packaged.pc.json",
        "packaged.pc.json",
    ]
    assert [p.name for p in authored_configs(corpus)] == [
        "a.pc.json",
        "b.pc.json",
        "packaged.pc.json",
    ]


def test_the_gate_examines_the_corpus_rather_than_passing_over_it():
    # A gate that walked nothing reports no findings and looks exactly like a
    # clean pass. So the assertion is a count of what it examined.
    examined = 0
    for path in pipes_config_corpus():
        report = check_scope(
            contract.PipesConfig.model_validate(json.loads(path.read_text()))
        )
        examined += (
            len(report.accepted) + len(report.out_of_scope) + len(report.unimplemented)
        )
    assert examined > 400, examined


def test_the_gate_reports_all_three_kinds(declared_and_unbuilt):
    doc = document([out_of_scope_step(), site_step("hc_corpus")])
    report = check_scope(
        contract.PipesConfig.model_validate(doc),
        site_operators=Registry().with_operators({"hc_corpus": lambda e, s: None}),
    )
    kinds = {kind for kind, _, _ in report.accepted} | {
        f.kind for f in report.out_of_scope + report.unimplemented
    }
    assert kinds == set(TokenKind)
    # The site operator is accepted, and so are `fan_out` and `generator` since
    # both were given a `build`; the fixture's token is declared and not built.
    # The order is the model's field order and not the JSON's — `PipeSpecFanOut`
    # declares `apply` before `input_channel` — which is stable and is what
    # "deterministic" has to mean here; it is asserted rather than described so
    # that a walk that started yielding in set order would be caught.
    #
    # **The unimplemented list read `["fan_out", "map_record", "generator"]`
    # at first and `["map_record"]` after that.** Tokens keep moving from
    # that list to the accepted one, and the ordering claim is what survives
    # every move: the transformation still precedes `generator`, wherever each
    # one lands. The unimplemented exemplar is now a declaration the fixture
    # makes, because a test whose subject is the unfinished token has a subject
    # that empties.
    assert [f.token for f in report.unimplemented] == ["aggregate"]
    assert report.out_of_scope == []
    assert [t for _, t, _ in report.accepted] == ["fan_out", "hc_corpus", "generator"]


def test_an_out_of_scope_token_is_located_in_the_document():
    doc = document([out_of_scope_step()])
    report = check_scope(contract.PipesConfig.model_validate(doc))
    assert len(report.out_of_scope) == 1
    finding = report.out_of_scope[0]
    assert finding.token == "aggregate"
    assert finding.where.endswith("apply[0]")


def test_findings_are_in_document_order():
    doc = document([out_of_scope_step(), map_record_step(), out_of_scope_step()])
    report = check_scope(contract.PipesConfig.model_validate(doc))
    assert [f.where for f in report.out_of_scope] == [
        f.where for f in sorted(report.out_of_scope, key=lambda f: f.where)
    ]
    assert report.out_of_scope[0].where.endswith("apply[0]")
    assert report.out_of_scope[1].where.endswith("apply[2]")


# --- the sources ------------------------------------------------------------


def test_the_config_query_names_what_the_go_node_names():
    src = go_source("jets/compute_pipes/actions_coordinate_cp.go")
    go_stmt = re.search(r'stmt := "(SELECT cpipes_config_json[^"]+)"', src)
    assert go_stmt is not None, "the Go node's config query moved"
    normalise = lambda s: re.sub(r"(%d|%s)", "?", " ".join(s.split()))
    assert normalise(CONFIG_QUERY) == normalise(go_stmt.group(1))


def test_a_file_source_reads_the_document(config_file):
    path = config_file(document([map_record_step()]))
    assert '"map_record"' in FileConfigSource(path).config_json(0)


def test_a_missing_file_is_a_startup_refusal(tmp_path: Path):
    with pytest.raises(ConfigNotFound):
        FileConfigSource(tmp_path / "absent.pc.json").config_json(1)


class _Cursor:
    def __init__(self, row):
        self.row = row
        self.seen = None

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    def execute(self, sql, params):
        self.seen = (sql, params)

    def fetchone(self):
        return self.row


class _Connection:
    def __init__(self, row):
        self._cursor = _Cursor(row)

    def cursor(self):
        return self._cursor


def test_the_execution_status_source_parameterises_the_key():
    # Parameterised and not formatted. The Go node interpolates an int with
    # %d, which is safe there because it is an int; this one is handed to a
    # driver, and a formatted key would be a string concatenation on a path
    # that reaches a database.
    conn = _Connection(('{"channels": []}',))
    assert ExecutionStatusConfigSource(conn).config_json(17) == '{"channels": []}'
    assert conn._cursor.seen == (CONFIG_QUERY, (17,))


def test_no_row_for_the_execution_key_is_a_startup_refusal():
    with pytest.raises(ConfigNotFound, match="17"):
        ExecutionStatusConfigSource(_Connection(None)).config_json(17)


def test_a_document_that_is_not_json_is_refused():
    with pytest.raises(ConfigInvalid, match="not JSON"):
        parse_config("{not json")


def test_a_document_that_is_not_a_pipeline_is_refused():
    with pytest.raises(ConfigInvalid, match="not valid"):
        parse_config(json.dumps({"channels": [{"no_name": 1}]}))


# --- the config block of a token in scope -----------------------------------


def _map_record_with(config: dict) -> dict:
    step = map_record_step()
    step["map_record_config"] = config
    return document([step])


def test_a_map_record_with_a_retain_window_is_refused_by_name():
    # Go drops the records outside the window and this node's map_record would
    # keep them: the same document, two results. So the gate refuses it before
    # a record moves, and names the property rather than the token, which is in
    # scope.
    doc = _map_record_with(
        {"retain_window": {"column": "a", "days_before_file_date": 30}}
    )
    report = check_scope(contract.PipesConfig.model_validate(doc))
    assert [f.token for f in report.out_of_scope] == ["map_record"]
    finding = report.out_of_scope[0]
    assert finding.where.endswith("apply[0].map_record_config.retain_window")
    assert "map_record_config.retain_window" in finding.reason
    with pytest.raises(OperatorOutOfScope, match="map_record_config.retain_window"):
        report.raise_if_out_of_scope()


def test_a_map_record_with_a_span_column_is_refused_by_name():
    doc = _map_record_with({"calculate_span_of": "a"})
    report = check_scope(contract.PipesConfig.model_validate(doc))
    assert [f.where.rsplit(".", 1)[-1] for f in report.out_of_scope] == [
        "calculate_span_of"
    ]


def test_an_unset_property_is_not_a_finding():
    # An empty string is what Go reads an absent `calculate_span_of` as, so a
    # document carrying one asks for nothing this node does not do.
    doc = _map_record_with(
        {"calculate_span_of": "", "on_error": "drop", "max_error_count": 3}
    )
    report = check_scope(contract.PipesConfig.model_validate(doc))
    assert report.out_of_scope == []
    assert ("transformation", "map_record") in {(k, t) for k, t, _ in report.accepted}


def test_what_map_record_honours_is_named_off_the_contract():
    # Every honoured name is a property of the contract's block, so a typo in
    # the list cannot quietly honour nothing; and the two Go-only properties
    # are properties of the block and are not honoured.
    from cpipes_node.scope import declaration

    fields = set(contract.model.MapRecordSpec.model_fields)
    honoured = set(declaration(TokenKind.TRANSFORMATION, "map_record").config_honoured)
    assert honoured <= fields, honoured - fields
    assert {"retain_window", "calculate_span_of"} <= fields - honoured


def test_the_corpus_documents_naming_either_property_are_refused():
    # Measured over the corpus rather than asserted on a fixture: the documents
    # whose map_record steps set either property are exactly those the gate
    # refuses on a config property, and none is refused on another.
    named = set()
    refused = set()
    for path in pipes_config_corpus():
        text = path.read_text()
        if '"retain_window"' in text or '"calculate_span_of"' in text:
            named.add(path.name)
        report = check_scope(contract.PipesConfig.model_validate(json.loads(text)))
        for f in report.out_of_scope:
            if ".map_record_config." in f.where:
                assert f.where.rsplit(".", 1)[-1] in {"retain_window", "calculate_span_of"}
                refused.add(path.name)
    assert named, "no corpus document names either property; the check examined nothing"
    assert refused == named


# --- what every implemented operator honours ----------------------------------

_WHEN = {
    "lhs": {"type": "value", "expr": "1"},
    "op": "==",
    "rhs": {"type": "value", "expr": "1"},
}

#: One set value per honoured property of every implemented operator's block,
#: so that each is accepted by a test rather than by the absence of one.
_HONOURED_VALUES: dict[str, dict[str, object]] = {
    "map_record": {
        "comment": "c",
        "error_channel": {"name": "errors", "type": "memory", "channel_spec_name": "out"},
        "fail_on_error": True,
        "file_mapping_table_name": "t",
        "is_debug": True,
        "max_error_count": 3,
        "on_error": "drop",
    },
    "filter": {
        "comment": "c",
        "max_output_records": 3,
        "row_length_strict": True,
        "when": _WHEN,
    },
    "partition_writer": {
        "comment": "c",
        "device_writer_type": "csv_writer",
        "jets_partition_key": "parts",
        "partition_size": 10,
        "sampling_max_count": 5,
        "sampling_rate": 2,
        "stream_data_out": True,
    },
    "merge_files": {"comment": "c", "first_partition_has_headers": True},
}


def _implemented_declarations() -> list[type]:
    from cpipes_node.scope import _REGISTRY

    return [cls for cls in _REGISTRY.values() if cls.implemented()]


def _contract_class(kind: TokenKind, token: str) -> type:
    model = contract.model
    for name, (struct, key) in model._MATRIX_KEYS.items():
        if key == token and contract.TOKEN_STRUCTS.get(struct) == kind.value:
            return getattr(model, name)
    raise AssertionError(f"the contract has no class for {kind.value} {token!r}")


def _block_classes(annotation: object) -> list[type]:
    import typing

    if isinstance(annotation, type) and issubclass(annotation, BaseModel):
        return [annotation]
    return [c for arg in typing.get_args(annotation) for c in _block_classes(arg)]


def _document_with_block(token: str, block: dict) -> dict:
    """A minimal document whose one step of `token` carries `block` as its own."""
    if token == "merge_files":
        from tests_merge import merge_document

        doc = merge_document()
        doc["pipes_config"][0]["merge_file_config"] = block
        return doc
    if token == "partition_writer":
        step = {
            "type": "partition_writer",
            "output_channel": {"name": "out", "type": "output", "channel_spec_name": "out"},
            "partition_writer_config": {"device_writer_type": "csv_writer", **block},
        }
    else:
        step = {"type": token, "output_channel": MEMORY_CHANNEL, "columns": []}
        step[f"{token}_config"] = block
    return document([step])


def test_every_implemented_operator_declares_what_it_honours():
    # A declaration naming nothing is not checked, so an implemented operator
    # without one would run every property of its block, honoured or not. And
    # the names are the contract's: a misspelt block or property honours nothing.
    for cls in _implemented_declarations():
        assert cls.config_honoured is not None, f"{cls.token} declares nothing"
        spec = _contract_class(cls.kind, cls.token)
        own_blocks = {
            name
            for name in spec.model_fields
            if name.endswith("_config")
            and name not in {"conditional_config", "bad_rows_config"}
        }
        if not cls.config_honoured:
            assert own_blocks == set(), (cls.token, own_blocks)
            continue
        assert own_blocks == {cls.config_block_name()}, (cls.token, own_blocks)
        block_fields = {
            field
            for block in _block_classes(spec.model_fields[cls.config_block_name()].annotation)
            for field in block.model_fields
        }
        assert set(cls.config_honoured) <= block_fields, (
            cls.token,
            set(cls.config_honoured) - block_fields,
        )
        assert set(cls.config_honoured) == set(_HONOURED_VALUES[cls.token]), cls.token


@pytest.mark.parametrize(
    ("token", "name"),
    [(token, name) for token, values in _HONOURED_VALUES.items() for name in values],
)
def test_every_honoured_property_is_accepted(token, name, monkeypatch):
    from cpipes_node.config import _is_set
    from cpipes_node.scope import declaration

    cls = declaration(TokenKind.PIPE if token == "merge_files" else TokenKind.TRANSFORMATION, token)
    doc = _document_with_block(token, {name: _HONOURED_VALUES[token][name]})
    config = contract.PipesConfig.model_validate(doc)
    assert check_scope(config).out_of_scope == []
    # Not vacuous: the property is set, and the gate examines it, because the
    # same document is refused by name once the declaration stops honouring it.
    monkeypatch.setattr(
        cls, "config_honoured", tuple(n for n in cls.config_honoured if n != name)
    )
    findings = check_scope(config).out_of_scope
    assert [f.where.rsplit(".", 2)[-2:] for f in findings] == [
        [cls.config_block_name(), name]
    ]
    assert _is_set(_HONOURED_VALUES[token][name])


def test_a_property_set_by_a_conditional_override_is_refused_by_name():
    # The override replaces the step's block after the gate has run, so a
    # property it sets would otherwise reach the operator unexamined.
    step = map_record_step()
    step["conditional_config"] = [
        {
            "when": _WHEN,
            "then": {
                "map_record_config": {
                    "retain_window": {"column": "a", "days_before_file_date": 30}
                }
            },
        }
    ]
    report = check_scope(contract.PipesConfig.model_validate(document([step])))
    assert [f.where.split(".apply[0].", 1)[1] for f in report.out_of_scope] == [
        "conditional_config[0].then.map_record_config.retain_window"
    ]
    with pytest.raises(OperatorOutOfScope, match="map_record_config.retain_window"):
        report.raise_if_out_of_scope()


def test_an_honoured_property_set_by_a_conditional_override_is_accepted():
    step = {
        "type": "partition_writer",
        "output_channel": {"name": "out", "type": "output", "channel_spec_name": "out"},
        "partition_writer_config": {"device_writer_type": "csv_writer"},
        "conditional_config": [
            {
                "when": _WHEN,
                "then": {
                    "partition_writer_config": {
                        "device_writer_type": "csv_writer",
                        "jets_partition_key": "parts",
                        "stream_data_out": True,
                    }
                },
            }
        ],
    }
    report = check_scope(contract.PipesConfig.model_validate(document([step])))
    assert report.out_of_scope == []
