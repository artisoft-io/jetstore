"""Environment substitution and the `when` expression, in the subset a guard needs.

Three Go files are mirrored here and only as far as a **guard** reaches:
`utils/conversions.go`'s substitution and int parsing, `eval_expression.go`'s
`BuildExprNodeEvaluator`, and `eval_operators.go`'s operator table. Nothing here
evaluates a *column*: that is `TransformationColumnSpec`'s vocabulary and it is
reached through `OperatorEnv.column_evaluator`.

**The subset is declared and everything outside it is refused by name, at build
time** — which is `scope.py`'s rule one level down, and for scope.py's reason. A
`when` this node could not evaluate and quietly treated as true would apply a
step an author asked it not to; treated as false it would skip one they asked
for. Both are silent, and the second is the scope rule's own failure mode. So
`SUPPORTED_OPERATORS` and `SUPPORTED_LEAF_TYPES` are the declaration, an
unsupported token raises `ExpressionUnsupported` naming the token and the task
that owes it, and the refusal happens while the graph is being built, before a
single record moves.

**What is in the subset is what makes a boolean**: the comparisons, the three
boolean operators, `IS` / `IS NOT`, and `IN` / `IN_NO_CASE` over a static list.
**And three that count**, compared to make one: `LENGTH`, and the element
operators `COUNT_ELEMENTS` and `COUNT_MATCHING_REGEX`
(`eval_operators_elements.go`), whose regular expression is Go's RE2, read by
`re2.py` rather than by Python's `re`. **And the four arithmetic operators**,
`+`, `-`, `*` and `/`, since 2026-12-20, because a column's `eval` needs them
and the table is shared. What is out is `ABS`, the other string and date
operators, `function` and `expr_proxy` — every one of them a thing a `when` can
contain and none of them a thing a `when` needs, so each is owed by the task
that owns the column vocabulary rather than guessed at here.

**Two places Go's answer depends on map iteration order, and both are mirrored
deterministically.** `ReplaceEnvVars` and `parseValue` both loop
`for k, v := range env`, so where two env keys appear in one string the result is
whichever the runtime yielded first. `node.environment` already refuses an env in
which one key is a prefix of another, which removes the first case; the second
survives in `parseValue`'s non-string short-circuit and is recorded as a finding
rather than reproduced, because a dict is ordered and there is no way to be
*unordered* on purpose.
"""

from __future__ import annotations

import datetime as _dt
import math
import re
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any, Protocol

from . import re2
from .errors import NodeError
from .writers import encode_rdf_type_to_txt

#: The maximum number of substitution passes `ReplaceEnvVars` makes. Copied
#: rather than chosen: a value carrying `$A` whose value carries `$B` resolves
#: to a depth the two engines must agree on.
MAX_SUBSTITUTION_PASSES = 5

#: `parseValue`'s default when the spec names none. `eval_expression.go` sets it
#: for `max_env_var_substitution <= 0`.
DEFAULT_VALUE_SUBSTITUTIONS = 3


class ExpressionError(NodeError):
    """The expression could not be built or could not be evaluated."""


class ExpressionUnsupported(ExpressionError):
    """The expression names something this node's `when` subset does not cover.

    A distinct type for `scope.py`'s reason: who repairs it differs. An
    unsupported operator sends the reader to the task that owes the column
    vocabulary; a malformed expression sends them to the authored document.
    """


def substitute(value: str, env: Mapping[str, Any] | None) -> str:
    """`utils.ReplaceEnvVars`: textual substitution, up to five passes.

    Textual and not templated, which is why `node.environment` refuses an env
    where one key is a prefix of another: `$FILE_KEY_PATH` would take
    `$FILE_KEY`'s value and keep a dangling `_PATH`.

    The pass count and the `'$' in value` guard are the Go loop's, so a value
    referring to a value that refers to a value resolves to the same depth in
    both engines.
    """
    if not env:
        return value
    passes = 0
    while "$" in value and passes < MAX_SUBSTITUTION_PASSES:
        passes += 1
        for key, replacement in env.items():
            value = value.replace(key, _as_text(replacement))
    return value


def _as_text(value: Any) -> str:
    """`ReplaceEnvVars`' switch on the env value's type.

    Go formats an int with `strconv.Itoa` and everything else with `%v`; the
    cases that differ from Python's `str` are the ones worth naming. `True`
    formats as `true` in Go and `True` in Python, so a bool env value
    substituted into a string is a divergence — and it is not reachable from
    anything this node sets, because the node sets an int and a string.
    """
    if isinstance(value, bool):
        return "true" if value else "false"
    if value is None:
        return "<nil>"
    return str(value)


def to_int_with_env(value: Any, env: Mapping[str, Any] | None) -> int:
    """`utils.ToIntWithEnv`: **substitute, then parse, with no arithmetic**.

    This is the whole of how `nbr_rows` and `nbr_nodes` are resolved, and the
    measured constraint it puts on the corpus is this: there is no
    expression a document can carry that divides a household count by a node
    count, so `nbr_rows` is computed where the env is assembled and every node
    is told the same number.
    """
    if isinstance(value, str):
        return go_string_to_int(substitute(value, env))
    if isinstance(value, bool):
        # Go's ToInt has no bool case and returns `unsupported type: bool`.
        raise ExpressionError(f"unsupported type: {type(value).__name__}")
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        return int(value)
    raise ExpressionError(f"unsupported type: {type(value).__name__}")


def to_bool(value: Any) -> bool:
    """`compute_pipes.ToBool`, which is how a `when`'s result becomes a decision.

    Every operator below answers `1` or `0` rather than a bool, which is Go's
    shape and is kept: the conversion from a number to a decision is one
    function in both engines, so a `when` yielding `2` or `"TRUE"` or `-1`
    decides the same way on either.
    """
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        if value.upper() == "TRUE":
            return True
        # `utils.String2Double`, whose error Go drops: a text that is not a
        # number, `' 1'` or `1e400` among them, is 0 and so false.
        try:
            return go_parse_float(value) > 0
        except ExpressionError:
            return False
    if isinstance(value, (int, float)):
        return value > 0
    return False


