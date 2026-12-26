# SPDX-License-Identifier: Apache-2.0
"""The parse half of signals in Python (00-decisions.md section 4.1; ADR-041 decisions 10 and 31):
the error of a payload crosses by its name, and by no other way.
"""

from __future__ import annotations

from types import SimpleNamespace

import grpc
import pytest

from aiops_sdk import _calls, _defs, _session, errors
from aiops_sdk.defs import signals_v0

from test_status import CallAbort, call_transport


class Broken(signals_v0.PayloadError):
    """An error of the plugin's own that is one of the definition."""


class Foreign(_defs.DefinitionError):
    """An error that another definition would declare, under the same name."""

    name = "payload"


def parse(raising=None, result=None):
    """parse makes one call of Parse on a contribution that raises or returns that."""

    class Sample(signals_v0.Ingest):
        def parse(self, ctx, raw):
            if raising is not None:
                raise raising
            return result

    target = _session.Target("contribution", str(signals_v0.DEFINITION), Sample(), "sample")
    activation = SimpleNamespace(name="row", active=True, config=None, targets={1: target})
    host = SimpleNamespace(connections={"peer": SimpleNamespace(hello=True, major=True)}, credentials=None, activations={"row": activation},
                           decls=SimpleNamespace(uses=()), log=errors.log, modules=(signals_v0,))
    transport = call_transport([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1")])
    request = signals_v0.ParseRequest(raw=signals_v0.RawGroup(family="sample", body=b"{}"))
    try:
        return _calls.Calls(host, 1).unary(signals_v0.METHODS[0])(request, transport), transport
    except CallAbort:
        return None, transport


@pytest.mark.parametrize(
    "error, name",
    [
        (signals_v0.PayloadError("no list"), "payload"),
        (Broken("no list"), "payload"),
        (Foreign("no list"), None),
        (_defs.DefinitionError("no list"), None),
        (ValueError("no list"), None),
        (errors.RemoteError(errors.UNKNOWN, "no list", "payload"), None),
    ],
)
def test_only_an_error_of_the_definition_has_its_name(error, name):
    reply, transport = parse(raising=error)
    assert reply is None
    assert (transport.code, transport.details) == (grpc.StatusCode.UNKNOWN, "no list")
    assert dict(transport.trailers or ()) == ({errors.METADATA_ERROR: name} if name else {})


def test_a_panic_has_no_name():
    class Loud(signals_v0.PayloadError):
        def __str__(self):
            raise RuntimeError("SECRET")

    _, transport = parse(raising=Loud())
    assert transport.code == grpc.StatusCode.INTERNAL and not transport.trailers


def test_what_a_payload_says_is_packed():
    said = signals_v0.Parsed(signals=[signals_v0.Signal(kind="alert", state="firing", source_id="a", idempotency_key="a", labels={"service": "cart"})], truncated=2)
    reply, _ = parse(result=said)
    assert reply.parsed == said


def test_a_text_that_is_no_utf8_does_not_cross():
    with pytest.raises(Exception):
        signals_v0.Signal(source_id="\ud800")


def test_the_spec_holds_the_routes():
    """A keyword of the language is a field with an underscore."""
    rule = signals_v0.Rule(to="service", from_=["app", "ci"])
    spec = signals_v0.RegisterSpec(routes=[signals_v0.Route(family="sample", auth=signals_v0.Auth(kind="bearer"), busy=503, default_label_map=[rule])])
    assert signals_v0.RegisterSpec.FromString(spec.SerializeToString()).routes[0].default_label_map[0].from_ == ["app", "ci"]
