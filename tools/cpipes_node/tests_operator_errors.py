"""An operator's error on one record, and `map_record`'s `on_error` policy.

Go's `MapRecordTransformationPipe.Apply` applies its policy to every error a
column evaluator returns, and an expression operator's error is one: an invalid
pattern, `LENGTH` of a number, a text that is not a number. Each case below is
one of those, met while a record is evaluated, under each of the three values
of `on_error`. `filter` and `partition_writer` apply no policy in Go: an error
fails the step, and it does here.
"""

from __future__ import annotations

import pytest

from cpipes_node.columns import ColumnFailed
from cpipes_node.expressions import ExpressionError, ExpressionUnsupported
from cpipes_node.operators.transformations import Filter, MapRecord
from tests_transformations import Cfg, args_for, env


def select(name: str) -> Cfg:
    return Cfg(type="select", expr=name)


def value(expr: str) -> Cfg:
    return Cfg(type="value", expr=expr)


def eval_column(expr: Cfg) -> Cfg:
    return Cfg(type="eval", name="b", eval_expr=expr)


#: Each builds, and fails on the record `["x", "p"]`: column `a` holds `x`.
FAILING = {
    "an invalid pattern read from a column": eval_column(
        Cfg(lhs=select("a"), op="COUNT_MATCHING_REGEX", rhs=select("c"))
    ),
    "LENGTH of a number": eval_column(Cfg(op="LENGTH", arg=value("5"))),
    "a failed coercion in a comparison": eval_column(
        Cfg(lhs=select("a"), op="==", rhs=value("1"))
    ),
    "arithmetic on a text that is not a number": eval_column(
        Cfg(lhs=select("a"), op="*", rhs=value("2"))
    ),
    "a case_expr when clause": Cfg(
        type="case",
        case_expr=[
            Cfg(
                when=Cfg(lhs=select("a"), op=">", rhs=value("1")),
                then=[Cfg(type="value", name="b", expr="'y'")],
            )
        ],
    ),
}

#: Not a record error: a `where` that cannot be evaluated skips the row, and
#: `add` ignores a value it cannot add (`aggregateRejects`, Go since 2026-12-20).
AN_AGGREGATE_WHERE = Cfg(
    type="count",
    name="b",
    expr="*",
    where=Cfg(lhs=select("a"), op="<", rhs=value("1.5")),
)

RECORD = ["x", "p", "a("]


def build(spec: Cfg, on_error: str | None):
    config = Cfg(on_error=on_error) if on_error else None
    return MapRecord.build(
        env(),
        args_for(
            source_columns=("a", "b", "c"),
            output_columns=("a", "b", "c"),
            columns=(spec,),
            config=config,
        ),
    )


@pytest.mark.parametrize("case", sorted(FAILING))
def test_pass_through_keeps_the_record_and_counts_the_error(case: str):
    for on_error in (None, "pass_through"):
        pipe = build(FAILING[case], on_error)
        pipe.apply(list(RECORD))
        assert pipe.error_count == 1
        # The column keeps the value it had: the record is the input here.
        assert list(pipe.output.channel.records) == [RECORD]


@pytest.mark.parametrize("case", sorted(FAILING))
def test_drop_sends_nothing(case: str):
    pipe = build(FAILING[case], "drop")
    pipe.apply(list(RECORD))
    assert pipe.error_count == 1
    assert list(pipe.output.channel.records) == []


@pytest.mark.parametrize("case", sorted(FAILING))
def test_fail_stops_the_run(case: str):
    pipe = build(FAILING[case], "fail")
    with pytest.raises(ColumnFailed, match="while applying column transformation"):
        pipe.apply(list(RECORD))


def test_the_error_names_the_clause_as_go_s_does():
    pipe = build(FAILING["a case_expr when clause"], "fail")
    with pytest.raises(ColumnFailed, match="while evaluating case_expr when clause #0"):
        pipe.apply(list(RECORD))


@pytest.mark.parametrize("on_error", ["pass_through", "drop", "fail"])
def test_a_pattern_this_node_cannot_answer_stops_the_run_whatever_the_policy(
    on_error: str,
):
    # Go would have counted, so no policy may stand in for its answer.
    pipe = build(FAILING["an invalid pattern read from a column"], on_error)
    with pytest.raises(ExpressionUnsupported):
        pipe.apply(["x", "p", r"\p{L}"])
    assert pipe.error_count == 0


def test_filter_applies_no_policy_and_fails_as_go_s_does():
    when = Cfg(lhs=select("a"), op="==", rhs=value("1"))
    pipe = Filter.build(env(), args_for(config=Cfg(when=when)))
    with pytest.raises(ExpressionError):
        pipe.apply(["x", "p"])


@pytest.mark.parametrize("on_error", ["pass_through", "drop", "fail"])
def test_a_sum_adding_a_text_that_is_not_a_number_ignores_the_value(on_error: str):
    # `add` reads a text on the right as the int on the left; `x` is not one, so
    # the value is ignored and the sum held is kept: no record error, whatever
    # the policy (it was one until 2026-12-20).
    pipe = build(Cfg(type="sum", name="b", expr="a"), on_error)
    pipe.apply(["x", 3, "c"])
    assert pipe.error_count == 0
    assert list(pipe.output.channel.records) == [["x", 3, "c"]]


@pytest.mark.parametrize("on_error", ["pass_through", "drop", "fail"])
def test_an_aggregate_where_that_cannot_be_evaluated_skips_the_row(on_error: str):
    # `x < 1.5` cannot be evaluated: the row is not counted, and is no error.
    pipe = build(AN_AGGREGATE_WHERE, on_error)
    pipe.apply(list(RECORD))
    assert pipe.error_count == 0
    assert list(pipe.output.channel.records) == [RECORD]
