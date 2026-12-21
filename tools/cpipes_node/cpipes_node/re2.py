"""Go's regular expressions, in RE2 syntax, matched as Go matches them.

`COUNT_MATCHING_REGEX` compiles its pattern with Go's `regexp.Compile`
(`GetCompiledRegex`, `eval_operators_other.go`), and Python's `re` is not RE2.
The two differ in three ways that change a count:

* **`re` accepts what RE2 refuses**: lookaround, backreferences, atomic groups,
  possessive quantifiers, `\\Z`, repetition counts above 1000. A pattern Go
  refuses makes the Go operator fail, so the expression's default applies; the
  same pattern quietly counted here would be a different answer.
* **The same spelling means different things**: `\\d`, `\\w`, `\\s` and `\\b` are
  ASCII in RE2 and Unicode in `re`; `$` is the end of the text in RE2 and the
  end or a final newline in `re`; `x{,3}` is literal text in RE2 and a
  repetition in `re`; `\\12` is an octal escape in RE2 and a backreference in
  `re`; `[[:alpha:]]` is a class in RE2 and a set of punctuation in `re`; and
  RE2 folds case by Unicode's simple case folding, which `re` does not expose.
* **`re` backtracks**, so a pattern such as `(a*)*b` takes exponential time on
  a text where RE2 takes linear time. A Python node answering a pattern Go
  answers in microseconds would hang on it.

So this module uses no regular expression library. **It parses the pattern as
Go's parser does** (`regexp/syntax`, `parse.go`: the main loop of `parse`,
`parsePerlFlags`, `parseRepeat`, `parseEscape`, `parseClass`), **compiles it to
an automaton as Go's compiler does, and runs it as a Pike VM**, which is how RE2
answers a match in time linear in the text. It adds no dependency. Every class
is a list of code point ranges, case folding included, so nothing is left to be
read by another engine's rules.

**What Go accepts and this module refuses** (`PatternUnsupported`), each
because an exact answer would need Unicode tables Python does not have:

* `\\p{…}` and `\\P{…}`, the Unicode classes, when the name is one Go knows
  (`unicode_names.NAMES`); a name Go does not know is refused as invalid, with
  Go's error, because Go refuses it too;
* under `(?i)`, a pattern naming any non-ASCII character, as a literal or in a
  class range, since Go folds it by simple case folding;
* a pattern too large or too deeply nested to be sure Go compiles it.

A refusal is not a pattern error: Go would have answered, so a default standing
in for that answer would be a silent difference. `expressions.compile_pattern`
therefore raises it past the expression's default.

**Only whether a pattern matches is answered**, which is all the operator asks:
there are no submatches, and greediness (`*?`, `(?U)`) is parsed and has no
effect, since whether a pattern matches somewhere in a text does not depend on
which match is preferred. Named groups are checked as Go checks them.
"""

from __future__ import annotations

import bisect
import functools
from dataclasses import dataclass, field

from .unicode_names import NAMES as _UNICODE_CLASS_NAMES

#: `unicode.MaxRune`.
MAX_RUNE = 0x10FFFF

#: The repetition limit of `regexp/syntax` (`parse`, the `{` case).
MAX_REPEAT = 1000

#: Go refuses a pattern whose compiled size exceeds `maxSize` (`parse.go`, 3,355,443
#: instructions) or whose parse tree is deeper than `maxHeight` (1000). Both are
#: estimated here with Go's formulas (`calcSize`, `calcHeight`) and this module
#: refuses well below them: no pattern near the limits is answered when Go might
#: refuse it, and no automaton is built that a Python list would hold badly.
MAX_SIZE = 100_000
MAX_HEIGHT = 300

_Range = tuple[int, int]

#: `perl_groups.go`'s `code1` to `code3`: `\d`, `\s`, `\w`, all ASCII.
_PERL: dict[str, tuple[_Range, ...]] = {
    "d": ((0x30, 0x39),),
    "s": ((0x09, 0x0A), (0x0C, 0x0D), (0x20, 0x20)),
    "w": ((0x30, 0x39), (0x41, 0x5A), (0x5F, 0x5F), (0x61, 0x7A)),
}

