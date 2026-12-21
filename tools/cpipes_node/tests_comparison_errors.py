"""The six comparisons, against Go's `eval_operators.go`, answer and error alike.

Every row below was measured from Go's `opEqual`, `opNotEqual`, `opLT`, `opLE`,
`opGT` and `opGE` (Go 1.27.5) on 2026-12-20, over every ordered pair of seven
values: four texts, an int, a double and a bool. None was written by reading the
Go source. The texts of the errors are each operator's own, irregular as they
are (`an int` and `a int`; `opLT` alone leaves out the parse error for a text on
the left of an int), and `opGT` and `opGE` name the operator they call with the
sides swapped, as Go wraps the error.

**The answers are the corrected Go's**: `opLT` and `opLE` compared a double on
the left with a text on the right as `text < double`, so `1.5 < '2'` was false and
`'2' > 1.5` was false. The four pairs where that changes the answer are marked;
this node answers them as the corrected Go does, and so did before.
"""

from __future__ import annotations

import datetime as dt

import pytest

from cpipes_node import expressions
from cpipes_node.expressions import ExpressionError, ExpressionUnsupported

#: (operator, lhs, rhs, Go's error): every pair of these seven values that Go refuses.
GO_ERRORS = [
    ("==", True, True, "opEqual incompatible types: bool and bool, rejected"),
    ("==", True, 1.5, "opEqual incompatible types: bool and float64, rejected"),
    ("==", True, 2, "opEqual incompatible types: bool and int, rejected"),
    ("==", True, "1.5", "opEqual incompatible types: bool and string, rejected"),
    ("==", True, "2", "opEqual incompatible types: bool and string, rejected"),
    ("==", True, "abc", "opEqual incompatible types: bool and string, rejected"),
    ("==", True, "nan", "opEqual incompatible types: bool and string, rejected"),
    ("==", 1.5, True, "opEqual float64 and bool, rejected"),
    (
        "==",
        1.5,
        "abc",
        'opEqual double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("==", 2, True, "opEqual int and bool, rejected"),
    (
        "==",
        2,
        "abc",
        'opEqual int and string, string not an int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "==",
        2,
        "nan",
        'opEqual int and string, string not an int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    ("==", "1.5", True, "opEqual string and bool, rejected"),
    ("==", "2", True, "opEqual string and bool, rejected"),
    ("==", "abc", True, "opEqual string and bool, rejected"),
    (
        "==",
        "abc",
        1.5,
        'opEqual string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "==",
        "abc",
        2,
        'opEqual string and int, string not an int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("==", "nan", True, "opEqual string and bool, rejected"),
    (
        "==",
        "nan",
        2,
        'opEqual string and int, string not an int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    (
        "!=",
        True,
        True,
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and bool, rejected",
    ),
    (
        "!=",
        True,
        1.5,
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and float64, rejected",
    ),
    (
        "!=",
        True,
        2,
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and int, rejected",
    ),
    (
        "!=",
        True,
        "1.5",
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and string, rejected",
    ),
    (
        "!=",
        True,
        "2",
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and string, rejected",
    ),
    (
        "!=",
        True,
        "abc",
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and string, rejected",
    ),
    (
        "!=",
        True,
        "nan",
        "opNotEqual Eval using opEqual: opEqual incompatible types: bool and string, rejected",
    ),
    (
        "!=",
        1.5,
        True,
        "opNotEqual Eval using opEqual: opEqual float64 and bool, rejected",
    ),
    (
        "!=",
        1.5,
        "abc",
        'opNotEqual Eval using opEqual: opEqual double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("!=", 2, True, "opNotEqual Eval using opEqual: opEqual int and bool, rejected"),
    (
        "!=",
        2,
        "abc",
        'opNotEqual Eval using opEqual: opEqual int and string, string not an int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "!=",
        2,
        "nan",
        'opNotEqual Eval using opEqual: opEqual int and string, string not an int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    (
        "!=",
        "1.5",
        True,
        "opNotEqual Eval using opEqual: opEqual string and bool, rejected",
    ),
    (
        "!=",
        "2",
        True,
        "opNotEqual Eval using opEqual: opEqual string and bool, rejected",
    ),
    (
        "!=",
        "abc",
        True,
        "opNotEqual Eval using opEqual: opEqual string and bool, rejected",
    ),
    (
        "!=",
        "abc",
        1.5,
        'opNotEqual Eval using opEqual: opEqual string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "!=",
        "abc",
        2,
        'opNotEqual Eval using opEqual: opEqual string and int, string not an int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "!=",
        "nan",
        True,
        "opNotEqual Eval using opEqual: opEqual string and bool, rejected",
    ),
    (
        "!=",
        "nan",
        2,
        'opNotEqual Eval using opEqual: opEqual string and int, string not an int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    ("<", True, True, "opLT incompatible types, rejected"),
    ("<", True, 1.5, "opLT incompatible types, rejected"),
    ("<", True, 2, "opLT incompatible types, rejected"),
    ("<", True, "1.5", "opLT incompatible types, rejected"),
    ("<", True, "2", "opLT incompatible types, rejected"),
    ("<", True, "abc", "opLT incompatible types, rejected"),
    ("<", True, "nan", "opLT incompatible types, rejected"),
    ("<", 1.5, True, "opLT float64 and bool, rejected"),
    (
        "<",
        1.5,
        "abc",
        'opLT double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("<", 2, True, "opLT int and bool, rejected"),
    (
        "<",
        2,
        "abc",
        'opLT int and string, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "<",
        2,
        "nan",
        'opLT int and string, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    ("<", "1.5", True, "opLT string and bool, rejected"),
    ("<", "2", True, "opLT string and bool, rejected"),
    ("<", "abc", True, "opLT string and bool, rejected"),
    (
        "<",
        "abc",
        1.5,
        'opLT string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("<", "abc", 2, "opLT string and int, string not a int"),
    ("<", "nan", True, "opLT string and bool, rejected"),
    ("<", "nan", 2, "opLT string and int, string not a int"),
    ("<=", True, True, "opLE incompatible types, rejected"),
    ("<=", True, 1.5, "opLE incompatible types, rejected"),
    ("<=", True, 2, "opLE incompatible types, rejected"),
    ("<=", True, "1.5", "opLE incompatible types, rejected"),
    ("<=", True, "2", "opLE incompatible types, rejected"),
    ("<=", True, "abc", "opLE incompatible types, rejected"),
    ("<=", True, "nan", "opLE incompatible types, rejected"),
    ("<=", 1.5, True, "opLE float64 and bool, rejected"),
    (
        "<=",
        1.5,
        "abc",
        'opLE double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("<=", 2, True, "opLE int and bool, rejected"),
    (
        "<=",
        2,
        "abc",
        'opLE int and string, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "<=",
        2,
        "nan",
        'opLE int and string, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    ("<=", "1.5", True, "opLE string and bool, rejected"),
    ("<=", "2", True, "opLE string and bool, rejected"),
    ("<=", "abc", True, "opLE string and bool, rejected"),
    (
        "<=",
        "abc",
        1.5,
        'opLE string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        "<=",
        "abc",
        2,
        'opLE string and int, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    ("<=", "nan", True, "opLE string and bool, rejected"),
    (
        "<=",
        "nan",
        2,
        'opLE string and int, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    (">", True, True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (">", True, 1.5, "opGT Eval using opLT: opLT float64 and bool, rejected"),
    (">", True, 2, "opGT Eval using opLT: opLT int and bool, rejected"),
    (">", True, "1.5", "opGT Eval using opLT: opLT string and bool, rejected"),
    (">", True, "2", "opGT Eval using opLT: opLT string and bool, rejected"),
    (">", True, "abc", "opGT Eval using opLT: opLT string and bool, rejected"),
    (">", True, "nan", "opGT Eval using opLT: opLT string and bool, rejected"),
    (">", 1.5, True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (
        ">",
        1.5,
        "abc",
        'opGT Eval using opLT: opLT string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (">", 2, True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (">", 2, "abc", "opGT Eval using opLT: opLT string and int, string not a int"),
    (">", 2, "nan", "opGT Eval using opLT: opLT string and int, string not a int"),
    (">", "1.5", True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (">", "2", True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (">", "abc", True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (
        ">",
        "abc",
        1.5,
        'opGT Eval using opLT: opLT double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        ">",
        "abc",
        2,
        'opGT Eval using opLT: opLT int and string, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (">", "nan", True, "opGT Eval using opLT: opLT incompatible types, rejected"),
    (
        ">",
        "nan",
        2,
        'opGT Eval using opLT: opLT int and string, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    (">=", True, True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (">=", True, 1.5, "opGE Eval using opLE: opLE float64 and bool, rejected"),
    (">=", True, 2, "opGE Eval using opLE: opLE int and bool, rejected"),
    (">=", True, "1.5", "opGE Eval using opLE: opLE string and bool, rejected"),
    (">=", True, "2", "opGE Eval using opLE: opLE string and bool, rejected"),
    (">=", True, "abc", "opGE Eval using opLE: opLE string and bool, rejected"),
    (">=", True, "nan", "opGE Eval using opLE: opLE string and bool, rejected"),
    (">=", 1.5, True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (
        ">=",
        1.5,
        "abc",
        'opGE Eval using opLE: opLE string and double, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (">=", 2, True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (
        ">=",
        2,
        "abc",
        'opGE Eval using opLE: opLE string and int, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        ">=",
        2,
        "nan",
        'opGE Eval using opLE: opLE string and int, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
    (">=", "1.5", True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (">=", "2", True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (">=", "abc", True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (
        ">=",
        "abc",
        1.5,
        'opGE Eval using opLE: opLE double and string, string not a double: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (
        ">=",
        "abc",
        2,
        'opGE Eval using opLE: opLE int and string, string not a int: error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax',
    ),
    (">=", "nan", True, "opGE Eval using opLE: opLE incompatible types, rejected"),
    (
        ">=",
        "nan",
        2,
        'opGE Eval using opLE: opLE int and string, string not a int: error parsing nan as int value: strconv.Atoi: parsing "nan": invalid syntax, also error parsing as float: value is NaN or Inf',
    ),
]

#: (operator, lhs, rhs, the answer): every pair Go answers. Four are the corrected
#: answer and not the one measured, marked: Go's double-and-string arms of `opLT`
#: and `opLE` compared the text's number with the double the wrong way round.
GO_ANSWERS = [
    ("==", 1.5, 1.5, 1),
    ("==", 1.5, 2, 0),
    ("==", 1.5, "1.5", 1),
    ("==", 1.5, "2", 0),
    ("==", 1.5, "nan", 0),
    ("==", 2, 1.5, 0),
    ("==", 2, 2, 1),
    ("==", 2, "1.5", 0),
    ("==", 2, "2", 1),
    ("==", "1.5", 1.5, 1),
    ("==", "1.5", 2, 0),
    ("==", "1.5", "1.5", 1),
    ("==", "1.5", "2", 0),
    ("==", "1.5", "abc", 0),
    ("==", "1.5", "nan", 0),
    ("==", "2", 1.5, 0),
    ("==", "2", 2, 1),
    ("==", "2", "1.5", 0),
    ("==", "2", "2", 1),
    ("==", "2", "abc", 0),
    ("==", "2", "nan", 0),
    ("==", "abc", "1.5", 0),
    ("==", "abc", "2", 0),
    ("==", "abc", "abc", 1),
    ("==", "abc", "nan", 0),
    ("==", "nan", 1.5, 0),
    ("==", "nan", "1.5", 0),
    ("==", "nan", "2", 0),
    ("==", "nan", "abc", 0),
    ("==", "nan", "nan", 1),
    ("!=", 1.5, 1.5, 0),
    ("!=", 1.5, 2, 1),
    ("!=", 1.5, "1.5", 0),
    ("!=", 1.5, "2", 1),
    ("!=", 1.5, "nan", 1),
    ("!=", 2, 1.5, 1),
    ("!=", 2, 2, 0),
    ("!=", 2, "1.5", 1),
    ("!=", 2, "2", 0),
    ("!=", "1.5", 1.5, 0),
    ("!=", "1.5", 2, 1),
    ("!=", "1.5", "1.5", 0),
    ("!=", "1.5", "2", 1),
    ("!=", "1.5", "abc", 1),
    ("!=", "1.5", "nan", 1),
    ("!=", "2", 1.5, 1),
    ("!=", "2", 2, 0),
    ("!=", "2", "1.5", 1),
    ("!=", "2", "2", 0),
    ("!=", "2", "abc", 1),
    ("!=", "2", "nan", 1),
    ("!=", "abc", "1.5", 1),
    ("!=", "abc", "2", 1),
    ("!=", "abc", "abc", 0),
    ("!=", "abc", "nan", 1),
    ("!=", "nan", 1.5, 1),
    ("!=", "nan", "1.5", 1),
    ("!=", "nan", "2", 1),
    ("!=", "nan", "abc", 1),
    ("!=", "nan", "nan", 0),
    ("<", 1.5, 1.5, 0),
    ("<", 1.5, 2, 1),
    ("<", 1.5, "1.5", 0),
    ("<", 1.5, "2", 1),  # corrected; Go measured 0
    ("<", 1.5, "nan", 0),
    ("<", 2, 1.5, 0),
    ("<", 2, 2, 0),
    ("<", 2, "1.5", 0),
    ("<", 2, "2", 0),
    ("<", "1.5", 1.5, 0),
    ("<", "1.5", 2, 1),
    ("<", "1.5", "1.5", 0),
    ("<", "1.5", "2", 1),
    ("<", "1.5", "abc", 1),
    ("<", "1.5", "nan", 1),
    ("<", "2", 1.5, 0),
    ("<", "2", 2, 0),
    ("<", "2", "1.5", 0),
    ("<", "2", "2", 0),
    ("<", "2", "abc", 1),
    ("<", "2", "nan", 1),
    ("<", "abc", "1.5", 0),
    ("<", "abc", "2", 0),
    ("<", "abc", "abc", 0),
    ("<", "abc", "nan", 1),
    ("<", "nan", 1.5, 0),
    ("<", "nan", "1.5", 0),
    ("<", "nan", "2", 0),
    ("<", "nan", "abc", 0),
    ("<", "nan", "nan", 0),
    ("<=", 1.5, 1.5, 1),
    ("<=", 1.5, 2, 1),
    ("<=", 1.5, "1.5", 1),
    ("<=", 1.5, "2", 1),  # corrected; Go measured 0
    ("<=", 1.5, "nan", 0),
    ("<=", 2, 1.5, 0),
    ("<=", 2, 2, 1),
    ("<=", 2, "1.5", 0),
    ("<=", 2, "2", 1),
    ("<=", "1.5", 1.5, 1),
    ("<=", "1.5", 2, 1),
    ("<=", "1.5", "1.5", 1),
    ("<=", "1.5", "2", 1),
    ("<=", "1.5", "abc", 1),
    ("<=", "1.5", "nan", 1),
    ("<=", "2", 1.5, 0),
    ("<=", "2", 2, 1),
    ("<=", "2", "1.5", 0),
    ("<=", "2", "2", 1),
    ("<=", "2", "abc", 1),
    ("<=", "2", "nan", 1),
    ("<=", "abc", "1.5", 0),
    ("<=", "abc", "2", 0),
    ("<=", "abc", "abc", 1),
    ("<=", "abc", "nan", 1),
    ("<=", "nan", 1.5, 0),
    ("<=", "nan", "1.5", 0),
    ("<=", "nan", "2", 0),
    ("<=", "nan", "abc", 0),
    ("<=", "nan", "nan", 1),
    (">", 1.5, 1.5, 0),
    (">", 1.5, 2, 0),
    (">", 1.5, "1.5", 0),
    (">", 1.5, "2", 0),
    (">", 1.5, "nan", 0),
    (">", 2, 1.5, 1),
    (">", 2, 2, 0),
    (">", 2, "1.5", 1),
    (">", 2, "2", 0),
    (">", "1.5", 1.5, 0),
    (">", "1.5", 2, 0),
    (">", "1.5", "1.5", 0),
    (">", "1.5", "2", 0),
    (">", "1.5", "abc", 0),
    (">", "1.5", "nan", 0),
    (">", "2", 1.5, 1),  # corrected; Go measured 0
    (">", "2", 2, 0),
    (">", "2", "1.5", 1),
    (">", "2", "2", 0),
    (">", "2", "abc", 0),
    (">", "2", "nan", 0),
    (">", "abc", "1.5", 1),
    (">", "abc", "2", 1),
    (">", "abc", "abc", 0),
    (">", "abc", "nan", 0),
    (">", "nan", 1.5, 0),
    (">", "nan", "1.5", 1),
    (">", "nan", "2", 1),
    (">", "nan", "abc", 1),
    (">", "nan", "nan", 0),
    (">=", 1.5, 1.5, 1),
    (">=", 1.5, 2, 0),
    (">=", 1.5, "1.5", 1),
    (">=", 1.5, "2", 0),
    (">=", 1.5, "nan", 0),
    (">=", 2, 1.5, 1),
    (">=", 2, 2, 1),
    (">=", 2, "1.5", 1),
    (">=", 2, "2", 1),
    (">=", "1.5", 1.5, 1),
    (">=", "1.5", 2, 0),
    (">=", "1.5", "1.5", 1),
    (">=", "1.5", "2", 0),
    (">=", "1.5", "abc", 0),
    (">=", "1.5", "nan", 0),
    (">=", "2", 1.5, 1),  # corrected; Go measured 0
    (">=", "2", 2, 1),
    (">=", "2", "1.5", 1),
    (">=", "2", "2", 1),
    (">=", "2", "abc", 0),
    (">=", "2", "nan", 0),
    (">=", "abc", "1.5", 1),
    (">=", "abc", "2", 1),
    (">=", "abc", "abc", 1),
    (">=", "abc", "nan", 0),
    (">=", "nan", 1.5, 0),
    (">=", "nan", "1.5", 1),
    (">=", "nan", "2", 1),
    (">=", "nan", "abc", 1),
    (">=", "nan", "nan", 1),
]


@pytest.mark.parametrize(("op", "lhs", "rhs", "message"), GO_ERRORS)
def test_a_pair_go_refuses_is_refused_with_go_s_text(op, lhs, rhs, message):
    with pytest.raises(ExpressionError) as caught:
        expressions.SUPPORTED_OPERATORS[op](lhs, rhs)
    assert not isinstance(caught.value, ExpressionUnsupported)
    assert str(caught.value) == message


@pytest.mark.parametrize(("op", "lhs", "rhs", "answer"), GO_ANSWERS)
def test_a_pair_go_answers_is_answered_as_go_does(op, lhs, rhs, answer):
    assert expressions.SUPPORTED_OPERATORS[op](lhs, rhs) == answer


def test_every_ordered_pair_is_in_one_table():
    values = ["abc", "1.5", "2", "nan", 2, 1.5, True]
    pairs = {(op, repr(a), repr(b)) for op, a, b, _ in GO_ERRORS + GO_ANSWERS}
    assert len(pairs) == len(GO_ERRORS) + len(GO_ANSWERS) == 6 * len(values) ** 2


@pytest.mark.parametrize("op", ["<", "<=", ">", ">="])
def test_a_double_against_a_text_compares_the_double_on_its_own_side(op):
    """The arm Go had backwards, from both sides and both ways round."""
    holds = {
        "<": lambda a, b: a < b,
        "<=": lambda a, b: a <= b,
        ">": lambda a, b: a > b,
        ">=": lambda a, b: a >= b,
    }[op]
    for double, text in ((1.5, "2"), (2.5, "2"), (2.0, "2")):
        number = float(text)
        assert expressions.SUPPORTED_OPERATORS[op](double, text) == int(
            holds(double, number)
        )
        assert expressions.SUPPORTED_OPERATORS[op](text, double) == int(
            holds(number, double)
        )


@pytest.mark.parametrize("op", ["==", "!=", "<", "<=", ">", ">="])
def test_a_time_against_a_text_or_a_time_is_this_node_s_refusal(op):
    """Go reads the text with `rdf.ParseDate` and answers, or fails on a text
    that is not a date; this node has no `ParseDate`, so no `on_error` policy may
    stand in for Go's answer. A time against anything else is Go's rejection."""
    when = dt.datetime(2024, 1, 2, tzinfo=dt.UTC)
    for lhs, rhs in ((when, "2024-01-03"), (when, when), (when, "abc")):
        with pytest.raises(ExpressionUnsupported, match="does not compare times"):
            expressions.SUPPORTED_OPERATORS[op](lhs, rhs)
    with pytest.raises(ExpressionError) as caught:
        expressions.SUPPORTED_OPERATORS[op](when, 2)
    assert not isinstance(caught.value, ExpressionUnsupported)
