# SPDX-License-Identifier: Apache-2.0
"""The in-tree PEP 517 backend of aiops-sdk (ADR-063 decision 35; G4-D5).

It builds a universal wheel and an sdist of the distribution on the standard library
alone, so no third-party item enters to build it: ``requires = []`` in pyproject.toml, and
pip runs it with ``--no-build-isolation --no-index``. Neither file it writes holds
``tests/`` (ADR-048 decision 31: no built package holds the test definition). The version
is ``0.0.0``, or the release that ``AIOPS_RELEASE`` names, mapped by ADR-041 decision 34:
the leading ``v`` is dropped, and ``-alpha.N``, ``-beta.N`` and ``-rc.N`` become ``aN``,
``bN`` and ``rcN``. Any other form fails the build.

The case file ``tests/data/versions.json`` holds the cases of that rule, and the Go mapping
of the templates, ``internal/authoring``'s PyVersion, reads the same file, so the two
implementations cannot drift (G4-D5).
"""

from __future__ import annotations

import base64
import gzip
import hashlib
import io
import os
import re
import tarfile
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
NAME = "aiops-sdk"
MODULE = "aiops_sdk"
TEXTS = ("LICENSE", "NOTICE", "THIRD_PARTY_LICENSES")
TAG = "py3-none-any"
# SOURCE_DATE_EPOCH keeps a build reproducible: every entry of the wheel and of the sdist
# carries the same time, so two builds of one tree are byte-equal.
EPOCH = 1_704_067_200  # 2024-01-01T00:00:00Z

REQUIRES = ("grpcio==1.85.4", "protobuf==7.36.2", "opentelemetry-proto==1.46.2", "typing-extensions==4.16.0")
TESTING = "pytest==9.2.0"

_RELEASE = re.compile(r"^v(\d+)\.(\d+)\.(\d+)(?:-(alpha|beta|rc)\.(\d+))?$")
_SUFFIX = {"alpha": "a", "beta": "b", "rc": "rc"}


class BackendError(Exception):
    """A build that the rules of the distribution refuse."""


def version() -> str:
    """The version of this build: 0.0.0, or AIOPS_RELEASE mapped by ADR-041 decision 34."""
    release = os.environ.get("AIOPS_RELEASE", "").strip()
    if not release:
        return "0.0.0"
    m = _RELEASE.match(release)
    if m is None:
        raise BackendError(f"AIOPS_RELEASE {release!r} is no release of the form vX.Y.Z, vX.Y.Z-alpha.N, vX.Y.Z-beta.N or vX.Y.Z-rc.N")
    major, minor, patch, kind, number = m.groups()
    out = f"{major}.{minor}.{patch}"
    if kind is not None:
        out += f"{_SUFFIX[kind]}{number}"
    return out


def _license_files() -> list[Path]:
    """The licence files that the distribution carries, in a stable order."""
    files = []
    for name in TEXTS:
        path = ROOT / name
        if path.is_dir():
            files += sorted(p for p in path.iterdir() if p.is_file())
        elif path.is_file():
            files.append(path)
    return files


def _metadata(v: str) -> bytes:
    lines = [
        "Metadata-Version: 2.4",
        f"Name: {NAME}",
        f"Version: {v}",
        "Summary: The Python SDK of the aiops-platform plugin system",
        "Requires-Python: ==3.12.*",
        "License-Expression: Apache-2.0",
        "License-File: LICENSE",
        "License-File: NOTICE",
    ]
    lines += [f"License-File: THIRD_PARTY_LICENSES/{p.name}" for p in _license_files() if p.parent.name == "THIRD_PARTY_LICENSES"]
    lines += [f"Requires-Dist: {r}" for r in REQUIRES]
    lines += ["Provides-Extra: testing", f'Requires-Dist: {TESTING}; extra == "testing"']
    return ("\n".join(lines) + "\n").encode()


def _wheel_metadata() -> bytes:
    return (
        "Wheel-Version: 1.0\n"
        "Generator: aiops-sdk in-tree backend\n"
        "Root-Is-Purelib: true\n"
        f"Tag: {TAG}\n"
    ).encode()


def _entry_points() -> bytes:
    return (
        "[console_scripts]\n"
        "aiops-sdk = aiops_sdk._cli:main\n"
        "\n"
        "[pytest11]\n"
        "aiops_sdk = aiops_sdk.testing._plugin\n"
    ).encode()