def parse_value(expr: str, max_substitutions: int = 0) -> Any:
    """`ExprBuilderContext.parseValue` — no env; see `parse_value_with_env`."""
    return parse_value_with_env(expr, None, max_substitutions)


def parse_value_with_env(
    expr: str, env: Mapping[str, Any] | None, max_substitutions: int = 0
) -> Any:
    """`ExprBuilderContext.parseValue`: a literal's type is read off its spelling.

    The order of the cases is the Go function's and is load-bearing: `'12'` is
    the string twelve because the quote case comes before the number cases, and
    a value containing `$` is substituted before anything tries to parse it.

    `max_substitutions == 1` is the documented special case — the whole string
    is one env key and its value is taken **without being stringified**, which
    is the only way an expression carries a non-string env value.
    """
    if max_substitutions <= 0:
        max_substitutions = DEFAULT_VALUE_SUBSTITUTIONS
    if expr in ("NULL", "null"):
        return None
    if expr in ("NaN", "NAN"):
        return math.nan
    if expr.startswith("'") and expr.endswith("'"):
        # TrimPrefix then TrimSuffix, which is Go's and is not the same as
        # `expr[1:-1]` for a one-character `'`.
        return expr.removeprefix("'").removesuffix("'")
    if "$" in expr:
        if env is None:
            raise ExpressionError(
                f"error: env var {expr} not found in context for value {expr}"
            )
        if max_substitutions == 1:
            if expr in env:
                return env[expr]
            raise ExpressionError(
                f"error: env var {expr} not found in context for value {expr}"
            )
        text = expr
        passes = 0
        while "$" in text and passes < max_substitutions:
            passes += 1
            for key, value in env.items():
                if isinstance(value, str):
                    text = text.replace(key, value)
                elif key in text:
                    # Go's `goto Substitution_Done`: a non-string env value ends
                    # the substitution and *becomes* the value, so `$SHARD_ID`
                    # reaches an expression as the int the node set rather than
                    # as its decimal text.
                    #
                    # **Go's answer here depends on map iteration order** when a
                    # value names two env keys and one of them is not a string:
                    # whichever key the runtime yields first decides whether the
                    # result is a substituted string or that key's value. This
                    # loop is over an ordered dict, so the Python node is
                    # deterministic and the Go node is not. Recorded rather than
                    # reproduced -- there is no way to be unordered on purpose.
                    return value
        return text
    if "." in expr:
        try:
            return go_parse_float(expr)
        except ExpressionError as exc:
            raise ExpressionError(f"error: expecting a double: {expr}") from exc
    try:
        return go_parse_int(expr, "ParseInt")
    except ExpressionError as exc:
        raise ExpressionError(f"error: expecting an int: {expr}") from exc


# --- the operators ----------------------------------------------------------


def nearly_equal(a: float, b: float) -> bool:
    """`rdf.NearlyEqual`, transcribed rather than approximated."""
    if a == b:
        return True
    diff = abs(a - b)
    tiny = 5e-324  # math.SmallestNonzeroFloat64
    if a == 0.0 or b == 0.0 or diff < tiny:
        return diff < 1e-10 * tiny
    return diff / (abs(a) + abs(b)) < 1e-10


#: Go's operator type for each comparison, and the one it calls. `opNotEqual`
#: calls `opEqual` with the same sides; `opGT` and `opGE` call `opLT` and
#: `opLE` with the sides swapped, so `a > b` is answered, and fails, as `b < a`.
_COMPARISONS: dict[str, tuple[str, str | None]] = {
    "==": ("opEqual", None),
    "!=": ("opNotEqual", "opEqual"),
    "<": ("opLT", None),
    "<=": ("opLE", None),
    ">": ("opGT", "opLT"),
    ">=": ("opGE", "opLE"),
}


def _is_number(value: Any) -> bool:
    return isinstance(value, (int, float)) and not isinstance(value, bool)


def _number_kind(value: Any) -> str:
    """How Go's comparison errors name a number's type: `int` or `double`."""
    return "double" if isinstance(value, float) else "int"


def _coerce_pair(name: str, lhs: Any, rhs: Any) -> tuple[Any, Any]:
    """Go's comparison coercion, for the pairs a guard can produce, in the words
    of `name` (`opEqual`, `opLT` or `opLE`).

    Each operator switches on both sides and coerces a string to the other
    side's numeric type, failing when the string is not a number. That is
    mirrored for (str, number) in both directions and for the numeric pairs,
    and every pair Go rejects raises Go's own text. **A pair Go answers and this
    node does not** (a time against a text or a time) raises
    `ExpressionUnsupported`, so no `on_error` policy stands in for Go's answer.
    """
    if isinstance(lhs, str) and isinstance(rhs, str):
        return lhs, rhs
    if _is_number(lhs) and _is_number(rhs):
        return lhs, rhs
    if isinstance(lhs, str):
        if _is_number(rhs):
            return _as_number(name, lhs, rhs, f"string and {_number_kind(rhs)}"), rhs
        if _is_time(rhs) and name != "opEqual":
            raise _time_comparison(name)
        raise ExpressionError(f"{name} string and {_go_type(rhs)}, rejected")
    if _is_number(lhs):
        if isinstance(rhs, str):
            return lhs, _as_number(name, rhs, lhs, f"{_number_kind(lhs)} and string")
        raise ExpressionError(f"{name} {_go_type(lhs)} and {_go_type(rhs)}, rejected")
    if _is_time(lhs):
        if isinstance(rhs, str) or _is_time(rhs):
            raise _time_comparison(name)
        if name == "opEqual":
            raise ExpressionError(f"opEqual datetime and {_go_type(rhs)}, rejected")
    if name == "opEqual":
        raise ExpressionError(
            f"opEqual incompatible types: {_go_type(lhs)} and {_go_type(rhs)}, rejected"
        )
    raise ExpressionError(f"{name} incompatible types, rejected")


