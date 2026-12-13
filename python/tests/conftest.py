# SPDX-License-Identifier: Apache-2.0
"""The tests of the Python job: their search path, and the home of plugin check (G4-D46).

pytest runs under -I, which ignores PYTHONPATH, so this file puts tests/ and each
tests/plugins/<p> on sys.path, and sets PYTHONPATH to python/tests when the variable is
absent, so that every process the tests start inherits it: aiopsctl, its step-4
`python -m <package>`, aiops-sdk, and the Go cross tests and the harness (G4-D46).

It builds no home. plugin check reads the home that the Go case of make python writes into
$(PYLOCAL)/home and exports as AIOPS_HOME, and a test reads that variable; a
repository-built aiopsctl boots no row, so a home built here with key, dist sign, trust
add and dist use would fail, and that reading of G4-D38 is not taken (the ruling on the
fixture home of 2026-12-11).
"""

from __future__ import annotations

import os
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent


def _paths() -> None:
    """_paths puts tests/ and each plugin of the test tree on the search path, and sets
    PYTHONPATH when it is absent, for the processes that the tests start."""
    os.environ.setdefault("PYTHONPATH", str(HERE))
    roots = [HERE] + sorted(p for p in (HERE / "plugins").glob("*") if p.is_dir())
    for p in roots:
        if str(p) not in sys.path:
            sys.path.insert(0, str(p))


_paths()
