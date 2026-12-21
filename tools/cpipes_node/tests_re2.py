"""`re2.py`: Go's RE2 answers, Go's refusals, and the refusals that are this node's.

Every expected answer below is Go's, measured with `regexp.Compile` and
`MatchString` (Go 1.27) on 2026-12-20, and none was written by reading the Go
documentation. They are chosen where Python's `re` answers differently, so a
module that handed the pattern to `re` would fail most of them.
"""

from __future__ import annotations

import pytest

from cpipes_node import re2

KELVIN = "\u212a"
LONG_S = "\u017f"

#: (pattern, text, Go's MatchString).
GO_ANSWERS = [
    # The whole element, anchored; RE2's `$` is the end of the text, not a final newline.
    ("^[0-9]{3}$", "123", True),
    ("^[0-9]{3}$", "1234", False),
    ("^[0-9]{3}$", "123\n", False),
    ("end$", "end\n", False),
    ("end$", "the end", True),
    ("^0?[0-9]{3}$", "0123", True),
    ("^0?[0-9]{3}$", "12", False),
    # Perl classes are ASCII.
    ("\\d", "5", True),
    ("\\d", "\u0665", False),
    ("\\w+", "\u00e9", False),
    ("^\\s$", "\t", True),
    ("^\\s$", "\v", False),
    ("^\\s$", "\u00a0", False),
    ("[[:space:]]", "\v", True),
    # Word boundaries are ASCII.
    ("\\bA1\\b", "A1", True),
    ("\\bA1\\b", "xA1", False),
    ("\\bA1\\b", "A1-B", True),
    ("\\bA1\\b", "\u00e9A1", True),
    ("\\BA", "xA", True),
    ("\\BA", "-A", False),
    # Multi-line and dot.
    ("(?m)^b$", "a\nb\nc", True),
    ("(?m)^b$", "ab", False),
    ("(?m)^$", "a", False),
    ("(?m)^$", "a\n", True),
    ("(?m)^$", "\n", True),
    ("a.c", "a\nc", False),
    ("(?s)a.c", "a\nc", True),
    # Repetition, and a `{` that is no repetition is literal.
    ("x{,3}", "x{,3}", True),
    ("x{,3}", "xxx", False),
    ("a{2}", "a", False),
    ("a{2,}b", "aab", True),
    ("^a{1,2}$", "aaa", False),
    ("a{1000}", "a", False),
    # Escapes: `\12` is octal, not a backreference.
    ("\\12", "\n", True),
    ("\\12", "12", False),
    ("\\0", "\x00", True),
    ("\\x41\\x{42}", "AB", True),
    ("\\Q.*\\E", ".*", True),
    ("\\Q.*\\E", "ab", False),
    # POSIX classes are classes.
    ("[[:alpha:]]", ":", False),
    ("[[:alpha:]]", "a", True),
    ("[[:^digit:]]", "5", False),
    ("[^\\d\\s]", " ", False),
    ("[a-]", "-", True),
    ("[]a]", "]", True),
    # Case folding, KELVIN SIGN and LONG S included, negation after folding.
    ("(?i)abc", "aBc", True),
    ("(?i)k", KELVIN, True),
    ("(?i)s", LONG_S, True),
    ("(?i)[a-z]+$", KELVIN, True),
    ("(?i)[^k]", KELVIN, False),
    ("(?i)[^k]", "x", True),
    ("(?i)\\W", KELVIN, False),
    ("(?i)[[:upper:]]", LONG_S, True),
    ("(?i)[[:upper:]]", "1", False),
    # Flags last to the end of the group, across `|`, and clear with `-`.
    ("a(?i)b|c", "C", True),
    ("a(?i)b|c", "AB", False),
    ("(?i:a)b", "AB", False),
    ("(?i)a(?-i)b", "AB", False),
    ("(?U)a+?", "aaa", True),
    ("(?P<code>[A-Z])(?<n>[0-9])", "A1", True),
    # The RE2 form of a lookahead, from element-operators.md.
    ("^([A-Y][0-9A-Z]*|Z([0-9A-Y][0-9A-Z]*)?)$", "ZZ1", False),
    ("^([A-Y][0-9A-Z]*|Z([0-9A-Y][0-9A-Z]*)?)$", "ZA", True),
    # Edges Go accepts and `re` refuses or reads otherwise.
    ("^*a", "a", True),
    ("(?)a", "a", True),
    ("", "", True),
    ("a|", "b", True),
    ("()", "x", True),
    ("^(a*)*$", "", True),
    ("[\\x{10000}-\\x{10FFFF}]", "\U0001f600", True),
    ("\u00e9", "e", False),
]