def _as_number(name: str, text: str, like: Any, pair: str) -> Any:
    """The string side of a comparison, read as Go reads it: `strconv.ParseFloat`
    against a double, `utils.String2Int` against an int, and Go's error.

    The words are each operator's own and are copied, irregular as they are:
    `opEqual` says `an int`, `opLT` and `opLE` say `a int`, and `opLT` alone
    leaves out the parse error for a text on the left of an int.
    """
    if isinstance(like, float):
        try:
            return go_parse_float(text)
        except ExpressionError as exc:
            raise ExpressionError(f"{name} {pair}, string not a double: {exc}") from exc
    try:
        return go_string_to_int(text)
    except ExpressionError as exc:
        if name == "opEqual":
            raise ExpressionError(f"{name} {pair}, string not an int: {exc}") from exc
        if name == "opLT" and pair == "string and int":
            raise ExpressionError(f"{name} {pair}, string not a int") from exc
        raise ExpressionError(f"{name} {pair}, string not a int: {exc}") from exc


def _time_comparison(name: str) -> ExpressionUnsupported:
    return ExpressionUnsupported(
        f"{name} of a time and a text or a time: Go reads the text with "
        "rdf.ParseDate and answers; this node does not compare times"
    )


#: `_compare`'s answer for a NaN on either side: no ordering holds, as Go's
#: `<` and `<=` answer false for a NaN, and it is not 0, so `==` is false too.
_UNORDERED = 2


def _compare(name: str, lhs: Any, rhs: Any) -> int:
    """-1, 0 or 1 for `lhs` against `rhs`, after `name`'s coercion, or
    `_UNORDERED` for a NaN.

    Float equality is `NearlyEqual`'s, which is false for a NaN. A NaN on either
    side holds no ordering: `opLT` and `opLE` compare with Go's `<` and `<=`.
    **A double against a text compares the double on the left with the text's
    number on the right**, whichever side the text is on, which is what Go's
    `opLT` and `opLE` do since their double-and-string arms were corrected (they
    compared the two the other way round).
    """
    left, right = _coerce_pair(name, lhs, rhs)
    if isinstance(left, float) or isinstance(right, float):
        if math.isnan(left) or math.isnan(right):
            return _UNORDERED
        if nearly_equal(float(left), float(right)):
            return 0
    if left == right:
        return 0
    return -1 if left < right else 1


def _comparison(op: str, want: tuple[int, ...]):  # type: ignore[no-untyped-def]
    """The operator `op`, as Go builds it: its own switch, or the one it calls.

    `want` is the answers of `_compare` that make it true, for the operator
    that does the comparing and with the sides that operator is given: `>` is
    `opLT` of the swapped sides, so it holds on -1. An error from the operator
    called is wrapped as Go wraps it (`opGT Eval using opLT: ...`).
    """
    name, via = _COMPARISONS[op]
    swapped = op in (">", ">=")

    def evaluate(lhs: Any, rhs: Any) -> int:
        # Every comparison answers 0 when either side is nil, so `NULL == NULL`
        # is false. Transcribed deliberately: it is surprising, it is what the
        # engine does, and `IS` is the operator that answers the nil question.
        if lhs is None or rhs is None:
            return 0
        sides = (rhs, lhs) if swapped else (lhs, rhs)
        if via is None:
            return 1 if _compare(name, *sides) in want else 0
        try:
            answer = _compare(via, *sides)
        except ExpressionUnsupported:
            raise
        except ExpressionError as exc:
            raise ExpressionError(f"{name} Eval using {via}: {exc}") from exc
        return 1 if answer in want else 0

    return evaluate


_op_equal = _comparison("==", (0,))
_op_not_equal = _comparison("!=", (-1, 1, _UNORDERED))


def _op_and(lhs: Any, rhs: Any) -> int:
    if lhs is None or rhs is None:
        return 0
    return 1 if to_bool(lhs) and to_bool(rhs) else 0


def _op_or(lhs: Any, rhs: Any) -> int:
    if lhs is None or rhs is None:
        return 0
    return 1 if to_bool(lhs) or to_bool(rhs) else 0


def _op_not(lhs: Any, _rhs: Any) -> int:
    if lhs is None:
        return 0
    return 0 if to_bool(lhs) else 1


def _is(is_not: int):  # type: ignore[no-untyped-def]
    def op(lhs: Any, rhs: Any) -> int:
        if lhs is None and rhs is None:
            return 1 - is_not
        if (
            isinstance(lhs, float)
            and isinstance(rhs, float)
            and math.isnan(lhs)
            and math.isnan(rhs)
        ):
            return 1 - is_not
        return is_not

    return op


def _in(no_case: bool):  # type: ignore[no-untyped-def]
    def op(lhs: Any, rhs: Any) -> int:
        if not isinstance(rhs, frozenset):
            raise ExpressionError(
                "error: operator IN / IN_NO_CASE is expecting static_list as rhs argument"
            )
        if no_case and isinstance(lhs, str):
            lhs = lhs.upper()
        # **A known divergence, and its direction is recorded** (see the report):
        # Go's static list is a `map[any]bool` keyed on the *dynamic type*, and
        # `parseValue` yields an `int64` where the node's env yields an `int`, so
        # `$SHARD_ID IN (0,1,2)` matches nothing in the Go engine and matches
        # here. Python has no int64, so mirroring would mean tagging every
        # parsed literal with a Go type -- encoding a defect in a second engine
        # to reproduce it. Nothing this phase authors uses IN over numbers.
        return 1 if lhs in rhs else 0

    return op


# --- the counting operators -------------------------------------------------

