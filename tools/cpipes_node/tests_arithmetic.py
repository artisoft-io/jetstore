"""The four arithmetic operators, `+`, `-`, `*` and `/`, as Go evaluates them.

The first tables are Go's own (`TestOpADD`, `TestOpADD_Dates`, `TestOpSUB`,
`TestOpSUB_Dates`, `TestOpMUL`, `TestOpMUL_InvalidTypes` in
`eval_operators_test.go`), case for case, less the two that pass a Go `uint`,
which Python has no counterpart for. The rest are Go's answers where Python's
own reading differs: `strconv`'s parsing, int64 wrapping, `opDIV`'s NaN, and
`time.Time`'s saturation, each taken from `BuildEvalOperator` (Go 1.27) on
2026-12-20. On that day the four operators were also compared with Go's over
every pair of a pool of 83 values (nulls, bools, ints, floats, texts and
times) for each operator, 27,556 cases, with no difference: 320 were refused as
unsupported, as `_time_and_int` and `_add_days` say, and none answered
otherwise.
"""

from __future__ import annotations

import datetime as dt
import math

import pytest

from cpipes_node import columns, expressions
from cpipes_node.expressions import ExpressionError, ExpressionUnsupported

ADD = expressions.SUPPORTED_OPERATORS["+"]
SUB = expressions.SUPPORTED_OPERATORS["-"]
MUL = expressions.SUPPORTED_OPERATORS["*"]
DIV = expressions.SUPPORTED_OPERATORS["/"]
UTC = dt.UTC


def same(got: object, want: object) -> bool:
    """Equal and of the same Python type, so `3` is not `3.0`."""
    return type(got) is type(want) and got == want


# --- Go's own tables ---------------------------------------------------------


@pytest.mark.parametrize(
    "lhs, rhs, want",
    [
        (1, 2, 3),
        (1.5, 2, 3.5),
        ("1.5", 2, 3),  # the text read as the int side's type, truncated
        (2, "1.5", 3),
        ("1.5", 2.0, 3.5),
        (2.1, "1.5", 3.6),
        ("5", "2", "52"),  # two texts concatenate
        ("hello", " world", "hello world"),
    ],
)
def test_add_answers_go_s_table(lhs: object, rhs: object, want: object):
    assert same(ADD(lhs, rhs), want)


def test_add_moves_a_date_by_days_as_go_s_table_does():
    tm = dt.datetime(2020, 1, 1, tzinfo=UTC)
    want = dt.datetime(2020, 1, 31, tzinfo=UTC)
    assert ADD(30, tm) == want
    assert ADD("30", tm) == want
    assert ADD(tm, "30") == want
    # Go's table adds `tm + 30` with 30 an `int`. A Go literal is an `int64`,
    # which that arm refuses; this node has one integer type, so it refuses the
    # pair rather than answer for one of the two.
    with pytest.raises(ExpressionUnsupported, match="int64"):
        ADD(tm, 30)


@pytest.mark.parametrize(
    "lhs, rhs, want",
    [
        (5, 2, 3),
        (5.5, 2, 3.5),
        ("5.5", 2, 3),
        (5, "2.5", 3),
        ("2.5", 5, -3),
        (5.0, "2.5", 2.5),
    ],
)
def test_sub_answers_go_s_table(lhs: object, rhs: object, want: object):
    assert same(SUB(lhs, rhs), want)


def test_sub_moves_a_date_back_by_days_as_go_s_table_does():
    tm = dt.datetime(2020, 1, 31, tzinfo=UTC)
    want = dt.datetime(2020, 1, 1, tzinfo=UTC)
    assert SUB(tm, "30") == want
    assert SUB("30", tm) == want
    assert SUB(30, tm) == want
    with pytest.raises(ExpressionUnsupported):
        SUB(tm, 30)


