"""`python -m cpipes_contract`: the same command as the installed `cpipes-contract`.

`pyproject.toml`'s `[project.scripts]` installs `cpipes-contract` as `cpipes_contract.main:main`;
this module runs that function, so the docs' and the code comments' `python -m cpipes_contract …`
works in any environment where the package is importable.
"""

from cpipes_contract.main import main

raise SystemExit(main())