#: `strings.TrimSpace`'s set, `unicode.IsSpace`, measured over every rune (Go
#: 1.27). Narrower than `str.isspace`, which also takes the four separators
#: U+001C to U+001F, so `str.strip()` would read a cell of them as blank.
_GO_SPACE = (
    "\t\n\v\f\r \x85\xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005"
    "\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
)


def _countable_elements(value: Any) -> list[Any]:
    """`countableElements`: the elements of a value that are present.

    A list or tuple is counted element by element and any other value is one
    element, so a column is counted the same whether it has one value or many.
    An element is present when it is not None and is not a text that is empty
    once trimmed, which is how a cast reads a blank cell. None has no element.
    """
    if value is None:
        return []
    values = value if isinstance(value, (list, tuple)) else (value,)
    return [
        e
        for e in values
        if e is not None and not (isinstance(e, str) and not e.strip(_GO_SPACE))
    ]


def _op_count_elements(lhs: Any, _rhs: Any) -> int:
    """`opCountElements`, unary: the number of elements of `lhs` present."""
    return len(_countable_elements(lhs))


def compile_pattern(pattern: str) -> re2.Program:
    """`GetCompiledRegex` through `re2.py`, with its errors made this module's.

    A pattern Go refuses is an `ExpressionError`, so the expression's default
    answers, as it does in Go. A pattern Go accepts and `re2.py` does not answer
    is an `ExpressionUnsupported`, which no default answers (`_Node.eval`):
    Go would have counted, and a default would be a different count.
    """
    try:
        return re2.compile_re2(pattern)
    except re2.PatternUnsupported as exc:
        raise ExpressionUnsupported(str(exc)) from exc
    except re2.PatternInvalid as exc:
        raise ExpressionError(f"while compiling regex '{pattern}': {exc}") from exc


def _op_count_matching_regex(lhs: Any, rhs: Any) -> int | None:
    """`opCountMatchingRegex`: the elements of `lhs` present and matching `rhs`.

    The pattern is read on every call, so it may come from a column. None for
    no pattern, since nothing was checked; an error for a pattern that is not a
    text. An element is matched as its text: a text as it is, any other value
    as a csv cell writes it (`encode_rdf_type_to_txt`). The match is a search.
    """
    if rhs is None:
        return None
    if not isinstance(rhs, str):
        raise ExpressionError(
            "error: count_matching_regex rhs argument must be a regular "
            f"expression as a string, got {type(rhs).__name__}"
        )
    compiled = compile_pattern(rhs)
    count = 0
    for element in _countable_elements(lhs):
        text = element if isinstance(element, str) else encode_rdf_type_to_txt(element)
        if compiled.search(text):
            count += 1
    return count


def _op_length(lhs: Any, _rhs: Any) -> int:
    """`opLength`, unary: a text's length, a list's element count, 0 for None.

    A text's length is Go's `len`, which counts UTF-8 bytes, so `'é'` is 2. A
    list's is every element, None and blank ones included: `COUNT_ELEMENTS` is
    the count of those present. Anything else is refused, as in Go
    (jetstore#2898).
    """
    if lhs is None:
        return 0
    if isinstance(lhs, str):
        return len(lhs.encode("utf-8", "surrogatepass"))
    if isinstance(lhs, (list, tuple)):
        return len(lhs)
    raise ExpressionError(
        "opLength expecting string or array argument, got "
        f"{type(lhs).__name__}, rejected"
    )


def check_constant_pattern(op: str, rhs: Any) -> None:
    """Refuse, while the graph is built, a constant pattern `re2.py` cannot answer.

    Only the refusal moves to build time. A constant pattern Go refuses is left
    to fail per record, where Go fails it, so its default still answers.
    """
    if op != "COUNT_MATCHING_REGEX" or not isinstance(rhs, _Value):
        return
    if not isinstance(rhs.value, str):
        return
    try:
        compile_pattern(rhs.value)
    except ExpressionUnsupported:
        raise
    except ExpressionError:
        return


# --- the arithmetic operators -----------------------------------------------
#
# `opADD`, `opSUB`, `opMUL` and `opDIV` (`eval_operators.go`), arm for arm. Each
# Go operator is a switch on the dynamic type of both sides, and a pair it does
# not list is an error naming both types, so the tables below list the pairs Go
# lists and nothing else: `'5' - '2'` is an error and `'5' + '2'` is `'52'`.
#
# Python's types stand for Go's as `_go_type` says: `str` is `string`, `float`
# is `float64`, `datetime.datetime` and `datetime.date` are `time.Time`, and
# `int` is Go's `int`. A Go literal is an `int64` (`parseValue` calls
# `ParseInt`), and the two Go integer types differ in one place only: a
# `time.Time` on the left takes an `int` on the right and refuses an `int64`,
# so `date + 30` is an error in Go and `30 + date` is a date. Python has one
# integer type, so that pair is refused as unsupported (`_time_and_int`) rather
# than answered one way for both.

_INT64_MIN = -(1 << 63)
_INT64_MAX = (1 << 63) - 1
_NS_PER_HOUR = 3600 * 10**9
_NS_PER_DAY = 24 * _NS_PER_HOUR

#: The most days a `time.Duration` holds: `time.Duration(days) * 24 * time.Hour`
#: wraps past it in Go, and that wrapped time is not one this node answers.
_MAX_DURATION_DAYS = _INT64_MAX // _NS_PER_DAY

