# SPDX-License-Identifier: Apache-2.0
"""Every generated module imports under the pinned protobuf (ADR-041 decision 34; lane G4).

The adapter generator writes the message modules and the glue of the protocol under
python/aiops_sdk/_wire, one module per definition and major under python/aiops_sdk/defs,
and the module of the test definition under python/tests/defs. The Python job imports
each of them: the compiler's message module refuses a runtime that is not the pin it
names, and the glue and the definition modules import the classes of the distribution.
"""

from __future__ import annotations

import importlib
import re
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
VERSIONED = re.compile(r"_v[0-9]+\.py$")


def generated_modules() -> list[str]:
    """generated_modules lists each generated module, by its import name.

    It reads the tree that the generator writes, which the parity check of make check
    holds to what the generator writes now, so a module that joins it is imported here
    without a second list.
    """
    names = []
    for path in sorted((ROOT / "aiops_sdk").rglob("*.py")):
        if path.name.endswith("_pb2.py") or path.name.startswith("zz_") or VERSIONED.search(path.name):
            names.append(".".join(path.relative_to(ROOT).with_suffix("").parts))
    for path in sorted((ROOT / "tests" / "defs").glob("*.py")):
        if path.name == "__init__.py":
            continue
        if path.name.endswith("_pb2.py") or VERSIONED.search(path.name):
            names.append("defs." + path.stem)
    return names


MODULES = (
    "aiops_sdk._wire.handshake_pb2",
    "aiops_sdk._wire.remote_v0_pb2",
    "aiops_sdk._wire.zz_glue",
    "aiops_sdk.defs._approval_v0_pb2",
    "aiops_sdk.defs.approval_v0",
    "aiops_sdk.defs._audit_v0_pb2",
    "aiops_sdk.defs.audit_v0",
    "aiops_sdk.defs._blob_v0_pb2",
    "aiops_sdk.defs.blob_v0",
    "aiops_sdk.defs._changes_v0_pb2",
    "aiops_sdk.defs.changes_v0",
    "aiops_sdk.defs._credentials_v0_pb2",
    "aiops_sdk.defs.credentials_v0",
    "aiops_sdk.defs._echoers_v0_pb2",
    "aiops_sdk.defs.echoers_v0",
    "aiops_sdk.defs._harnesses_v0_pb2",
    "aiops_sdk.defs.harnesses_v0",
    "aiops_sdk.defs._kv_v0_pb2",
    "aiops_sdk.defs.kv_v0",
    "aiops_sdk.defs._llm_v0_pb2",
    "aiops_sdk.defs.llm_v0",
    "aiops_sdk.defs._metrics_v0_pb2",
    "aiops_sdk.defs.metrics_v0",
    "aiops_sdk.defs._notifiers_v0_pb2",
    "aiops_sdk.defs.notifiers_v0",
    "aiops_sdk.defs._secrets_v0_pb2",
    "aiops_sdk.defs.secrets_v0",
    "aiops_sdk.defs._signals_v0_pb2",
    "aiops_sdk.defs.signals_v0",
    "aiops_sdk.defs._stampers_v0_pb2",
    "aiops_sdk.defs.stampers_v0",
    "aiops_sdk.defs._tenants_v0_pb2",
    "aiops_sdk.defs.tenants_v0",
    "aiops_sdk.defs._tools_v0_pb2",
    "aiops_sdk.defs.tools_v0",
    "aiops_sdk.defs._tracer_v0_pb2",
    "aiops_sdk.defs.tracer_v0",
    "defs._probe_v0_pb2",
    "defs.probe_v0",
)


def test_the_module_list_is_every_generated_module():
    """The list names each generated module of the tree, and no other."""
    assert sorted(MODULES) == sorted(generated_modules())


@pytest.mark.parametrize("module", MODULES)
def test_generated_module_imports(module):
    """test_generated_module_imports imports one generated module under the pin."""
    assert importlib.import_module(module) is not None