#: Patterns Go's `regexp.Compile` refuses, so the operator fails and a default answers.
GO_REFUSES = [
    "(?!ZZ)",
    "(?=a)",
    "(?<=a)b",
    "(?<!a)b",
    "(a)\\1",
    "a**",
    "a*+",
    "a++",
    "a{1001}",
    "a{2,1}",
    "(a{1000}){1000}",
    "(a{40}){30}",
    "\\Z",
    "(?P=n)",
    "(?>a)",
    "*a",
    "(a",
    "a)",
    "[a",
    "[z-a]",
    "\\C",
    "\\q",
    "(?#c)",
    "\\8",
    "(?P<>a)",
    "(?i-)a",
    "[[:foo:]]",
    "a|*",
    "(*)",
    "\\",
    "\\x{110000}",
    "(?P<a-b>x)",
    "\\\u00e9",
    "[a-\\d]",
]

#: Patterns Go accepts and this node does not answer, each needing a Unicode table.
#: A class name is looked up as Go's `canonicalName` reads it: case, `_`, `-` and
#: spaces ignored, a category alias or a script, `Any`, `Assigned`, `ASCII`.
NOT_ANSWERED = [
    "\\pL",
    "\\p{Greek}",
    "[\\PL]",
    "\\p{greek}",
    "\\p{Letter}",
    "\\p{^Han}",
    "\\p{Old_Italic}",
    "\\p{old-italic}",
    "\\p{ascii}",
    "\\pN",
    "[\\P{Any}]",
    "\\p{ L u }",
    "\\p{Assigned}",
    "\\p{LC}",
    "\\p{lc}",
    "(?i)\u00e9",
    "(?i)[\u00e0-\u00ff]",
    "(?i)\\x{212a}",
]


@pytest.mark.parametrize(("pattern", "text", "expected"), GO_ANSWERS)
def test_a_pattern_answers_as_go_does(pattern, text, expected):
    assert re2.compile_re2(pattern).search(text) is expected


@pytest.mark.parametrize("pattern", GO_REFUSES)
def test_a_pattern_go_refuses_is_refused_as_invalid(pattern):
    with pytest.raises(re2.PatternInvalid):
        re2.compile_re2(pattern)