#: `strconv.Atoi`, base 10: a sign and ASCII digits, no underscore.
_GO_ATOI = re.compile(r"[+-]?[0-9]+")
#: `strconv.ParseFloat`'s decimal and hexadecimal syntax. An underscore may
#: stand only between two digits, or after the `0x` prefix (`underscoreOK`).
_DEC = r"[0-9](?:_?[0-9])*"
_HEX = r"[0-9a-fA-F](?:_?[0-9a-fA-F])*"
_GO_DECIMAL_FLOAT = re.compile(
    rf"[+-]?(?:{_DEC}(?:\.(?:{_DEC})?)?|\.{_DEC})(?:[eE][+-]?{_DEC})?"
)
_GO_HEX_FLOAT = re.compile(
    rf"[+-]?0[xX]_?(?:{_HEX}(?:\.(?:{_HEX})?)?|\.{_HEX})[pP][+-]?{_DEC}"
)
#: The special values, case-insensitive. Go takes a sign on the infinities and
#: none on NaN, where Python's `float` takes `-nan`.
_GO_FLOAT_SPECIALS = frozenset(
    {"inf", "+inf", "-inf", "infinity", "+infinity", "-infinity", "nan"}
)


def _wrap_int64(value: int) -> int:
    """Go's 64-bit `int` on amd64: two's complement, wrapping on overflow."""
    return ((value - _INT64_MIN) % (1 << 64)) + _INT64_MIN


def _go_quote(text: str) -> str:
    """`strconv.Quote`, which is how a `strconv` error names its input.

    A printable rune is kept, as Go's `IsPrint` keeps it (letters, marks,
    numbers, punctuation, symbols and the ASCII space, which is what
    `str.isprintable` keeps); `"` and `\\` are escaped, and every other rune is
    written as Go writes it.
    """
    out = ['"']
    for ch in text:
        code = ord(ch)
        if ch in ('"', "\\"):
            out.append("\\" + ch)
        elif ch.isprintable():
            out.append(ch)
        elif ch in _GO_QUOTE_ESCAPES:
            out.append(_GO_QUOTE_ESCAPES[ch])
        elif code < 0x20 or code == 0x7F:
            out.append(f"\\x{code:02x}")
        elif code < 0x10000:
            out.append(f"\\u{code:04x}")
        else:
            out.append(f"\\U{code:08x}")
    out.append('"')
    return "".join(out)


_GO_QUOTE_ESCAPES = {
    "\a": "\\a",
    "\b": "\\b",
    "\f": "\\f",
    "\n": "\\n",
    "\r": "\\r",
    "\t": "\\t",
    "\v": "\\v",
}


def go_parse_float(text: str) -> float:
    """`strconv.ParseFloat(text, 64)`, refusing what Go refuses.

    Narrower than `float`, which takes surrounding spaces, Unicode digits and
    `-nan`, and answers infinity for `1e400` where Go answers `ErrRange`.
    """
    if text.lower() in _GO_FLOAT_SPECIALS:
        return float(text)
    try:
        if _GO_DECIMAL_FLOAT.fullmatch(text):
            value = float(text.replace("_", ""))
        elif _GO_HEX_FLOAT.fullmatch(text):
            value = float.fromhex(text.replace("_", ""))
        else:
            raise ExpressionError(
                f"strconv.ParseFloat: parsing {_go_quote(text)}: invalid syntax"
            )
    except OverflowError:
        value = math.inf
    if math.isinf(value):
        raise ExpressionError(
            f"strconv.ParseFloat: parsing {_go_quote(text)}: value out of range"
        )
    return value


def go_parse_int(text: str, func: str = "Atoi") -> int:
    """`strconv.Atoi`, or `strconv.ParseInt(text, 10, 64)`: one function on amd64.

    A sign and ASCII digits, in the int64 range. Narrower than `int`, which
    takes surrounding spaces, `_` between digits and Unicode digits. `func`
    names the Go function in the error, as Go's own error does.
    """
    if not _GO_ATOI.fullmatch(text):
        raise ExpressionError(
            f"strconv.{func}: parsing {_go_quote(text)}: invalid syntax"
        )
    value = int(text)
    if not _INT64_MIN <= value <= _INT64_MAX:
        raise ExpressionError(
            f"strconv.{func}: parsing {_go_quote(text)}: value out of range"
        )
    return value


def go_string_to_int(text: str) -> int:
    """`utils.String2Int` as Go parses: `Atoi`, then `ParseFloat` truncated.

    Every reading of a text as an int that Go makes through `String2Int` makes
    it through this one: `ToIntWithEnv`, a comparison with an int, and the
    arithmetic operators. A float outside the int64 range converts as amd64
    converts it, to the smallest int64. The error is Go's, both parses named.
    """
    try:
        return go_parse_int(text)
    except ExpressionError as exc:
        atoi_error = exc
    try:
        number = go_parse_float(text)
    except ExpressionError as exc:
        raise ExpressionError(
            f"error parsing {text} as int value: {atoi_error}, "
            f"also error parsing as float: {exc}"
        ) from exc
    if math.isnan(number) or math.isinf(number):
        raise ExpressionError(
            f"error parsing {text} as int value: {atoi_error}, "
            "also error parsing as float: value is NaN or Inf"
        )
    if -(2.0**63) <= number < 2.0**63:
        return int(number)
    return _INT64_MIN


def _go_type(value: Any) -> str:
    """The Go type a Python value stands for, as `%T` names it."""
    if isinstance(value, bool):
        return "bool"
    if isinstance(value, int):
        return "int"
    if isinstance(value, float):
        return "float64"
    if isinstance(value, str):
        return "string"
    if isinstance(value, _dt.date):
        return "time.Time"
    return type(value).__name__


def _is_int(value: Any) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


def _is_time(value: Any) -> bool:
    return isinstance(value, _dt.date)


def _incompatible(name: str, lhs: Any, rhs: Any) -> ExpressionError:
    return ExpressionError(
        f"{name} incompatible types: '{_go_type(lhs)}' and '{_go_type(rhs)}', rejected"
    )


def _int_operand(name: str, text: str, what: str) -> int:
    try:
        return go_string_to_int(text)
    except ExpressionError as exc:
        raise ExpressionError(f"{name} {what}, string not an int: {exc}") from exc