#: `perl_groups.go`'s `posixGroup`, positive forms; `[:^name:]` negates.
_POSIX: dict[str, tuple[_Range, ...]] = {
    "alnum": ((0x30, 0x39), (0x41, 0x5A), (0x61, 0x7A)),
    "alpha": ((0x41, 0x5A), (0x61, 0x7A)),
    "ascii": ((0x00, 0x7F),),
    "blank": ((0x09, 0x09), (0x20, 0x20)),
    "cntrl": ((0x00, 0x1F), (0x7F, 0x7F)),
    "digit": ((0x30, 0x39),),
    "graph": ((0x21, 0x7E),),
    "lower": ((0x61, 0x7A),),
    "print": ((0x20, 0x7E),),
    "punct": ((0x21, 0x2F), (0x3A, 0x40), (0x5B, 0x60), (0x7B, 0x7E)),
    "space": ((0x09, 0x0D), (0x20, 0x20)),
    "upper": ((0x41, 0x5A),),
    "word": ((0x30, 0x39), (0x41, 0x5A), (0x5F, 0x5F), (0x61, 0x7A)),
    "xdigit": ((0x30, 0x39), (0x41, 0x46), (0x61, 0x66)),
}

#: The only non-ASCII runes in the simple case folding orbit of an ASCII letter,
#: measured with `unicode.SimpleFold` over every ASCII rune (Unicode 17.0.0, Go
#: 1.27): KELVIN SIGN with k and K, LATIN SMALL LETTER LONG S with s and S.
_ASCII_FOLD_EXTRA = {"k": 0x212A, "s": 0x017F}


class PatternError(ValueError):
    """The pattern could not be read as RE2."""


class PatternInvalid(PatternError):
    """Go's `regexp.Compile` refuses the pattern too."""


class PatternUnsupported(PatternError):
    """Go accepts the pattern, and this module does not answer it exactly."""


# --- the parse tree ---------------------------------------------------------

# The empty-width assertions, `syntax.EmptyOp`'s six.
BEGIN_TEXT, END_TEXT, BEGIN_LINE, END_LINE, WORD_BOUNDARY, NO_WORD_BOUNDARY = range(6)


@dataclass(frozen=True)
class _Class:
    ranges: tuple[_Range, ...]  # sorted and merged


@dataclass(frozen=True)
class _Empty:
    op: int


@dataclass(frozen=True)
class _Concat:
    subs: tuple[_Node, ...]


@dataclass(frozen=True)
class _Alternate:
    subs: tuple[_Node, ...]


@dataclass(frozen=True)
class _Repeat:
    sub: _Node
    min: int
    max: int  # -1 for no maximum
    counted: bool  # x{n,m}, Go's OpRepeat, and not x*, x+ or x?


_Node = _Class | _Empty | _Concat | _Alternate | _Repeat


@dataclass(frozen=True)
class _Flags:
    """`regexp/syntax`'s parse flags, as far as they change an answer."""

    fold: bool = False  # (?i), FoldCase
    one_line: bool = True  # cleared by (?m); OneLine is part of syntax.Perl
    dot_nl: bool = False  # (?s), DotNL


@dataclass
class _Item:
    """One parsed node, with Go's estimate of its compiled size and its height."""

    node: _Node
    size: int
    height: int


@dataclass
class _Frame:
    """An open group, as Go's `opLeftParen` holds it on the stack."""

    flags: _Flags  # the flags when the group opened, restored when it closes
    capture: bool
    alternatives: list[list[_Item]] = field(default_factory=list)
    items: list[_Item] = field(default_factory=list)


def _merge(ranges: list[_Range]) -> tuple[_Range, ...]:
    """`cleanClass`: sort and merge overlapping or adjacent ranges."""
    merged: list[_Range] = []
    for lo, hi in sorted(ranges):
        if merged and lo <= merged[-1][1] + 1:
            if hi > merged[-1][1]:
                merged[-1] = (merged[-1][0], hi)
        else:
            merged.append((lo, hi))
    return tuple(merged)


