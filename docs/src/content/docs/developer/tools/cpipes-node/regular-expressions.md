---
title: Regular expressions in the Python node
description: How the Python node reads COUNT_MATCHING_REGEX's pattern as Go's RE2 and not as Python's re, what it refuses, and why it uses no regular expression library.
kind: explanation
sidebar:
  order: 4
---

**Added 2026-12-20.** `COUNT_MATCHING_REGEX` takes a pattern in Go's RE2 syntax
([Counting array elements in an expression](/docs/developer/compute-pipes/element-operators/)), and
Python's `re` is not RE2. Handed to `re`, many patterns would give another count with nothing to say
so: `\d`, `\w`, `\s` and `\b` are ASCII in RE2 and Unicode in `re`; `$` is the end of the text in RE2
and also the place before a final newline in `re`; `x{,3}` is literal text in RE2 and a repetition in
`re`; `\12` is an octal escape in RE2 and a backreference in `re`; `[[:alpha:]]` is a class in RE2
only; and `re` accepts lookahead, backreferences and possessive quantifiers, which RE2 refuses, so a
pattern the Go operator fails on would be counted.

## How the node reads a pattern

`cpipes_node/re2.py` uses no regular expression library and adds no dependency. It parses the pattern
as Go's `regexp/syntax` parser does, compiles it to an automaton, and runs it as a Pike VM, the way
RE2 answers a match: in time linear in the text, where `re` can take exponential time on a pattern
such as `(a*)*b`. Every class is a list of code point ranges, case folding included.

Its answers are Go's: checked on 2026-12-20 against `regexp.MatchString` (Go 1.27) over 430,000
generated patterns (some 275,000 of them ones Go accepts), each on a dozen texts, with no difference, and pinned in `tests_re2.py` by a table
of Go's answers chosen where `re` answers otherwise.

## What it refuses

A pattern Go refuses is refused here too, as an error, so the expression's `default` answers, as in
Go. That includes nested counted repeats whose counts multiply past 1000, as `(a{40}){30}` does
(`repeatIsValid` in Go's `regexp/syntax`, `_repeat_is_valid` in `re2.py`).

**The error is Go's, word for word** (since 2026-12-20): it names the part of the pattern Go names,
and the whole pattern only for a parenthesis that does not pair. A nested repetition names both
operators, `` invalid nested repetition operator: `**` `` for `a**`, an escape names the escape as
far as Go read it, and a class range names the range. Measured against `regexp.Compile` (Go 1.27.5)
over 30,000 generated patterns, with no difference besides the `\p` and `\P` below, which Go refuses
when the class name is not one of its tables.

**A Unicode class whose name Go does not know is refused as invalid, with Go's error** (since
2026-12-20; until then it was refused as not evaluated, which ended the run where Go lets the
`default` answer): `` invalid character class range: `\p{Foo}` ``. The node reads the name as Go's
`parseUnicodeClass` does (one letter, or up to the next `}`, a leading `^` dropped) and looks it up
after Go's `canonicalName`, which ignores case, `_`, `-` and spaces, in `unicode_names.NAMES`: the
257 names Go 1.27.5 accepts (Unicode 17.0.0), its categories, scripts, category aliases, `Any`,
`Assigned` and `ASCII`. Measured against `regexp.Compile` over 10,419 patterns naming classes,
6,526 of them ones Go accepts: no difference. That table follows Go's Unicode version and is
regenerated when the toolchain's changes. **`tests_unicode_names.py` says when** (since
2026-12-20): it runs `go run ./tools/cpipes_node/unicode_names_go`, which prints the names Go's
`regexp/syntax` accepts and Go's `unicode.Version`, and fails when either differs from the table,
naming the names gained and lost. It skips, saying so, when `go` is not on `PATH`. On a Go upgrade
that keeps Unicode 17.0.0 it passes; on one that moves to a new Unicode version it fails until the
table and `UNICODE_VERSION` are regenerated from that program's output.

Three kinds of pattern Go accepts are refused as **not evaluated by this node**, because an exact
answer needs Unicode tables Python does not have:

| Pattern | Why |
|---|---|
| `\p{…}`, `\P{…}` naming a class Go knows | the Unicode classes |
| a non-ASCII character under `(?i)`, as a literal or in a class range | Go folds it by Unicode's simple case folding (for ASCII letters the node folds exactly, KELVIN SIGN and LONG S included) |
| a pattern near Go's size or nesting limits | the node refuses well below them rather than estimate near them |

**A refusal waits for the whole pattern to parse** (since 2026-12-20 for a non-ASCII character
under `(?i)`; the `\p` classes before it), so a pattern Go refuses is refused as invalid with Go's
error, as `` missing closing ): `(?i)é(` `` and `` invalid repeat count: `{2000}` `` for
`(?i)é{2000}`, and the `default` answers as in Go. Measured against `regexp.Compile` (Go 1.27.5) over
30,000 generated patterns starting `(?i)` and naming non-ASCII characters, 23,505 of them ones Go
refuses: no difference, where 6,463 had been refused as not evaluated, ending the run. When a
pattern holds more than one construct the node does not evaluate, the first one is named.

**No `default` answers a refusal**: Go would have counted, and a default would be a different count. A
constant pattern is refused when the graph is built; one read from a column is refused at the row
that carries it, and stops the run.