def _float_operand(name: str, text: str, what: str) -> float:
    try:
        return go_parse_float(text)
    except ExpressionError as exc:
        raise ExpressionError(f"{name} {what}, string not a float64: {exc}") from exc


def _as_utc(value: _dt.date) -> _dt.datetime:
    """A `time.Time` as an instant: a date is its midnight, a naive time is UTC."""
    if not isinstance(value, _dt.datetime):
        return _dt.datetime(value.year, value.month, value.day, tzinfo=_dt.UTC)
    if value.tzinfo is None:
        return value.replace(tzinfo=_dt.UTC)
    return value


def _add_days(value: _dt.date, days: int) -> _dt.date:
    """`t.Add(time.Duration(days) * 24 * time.Hour)`.

    The duration is added as an instant, so an aware time keeps its zone and
    moves by exactly that many hours, as a Go `time.Time` does. Past
    `_MAX_DURATION_DAYS` Go's duration wraps, and past year 9999 Python's
    datetime ends; both are refused as unsupported, since Go answers there.
    """
    if abs(days) > _MAX_DURATION_DAYS:
        raise ExpressionUnsupported(
            f"adding {days} days to a time overflows Go's time.Duration, which "
            "wraps; this node does not answer a wrapped time"
        )
    try:
        if isinstance(value, _dt.datetime) and value.tzinfo is not None:
            moved = value.astimezone(_dt.UTC) + _dt.timedelta(days=days)
            return moved.astimezone(value.tzinfo)
        return value + _dt.timedelta(days=days)
    except OverflowError as exc:
        raise ExpressionUnsupported(
            f"adding {days} days to {value!r} leaves the years Python's datetime "
            "holds; Go answers a time there and this node does not"
        ) from exc


def _days_between(lhs: _dt.date, rhs: _dt.date) -> int:
    """`int(lhs.Sub(rhs).Hours() / 24)`, with `Sub`'s saturation.

    `Sub` answers the largest or smallest `time.Duration` when the difference
    does not fit, about 292 years, so two times 600 years apart are 106751 days
    apart in Go, and here.
    """
    delta = _as_utc(lhs) - _as_utc(rhs)
    ns = (delta.days * 86400 + delta.seconds) * 10**9 + delta.microseconds * 1000
    ns = max(_INT64_MIN, min(_INT64_MAX, ns))
    # Duration.Hours: whole hours, truncated toward zero, plus the remainder.
    hours = abs(ns) // _NS_PER_HOUR * (1 if ns >= 0 else -1)
    remainder = ns - hours * _NS_PER_HOUR
    return int((float(hours) + remainder / (60 * 60 * 1e9)) / 24)


def _time_and_int(name: str) -> ExpressionUnsupported:
    """A `time.Time` on the left and an integer on the right.

    Go takes an `int` here and refuses an `int64`, and a literal is an `int64`,
    so the answer depends on a Go type this node does not carry.
    """
    return ExpressionUnsupported(
        f"{name} of a time and an integer: Go answers a time when the integer is "
        "an int (an env var, a count) and refuses an int64 (a literal such as "
        "30); this node has one integer type and does not guess which. Put the "
        "integer on the left of +, or write it as a quoted text ('30')"
    )


def _op_add(lhs: Any, rhs: Any) -> Any:
    """`opADD`: numbers add, texts concatenate, a time moves by whole days."""
    name = "opADD"
    if lhs is None or rhs is None:
        return None
    if isinstance(lhs, bool) or isinstance(rhs, bool):
        raise _incompatible(name, lhs, rhs)
    if isinstance(lhs, str):
        if isinstance(rhs, str):
            return lhs + rhs
        if _is_int(rhs):
            return _wrap_int64(_int_operand(name, lhs, "string and int") + rhs)
        if isinstance(rhs, float):
            return _float_operand(name, lhs, "string and float64") + rhs
        if _is_time(rhs):
            try:
                days = go_string_to_int(lhs)
            except ExpressionError as exc:
                raise ExpressionError(
                    f"{name} string and time, string not an int (days)"
                ) from exc
            return _add_days(rhs, days)
    elif _is_int(lhs):
        if isinstance(rhs, str):
            return _wrap_int64(lhs + _int_operand(name, rhs, "int and string"))
        if _is_int(rhs):
            return _wrap_int64(lhs + rhs)
        if isinstance(rhs, float):
            return float(lhs) + rhs
        if _is_time(rhs):
            return _add_days(rhs, lhs)
    elif isinstance(lhs, float):
        if isinstance(rhs, str):
            return lhs + _float_operand(name, rhs, "float64 and string")
        if _is_int(rhs):
            return lhs + float(rhs)
        if isinstance(rhs, float):
            return lhs + rhs
    elif _is_time(lhs):
        if isinstance(rhs, str):
            try:
                days = go_string_to_int(rhs)
            except ExpressionError as exc:
                raise ExpressionError(
                    f"{name} time and string, string not an time duration in days"
                ) from exc
            return _add_days(lhs, days)
        if _is_int(rhs):
            raise _time_and_int(name)
    raise _incompatible(name, lhs, rhs)


