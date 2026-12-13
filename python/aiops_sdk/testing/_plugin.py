# SPDX-License-Identifier: Apache-2.0
"""The pytest11 entry point of aiops-sdk: the fixture named host (ADR-041 decision 33; G4-D14).

This is the one module of the package that imports pytest, so the SDK that a plugin image
carries needs it not (ADR-063 decision 33). The fixture yields the callable
``aiops_sdk.testing.host`` itself, so a test writes
``with host(plugin=..., against=...) as h: h.run_conformance()``, and neither a fixture
only nor a context manager only closes the way back (ADR-041 decision 33, the addition of
2026-12-11 under it).
"""

from __future__ import annotations

import pytest

from aiops_sdk.testing import host as _host


@pytest.fixture(name="host")
def host_fixture():
    """host_fixture yields the same callable as aiops_sdk.testing.host."""
    return _host
