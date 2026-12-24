"""The two ways the docs run the tooling: the installed `cpipes-contract` and `python -m`.

`pyproject.toml` installs `cpipes-contract` as `cpipes_contract.main:main`, and the docs and the
code's own comments also write `python -m cpipes_contract …`. Until 2026-12-20 the package had no
`__main__.py`, so that second form stopped with *No module named cpipes_contract.__main__*.
"""

from __future__ import annotations

import subprocess
import sys
import tomllib
from pathlib import Path

HERE = Path(__file__).parent


def test_the_installed_command_is_main():
    scripts = tomllib.loads((HERE / "pyproject.toml").read_text())["project"]["scripts"]
    assert scripts == {"cpipes-contract": "cpipes_contract.main:main"}


def test_python_dash_m_runs_main():
    run = subprocess.run(
        [sys.executable, "-m", "cpipes_contract", "check"],
        cwd=HERE, capture_output=True, text=True,
    )
    assert run.returncode == 0, run.stderr
    assert run.stdout.startswith("ok: ")


def test_python_dash_m_passes_the_exit_status(tmp_path):
    # `check --code` over an empty root finds no cited file, and main returns 1 rather than
    # raising, so this is the status `__main__` hands on, not one argparse exits with.
    run = subprocess.run(
        [sys.executable, "-m", "cpipes_contract", "check", "--code", str(tmp_path)],
        cwd=HERE, capture_output=True, text=True,
    )
    assert run.returncode == 1, (run.stdout, run.stderr)
