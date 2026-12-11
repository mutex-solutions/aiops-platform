# SPDX-License-Identifier: Apache-2.0
"""The package of the fixture acme/pyprobe, a Python plugin of the test definition probe.

A directory that holds plugin.toml is the directory of a Python plugin, and aiops-sdk
manifest writes its plugin.yaml from the declarations here: two listeners on probe/seen,
one at each of its stages, which call the callback Echo inside the listener's call, as
python/tests/plugins/probe_user does (ADR-048 decision 31, its note of 2026-12-11;
ADR-063 decision 51; G4-D44). The listener of the forward direction is test code and no
part of the wheel, so the fixture attaches it to the context of the call it receives.
"""

from dataclasses import dataclass

from aiops_sdk import listens
from defs import probe_v0


@dataclass
class Config:
    name: str = "pyprobe"


@listens(probe_v0.PROBE_SEEN, "early", needs=(probe_v0.PROBE,), config=Config)
def seen_early(ctx, msg):
    client(ctx).echo(msg)


@listens(probe_v0.PROBE_SEEN, "late", needs=(probe_v0.PROBE,), config=Config)
def seen_late(ctx, msg):
    client(ctx).echo(msg)


def client(ctx):
    """client binds the test-side client of probe to the context of the call."""
    import importlib

    ctx.probe = importlib.import_module("probe_client").Probe(ctx)
    return ctx.probe
