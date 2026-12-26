# SPDX-License-Identifier: Apache-2.0
"""The suite of notifiers on the plugin, through the fixture (ADR-041 decision 33).

plugin check runs no Python test, so this one runs on the author's machine and on the
runner of the plugin's workflow: `pytest tests`. AIOPSCTL names the aiopsctl to run the
check, or else the program is on the search path, and the home it reads is the one the
workflow prepared.
"""

from aiops_sdk.testing import host


def test_conformance():
    """test_conformance runs the obligations of the registry on the plugin."""
    with host(plugin=".") as h:
        h.run_conformance()
