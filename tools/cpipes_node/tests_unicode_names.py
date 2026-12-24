"""`unicode_names.py` against the Go toolchain on PATH: the table must not drift.

The table is the set of `\\p{name}` names Go's `regexp/syntax` accepts, taken from
one Go release, and that set follows `unicode.Version`: a Go upgrade that moves
to a new Unicode version adds scripts. A name Go accepts and the table lacks is
refused by `re2.py` as **invalid**, so the expression's `default` answers where
Go counts; a name the table keeps and Go dropped is refused as unsupported where
Go lets the `default` answer.

`unicode_names_go/main.go` prints Go's set. This test compares the two and skips,
with the reason, when `go` is not on PATH.
"""

from __future__ import annotations

import shutil
import subprocess

import pytest

from conftest import JETSTORE_ROOT
from cpipes_node import unicode_names

GO = shutil.which("go")


def _go_names() -> tuple[str, set[str]]:
    """Go's Unicode version and the canonical names it accepts."""
    run = subprocess.run(
        [GO, "run", "./tools/cpipes_node/unicode_names_go"],
        cwd=JETSTORE_ROOT,
        capture_output=True,
        text=True,
        timeout=600,
        check=False,
    )
    assert run.returncode == 0, f"go run failed:\n{run.stderr}"
    header, *names = run.stdout.splitlines()
    word, version, _toolchain = header.split()
    assert word == "unicode", header
    return version, set(names)


@pytest.mark.skipif(GO is None, reason="go is not on PATH: the table is checked against Go")
def test_the_table_is_the_names_go_accepts():
    version, names = _go_names()
    missing = sorted(names - unicode_names.NAMES)
    extra = sorted(unicode_names.NAMES - names)
    regenerate = (
        "regenerate cpipes_node/unicode_names.py from "
        "`go run ./tools/cpipes_node/unicode_names_go` and update UNICODE_VERSION"
    )
    assert not missing and not extra, (
        f"Go (Unicode {version}) accepts {missing} the table lacks, and the table "
        f"has {extra} Go does not accept: {regenerate}"
    )
    assert version == unicode_names.UNICODE_VERSION, (
        f"Go is at Unicode {version}, the table at {unicode_names.UNICODE_VERSION}: "
        f"{regenerate}"
    )