#: (pattern, Go's error after `error parsing regexp: `), measured with
#: `regexp.Compile` (Go 1.27.5) on 2026-12-20. Go names the whole pattern only
#: for a parenthesis that does not pair; every other error names the part it is
#: about, and a nested repetition names both operators. A differential of 30,000
#: random patterns over these characters found no other difference in the text
#: of an error. A Unicode class whose name Go does not know is Go's
#: `invalid character class range` (since 2026-12-20; it was refused as
#: unsupported), measured over 21,173 patterns naming classes: no difference
#: but where `(?i)` meets a non-ASCII character first. That one is deferred too
#: since 2026-12-20, so the pattern's own error wins: measured over 30,000
#: patterns starting `(?i)` and naming non-ASCII characters, 23,505 of them
#: ones Go refuses, no difference (6,463 before).
GO_ERRORS = [
    ("\\p{Foo}", "invalid character class range: `\\p{Foo}`"),
    ("a\\P{^Nope}b", "invalid character class range: `\\P{^Nope}`"),
    ("\\pX", "invalid character class range: `\\pX`"),
    ("\\p", "invalid character class range: `\\p`"),
    ("[\\p{Greekk}]", "invalid character class range: `\\p{Greekk}`"),
    ("\\p{Greek", "invalid character class range: `\\p{Greek`"),
    ("[a\\p{Latin", "invalid character class range: `\\p{Latin`"),
    ("\\p{}", "invalid character class range: `\\p{}`"),
    ("\\p{^}", "invalid character class range: `\\p{^}`"),
    # A class Go knows does not hide a later error: Go refuses the pattern.
    ("\\p{L}x\\p{Qq}", "invalid character class range: `\\p{Qq}`"),
    ("\\pN(a", "missing closing ): `\\pN(a`"),
    ("[\\p{L}", "missing closing ]: `[\\p{L}`"),
    ("\\p{L}{2000}", "invalid repeat count: `{2000}`"),
    # Nor does a non-ASCII character under (?i).
    ("(?i)\u00e9(", "missing closing ): `(?i)\u00e9(`"),
    ("(?i)\u00e9{2000}", "invalid repeat count: `{2000}`"),
    ("(?i)(\u00e9{10}){200}", "invalid repeat count: `{200}`"),
    ("(?i)[\u00e9-\u00ff", "missing closing ]: `[\u00e9-\u00ff`"),
    ("(?i)[\u00e0-\u00ff]**", "invalid nested repetition operator: `**`"),
    ("(?i)\u00e9\\q", "invalid escape sequence: `\\q`"),
    ("(?i)\\x{212a})", "unexpected ): `(?i)\\x{212a})`"),
    ("(?i)\u00e9\\p{Foo}", "invalid character class range: `\\p{Foo}`"),
    ("a**", "invalid nested repetition operator: `**`"),
    ("a*+", "invalid nested repetition operator: `*+`"),
    ("a*?+", "invalid nested repetition operator: `*?+`"),
    ("a+?*?", "invalid nested repetition operator: `+?*?`"),
    ("xa{2}{3}", "invalid nested repetition operator: `{2}{3}`"),
    ("a{2}*", "invalid nested repetition operator: `{2}*`"),
    ("a*{2}", "invalid nested repetition operator: `*{2}`"),
    ("(a**)", "invalid nested repetition operator: `**`"),
    ("ab??*", "invalid nested repetition operator: `??*`"),
    ("a{2}?{3}", "invalid nested repetition operator: `{2}?{3}`"),
    ("a{100}{100}", "invalid nested repetition operator: `{100}{100}`"),
    ("*", "missing argument to repetition operator: `*`"),
    ("+a", "missing argument to repetition operator: `+`"),
    ("a|*", "missing argument to repetition operator: `*`"),
    ("(*)", "missing argument to repetition operator: `*`"),
    ("(?:*)", "missing argument to repetition operator: `*`"),
    ("{2}", "missing argument to repetition operator: `{2}`"),
    ("a{2,1}", "invalid repeat count: `{2,1}`"),
    ("a{1001}", "invalid repeat count: `{1001}`"),
    ("a{2}{1001}", "invalid repeat count: `{1001}`"),
    ("(a{100}){100}", "invalid repeat count: `{100}`"),
    ("((a{10}){10}){11}", "invalid repeat count: `{11}`"),
    ("a{0,1001}", "invalid repeat count: `{0,1001}`"),
    ("(a{2}){501}?", "invalid repeat count: `{501}?`"),
    ("a)", "unexpected ): `a)`"),
    ("(a", "missing closing ): `(a`"),
    ("a(?:b", "missing closing ): `a(?:b`"),
    ("[a-", "missing closing ]: `[a-`"),
    ("x[]", "missing closing ]: `[]`"),
    ("b[ac", "missing closing ]: `[ac`"),
    ("a[b-a]", "invalid character class range: `b-a`"),
    ("[[:foo:]]", "invalid character class range: `[:foo:]`"),
    ("[[:^foo:]]", "invalid character class range: `[:^foo:]`"),
    ("a\\", "trailing backslash at end of expression: ``"),
    ("\\C", "invalid escape sequence: `\\C`"),
    ("a\\1", "invalid escape sequence: `\\1`"),
    ("\\8", "invalid escape sequence: `\\8`"),
    ("a{2}x\\q", "invalid escape sequence: `\\q`"),
    ("\\x", "invalid escape sequence: `\\x`"),
    ("\\xg1", "invalid escape sequence: `\\xg1`"),
    ("a\\x1", "invalid escape sequence: `\\x1`"),
    ("\\x{", "invalid escape sequence: `\\x{`"),
    ("\\x{}", "invalid escape sequence: `\\x{}`"),
    ("\\x{zz}", "invalid escape sequence: `\\x{z`"),
    ("\\x{110000}", "invalid escape sequence: `\\x{110000`"),
    ("[a-\\q]", "invalid escape sequence: `\\q`"),
    ("[\\x{110000}]", "invalid escape sequence: `\\x{110000`"),
    ("a(?P<nb", "invalid named capture: `(?P<nb`"),
    ("(?P<1-a>x)", "invalid named capture: `(?P<1-a>`"),
    ("(?P<>x)", "invalid named capture: `(?P<>`"),
    ("(?<a b>x)", "invalid named capture: `(?<a b>`"),
    ("a(?zb)", "invalid or unsupported Perl syntax: `(?z`"),
    ("(?i", "invalid or unsupported Perl syntax: `(?i`"),
    ("(?i-)", "invalid or unsupported Perl syntax: `(?i-)`"),
    ("(?--i)", "invalid or unsupported Perl syntax: `(?--`"),
    ("(?P=a)", "invalid or unsupported Perl syntax: `(?P`"),
]


