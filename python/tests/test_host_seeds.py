# SPDX-License-Identifier: Apache-2.0
"""The seeds of the fixture of a Python plugin's tests and its calls() (ADR-041, the addition
of 2026-12-23 under decision 35; ADR-064 decision 51).

``host(plugin, tenant=..., secrets=...)`` hands the two seeds to ``plugin check --seed`` in a
file of mode 0600 that it removes, and ``calls(definition)`` lists the callbacks of a
definition that the run answered, each as the tenant and the string fields of the request.
"""

from __future__ import annotations

import json
import os
from pathlib import Path

import pytest

from aiops_sdk.testing import host
from test_fixture import AGAINST, PLUGINS, a_report, home

TOKEN = "s3cret-value"


def a_binary(directory: Path, report: dict) -> Path:
    """a_binary writes a stand-in named aiopsctl in directory that keeps its arguments, the
    path of the seed, its mode and its content, and prints report."""
    path = directory / "aiopsctl"
    path.write_text(
        "#!/bin/sh\n"
        f'printf "%s\\n" "$*" >> "{directory}/calls.txt"\n'
        'while [ $# -gt 0 ]; do\n'
        f'  if [ "$1" = --seed ]; then echo "$2" > "{directory}/path"; stat -c %a "$2" > "{directory}/mode"; cat "$2" > "{directory}/seed"; fi\n'
        "  shift\n"
        "done\n"
        f"cat <<'REPORT'\n{json.dumps(report)}\nREPORT\n"
    )
    path.chmod(0o755)
    return path


def test_the_seeds_go_in_a_file_that_is_removed(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    report = a_report()
    report["Calls"] = [
        {"Definition": "secrets", "Tenant": "acme", "Method": "Get", "Args": ["api-token"]},
        {"Definition": "metrics", "Tenant": "acme", "Method": "Export", "Args": None},
        {"Definition": "secrets", "Tenant": "acme", "Method": "Get", "Args": ["other"]},
    ]
    monkeypatch.setenv("AIOPSCTL", str(a_binary(tmp_path, report)))
    with host(plugin=tmp_path, tenant="acme", secrets={"api-token": TOKEN}) as h:
        assert h.calls("secrets") == [("acme", "api-token"), ("acme", "other")]
        assert h.calls("metrics") == [("acme",)]
        assert h.calls("kv") == []
    assert json.loads((tmp_path / "seed").read_text()) == {"tenant": "acme", "secrets": {"api-token": TOKEN}}
    assert (tmp_path / "mode").read_text() == "600\n"
    assert not os.path.exists((tmp_path / "path").read_text().strip()), "the fixture leaves the seed"
    assert TOKEN not in (tmp_path / "calls.txt").read_text(), "a secret is on the command line"


def test_no_seed_is_no_flag(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("AIOPSCTL", str(a_binary(tmp_path, a_report())))
    with host(plugin=tmp_path) as h:
        assert h.calls("secrets") == []
    assert (tmp_path / "calls.txt").read_text() == f"plugin check {tmp_path} --json\n"
    with host(plugin=tmp_path, tenant="acme"):
        pass
    assert json.loads((tmp_path / "seed").read_text()) == {"tenant": "acme"}


def test_host_seeds_and_calls() -> None:
    """The sketch of 07-c4-plugin-sdk.md section 6, on the plugin secrets_user."""
    home()
    with host(plugin=PLUGINS / "secrets_user", against=AGAINST, tenant="acme", secrets={"api-token": TOKEN}) as h:
        h.run_conformance()
        assert h.calls("secrets") == [("acme", "api-token")]
        assert h.calls("tenants") == [("acme",)]
        assert h.calls("kv") == [("acme", "session-acme-[secret]")]
        assert [c["Method"] for c in h.report["Calls"]] == ["Get", "Info", "Set"]
        assert TOKEN not in json.dumps(h.report) + h.stderr
        assert not os.path.exists(h.command[h.command.index("--seed") + 1])


def test_a_run_with_no_seed_fails_and_lists_its_calls() -> None:
    home()
    with host(plugin=PLUGINS / "secrets_user", against=AGAINST) as h:
        with pytest.raises(AssertionError):
            h.run_conformance()
        assert h.calls("secrets") == [("default", "api-token")]