def _negate(ranges: list[_Range]) -> list[_Range]:
    """`negateClass`, over every rune up to `unicode.MaxRune`."""
    out: list[_Range] = []
    nxt = 0
    for lo, hi in _merge(ranges):
        if lo > nxt:
            out.append((nxt, lo - 1))
        nxt = hi + 1
    if nxt <= MAX_RUNE:
        out.append((nxt, MAX_RUNE))
    return out


def _fold_ascii(lo: int, hi: int) -> list[_Range]:
    """`appendFoldedRange` for a range of ASCII runes, exactly.

    The caller, `_Parser.fold`, never passes a range reaching beyond ASCII: Go
    folds it by Unicode's simple case folding, and an approximation of that
    table would be a different answer for some text with nothing to say so.
    """
    out = [(lo, hi)]
    for cp in range(lo, hi + 1):
        ch = chr(cp)
        if ch.isalpha():
            other = ord(ch.swapcase())
            out.append((other, other))
            extra = _ASCII_FOLD_EXTRA.get(ch.lower())
            if extra is not None:
                out.append((extra, extra))
    return out


def _class(ranges: list[_Range]) -> _Item:
    return _Item(_Class(_merge(ranges)), 1, 1)


def _empty(op: int) -> _Item:
    return _Item(_Empty(op), 1, 1)


# --- the parser -------------------------------------------------------------