def _package_files() -> list[Path]:
    """Every file of the import package, in a stable order, and no test tree."""
    root = ROOT / MODULE
    return sorted(p for p in root.rglob("*") if p.is_file() and "__pycache__" not in p.parts and p.suffix != ".pyc")


def _zipinfo(name: str) -> zipfile.ZipInfo:
    info = zipfile.ZipInfo(name, date_time=(2024, 1, 1, 0, 0, 0))
    info.compress_type = zipfile.ZIP_DEFLATED
    info.external_attr = (0o644 << 16)
    return info


def _record(v: str, rows: list[tuple[str, bytes]]) -> bytes:
    out = []
    for name, data in rows:
        digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).rstrip(b"=").decode()
        out.append(f"{name},sha256={digest},{len(data)}")
    out.append(f"{NAME.replace('-', '_')}-{v}.dist-info/RECORD,,")
    return ("\n".join(out) + "\n").encode()


def build_wheel(wheel_directory, config_settings=None, metadata_directory=None) -> str:
    """build_wheel writes the universal wheel and returns its file name."""
    v = version()
    dist = f"{NAME.replace('-', '_')}-{v}.dist-info"
    entries: list[tuple[str, bytes]] = []
    for path in _package_files():
        entries.append((f"{MODULE}/{path.relative_to(ROOT / MODULE).as_posix()}", path.read_bytes()))
    entries.append((f"{dist}/METADATA", _metadata(v)))
    entries.append((f"{dist}/WHEEL", _wheel_metadata()))
    entries.append((f"{dist}/entry_points.txt", _entry_points()))
    for path in _license_files():
        entries.append((f"{dist}/licenses/{path.relative_to(ROOT).as_posix()}", path.read_bytes()))
    entries.sort()
    entries.append((f"{dist}/RECORD", _record(v, entries)))
    name = f"{NAME.replace('-', '_')}-{v}-{TAG}.whl"
    path = Path(wheel_directory) / name
    path.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(path, "w") as zf:
        for entry, data in entries:
            zf.writestr(_zipinfo(entry), data)
    return name


def _sdist_files() -> list[Path]:
    files = [ROOT / "pyproject.toml", ROOT / "README.md", ROOT / "LICENSE", ROOT / "NOTICE", ROOT / "_build" / "backend.py"]
    files += _license_files()
    files += _package_files()
    return sorted({p for p in files if p.is_file()})


def build_sdist(sdist_directory, config_settings=None) -> str:
    """build_sdist writes the sdist and returns its file name."""
    v = version()
    top = f"{NAME.replace('-', '_')}-{v}"
    name = f"{top}.tar.gz"
    path = Path(sdist_directory) / name
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.GNU_FORMAT) as tf:
        for src in _sdist_files():
            rel = src.relative_to(ROOT).as_posix()
            if rel.split("/")[0] == "tests":
                continue
            data = src.read_bytes()
            info = tarfile.TarInfo(f"{top}/{rel}")
            info.size = len(data)
            info.mtime = EPOCH
            info.mode = 0o644
            info.uid = info.gid = 0
            info.uname = info.gname = ""
            tf.addfile(info, io.BytesIO(data))
    body = raw.getvalue()
    with open(path, "wb") as fh:
        with gzip.GzipFile(fileobj=fh, mode="wb", mtime=EPOCH) as gz:
            gz.write(body)
    return name


def get_requires_for_build_wheel(config_settings=None) -> list[str]:
    return []


def get_requires_for_build_sdist(config_settings=None) -> list[str]:
    return []


def prepare_metadata_for_build_wheel(metadata_directory, config_settings=None) -> str:
    v = version()
    dist = f"{NAME.replace('-', '_')}-{v}.dist-info"
    path = Path(metadata_directory) / dist
    path.mkdir(parents=True, exist_ok=True)
    (path / "METADATA").write_bytes(_metadata(v))
    (path / "WHEEL").write_bytes(_wheel_metadata())
    (path / "entry_points.txt").write_bytes(_entry_points())
    for src in _license_files():
        dest = path / "licenses" / src.relative_to(ROOT).as_posix()
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(src.read_bytes())
    return dist
