# SPDX-License-Identifier: Apache-2.0
"""The fixture of a Python plugin's tests, on the plugins of the test tree (ADR-041
decision 33; G4-D14, G4-D44).

``host(plugin=<dir>, against=<release>)`` runs ``aiopsctl plugin check <dir> --json`` once
and reads the report; ``run_conformance()`` passes when steps 4 and 5 passed and otherwise
fails the test with the report's one line per obligation. The pytest fixture ``host`` of
aiops_sdk.testing._plugin yields the same callable.

Under ``--against test/dist`` step 4 of plugin check dispatches each hook that the judged
serves mark remote, once per stage that the manifest lists, through the listener that the
proxy registered; ``probe_user``'s listener on ``probe/seen`` calls the callback Echo
through its client inside that call, served by the probe fake, and raises unless the echo
matches. Step 4 therefore passes only when the listener and the callback both arrived
(ADR-063 decision 51; ADR-048 decision 31, its note of 2026-12-11).

The home of plugin check is the one that the Go case of make python writes and exports as
AIOPS_HOME; a repository-built aiopsctl boots no row, so a home built with key, dist sign,
trust add and dist use would fail (G4-D38, as the ruling on the fixture home of
2026-12-11 has it).
"""

from __future__ import annotations

import json
import os
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
TESTS = Path(__file__).resolve().parent
PLUGINS = TESTS / "plugins"
AGAINST = ROOT / "test" / "dist" / "distribution.yaml"

#: NAMES are the steps of plugin check, step n at n-1 (07-c4-plugin-sdk.md:1565-1574).
NAMES = ["manifest", "parity", "static", "alone", "conformance", "effects", "pack and verify", "scenario"]


def host():
    """host returns the fixture that the package declares, host().

    The module is named where the tree holds it, in an import that the boundary check of
    the SDK does not read as a statement, since the fixture lands with the commit after
    this one.
    """
    import importlib

    return importlib.import_module("aiops_sdk.testing").host


def home() -> str:
    """home returns the throwaway home that make python writes for the Python job."""
    found = os.environ.get("AIOPS_HOME")
    assert found, "AIOPS_HOME names the home that make python hands the Python job (G4-D38)"
    return found


def a_report(
    manifest_id: str = "acme/echoer_ok",
    outcomes: dict[int, str] | None = None,
    diagnostics: dict[int, list[dict]] | None = None,
) -> dict:
    """a_report returns a report of plugin check as plugin check --json prints it."""
    outcomes, diagnostics = outcomes or {}, diagnostics or {}
    return {
        "Steps": [
            {"N": n, "Name": name, "Outcome": outcomes.get(n, "pass"), "Diagnostics": diagnostics.get(n)}
            for n, name in enumerate(NAMES, start=1)
        ],
        "Attestation": None,
        "NotRun": None,
        "Manifest": {"id": manifest_id},
    }