@pytest.mark.parametrize(
    "lhs, rhs, want",
    [
        (5, 2, 10),
        (5.5, 2, 11.0),
        ("5.5", 2, 10),
        ("5.5", 2.0, 11.0),
        (5.0, "2.5", 12.5),
        (5, "2", 10),
    ],
)
def test_mul_answers_go_s_table(lhs: object, rhs: object, want: object):
    assert same(MUL(lhs, rhs), want)


@pytest.mark.parametrize(
    "lhs, rhs", [("abc", 2), (5, "abc"), (5.0, "abc"), ("5.0", "1.0")]
)
def test_mul_refuses_go_s_invalid_types(lhs: object, rhs: object):
    with pytest.raises(ExpressionError) as exc:
        MUL(lhs, rhs)
    assert not isinstance(exc.value, ExpressionUnsupported)


# --- the pairs Go does not list ---------------------------------------------


@pytest.mark.parametrize(
    "op, lhs, rhs, message",
    [
        (SUB, "5", "2", "opSUB incompatible types: 'string' and 'string'"),
        (MUL, "5", "2", "opMUL incompatible types: 'string' and 'string'"),
        (ADD, True, 1, "opADD incompatible types: 'bool' and 'int'"),
        (ADD, 1.0, dt.date(2020, 1, 1), "'float64' and 'time.Time'"),
        (ADD, dt.date(2020, 1, 1), dt.date(2020, 1, 1), "'time.Time' and 'time.Time'"),
        (MUL, dt.date(2020, 1, 1), 1, "'time.Time' and 'int'"),
        (DIV, True, 1, "invalid data: not a double: true"),
        (DIV, dt.date(2020, 1, 1), 1, "not a double"),
        (DIV, "abc", 1, 'parsing "abc": invalid syntax'),
    ],
)
def test_a_pair_go_does_not_list_is_an_error(op, lhs, rhs, message: str):
    with pytest.raises(ExpressionError, match=message) as exc:
        op(lhs, rhs)
    assert not isinstance(exc.value, ExpressionUnsupported)


@pytest.mark.parametrize("op", [ADD, SUB, MUL, DIV])
@pytest.mark.parametrize("lhs, rhs", [(None, 1), (1, None), (None, None), (None, "x")])
def test_a_null_on_either_side_is_null(op, lhs: object, rhs: object):
    assert op(lhs, rhs) is None


# --- division ---------------------------------------------------------------


def test_division_is_always_a_float():
    assert same(DIV(5, 2), 2.5)
    assert same(DIV("5", "2"), 2.5)
    assert same(DIV(6, 3), 2.0)


@pytest.mark.parametrize("divisor", [0, 0.0, -0.0, 1e-11, "0", "-1e-11"])
def test_a_divisor_within_1e_10_of_zero_gives_nan(divisor: object):
    assert math.isnan(DIV(5, divisor))


def test_a_divisor_of_exactly_1e_10_divides():
    assert DIV(5, -1e-10) == -5e10


# --- Go's parsing, which is not Python's ------------------------------------


@pytest.mark.parametrize(
    "text, want",
    [
        ("1_000", 1000.0),  # an underscore between digits, as Go reads it
        ("0x_1p0", 1.0),
        ("0x1.8p1", 3.0),
        ("1.", 1.0),
        (".5", 0.5),
        ("+Inf", math.inf),
        ("1e-400", 0.0),  # an underflow is zero and no error
        ("1e5_0", 1e50),
    ],
)
def test_a_text_read_as_a_float_is_read_as_go_parses_it(text: str, want: float):
    assert ADD(0.0, text) == want


@pytest.mark.parametrize(
    "text", [" 1", "1 ", "1__0", "-nan", "+nan", "0x1", "1e400", "١", "", "0b101"]
)
def test_a_text_go_does_not_parse_as_a_float_is_an_error(text: str):
    # Python's `float` takes the first seven; Go takes none of them.
    with pytest.raises(ExpressionError, match="not a float64"):
        ADD(0.0, text)


