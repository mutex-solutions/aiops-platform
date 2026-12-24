# SPDX-License-Identifier: Apache-2.0
"""The fixture of a Python plugin's tests (ADR-041 decision 33; G4-D14).

``host(plugin=<dir>, against=<release>)`` is a context manager, and the pytest fixture
``host`` of :mod:`aiops_sdk.testing._plugin` yields the same callable. It finds the
binary of aiopsctl in the variable ``AIOPSCTL``, or else on the search path, runs
``plugin check <dir> --json`` against the release that ``against`` names, once, and
reads the report. ``run_conformance()`` passes when steps 4 and 5 of the report passed,
and otherwise fails the test with the report's one line per obligation
(07-c4-plugin-sdk.md:1236-1243, :1577-1578; ADR-063 decision 17).

``tenant`` and ``secrets`` seed the fakes that answer the callbacks of the run: the tenant
that it serves them under, ``default`` when absent, and the values by name that ``secrets``
holds in the scope of the plugin. ``calls(definition)`` lists the callbacks of a definition
that the run answered (ADR-041, the addition of 2026-12-23 under decision 35).

The module imports no pytest: ``_plugin.py`` is the one module of the package that does,
and it registers the fixture, so that no plugin image needs pytest (ADR-063 decision 33).
``plugin check`` runs no Python test, so the fixture cannot call itself (ADR-063 decision
54, readings 5 and 6). It needs neither a Go toolchain nor a container runtime.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import tempfile
from collections.abc import Mapping
from pathlib import Path

__all__ = ["Host", "host"]

# The steps of plugin check whose outcome run_conformance reads (ADR-041 decision 33).
CONFORMANCE_STEPS = (4, 5)


class Host:
    """One run of plugin check of a plugin directory: the report as read, and its steps."""

    def __init__(self, plugin: Path, command: list[str], code: int, stderr: str, report: dict) -> None:
        self.plugin = plugin
        self.command = command
        self.code = code
        self.stderr = stderr
        self.report = report

    def step(self, n: int) -> dict:
        """step returns step n of the report, 1 to 8."""
        return self.report["Steps"][n - 1]

    def calls(self, definition: str) -> list[tuple[str, ...]]:
        """calls returns the callbacks of definition that the run answered, in their order,
        each as the tenant and the string fields of its request. The report names the method
        of each, and shows a value of ``secrets`` as ``[secret]``."""
        calls = self.report.get("Calls") or []
        return [(c["Tenant"], *(c["Args"] or [])) for c in calls if c["Definition"] == definition]

    def run_conformance(self) -> None:
        """run_conformance fails the test unless steps 4 and 5 passed.

        It raises AssertionError with one line per obligation that the report names, and
        one line for a step that did not pass and named no obligation
        (ADR-041 decision 33; 07-c4-plugin-sdk.md:1577-1578).
        """
        lines: list[str] = []
        for n in CONFORMANCE_STEPS:
            step = self.step(n)
            if step["Outcome"] == "pass":
                continue
            said = False
            for d in step["Diagnostics"] or []:
                if d.get("Warning"):
                    continue
                said = True
                if step["Name"] == "conformance":
                    lines.append(d["Text"])
                else:
                    lines.append(f"step {n} {step['Name']}: {d['Text']}")
            if not said:
                lines.append(f"step {n} {step['Name']}: {step['Outcome']}")
        if lines:
            raise AssertionError("\n".join(lines))


def binary() -> str:
    """binary returns the command of aiopsctl: AIOPSCTL, or aiopsctl on the search path."""
    name = os.environ.get("AIOPSCTL") or shutil.which("aiopsctl")
    if not name:
        raise RuntimeError(
            "aiopsctl: set AIOPSCTL to its command, or put aiopsctl on the search path "
            "(ADR-041 decision 33)"
        )
    return name


class host:
    """host is the fixture: one run of plugin check of plugin, as a context manager."""

    def __init__(
        self,
        plugin: str | os.PathLike[str],
        *,
        against: str | os.PathLike[str] | None = None,
        tenant: str | None = None,
        secrets: Mapping[str, str] | None = None,
    ) -> None:
        self.plugin = Path(plugin)
        self.against = None if against is None else Path(against)
        seed = {"tenant": tenant, "secrets": None if secrets is None else dict(secrets)}
        self._seed = {k: v for k, v in seed.items() if v is not None}
        self._host: Host | None = None

    def __enter__(self) -> Host:
        if self._host is None:
            self._host = self._run()
        return self._host

    def __exit__(self, *exc: object) -> None:
        return None

    def _command(self) -> list[str]:
        command = [binary(), "plugin", "check", str(self.plugin), "--json"]
        if self.against is not None:
            command += ["--against", str(self.against)]
        return command

    def _run(self) -> Host:
        command = self._command()
        if not self._seed:
            return self._check(command)
        # A file of mode 0600, which the block removes: a secret on the command line is in the
        # list of processes, and one in the environment reaches the process of the plugin.
        with tempfile.NamedTemporaryFile("w", encoding="utf-8", suffix=".json") as seed:
            json.dump(self._seed, seed)
            seed.flush()
            return self._check([*command, "--seed", seed.name])

    def _check(self, command: list[str]) -> Host:
        done = subprocess.run(command, capture_output=True, text=True)
        try:
            report = json.loads(done.stdout)
        except json.JSONDecodeError as err:
            raise RuntimeError(
                f"{' '.join(command)}: no report of plugin check on its standard output: {err}\n{done.stderr}"
            ) from err
        return Host(self.plugin, command, done.returncode, done.stderr, report)