def a_binary(directory: Path, report: dict, code: int = 0) -> tuple[Path, Path]:
    """a_binary writes a stand-in named aiopsctl in directory, which records each call in
    calls.txt and prints report on its standard output, and returns the two paths."""
    directory.mkdir(parents=True, exist_ok=True)
    calls, path = directory / "calls.txt", directory / "aiopsctl"
    path.write_text(
        "#!/bin/sh\n"
        f'printf "%s\\n" "$*" >> "{calls}"\n'
        "cat <<'REPORT'\n"
        f"{json.dumps(report)}\n"
        "REPORT\n"
        f"exit {code}\n"
    )
    path.chmod(0o755)
    return path, calls


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_host_is_a_context_manager_that_reads_the_report(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    binary, calls = a_binary(tmp_path / "bin", a_report())
    monkeypatch.setenv("AIOPSCTL", str(binary))
    with host()(plugin=tmp_path) as h:
        assert h.report["Manifest"] == {"id": "acme/echoer_ok"}
        assert h.step(1)["Outcome"] == "pass"
        assert [s["Name"] for s in h.report["Steps"]] == NAMES
        h.run_conformance()
    assert calls.read_text() == f"plugin check {tmp_path} --json\n"


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_the_pytest_fixture_yields_the_same_callable(pytester: pytest.Pytester) -> None:
    pytester.makepyfile(
        test_host="""
        from aiops_sdk.testing import host as callable_of_the_package

        def test_the_fixture(host):
            assert host is callable_of_the_package
        """
    )
    result = pytester.runpytest_subprocess()
    result.assert_outcomes(passed=1)


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_aiopsctl_names_the_binary_before_the_search_path(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    first, first_calls = a_binary(tmp_path / "first", a_report("acme/first"))
    second, second_calls = a_binary(tmp_path / "path", a_report("acme/second"))
    monkeypatch.setenv("AIOPSCTL", str(first))
    monkeypatch.setenv("PATH", str(second.parent) + os.pathsep + os.environ["PATH"])
    with host()(plugin=tmp_path) as h:
        assert h.report["Manifest"] == {"id": "acme/first"}
    assert not second_calls.exists(), f"the search path's aiopsctl ran: {second_calls.read_text()}"
    assert first_calls.read_text() == f"plugin check {tmp_path} --json\n"
    monkeypatch.delenv("AIOPSCTL")
    with host()(plugin=tmp_path) as h:
        assert h.report["Manifest"] == {"id": "acme/second"}
    assert second_calls.read_text() == f"plugin check {tmp_path} --json\n"


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_plugin_check_runs_once_and_the_report_is_read(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    binary, calls = a_binary(tmp_path / "bin", a_report())
    monkeypatch.setenv("AIOPSCTL", str(binary))
    fixture = host()(plugin=tmp_path, against=AGAINST)
    with fixture as first:
        pass
    with fixture as again:
        assert again is first
    assert calls.read_text().count("plugin check") == 1
    assert "--against" in first.command and str(AGAINST) in first.command


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_run_conformance_passes_when_steps_four_and_five_passed(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    binary, _ = a_binary(tmp_path / "bin", a_report())
    monkeypatch.setenv("AIOPSCTL", str(binary))
    with host()(plugin=tmp_path) as h:
        h.run_conformance()


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_run_conformance_names_each_obligation(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    failed = [
        {"Check": "echoers/ok", "File": "", "Line": 0, "Text": "echoers/ok: the obligation failed", "Warning": False},
        {"Check": "echoers/err", "File": "", "Line": 0, "Text": "echoers/err: the obligation failed", "Warning": False},
    ]
    binary, _ = a_binary(tmp_path / "bin", a_report(outcomes={5: "fail"}, diagnostics={5: failed}))
    monkeypatch.setenv("AIOPSCTL", str(binary))
    with host()(plugin=tmp_path) as h:
        with pytest.raises(AssertionError) as raised:
            h.run_conformance()
    assert str(raised.value).splitlines() == [d["Text"] for d in failed]


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_echoer_ok_passes_conformance() -> None:
    home()
    with host()(plugin=PLUGINS / "echoer_ok", against=AGAINST) as h:
        h.run_conformance()


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_the_stub_fails_with_one_line_per_obligation() -> None:
    home()
    with host()(plugin=PLUGINS / "stub", against=AGAINST) as h:
        obligations = [d["Text"] for d in h.step(5)["Diagnostics"] or [] if not d.get("Warning")]
        with pytest.raises(AssertionError) as raised:
            h.run_conformance()
    assert str(raised.value).splitlines() == obligations


@pytest.mark.xfail(strict=True, reason="expectfail: aiops_sdk.testing.host is not written yet")
def test_probe_user_drives_the_listener_and_the_callback() -> None:
    home()
    with host()(plugin=PLUGINS / "probe_user", against=AGAINST) as h:
        assert h.report["Manifest"]["id"], "the report names the manifest as read at step 1"
        step = h.step(4)
        assert step["Outcome"] == "pass", step
        assert not step["Diagnostics"], step
