# SPDX-License-Identifier: Apache-2.0
"""The test-side client of the probe definition, on the callback envelope (ADR-041
decision 13; ADR-063 decision 51).

The client of a definition is written from its proto, and at S2b the one definition that a
plugin calls back is the test definition, so this client is test code under `python/` and
is in no wheel: `Probe(ctx)` binds the envelope of the key `probe` that the call context
holds to the call in flight, and each call of the definition encodes the request of the
definition's proto and decodes its answer.
"""

from __future__ import annotations

from defs import probe_v0


class Probe:
    """The client of probe at major 0, bound to the call that the context belongs to."""

    def __init__(self, ctx):
        self._envelope = ctx.probe

    def echo(self, msg: str) -> str:
        """echo calls Echo through the envelope and returns its answer."""
        request = probe_v0.EchoRequest(msg=msg)
        return probe_v0.EchoReply.FromString(self._envelope.call("Echo", request.SerializeToString())).result
