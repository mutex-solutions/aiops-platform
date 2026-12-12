# SPDX-License-Identifier: Apache-2.0
"""The build of aiops-sdk, by the in-tree backend (ADR-063 decision 35; G4-D5).

Every case here reads the distribution that the Python job installed: the backend builds a
wheel and an sdist, the metadata is read back from the installed dist-info, and the rule of
ADR-041 decision 34 is checked over python/tests/data/versions.json, the same case file that
the Go mapping of the templates reads.
"""

from __future__ import annotations

import base64
import hashlib
import importlib.metadata
import json
import os
import shutil
import subprocess
import sys
import zipfile
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]


def backend():
    """backend loads the in-tree backend from python/_build, where pyproject names it.

    It is loaded by its path: the module is no importable name of the distribution, which
    U2 reads over python/, and only the build tool loads it.
    """
    import importlib.util

    spec = importlib.util.spec_from_file_location("aiops_sdk_backend", ROOT / "_build" / "backend.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def entries(path: Path) -> list[str]:
    """entries lists the member names of a wheel or of an sdist."""
    if path.suffix == ".whl":
        with zipfile.ZipFile(path) as zf:
            return zf.namelist()
    import tarfile

    with tarfile.open(path) as tf:
        return tf.getnames()


def test_the_backend_builds_a_wheel_and_an_sdist_without_tests(tmp_path):
    mod = backend()
    wheel = tmp_path / mod.build_wheel(str(tmp_path))
    sdist = tmp_path / mod.build_sdist(str(tmp_path))
    assert wheel.name == "aiops_sdk-0.0.0-py3-none-any.whl"
    assert sdist.name == "aiops_sdk-0.0.0.tar.gz"
    for path in (wheel, sdist):
        names = entries(path)
        assert "aiops_sdk/__init__.py" in names or any(n.endswith("/aiops_sdk/__init__.py") for n in names)
        assert not [n for n in names if "/tests/" in n or n.startswith("tests/")], path.name
    with zipfile.ZipFile(wheel) as zf:
        assert "aiops_sdk-0.0.0.dist-info/METADATA" in zf.namelist()


def test_the_installed_metadata():
    md = importlib.metadata.metadata("aiops-sdk")
    assert md["Name"] == "aiops-sdk"
    assert md["Version"] == "0.0.0"
    assert md["Requires-Python"] == "==3.12.*"
    assert md["License-Expression"] == "Apache-2.0"
    requires = md.get_all("Requires-Dist") or []
    for want in (
        "grpcio==1.85.4",
        "protobuf==7.36.2",
        "typing-extensions==4.16.0",
        'pytest==9.2.0; extra == "testing"',
    ):
        assert want in requires, (want, requires)
    files = md.get_all("License-File") or []
    assert "LICENSE" in files and "NOTICE" in files
    assert [f for f in files if f.startswith("THIRD_PARTY_LICENSES/")]


def test_the_entry_points():
    eps = importlib.metadata.entry_points()
    scripts = {e.name: e.value for e in eps.select(group="console_scripts") if e.name == "aiops-sdk"}
    assert scripts == {"aiops-sdk": "aiops_sdk._cli:main"}
    plugin = {e.name: e.value for e in eps.select(group="pytest11") if e.name == "aiops_sdk"}
    assert plugin == {"aiops_sdk": "aiops_sdk.testing._plugin"}


def test_record_hashes_and_two_equal_builds(tmp_path):
    mod = backend()
    first, second = tmp_path / "one", tmp_path / "two"
    first.mkdir()
    second.mkdir()
    mod.build_wheel(str(first))
    mod.build_wheel(str(second))
    mod.build_sdist(str(first))
    mod.build_sdist(str(second))
    for name in ("aiops_sdk-0.0.0-py3-none-any.whl", "aiops_sdk-0.0.0.tar.gz"):
        assert (first / name).read_bytes() == (second / name).read_bytes(), name
    with zipfile.ZipFile(first / "aiops_sdk-0.0.0-py3-none-any.whl") as zf:
        record = zf.read("aiops_sdk-0.0.0.dist-info/RECORD").decode().splitlines()
        for line in record:
            member, digest = line.split(",")[0], line.split(",")[1]
            if not digest:
                continue
            want = base64.urlsafe_b64encode(hashlib.sha256(zf.read(member)).digest()).rstrip(b"=").decode()
            assert digest == "sha256=" + want, member


def test_the_release_rule():
    mod = backend()
    cases = json.loads((Path(__file__).parent / "data" / "versions.json").read_text())["cases"]
    for case in cases:
        release = case["release"]
        if case.get("refused"):
            with pytest.raises(mod.BackendError):
                _version_with(mod, release)
        else:
            assert _version_with(mod, release) == case["version"], release


@pytest.mark.xfail(strict=True, reason="expectfail: python-env reuses a nonempty but incomplete wheelhouse")
@pytest.mark.parametrize("damage", ["missing", "corrupt"])
def test_python_env_repairs_an_incomplete_wheelhouse(tmp_path, damage):
    """A matching stamp does not prove that the shared cache still holds every wheel."""
    cache = Path(sys.base_prefix).parent
    pins = hashlib.sha256((ROOT / "constraints.txt").read_bytes()).hexdigest()[:16]
    source = cache / f"wheelhouse-{pins}"
    wheels = shutil.copytree(source, tmp_path / "wheels")
    local = tmp_path / "local"

    def prepare():
        # Only the download may use this local source. No index or user pip cache is needed.
        env = {k: v for k, v in os.environ.items() if not k.startswith("PIP_")}
        env.update(PIP_NO_INDEX="1", PIP_FIND_LINKS=str(source), PIP_NO_CACHE_DIR="1", PIP_CONFIG_FILE=os.devnull)
        subprocess.run(
            ["make", "-s", "python-env", f"PYDIR={cache}", f"WHEELHOUSE={wheels}", f"PYLOCAL={local}"],
            cwd=ROOT.parent, env=env, check=True,
        )

    prepare()
    wheel = next(wheels.glob("typing_extensions-*.whl"))
    if damage == "missing":
        wheel.unlink()
    else:
        wheel.write_bytes(b"incomplete download")
        (local / "stamp").unlink()
    prepare()
    assert wheel.is_file() and wheel.read_bytes() == (source / wheel.name).read_bytes()


def _version_with(mod, release: str) -> str:
    """_version_with runs the backend's version rule with AIOPS_RELEASE set to release."""
    old = os.environ.get("AIOPS_RELEASE")
    os.environ["AIOPS_RELEASE"] = release
    try:
        return mod.version()
    finally:
        if old is None:
            del os.environ["AIOPS_RELEASE"]
        else:
            os.environ["AIOPS_RELEASE"] = old
