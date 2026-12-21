"""`COUNT_ELEMENTS`, `COUNT_MATCHING_REGEX` and `LENGTH`, as the Go engine answers them.

The tables are `eval_operators_elements_test.go`'s (`TestOpCountElements`,
`TestOpCountMatchingRegex`), so a difference between the two engines is a
difference between two tables of the same cases. The rest is what the Python
node adds: when a pattern is refused, and by whom.
"""

from __future__ import annotations

import datetime as dt

import pytest

from cpipes_node import columns, expressions
from cpipes_node.columns import ColumnUnsupported
from cpipes_node.expressions import (
    ExpressionError,
    ExpressionUnsupported,
    evaluate_when,
)
from tests_expressions import Node, binary, select, value

COUNT_ELEMENTS = expressions.SUPPORTED_OPERATORS["COUNT_ELEMENTS"]
COUNT_MATCHING_REGEX = expressions.SUPPORTED_OPERATORS["COUNT_MATCHING_REGEX"]
LENGTH = expressions.SUPPORTED_OPERATORS["LENGTH"]


@pytest.mark.parametrize(
    ("lhs", "want"),
    [
        (None, 0),
        ("A1", 1),
        ("  ", 0),
        (12, 1),
        (["A1", "B2", "C3"], 3),
        (["A1", None, "", " ", "B2"], 2),
        ([], 0),
        (("A1", "", "B2"), 2),
        ([dt.date(2024, 11, 6), None], 1),
    ],
)
def test_count_elements_is_the_go_table(lhs, want):
    assert COUNT_ELEMENTS(lhs, None) == want


def test_blank_is_gos_trim_space_and_not_pythons():
    # `strings.TrimSpace` trims NBSP and the ideographic space, as `str.strip` does,
    # and does not trim U+001C to U+001F, which `str.strip` does.
    assert COUNT_ELEMENTS(["\u00a0", "\u3000", "\x1c", "\x1f "], None) == 2


@pytest.mark.parametrize(
    ("lhs", "rhs", "want"),
    [
        (None, "^[0-9]{3}$", 0),
        (["123"], None, None),
        ("123", "^[0-9]{3}$", 1),
        ("12A", "^[0-9]{3}$", 0),
        (["0123", "123", "12", None, "", "999"], "^0?[0-9]{3}$", 3),
        (["A123", "123"], "^[0-9]{3}$", 1),
        (["A123", "123"], "[0-9]{3}", 2),
        ([123, 45], "^[0-9]{3}$", 1),
        ([dt.datetime(2024, 11, 6)], "^2024-11-06$", 1),
    ],
)
def test_count_matching_regex_is_the_go_table(lhs, rhs, want):
    assert COUNT_MATCHING_REGEX(lhs, rhs) == want


def test_a_pattern_that_is_not_a_text_or_does_not_compile_is_an_error():
    with pytest.raises(ExpressionError, match="must be a regular expression"):
        COUNT_MATCHING_REGEX(["123"], 3)
    # RE2 has no lookahead, so Go refuses the pattern; so does this node.
    with pytest.raises(ExpressionError, match="while compiling regex") as exc:
        COUNT_MATCHING_REGEX(["ZZ1"], "^(?!ZZ).")
    assert not isinstance(exc.value, ExpressionUnsupported)


def test_each_call_reads_its_own_pattern():
    assert COUNT_MATCHING_REGEX(["123", "ABC"], "^[0-9]+$") == 1
    assert COUNT_MATCHING_REGEX(["123", "ABC", "DEF"], "^[A-Z]+$") == 2


def test_the_pattern_is_re2_and_not_pythons():
    # `$` is the end of the text, `\d` is ASCII, and `x{,3}` is literal text.
    assert COUNT_MATCHING_REGEX(["123\n", "\u0665\u0665\u0665"], "^\\d{3}$") == 0
    assert COUNT_MATCHING_REGEX(["x{,3}", "xx"], "^x{,3}$") == 1