class _Parser:
    """Go's `parse` loop over one pattern."""

    def __init__(self, pattern: str) -> None:
        self.s = pattern
        self.i = 0
        self.flags = _Flags()
        self.stack: list[_Frame] = []
        self.top = _Frame(self.flags, capture=False)
        #: The first construct Go answers and this module does not (a Unicode
        #: class Go knows, a non-ASCII character under `(?i)`), if any. Refused
        #: once the whole pattern has parsed, so a pattern Go refuses later is
        #: refused as Go refuses it, with Go's error.
        self.deferred: PatternUnsupported | None = None

    def invalid(self, what: str, expr: str | None = None) -> PatternInvalid:
        """`syntax.Error`: the code, then the text Go names, by default the pattern.

        Go names the whole pattern only for a parenthesis that does not pair
        (`ErrMissingParen`, `ErrUnexpectedParen`). Every other error names the
        part of the pattern it is about, each as its `&Error{...}` in `parse.go`
        cuts it, and each call site below passes that part.
        """
        return PatternInvalid(
            f"error parsing regexp: {what}: `{self.s if expr is None else expr}`"
        )

    def unsupported(self, what: str) -> PatternUnsupported:
        return PatternUnsupported(
            f"the pattern {self.s!r} uses {what}, which Go's RE2 accepts and this "
            "node does not evaluate"
        )

    def defer(self, refusal: PatternUnsupported) -> None:
        """Remember the first refusal, raised once the pattern has parsed."""
        if self.deferred is None:
            self.deferred = refusal

    def fold(self, lo: int, hi: int) -> list[_Range]:
        """`appendFoldedRange`: exact for ASCII; a range reaching beyond it is
        deferred, since Go folds it by Unicode's simple case folding, which this
        module does not have. The range is kept unfolded meanwhile: the pattern
        is refused before anything matches with it."""
        if hi >= 0x80:
            self.defer(
                PatternUnsupported(
                    f"the pattern {self.s!r} is case-insensitive and names a "
                    "non-ASCII character; Go folds it by Unicode's simple case "
                    "folding, which this node does not have, so it does not "
                    "evaluate the pattern"
                )
            )
            return [(lo, hi)]
        return _fold_ascii(lo, hi)

    def push(self, item: _Item) -> None:
        self.top.items.append(item)

    def literal(self, cp: int) -> None:
        """`parser.literal`: one rune, folded under (?i)."""
        if self.flags.fold and (cp >= 0x80 or chr(cp).isalpha()):
            self.push(_class(self.fold(cp, cp)))
        else:
            self.push(_class([(cp, cp)]))

    def repeat(
        self, op: str, lo: int, hi: int, before: int, after: int, last_repeat: int
    ) -> None:
        """`parser.repeat`: Go refuses a repetition of a repetition (`a**`) and
        one with nothing before it, at the start of a group or an alternative.

        `before` is where this operator starts, `after` where the pattern goes
        on (past a non-greedy `?`), and `last_repeat` where the operator just
        before it started, or -1. Go names the operator in the errors, and for
        a nested repetition both operators: `**` in `a**`, not the pattern.
        """
        if last_repeat >= 0:
            raise self.invalid(
                "invalid nested repetition operator", self.s[last_repeat:after]
            )
        if not self.top.items:
            raise self.invalid(
                "missing argument to repetition operator", self.s[before:after]
            )
        sub = self.top.items[-1]
        if op == "*":
            lo, hi, size = 0, -1, 2 + sub.size
        elif op == "+":
            lo, hi, size = 1, -1, 1 + sub.size
        elif op == "?":
            lo, hi, size = 0, 1, 1 + sub.size
        elif hi == -1:
            size = 2 + sub.size if lo == 0 else 1 + lo * sub.size
        else:
            size = hi * sub.size + (hi - lo)
        node = _Repeat(sub.node, lo, hi, counted=op == "{")
        if (
            node.counted
            and (lo >= 2 or hi >= 2)
            and not _repeat_is_valid(node, MAX_REPEAT)
        ):
            raise self.invalid("invalid repeat count", self.s[before:after])
        self.top.items[-1] = _Item(node, max(1, size), 1 + sub.height)

    @staticmethod
    def concat(items: list[_Item]) -> _Item:
        if len(items) == 1:
            return items[0]
        return _Item(
            _Concat(tuple(i.node for i in items)),
            max(1, sum(i.size for i in items)),
            1 + max((i.height for i in items), default=0),
        )

    def alternate(self, frame: _Frame) -> _Item:
        parts = [self.concat(a) for a in (*frame.alternatives, frame.items)]
        if len(parts) == 1:
            return parts[0]
        return _Item(
            _Alternate(tuple(p.node for p in parts)),
            sum(p.size for p in parts) + len(parts) - 1,
            1 + max(p.height for p in parts),
        )

    def open_group(self, capture: bool) -> None:
        self.stack.append(self.top)
        self.top = _Frame(self.flags, capture=capture)

    def close_group(self) -> None:
        """`parseRightParen`: Go restores the flags the group opened with."""
        if not self.stack:
            raise self.invalid("unexpected )")
        inner = self.alternate(self.top)
        frame = self.top
        self.top = self.stack.pop()
        self.flags = frame.flags
        size = inner.size + 2 if frame.capture else inner.size
        self.push(_Item(inner.node, size, inner.height + 1))

    def parse(self) -> _Node:
        s = self.s
        last_repeat = -1
        while self.i < len(s):
            repeat = -1
            c = s[self.i]
            if c == "(":
                if s.startswith("(?", self.i):
                    self.parse_perl_flags()
                else:
                    self.open_group(capture=True)
                    self.i += 1
            elif c == "|":
                self.top.alternatives.append(self.top.items)
                self.top.items = []
                self.i += 1
            elif c == ")":
                self.close_group()
                self.i += 1
            elif c == "^":
                self.push(_empty(BEGIN_TEXT if self.flags.one_line else BEGIN_LINE))
                self.i += 1
            elif c == "$":
                self.push(_empty(END_TEXT if self.flags.one_line else END_LINE))
                self.i += 1
            elif c == ".":
                self.push(
                    _class(
                        [(0, MAX_RUNE)] if self.flags.dot_nl else _negate([(10, 10)])
                    )
                )
                self.i += 1
            elif c == "[":
                self.parse_class()
            elif c in "*+?":
                before = self.i
                self.i += 1
                if self.i < len(s) and s[self.i] == "?":
                    self.i += 1  # non-greedy: the same answer
                self.repeat(c, 0, 0, before, self.i, last_repeat)
                repeat = before
            elif c == "{":
                parsed = self.parse_repeat()
                if parsed is None:
                    self.literal(ord("{"))  # Go: a { that is no repeat is literal
                    self.i += 1
                else:
                    lo, hi, end = parsed
                    before = self.i
                    if lo < 0 or lo > MAX_REPEAT or hi > MAX_REPEAT or (0 <= hi < lo):
                        raise self.invalid("invalid repeat count", s[before:end])
                    self.i = end
                    if self.i < len(s) and s[self.i] == "?":
                        self.i += 1
                    self.repeat("{", lo, hi, before, self.i, last_repeat)
                    repeat = before
            elif c == "\\":
                self.parse_backslash()
            else:
                self.literal(ord(c))
                self.i += 1
            last_repeat = repeat
        if self.stack:
            raise self.invalid("missing closing )")
        whole = self.alternate(self.top)
        if self.deferred is not None:
            raise self.deferred
        if whole.size > MAX_SIZE or whole.height > MAX_HEIGHT:
            raise self.unsupported(
                "a size or nesting depth near Go's limits (maxSize, maxHeight)"
            )
        return whole.node

    def parse_perl_flags(self) -> None:
        """`parsePerlFlags`: a named capture, a non-capturing group, or flags."""
        s, start = self.s, self.i
        t = s[start:]
        starts_with_p = len(t) > 4 and t[2] == "P" and t[3] == "<"
        starts_with_name = len(t) > 3 and t[2] == "<"
        if starts_with_p or starts_with_name:
            end = t.find(">")
            if end < 0:
                raise self.invalid("invalid named capture", t)
            name = t[4 if starts_with_p else 3 : end]
            # `isValidCaptureName`: one or more ASCII letters, digits or `_`.
            if not name or not all(
                ch == "_" or (ch.isascii() and ch.isalnum()) for ch in name
            ):
                raise self.invalid("invalid named capture", t[: end + 1])
            self.open_group(capture=True)
            self.i = start + end + 1
            return
        flags = self.flags
        sign = 1
        saw_flag = False
        j = start + 2
        while j < len(s):
            c = s[j]
            j += 1
            if c == "i":
                flags = _with(flags, fold=sign > 0)
                saw_flag = True
            elif c == "m":
                flags = _with(flags, one_line=sign < 0)
                saw_flag = True
            elif c == "s":
                flags = _with(flags, dot_nl=sign > 0)
                saw_flag = True
            elif c == "U":
                saw_flag = True  # ungreedy: the same answer
            elif c == "-":
                if sign < 0:
                    break
                sign = -1
                saw_flag = False
            elif c in ":)":
                if sign < 0 and not saw_flag:
                    break
                if c == ":":
                    self.open_group(capture=False)
                self.flags = flags
                self.i = j
                return
            else:
                break
        # Go names the text read so far, up to the rune that stopped it.
        raise self.invalid("invalid or unsupported Perl syntax", s[start:j])

    def parse_repeat(self) -> tuple[int, int, int] | None:
        """`parseRepeat`: `{n}`, `{n,}` or `{n,m}`, else None and `{` is literal."""
        s = self.s
        j = self.i + 1
        lo, j = _parse_int(s, j)
        if lo is None or j >= len(s):
            return None
        hi = lo
        if s[j] == ",":
            j += 1
            if j >= len(s):
                return None
            if s[j] == "}":
                hi = -1
            else:
                parsed, j = _parse_int(s, j)
                if parsed is None:
                    return None
                hi = parsed
                if hi < 0:
                    lo = -1
        if j >= len(s) or s[j] != "}":
            return None
        return lo, hi, j + 1

    def parse_backslash(self) -> None:
        s, i = self.s, self.i
        nxt = s[i + 1] if i + 1 < len(s) else ""
        if nxt == "A":
            self.push(_empty(BEGIN_TEXT))
            self.i += 2
        elif nxt == "b":
            self.push(_empty(WORD_BOUNDARY))
            self.i += 2
        elif nxt == "B":
            self.push(_empty(NO_WORD_BOUNDARY))
            self.i += 2
        elif nxt == "C":
            raise self.invalid("invalid escape sequence", "\\C")
        elif nxt == "Q":
            end = s.find("\\E", i + 2)
            for ch in s[i + 2 :] if end < 0 else s[i + 2 : end]:
                self.literal(ord(ch))
            self.i = len(s) if end < 0 else end + 2
        elif nxt == "z":
            self.push(_empty(END_TEXT))
            self.i += 2
        elif nxt in ("p", "P"):
            self.i = self.unicode_class(i)
            self.push(_class([]))  # a stand-in: the pattern is refused at the end
        elif nxt and nxt.lower() in _PERL:
            self.push(_class(self.group(_PERL[nxt.lower()], nxt.isupper())))
            self.i += 2
        else:
            cp, self.i = self.parse_escape(i)
            self.literal(cp)

    def unicode_class(self, i: int) -> int:
        """`parseUnicodeClass` at `\\p` or `\\P`: where the pattern continues.

        Go reads the name as one rune or as the text up to the next `}`, drops
        a leading `^`, and looks it up (`unicodeTable`). A name it does not
        find is `ErrInvalidCharRange`, raised here and naming the escape as Go
        cuts it (`\\pX`, `\\p{Name}`, or the rest of the pattern when no `}`
        closes it). A name it finds is a class this module has no table for: it
        is deferred, and the pattern refused as unsupported once it has parsed.
        """
        s = self.s
        if i + 2 < len(s) and s[i + 2] == "{":
            end = s.find("}", i)
            if end < 0:
                raise self.invalid("invalid character class range", s[i:])
            seq, name = s[i : end + 1], s[i + 3 : end]
        else:
            seq = s[i : i + 3]
            name = seq[2:]
        name = name.removeprefix("^")
        if _canonical_name(name) not in _UNICODE_CLASS_NAMES:
            raise self.invalid("invalid character class range", seq)
        self.defer(self.unsupported(f"a Unicode class (\\p, \\P), {seq},"))
        return i + len(seq)

    def group(self, ranges: tuple[_Range, ...], negated: bool) -> list[_Range]:
        """`appendGroup`: fold the positive class under (?i), then negate."""
        out: list[_Range] = []
        for lo, hi in ranges:
            out.extend(self.fold(lo, hi) if self.flags.fold else [(lo, hi)])
        return _negate(out) if negated else out

    def parse_escape(self, i: int) -> tuple[int, int]:
        """`parseEscape`: one escaped rune, and where the pattern continues."""
        s = self.s
        j = i + 1
        if j >= len(s):
            raise self.invalid("trailing backslash at end of expression", "")
        c = s[j]
        j += 1
        if c in "1234567" and (j >= len(s) or s[j] not in "01234567"):
            raise self.invalid("invalid escape sequence", s[i:j])  # a backreference
        if c in "01234567":
            r = int(c)
            for _ in range(2):
                if j >= len(s) or s[j] not in "01234567":
                    break
                r = r * 8 + int(s[j])
                j += 1
            return r, j
        if c == "x":
            return self.parse_hex(i, j)
        simple = {"a": 7, "f": 12, "n": 10, "r": 13, "t": 9, "v": 11}
        if c in simple:
            return simple[c], j
        if c.isascii() and not c.isalnum():
            return ord(c), j  # escaped punctuation is itself, `\_` included
        raise self.invalid("invalid escape sequence", s[i:j])

    def parse_hex(self, i: int, j: int) -> tuple[int, int]:
        """`\\x`: two hex digits, or any number in braces.

        Go names the escape as far as it read it, the rune that stopped it
        included: `\\x{z` for `\\x{zz}`, `\\x{110000` for a rune past the
        last.
        """
        s = self.s

        def bad(end: int) -> PatternInvalid:
            return self.invalid("invalid escape sequence", s[i:end])

        hexdigits = "0123456789abcdefABCDEF"
        if j >= len(s):
            raise bad(j)
        if s[j] == "{":
            j += 1
            digits = ""
            while True:
                if j >= len(s):
                    raise bad(j)
                c = s[j]
                j += 1
                if c == "}":
                    break
                if c not in hexdigits:
                    raise bad(j)
                digits += c
                if int(digits, 16) > MAX_RUNE:
                    raise bad(j)
            if not digits:
                raise bad(j)
            return int(digits, 16), j
        pair = s[j : j + 2]
        if len(pair) < 2 or any(c not in hexdigits for c in pair):
            raise bad(j + len(pair))
        return int(pair, 16), j + 2

    def parse_class(self) -> None:
        """`parseClass`: folded per item under (?i), negated after."""
        s = self.s
        j = self.i + 1
        negated = False
        if j < len(s) and s[j] == "^":
            negated = True
            j += 1
        ranges: list[_Range] = []
        first = True
        while j >= len(s) or s[j] != "]" or first:
            first = False
            if s.startswith("[:", j) and len(s) - j > 2:
                close = s.find(":]", j + 2)
                if close >= 0:
                    name = s[j + 2 : close]
                    negative = name.startswith("^")
                    posix = _POSIX.get(name[1:] if negative else name)
                    if posix is None:
                        raise self.invalid(
                            "invalid character class range", s[j : close + 2]
                        )
                    ranges.extend(self.group(posix, negative))
                    j = close + 2
                    continue
            if s.startswith(("\\p", "\\P"), j):
                j = self.unicode_class(j)
                continue
            if j + 1 < len(s) and s[j] == "\\" and s[j + 1].lower() in _PERL:
                ranges.extend(self.group(_PERL[s[j + 1].lower()], s[j + 1].isupper()))
                j += 2
                continue
            rng = j
            lo, j = self.class_char(j)
            hi = lo
            if j + 1 < len(s) and s[j] == "-" and s[j + 1] != "]":
                hi, j = self.class_char(j + 1)
                if hi < lo:
                    raise self.invalid("invalid character class range", s[rng:j])
            if self.flags.fold:
                ranges.extend(self.fold(lo, hi))
            else:
                ranges.append((lo, hi))
        self.i = j + 1
        self.push(_class(_negate(ranges) if negated else ranges))

    def class_char(self, j: int) -> tuple[int, int]:
        """`parseClassChar`: an escape or one rune.

        Go names the whole class, from its `[` to the end of the pattern.
        """
        if j >= len(self.s):
            raise self.invalid("missing closing ]", self.s[self.i :])
        if self.s[j] == "\\":
            return self.parse_escape(j)
        return ord(self.s[j]), j + 1