@pytest.mark.parametrize(
    "text, want",
    [
        ("+5", 5),
        ("00012", 12),
        ("1.9", 1),
        ("-1.9", -1),
        (".5", 0),
        ("1_000", 1000),  # not Atoi's, but ParseFloat's, then truncated
        ("9223372036854775808", -(2**63)),  # past int64: as amd64 converts it
        ("1e19", -(2**63)),
    ],
)
def test_a_text_read_as_an_int_is_read_as_string2int_reads_it(text: str, want: int):
    assert same(ADD(0, text), want)


@pytest.mark.parametrize("text", [" 1", "1__0", "inf", "nan", "abc"])
def test_a_text_string2int_refuses_is_an_error(text: str):
    with pytest.raises(ExpressionError, match="not an int"):
        ADD(0, text)


# --- integers and times as Go holds them ------------------------------------


def test_an_int_wraps_at_64_bits():
    assert ADD(2**63 - 1, 1) == -(2**63)
    assert MUL(2**63 - 1, 3) == 2**63 - 3
    assert SUB(-(2**63), 1) == 2**63 - 1


def test_two_times_give_the_days_between_them_truncated():
    later = dt.datetime(2020, 3, 1, 12, tzinfo=UTC)
    earlier = dt.datetime(2020, 1, 1, tzinfo=UTC)
    assert same(SUB(later, earlier), 60)
    assert same(SUB(earlier, later), -60)
    # A date is its midnight, and a naive time is UTC, as a Go time parsed
    # without a zone is.
    assert SUB(dt.date(2020, 3, 1), dt.datetime(2020, 1, 1)) == 60


def test_the_days_between_saturate_as_go_s_duration_does():
    # `Sub` answers the largest Duration, about 292 years, past it.
    assert SUB(dt.date(2500, 1, 1), dt.date(1900, 1, 1)) == 106751


def test_a_date_stays_a_date():
    assert same(ADD(1, dt.date(2020, 2, 28)), dt.date(2020, 2, 29))


def test_an_aware_time_moves_by_exact_days_and_keeps_its_zone():
    zone = dt.timezone(dt.timedelta(hours=-5))
    moved = ADD(1, dt.datetime(2020, 1, 1, 23, tzinfo=zone))
    assert moved == dt.datetime(2020, 1, 2, 23, tzinfo=zone)
    assert moved.tzinfo is zone


def test_more_days_than_a_duration_holds_is_unsupported():
    # Go wraps the duration and answers a time three centuries off.
    assert ADD(106751, dt.date(2000, 1, 1)) == dt.date(2292, 4, 10)
    with pytest.raises(ExpressionUnsupported, match="wraps"):
        ADD(106752, dt.date(2000, 1, 1))


# --- in an expression -------------------------------------------------------


class Spec:
    """A stand-in for a validated `ExpressionNode`; see `tests_columns.Spec`."""

    def __init__(self, **fields: object) -> None:
        self.__dict__.update(fields)

    def __getattr__(self, name: str) -> None:
        return None


def test_an_eval_column_computes_over_the_record():
    expr = columns.build_record_expression(
        Spec(
            lhs=Spec(
                lhs=Spec(type="select", expr="a"),
                op="*",
                rhs=Spec(type="value", expr="2"),
            ),
            op="/",
            rhs=Spec(type="select", expr="b"),
        ),
        {"a": 0, "b": 1},
        None,
    )
    assert expr.eval(["3", "4"]) == 1.5


def test_a_when_guard_can_compute():
    spec = Spec(
        lhs=Spec(
            lhs=Spec(type="select", expr="$N"), op="+", rhs=Spec(type="value", expr="1")
        ),
        op="==",
        rhs=Spec(type="value", expr="3"),
    )
    assert expressions.evaluate_when(spec, {"$N": 2}) is True
    assert expressions.evaluate_when(spec, {"$N": 3}) is False


def test_an_arithmetic_error_answers_the_node_s_default():
    spec = Spec(
        lhs=Spec(type="value", expr="'abc'"),
        op="*",
        rhs=Spec(type="value", expr="2"),
        default=Spec(type="value", expr="-1"),
    )
    assert expressions.build(spec, {}).eval({}) == -1