@pytest.mark.parametrize(
    ("lhs", "want"),
    [
        (None, 0),
        ("", 0),
        ("A1", 2),
        ("é", 2),  # Go's len counts UTF-8 bytes
        (["A1", None, "", " "], 4),  # every element, as jetstore#2898 counts them
        ([], 0),
        (("a",), 1),
    ],
)
def test_length_is_a_texts_bytes_or_a_lists_elements(lhs, want):
    assert LENGTH(lhs, None) == want


@pytest.mark.parametrize("lhs", [12, 1.5, dt.date(2024, 1, 1), frozenset({"a"})])
def test_length_of_anything_else_is_refused(lhs):
    with pytest.raises(
        ExpressionError, match="opLength expecting string or array argument"
    ):
        LENGTH(lhs, None)


# --- in an expression -------------------------------------------------------

COLUMNS = {"codes": 0, "pattern": 1}


def _failing_codes(pattern: Node, default: Node | None = None) -> Node:
    """COUNT_MATCHING_REGEX(codes, pattern) < COUNT_ELEMENTS(codes)."""
    return binary(
        Node(
            lhs=select("codes"), op="COUNT_MATCHING_REGEX", rhs=pattern, default=default
        ),
        "<",
        Node(op="count_elements", arg=select("codes")),
    )


def test_the_operators_count_per_row_in_a_record_expression():
    # `TestElementOperatorsInAnExpression`'s rows, compared rather than subtracted:
    # this node's subset has no arithmetic.
    expr = columns.build_record_expression(
        _failing_codes(select("pattern")), COLUMNS, None
    )
    rows = [
        ([["A10", "B20", "ZZ9", "c3"], "^[A-Z][0-9]+$"], 1),
        (["A10", "^[A-Z][0-9]+$"], 0),
        ([None, "^[A-Z][0-9]+$"], 0),
        ([["123", "12"], "^[0-9]{3}$"], 1),
    ]
    for record, want in rows:
        assert expr.eval(record) == want


def test_a_pattern_go_refuses_lets_the_default_answer():
    expr = columns.build_record_expression(
        _failing_codes(select("pattern"), default=value("0")), COLUMNS, None
    )
    # count 0 (the default) < 2 elements
    assert expr.eval([["A1", "B2"], "^(?!ZZ)"]) == 1


def test_a_pattern_this_node_cannot_answer_is_not_answered_by_the_default():
    # Go would have counted, so a default standing in for that count would be a
    # different answer with nothing to say so.
    expr = columns.build_record_expression(
        _failing_codes(select("pattern"), default=value("0")), COLUMNS, None
    )
    with pytest.raises(ExpressionUnsupported, match="Unicode class"):
        expr.eval([["A1"], "^\\pL"])


def test_a_constant_pattern_this_node_cannot_answer_is_refused_while_building():
    with pytest.raises(ColumnUnsupported, match="Unicode class"):
        columns.build_record_expression(_failing_codes(value("'^\\pL'")), COLUMNS, None)
    with pytest.raises(ExpressionUnsupported, match="non-ASCII"):
        evaluate_when(
            binary(
                Node(
                    lhs=select("$CODES"),
                    op="COUNT_MATCHING_REGEX",
                    rhs=value("'(?i)é'"),
                ),
                ">",
                value("0"),
            ),
            {"$CODES": ["É"]},
        )


def test_a_constant_pattern_go_refuses_still_fails_per_row_as_in_go():
    # Building succeeds, as `BuildExprNodeEvaluator` does in Go; the row fails.
    expr = columns.build_record_expression(
        _failing_codes(value("'a**'")), COLUMNS, None
    )
    with pytest.raises(ExpressionError, match="invalid nested repetition"):
        expr.eval([["a"], None])


def test_a_guard_can_count():
    guard = binary(Node(op="COUNT_ELEMENTS", arg=select("$CODES")), ">", value("1"))
    assert evaluate_when(guard, {"$CODES": ["A1", "", "B2"]}) is True
    assert evaluate_when(guard, {"$CODES": ["A1", None]}) is False