def _canonical_name(name: str) -> str:
    """`canonicalName`: `_`, `-` and space dropped, the first other character
    upper-cased and the rest lower-cased, ASCII letters only."""
    out: list[str] = []
    for ch in name:
        if ch in "_- ":
            continue
        if not out:
            out.append(ch.upper() if "a" <= ch <= "z" else ch)
        else:
            out.append(ch.lower() if "A" <= ch <= "Z" else ch)
    return "".join(out)


def _repeat_is_valid(node: _Node, n: int) -> bool:
    """`repeatIsValid`: nested counted repetitions multiply to at most 1000."""
    if isinstance(node, _Repeat) and node.counted:
        m = node.max
        if m == 0:
            return True
        if m < 0:
            m = node.min
        if m > n:
            return False
        if m > 0:
            n //= m
    if isinstance(node, _Repeat):
        return _repeat_is_valid(node.sub, n)
    if isinstance(node, (_Concat, _Alternate)):
        return all(_repeat_is_valid(sub, n) for sub in node.subs)
    return True


def _with(flags: _Flags, **change: bool) -> _Flags:
    return _Flags(**{**flags.__dict__, **change})


def _parse_int(s: str, j: int) -> tuple[int | None, int]:
    """`parseInt`: decimal digits with no leading zero; -1 when too big."""
    if j >= len(s) or not ("0" <= s[j] <= "9"):
        return None, j
    if j + 1 < len(s) and s[j] == "0" and "0" <= s[j + 1] <= "9":
        return None, j
    k = j
    while k < len(s) and "0" <= s[k] <= "9":
        k += 1
    n = 0
    for ch in s[j:k]:
        if n >= 100_000_000:
            n = -1
            break
        n = n * 10 + int(ch)
    return n, k


