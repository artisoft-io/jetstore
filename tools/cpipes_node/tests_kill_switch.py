"""The kill switch: `cluster_config.kill_switch_min`, held to the Go node's rule.

What is asserted is what `newKillSwitch` and `ProcessFilesAndReportStatus` do:
the deadline is the invocation's start plus the setting, it applies on a Lambda
only, the reader checks it once per row, and the node that reaches it finishes
what it read, records its shard `interrupted` with `ErrKillSwitch`'s text and
the rows it read, and fails.

**Time is a counter the operator moves**, so a row costs what the test says it
costs and nothing depends on how fast the machine is.
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import pytest

from conftest import go_source, runtime_document, site_step
from cpipes_node import kill_switch
from cpipes_node.args import NodeArgs
from cpipes_node.config import FileConfigSource
from cpipes_node.node import coordinate
from cpipes_node.side_effects import (
    STATUS_COMPLETED,
    STATUS_INTERRUPTED,
    KillSwitch,
    status_for,
)
from cpipes_node.site import Registry

LOAD_FILES_GO = "jets/compute_pipes/actions_load_files.go"
LOAD_MAIN_INPUT_GO = "jets/compute_pipes/actions_load_main_input.go"
KILL_SWITCH_GO = "jets/compute_pipes/actions_kill_switch.go"
COORDINATE_GO = "jets/compute_pipes/actions_coordinate_cp.go"

#: Stands for the Lambda runtime's context: what matters is that there is one.
LAMBDA_CONTEXT = object()


@dataclass
class FakeClock:
    t: float = 0.0

    def __call__(self) -> float:
        return self.t


class Recording:
    """A connection that answers the config SELECT and the INSERT's RETURNING,
    and records every statement."""

    def __init__(self, document: dict | None = None) -> None:
        self.document = document
        self.calls: list[tuple[str, tuple[Any, ...]]] = []

    def cursor(self) -> Any:
        connection = self

        class _Cursor:
            def __enter__(self) -> Any:
                return self

            def __exit__(self, *exc: object) -> None:
                return None

            def execute(self, sql: str, params: tuple[Any, ...] = ()) -> None:
                connection.calls.append((sql, params))
                self.last = sql

            def fetchone(self) -> Any:
                if "cpipes_config_json" in self.last:
                    return (json.dumps(connection.document),)
                if "RETURNING key" in self.last:
                    return (7,)
                return None

        return _Cursor()

    def commit(self) -> None:
        pass

    def rollback(self) -> None:
        pass

    def updates(self) -> list[tuple[Any, ...]]:
        return [
            params
            for sql, params in self.calls
            if sql.startswith("UPDATE jetsapi.pipeline_execution_details SET (")
        ]


def _document(minutes: int | None, nbr_rows: int = 200) -> dict:
    doc = runtime_document([site_step("tick")])
    doc["pipes_config"][0]["input_channel"]["nbr_rows"] = nbr_rows
    if minutes is not None:
        doc["cluster_config"] = {"kill_switch_min": minutes}
    return doc


def _ticking(clock: FakeClock, seconds: float, applied: list, done: list):
    """A site operator for which each row costs `seconds` of `clock`."""

    class Tick:
        def apply(self, record: list) -> None:
            applied.append(record)
            clock.t += seconds

        def done(self) -> None:
            done.append(True)

        def finally_(self) -> None:
            pass

    return Registry().with_operators({"tick": lambda e, s: Tick()})


def _source(tmp_path: Path, doc: dict) -> FileConfigSource:
    path = tmp_path / "p.pc.json"
    path.write_text(json.dumps(doc))
    return FileConfigSource(path)


# --- held to the Go source --------------------------------------------------


def test_the_error_text_is_err_kill_switch_s():
    """The shard's `error_message`, and what the run's failure details carry."""
    source = go_source(LOAD_FILES_GO)
    match = re.search(r'ErrKillSwitch\s*=\s*errors\.New\("([^"]*)"\)', source)
    assert match is not None
    assert kill_switch.ERR_KILL_SWITCH == match.group(1)
    assert str(KillSwitch()) == match.group(1)


def test_the_go_rule_is_the_one_mirrored():
    """A Lambda's limit, from the invocation's start, checked before each row."""
    rule = go_source(KILL_SWITCH_GO)
    body = rule[rule.index("func newKillSwitch(") :]
    assert "lambdacontext.FromContext(ctx)" in body
    assert "nodeStart.Add(time.Duration(killSwitchMin) * time.Minute)" in body
    coordinate_source = go_source(COORDINATE_GO)
    start = coordinate_source.index("func (args *ComputePipesNodeArgs) CoordinateComputePipes(")
    assert "nodeStart := time.Now()" in coordinate_source[start : start + 400]
    # The generator arm: the check comes before the send.
    main_input = go_source(LOAD_MAIN_INPUT_GO)
    arm = main_input[main_input.index('if inputChannelConfig.Type == "generator"') :]
    assert arm.index("cpCtx.killSwitch.reached(") < arm.index("computePipesInputCh <-")


def test_the_deadline_is_off_without_a_lambda_or_a_setting():
    assert kill_switch.new_deadline(on_lambda=False, node_start=0, minutes=13) is kill_switch.OFF
    assert kill_switch.new_deadline(on_lambda=True, node_start=0, minutes=0) is kill_switch.OFF
    assert not kill_switch.OFF.reached()
    clock = FakeClock(100.0)
    deadline = kill_switch.new_deadline(
        on_lambda=True, node_start=100.0, minutes=2, clock=clock
    )
    clock.t = 219.9
    assert not deadline.reached()
    clock.t = 220.0
    assert deadline.reached()


# --- the reader -------------------------------------------------------------


def test_a_lambda_node_stops_reading_at_the_limit_and_records_interrupted(
    tmp_path: Path,
):
    """Ten seconds a row against a one-minute limit: six rows, then the stop.

    The check before the seventh row finds sixty seconds gone and the source
    stops; the pipes are finished as at the end of the input (`done` is called),
    the row records `interrupted`, `ErrKillSwitch`'s text and the six rows read,
    and the node raises so the invocation fails.
    """
    clock, applied, done = FakeClock(), [], []
    connection = Recording()
    with pytest.raises(KillSwitch) as raised:
        coordinate(
            NodeArgs(id=0, pe=1),
            _source(tmp_path, _document(minutes=1)),
            site_operators=_ticking(clock, 10, applied, done),
            connection=connection,
            lambda_context=LAMBDA_CONTEXT,
            clock=clock,
        )
    assert len(applied) == 6
    assert done == [True]
    assert raised.value.result.source_rows == 6
    assert status_for(raised.value) == STATUS_INTERRUPTED

    (update,) = connection.updates()
    # (cpipes_step_id, status, error_message, input_records_count, ...)
    assert update[1] == STATUS_INTERRUPTED
    assert update[2] == kill_switch.ERR_KILL_SWITCH
    assert update[3] == 6


def test_a_node_off_lambda_is_not_stopped(tmp_path: Path):
    """The local driver, as the ECS task in Go: the same document reads all of it."""
    clock, applied, done = FakeClock(), [], []
    connection = Recording()
    result = coordinate(
        NodeArgs(id=0, pe=1),
        _source(tmp_path, _document(minutes=1)),
        site_operators=_ticking(clock, 10, applied, done),
        connection=connection,
        clock=clock,
    )
    assert len(applied) == 200 and result.source_rows == 200
    (update,) = connection.updates()
    assert update[1] == STATUS_COMPLETED and update[2] == "" and update[3] == 200


def test_a_lambda_node_with_no_setting_is_not_stopped(tmp_path: Path):
    clock, applied, done = FakeClock(), [], []
    result = coordinate(
        NodeArgs(id=0, pe=1),
        _source(tmp_path, _document(minutes=None)),
        site_operators=_ticking(clock, 10, applied, done),
        lambda_context=LAMBDA_CONTEXT,
        clock=clock,
    )
    assert result.source_rows == 200


def test_each_invocation_of_one_process_measures_from_its_own_start(monkeypatch):
    """Two invocations of one `awslambda.Node`, the second an hour after the first.

    A deadline taken when the process started would stop the second on its
    first row; taken per invocation, each reads the same eight rows: a hundred
    seconds a row against thirteen minutes.
    """
    from cpipes_node.awslambda import Node
    from cpipes_node.settings import Settings

    clock, applied, done = FakeClock(), [], []
    monkeypatch.setattr(kill_switch, "now", clock)
    connection = Recording(_document(minutes=13, nbr_rows=10))
    node = Node(
        settings=Settings.from_env(
            {"JETS_BUCKET": "b", "JETS_REGION": "us-east-1", "JETS_DSN_SECRET": "s"}
        ),
        site_operators=_ticking(clock, 100, applied, done),
        connect=lambda s: connection,
    )

    with pytest.raises(KillSwitch):
        node.handler({"id": 0, "jp": "0000P", "pe": 9}, LAMBDA_CONTEXT)
    first = len(applied)

    clock.t = 3600.0
    with pytest.raises(KillSwitch):
        node.handler({"id": 0, "jp": "0000P", "pe": 9}, LAMBDA_CONTEXT)
    second = len(applied) - first

    assert first == second == 8
    assert [u[3] for u in connection.updates()] == [8, 8]
    assert [u[1] for u in connection.updates()] == [STATUS_INTERRUPTED] * 2


def test_the_handler_without_a_context_is_not_on_lambda(monkeypatch):
    """The handler's `context` is the Lambda condition, so a caller that passes
    none (the local driver's path, or a test) gets no kill switch."""
    from cpipes_node.awslambda import Node
    from cpipes_node.settings import Settings

    clock, applied, done = FakeClock(), [], []
    monkeypatch.setattr(kill_switch, "now", clock)
    node = Node(
        settings=Settings.from_env(
            {"JETS_BUCKET": "b", "JETS_REGION": "us-east-1", "JETS_DSN_SECRET": "s"}
        ),
        site_operators=_ticking(clock, 100, applied, done),
        connect=lambda s: Recording(_document(minutes=13, nbr_rows=10)),
    )
    node.handler({"id": 0, "jp": "0000P", "pe": 9})
    assert len(applied) == 10