@pytest.mark.parametrize(("pattern", "message"), GO_ERRORS)
def test_a_refusal_names_what_go_names(pattern, message):
    with pytest.raises(re2.PatternInvalid) as caught:
        re2.compile_re2(pattern)
    assert str(caught.value) == f"error parsing regexp: {message}"


@pytest.mark.parametrize("pattern", NOT_ANSWERED)
def test_a_pattern_needing_a_unicode_table_is_not_answered(pattern):
    with pytest.raises(re2.PatternUnsupported):
        re2.compile_re2(pattern)


@pytest.mark.parametrize(
    ("pattern", "names"),
    [
        ("(?i)\u00e9\\pL", "non-ASCII"),
        ("\\pL(?i)\u00e9", "Unicode class"),
        ("(?i)[a\u00e9]\\p{Greek}", "non-ASCII"),
    ],
)
def test_the_first_construct_not_answered_is_the_one_named(pattern, names):
    with pytest.raises(re2.PatternUnsupported, match=names):
        re2.compile_re2(pattern)


def test_a_pattern_too_large_to_be_sure_of_is_not_answered():
    # Go compiles it (101,000 instructions against its 3,355,443); this module
    # refuses well below Go's limit rather than estimate near it.
    with pytest.raises(re2.PatternUnsupported, match="maxSize"):
        re2.compile_re2("a{1000}" * 101)
    assert re2.compile_re2("a{1000}" * 2).search("a" * 2000) is True


def test_matching_is_linear_where_backtracking_is_exponential():
    # Python's `re` takes exponential time here; a Pike VM does not.
    program = re2.compile_re2("^(a*)*b$")
    assert program.search("a" * 5000) is False
    assert program.search("a" * 5000 + "b") is True


def test_a_compiled_pattern_is_cached_by_its_text():
    assert re2.compile_re2("^[A-Z]$") is re2.compile_re2("^[A-Z]$")


def test_every_class_name_go_knows_is_known_and_its_variants_too():
    """`unicode_names.NAMES` is Go's lookup, canonical; a variant of each name
    that `canonicalName` folds to it is a class Go answers."""
    from cpipes_node.unicode_names import NAMES

    assert len(NAMES) == 257
    for name in NAMES:
        for spelling in (name, name.lower(), name.upper(), "_" + name, " ".join(name)):
            with pytest.raises(re2.PatternUnsupported):
                re2.compile_re2(f"\\p{{{spelling}}}")