# --- the automaton ----------------------------------------------------------

# Instruction kinds, `syntax.InstOp`'s as far as a match needs them.
_RUNE, _EMPTY, _SPLIT, _MATCH = range(4)


class Program:
    """A compiled pattern: `syntax.Prog`, run by a Pike VM.

    `search` answers `regexp.MatchString`: whether the pattern matches anywhere
    in the text. The VM keeps one thread per instruction, so its time is linear
    in the text whatever the pattern.
    """

    def __init__(self, node: _Node) -> None:
        # Each instruction is (kind, arg, out, out1): a rune class's (los, ranges),
        # an assertion's op, or a split's second branch.
        self.insts: list[list] = [[_MATCH, None, -1, -1]]
        self.start = self._compile(node, 0)

    def _add(self, kind: int, arg: object, out: int, out1: int = -1) -> int:
        self.insts.append([kind, arg, out, out1])
        return len(self.insts) - 1

    def _compile(self, node: _Node, out: int) -> int:
        """Compile `node` so that, once matched, it continues at `out`."""
        if isinstance(node, _Class):
            los = tuple(lo for lo, _ in node.ranges)
            return self._add(_RUNE, (los, node.ranges), out)
        if isinstance(node, _Empty):
            return self._add(_EMPTY, node.op, out)
        if isinstance(node, _Concat):
            for sub in reversed(node.subs):
                out = self._compile(sub, out)
            return out
        if isinstance(node, _Alternate):
            entries = [self._compile(sub, out) for sub in node.subs]
            entry = entries[-1]
            for other in reversed(entries[:-1]):
                entry = self._add(_SPLIT, None, other, entry)
            return entry
        # _Repeat. The optional copies first, nested as Go writes x{2,5}:
        # xx(x(x(x)?)?)?, then the required ones before them.
        if node.max == -1:
            loop = self._add(_SPLIT, None, -1, out)
            body = self._compile(node.sub, loop)
            self.insts[loop][2] = body
            entry = loop if node.min == 0 else body
            required = node.min - 1 if node.min > 0 else 0
        else:
            entry = out
            for _ in range(node.max - node.min):
                body = self._compile(node.sub, entry)
                entry = self._add(_SPLIT, None, body, out)
            required = node.min
        for _ in range(required):
            entry = self._compile(node.sub, entry)
        return entry

    def search(self, text: str) -> bool:
        insts = self.insts
        n = len(text)
        current: list[int] = []
        for pos in range(n + 1):
            prev = text[pos - 1] if pos > 0 else ""
            nxt = text[pos] if pos < n else ""
            seen: set[int] = set()
            runes: list[int] = []
            stack = [*reversed(current), self.start]
            while stack:
                pc = stack.pop()
                if pc in seen:
                    continue
                seen.add(pc)
                kind, arg, out, out1 = insts[pc]
                if kind == _MATCH:
                    return True
                if kind == _RUNE:
                    runes.append(pc)
                elif kind == _SPLIT:
                    stack.append(out1)
                    stack.append(out)
                elif _holds(arg, pos, n, prev, nxt):
                    stack.append(out)
            if pos == n:
                break
            cp = ord(nxt)
            current = []
            for pc in runes:
                los, ranges = insts[pc][1]
                k = bisect.bisect_right(los, cp) - 1
                if k >= 0 and cp <= ranges[k][1]:
                    current.append(insts[pc][2])
        return False


def _is_word(ch: str) -> bool:
    return ch != "" and ch.isascii() and (ch.isalnum() or ch == "_")


def _holds(op: int, pos: int, n: int, prev: str, nxt: str) -> bool:
    """`syntax.EmptyOpContext`: which assertions hold between `prev` and `nxt`."""
    if op == BEGIN_TEXT:
        return pos == 0
    if op == END_TEXT:
        return pos == n
    if op == BEGIN_LINE:
        return pos == 0 or prev == "\n"
    if op == END_LINE:
        return pos == n or nxt == "\n"
    if op == WORD_BOUNDARY:
        return _is_word(prev) != _is_word(nxt)
    return _is_word(prev) == _is_word(nxt)  # NO_WORD_BOUNDARY


def parse(pattern: str) -> _Node:
    """The parse tree of `pattern`, or an error.

    `PatternInvalid` when Go refuses the pattern, `PatternUnsupported` when Go
    accepts it and this module cannot answer it exactly.
    """
    return _Parser(pattern).parse()


@functools.lru_cache(maxsize=1024)
def compile_re2(pattern: str) -> Program:
    """`GetCompiledRegex`: the compiled pattern, cached by its text."""
    return Program(parse(pattern))
