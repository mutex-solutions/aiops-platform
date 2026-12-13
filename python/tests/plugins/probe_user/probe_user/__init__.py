# SPDX-License-Identifier: Apache-2.0
"""The declarations of the test plugin probe_user.

The plugin of the test definition of ADR-063 decision 51: one contribution to echoers
that declares the callback probe as a need, and two listeners on the test hook, one at
each of its stages, which call the callback through the call context. A listener takes
the call context and then the fields of the hook's payload, in field order, as a
contribution method does (ADR-041 decision 32), and a key that a need and a want both
name is a need in the manifest (ADR-048 decisions 31, 33 and 34).

The client of a definition is test code and no part of the wheel (ADR-041 decision 29), so
the plugin attaches the one that `probe_client` holds to the context of the call it
receives, and the listener reaches Echo through `ctx.probe.echo(msg)` inside that call.
"""

from dataclasses import dataclass

from aiops_sdk import contributes, listens
from aiops_sdk.defs import echoers_v0
from defs import probe_v0


@dataclass
class Config:
    name: str = "probe-user"


def client(ctx):
    """client returns the test-side client of the key probe, bound to this call.

    The module is named here, where the tree holds it with the Python tests, and not in an
    import statement of this module: the import boundary of the SDK reads the statements
    of every Python file, and the client lands with the fixture that drives it.
    """
    import importlib

    return importlib.import_module("probe_client").Probe(ctx)


@contributes(echoers_v0.DEFINITION, needs=(probe_v0.PROBE,), config=Config)
class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return config.name

    def echo(self, ctx, msg):
        return msg


@listens(probe_v0.PROBE_SEEN, "early", wants=(probe_v0.PROBE,), config=Config)
def seen_early(ctx, msg):
    return echo(ctx, "early")


@listens(probe_v0.PROBE_SEEN, "late", wants=(probe_v0.PROBE,), config=Config)
def seen_late(ctx, msg):
    return echo(ctx, "late")


def echo(ctx, word):
    """echo calls Echo through the client and answers the call with its answer.

    Step 4 dispatches each hook that the manifest lists, once per stage, and fails a hook
    that no listener answers (ADR-063 decision 51; G4-D44): the listener answers with the
    answer of the callback that it makes inside its call, and raises unless that answer is
    the message it asked for.
    """
    ctx.probe = client(ctx)
    reply = ctx.probe.echo(word)
    if reply != word:
        raise RuntimeError(f"the callback answered {reply!r} to {word!r}")
    return reply