def _op_sub(lhs: Any, rhs: Any) -> Any:
    """`opSUB`: numbers subtract, a time moves back, two times give days.

    No arm takes two texts, so `'5' - '2'` is an error, as in Go.
    """
    name = "opSUB"
    if lhs is None or rhs is None:
        return None
    if isinstance(lhs, bool) or isinstance(rhs, bool):
        raise _incompatible(name, lhs, rhs)
    if isinstance(lhs, str):
        if _is_int(rhs):
            return _wrap_int64(_int_operand(name, lhs, "string and int") - rhs)
        if isinstance(rhs, float):
            return _float_operand(name, lhs, "string and float64") - rhs
        if _is_time(rhs):
            try:
                days = go_string_to_int(lhs)
            except ExpressionError as exc:
                raise ExpressionError(
                    f"{name} string and time, string not an int (days): {exc}"
                ) from exc
            return _add_days(rhs, -days)
    elif _is_int(lhs):
        if isinstance(rhs, str):
            return _wrap_int64(lhs - _int_operand(name, rhs, "int and string"))
        if _is_int(rhs):
            return _wrap_int64(lhs - rhs)
        if isinstance(rhs, float):
            return float(lhs) - rhs
        if _is_time(rhs):
            return _add_days(rhs, -lhs)
    elif isinstance(lhs, float):
        if isinstance(rhs, str):
            return lhs - _float_operand(name, rhs, "float64 and string")
        if _is_int(rhs):
            return lhs - float(rhs)
        if isinstance(rhs, float):
            return lhs - rhs
    elif _is_time(lhs):
        if isinstance(rhs, str):
            try:
                days = go_string_to_int(rhs)
            except ExpressionError as exc:
                raise ExpressionError(
                    f"{name} time and string, string not an time duration in "
                    f"days: {exc}"
                ) from exc
            return _add_days(lhs, -days)
        if _is_int(rhs):
            raise _time_and_int(name)
        if _is_time(rhs):
            return _days_between(lhs, rhs)
    raise _incompatible(name, lhs, rhs)


def _op_mul(lhs: Any, rhs: Any) -> Any:
    """`opMUL`: numbers only, a text read as the other side's number."""
    name = "opMUL"
    if lhs is None or rhs is None:
        return None
    if isinstance(lhs, bool) or isinstance(rhs, bool):
        raise _incompatible(name, lhs, rhs)
    if isinstance(lhs, str):
        if _is_int(rhs):
            return _wrap_int64(_int_operand(name, lhs, "string and int") * rhs)
        if isinstance(rhs, float):
            return _float_operand(name, lhs, "string and float64") * rhs
    elif _is_int(lhs):
        if isinstance(rhs, str):
            return _wrap_int64(lhs * _int_operand(name, rhs, "int and string"))
        if _is_int(rhs):
            return _wrap_int64(lhs * rhs)
        if isinstance(rhs, float):
            return float(lhs) * rhs
    elif isinstance(lhs, float):
        if isinstance(rhs, str):
            return lhs * _float_operand(name, rhs, "float64 and string")
        if _is_int(rhs):
            return lhs * float(rhs)
        if isinstance(rhs, float):
            return lhs * rhs
    raise _incompatible(name, lhs, rhs)


def _to_double(value: Any) -> float:
    """`ToDouble`: a text parsed, a number widened, anything else refused."""
    if isinstance(value, str):
        return go_parse_float(value)
    if _is_int(value):
        return float(value)
    if isinstance(value, float):
        return value
    raise ExpressionError(f"invalid data: not a double: {_as_text(value)}")


def _op_div(lhs: Any, rhs: Any) -> Any:
    """`opDIV`: always a float, and NaN for a divisor within 1e-10 of zero."""
    if lhs is None or rhs is None:
        return None
    numerator = _to_double(lhs)
    divisor = _to_double(rhs)
    if abs(divisor) < 1e-10:
        return math.nan
    return numerator / divisor


#: The operator table, which is the declaration. Keyed upper-case, as
#: `BuildEvalOperator` keys its switch.
SUPPORTED_OPERATORS: dict[str, Any] = {
    "==": _op_equal,
    "!=": _op_not_equal,
    "<": _comparison("<", (-1,)),
    "<=": _comparison("<=", (-1, 0)),
    ">": _comparison(">", (-1,)),
    ">=": _comparison(">=", (-1, 0)),
    "AND": _op_and,
    "OR": _op_or,
    "NOT": _op_not,
    "IS": _is(0),
    "IS NOT": _is(1),
    "IN": _in(False),
    "IN_NO_CASE": _in(True),
    "LENGTH": _op_length,
    "COUNT_ELEMENTS": _op_count_elements,
    "COUNT_MATCHING_REGEX": _op_count_matching_regex,
    "+": _op_add,
    "-": _op_sub,
    "*": _op_mul,
    "/": _op_div,
}

#: The leaf node types the subset covers, upper-cased as the Go switch does.
SUPPORTED_LEAF_TYPES: frozenset[str] = frozenset({"VALUE", "SELECT", "STATIC_LIST"})

#: Everything the contract has and this subset does not, with the task that owes
#: it. Read only to make the refusal say where the repair is; membership is not
#: what decides the refusal, so a token missing from here is still refused.
OWED_ELSEWHERE: dict[str, str] = {
    "EXPR_PROXY": "the expression and column evaluator work",
    "FUNCTION": "the expression and column evaluator work",
    "ABS": "the expression and column evaluator work",
    "CONTAINS": "the expression and column evaluator work",
    "CONTAINS_NO_CASE": "the expression and column evaluator work",
    "NEW_UUID": "the expression and column evaluator work",
    "DISTANCE_MONTHS": "the expression and column evaluator work",
    "APPLY_FORMAT": "the expression and column evaluator work",
    "APPLY_REGEX": "the expression and column evaluator work",
    "FIND_AND_REPLACE": "the expression and column evaluator work",
    "TO_ARRAY": "the expression and column evaluator work",
    "TO_DATE": "the expression and column evaluator work",
}


def _refusal(what: str, token: str) -> ExpressionUnsupported:
    owed = OWED_ELSEWHERE.get(token.upper())
    where = f"; owed by {owed}" if owed else ""
    return ExpressionUnsupported(
        f"a `when` expression names the {what} {token!r}, which this node's "
        f"guard subset does not cover{where}. The subset is "
        f"{sorted(SUPPORTED_OPERATORS)} over leaf types "
        f"{sorted(SUPPORTED_LEAF_TYPES)}. It is refused while the graph is "
        "built rather than treated as true or false, because either reading "
        "would silently apply or skip a step an author decided about."
    )


# --- the evaluator ----------------------------------------------------------


class Expression(Protocol):
    """One built node of a `when`. `env` is the input, as Go's `Eval` takes it."""

    def eval(self, env: Mapping[str, Any]) -> Any: ...


@dataclass(frozen=True)
class _Value:
    value: Any

    def eval(self, env: Mapping[str, Any]) -> Any:
        return self.value


@dataclass(frozen=True)
class _SelectFromEnv:
    """`expressionSelectLeaf` with `columns == nil`: the input *is* the env map.

    That branch is the one a `when` takes, and `eval_expression.go` says so in a
    comment of its own: with no columns map, `spec.Expr` is the key to read in
    the environment and is never itself substituted, or every env-reading select
    would look up the wrong key.
    """

    name: str
    default: Expression | None = None

    def eval(self, env: Mapping[str, Any]) -> Any:
        if self.name in env:
            return env[self.name]
        if self.default is not None:
            return self.default.eval(env)
        return None


@dataclass(frozen=True)
class _StaticList:
    values: frozenset[Any]

    def eval(self, env: Mapping[str, Any]) -> Any:
        return self.values


@dataclass(frozen=True)
class _Node:
    lhs: Expression
    op_name: str
    rhs: Expression | None
    default: Expression | None = None

    def eval(self, env: Mapping[str, Any]) -> Any:
        op = SUPPORTED_OPERATORS[self.op_name]
        try:
            left = self.lhs.eval(env)
            right = self.rhs.eval(env) if self.rhs is not None else None
            return op(left, right)
        except ExpressionUnsupported:
            # Not the expression's failure but this node's: Go would have
            # answered, so no default may stand in for that answer.
            raise
        except ExpressionError:
            if self.default is not None:
                return self.default.eval(env)
            raise


def build(spec: Any, env: Mapping[str, Any] | None) -> Expression | None:
    """`BuildExprNodeEvaluator` for a `when`: None when the spec is absent.

    The branch order is the Go function's — unary, binary, leaf — because a node
    carrying both `arg` and `lhs` must be read the same way by both engines.
    """
    if spec is None:
        return None
    default = build(getattr(spec, "default", None), env)
    op = (getattr(spec, "op", None) or "").upper()
    arg = getattr(spec, "arg", None)
    lhs = getattr(spec, "lhs", None)
    rhs = getattr(spec, "rhs", None)

    if arg is not None:
        if not op:
            raise ExpressionError(
                "error: case unary operator node, must have arg, and op != nil"
            )
        if op not in SUPPORTED_OPERATORS:
            raise _refusal("operator", op)
        built = build(arg, env)
        assert built is not None
        return _Node(built, op, None, default)

    if lhs is not None:
        if rhs is None or not op:
            raise ExpressionError("error: case node, must have lhs, rhs, and op != nil")
        if op not in SUPPORTED_OPERATORS:
            raise _refusal("operator", op)
        # The builder's own check: the right-hand side of IN must be a static
        # list, refused at build time rather than met as a type error per record.
        if (
            op in ("IN", "IN_NO_CASE")
            and (getattr(rhs, "type", None) or "").upper() != "STATIC_LIST"
        ):
            raise ExpressionError(
                f"error: operator {op} must have static_list as rhs argument"
            )
        built_lhs = build(lhs, env)
        built_rhs = build(rhs, env)
        assert built_lhs is not None and built_rhs is not None
        if op == "IN_NO_CASE" and isinstance(built_rhs, _StaticList):
            built_rhs = _StaticList(
                frozenset(
                    v.upper() if isinstance(v, str) else v for v in built_rhs.values
                )
            )
        check_constant_pattern(op, built_rhs)
        return _Node(built_lhs, op, built_rhs, default)

    leaf = (getattr(spec, "type", None) or "").upper()
    if not leaf:
        raise ExpressionError(
            "error build_when: cannot determine if expr is node or leaf? "
            f"spec type {getattr(spec, 'type', None)!r}"
        )
    if leaf not in SUPPORTED_LEAF_TYPES:
        raise _refusal("leaf node type", leaf)

    expr = getattr(spec, "expr", None) or ""
    max_subs = getattr(spec, "max_env_var_substitution", 0) or 0
    if getattr(spec, "as_rdf_type", None):
        # CastToRdfType is the column vocabulary's, not a guard's.
        raise _refusal("leaf cast", "as_rdf_type")

    if leaf == "VALUE":
        if not expr:
            raise ExpressionError("error: Type value must have Expr != nil")
        return _Value(parse_value_with_env(expr, env, max_subs))

    if leaf == "SELECT":
        if not expr and getattr(spec, "expr_pos", None) is None:
            raise ExpressionError(
                "error: Type select must have Expr or ExprPos not nil"
            )
        if not expr:
            # `expr_pos` selects by column position, which needs a record. A
            # `when` is evaluated against the env, so there is no position to
            # read and the document is wrong rather than unsupported.
            raise ExpressionError(
                "error: a `when` expression selects by expr_pos; a guard is "
                "evaluated against the environment and not against a record, "
                "so there is no column position to read"
            )
        return _SelectFromEnv(expr, default)

    values: list[Any] = []
    for item in getattr(spec, "expr_list", None) or ():
        values.append(parse_value_with_env(item, env, max_subs))
    if not values:
        raise ExpressionError("error: Type static_list must have non empty expr_list")
    return _StaticList(frozenset(values))


def evaluate_when(spec: Any, env: Mapping[str, Any] | None) -> bool:
    """Build the guard and read its answer. True when the spec is absent.

    Absent means *apply the step*, which is the Go builder's behaviour: `when`
    is only consulted when it is there. The asymmetry is worth naming — an
    absent guard applies and a false guard does not — because it is the reason
    a guard this node cannot evaluate may not be defaulted either way.
    """
    built = build(spec, env)
    if built is None:
        return True
    return to_bool(built.eval(env or {}))
