# SPDX-License-Identifier: Apache-2.0
"""The statuses that a Python exception crosses as, and the UTF-8 of a status (ADR-041
decisions 10 and 19, and their additions of 2026-12-02 to 2026-12-05; G4-D17 and G4-D18).

The table of G4-D17 read on the plugin side: an Exception is the plugin's own error and
crosses as UNKNOWN with its text, whatever its chain holds; the SDK's `Cancelled` and
`DeadlineExceeded` keep their codes only when the call's context has ended; a
`BaseException` outside that contract, an exception raised while the text is read and a
result outside its contract are read as a panic, INTERNAL with no reason and the traceback
in the log; and a `str` result with a lone surrogate is UNKNOWN, naming the field.
"""

from __future__ import annotations

import logging
from types import SimpleNamespace

import grpc
import pytest

try:  # the commit before serve() exists: every case is marked expected to fail
    from aiops_sdk import _calls, _text, errors
except ImportError:
    _calls = _text = errors = None
from aiops_sdk.defs import echoers_v0


def test_an_exception_gives_unknown_with_its_text():
    assert errors.status_of(ValueError("boom")) == errors.Status(errors.UNKNOWN, "", "boom")


def test_an_error_of_the_plugin_gives_unknown_whatever_its_code():
    exc = errors.RemoteError(errors.PERMISSION_DENIED, "not yours", "gate-check-9")
    assert errors.status_of(exc) == errors.Status(errors.UNKNOWN, "", "not yours")


def test_a_public_remote_error_cannot_claim_an_sdk_refusal():
    exc = errors.RemoteError(errors.RESOURCE_EXHAUSTED, "plugin error", "bound", sdk=True)
    assert errors.status_of(exc) == errors.Status(errors.UNKNOWN, "", "plugin error")


@pytest.mark.parametrize("error", [
    errors.RemoteError(errors.PERMISSION_DENIED, "plugin error", "gate-check-9", sdk=True),
    errors.bound("plugin error"),
])
def test_an_exception_escaping_plugin_code_is_not_an_sdk_refusal(error):
    def contribution():
        raise error

    _, status = errors.attempt("the contribution", contribution)
    assert status == errors.Status(errors.UNKNOWN, "", "plugin error")


def test_a_remote_error_in_the_cause_crosses_as_the_outer_text():
    try:
        try:
            raise errors.RemoteError(errors.UNAVAILABLE, "the kernel is gone")
        except errors.RemoteError as inner:
            raise RuntimeError("the plugin failed") from inner
    except RuntimeError as exc:
        assert errors.status_of(exc) == errors.Status(errors.UNKNOWN, "", "the plugin failed")


def test_a_remote_error_in_the_context_crosses_as_the_outer_text():
    try:
        raise errors.RemoteError(errors.CANCELLED, "hidden")
    except errors.RemoteError:
        pass
    try:
        raise RuntimeError("after the context")
    except RuntimeError as exc:
        assert errors.status_of(exc) == errors.Status(errors.UNKNOWN, "", "after the context")


def test_cancelled_keeps_its_code_only_when_the_context_has_ended():
    assert errors.status_of(errors.Cancelled(), ended=True).code == errors.CANCELLED
    assert errors.status_of(errors.Cancelled(), ended=False) == errors.Status(errors.UNKNOWN, "", "the call was cancelled")


def test_deadline_exceeded_keeps_its_code_only_when_the_context_has_ended():
    assert errors.status_of(errors.DeadlineExceeded(), ended=True).code == errors.DEADLINE_EXCEEDED
    assert errors.status_of(errors.DeadlineExceeded(), ended=False).code == errors.UNKNOWN


@pytest.mark.parametrize("error, expected", [
    (errors.Cancelled, grpc.StatusCode.CANCELLED),
    (errors.DeadlineExceeded, grpc.StatusCode.DEADLINE_EXCEEDED),
])
def test_the_context_can_end_while_the_contribution_is_running(error, expected):
    """The handler must read the transport's state when the exception escapes (G4-D17)."""
    from aiops_sdk import _session

    class Aborted(Exception):
        pass

    class Transport:
        active = True
        remaining = None if error is errors.Cancelled else 1.0

        def peer(self):
            return "peer"

        def invocation_metadata(self):
            return [(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1")]

        def is_active(self):
            return self.active

        def time_remaining(self):
            return self.remaining

        def abort(self, code, message):
            raise Aborted(code, message)

    transport = Transport()

    class Echoer(echoers_v0.Echoer):
        def echo(self, ctx, msg):
            assert not ctx.cancelled()
            if error is errors.Cancelled:
                transport.active = False
            else:
                transport.remaining = 0.0
            raise error(msg)

    target = _session.Target("contribution", "echoers@0.2", Echoer(), "test")
    activation = SimpleNamespace(name="row", active=True, config=None, targets={1: target})
    host = SimpleNamespace(
        connections={"peer": SimpleNamespace(hello=True, major=True)}, credentials=None,
        activations={"row": activation}, decls=SimpleNamespace(uses=()), log=errors.log,
    )
    handler = _calls.Calls(host, 1).unary(echoers_v0.METHODS[0])
    with pytest.raises(Aborted) as caught:
        handler(echoers_v0.EchoRequest(msg="ended"), transport)
    assert caught.value.args == (expected, "ended")


class CallAbort(Exception):
    """The refusal of a call in the cases of its metadata and its target's definition."""


def call_transport(metadata):
    """call_transport is a transport context of one served call with the given metadata."""

    class Transport:
        peer_name = "peer"
        trailers = None
        code = None
        reason = None
        details = None

        def peer(self):
            return self.peer_name

        def invocation_metadata(self):
            return metadata

        def is_active(self):
            return True

        def time_remaining(self):
            return None

        def auth_context(self):
            return {}

        def set_trailing_metadata(self, md):
            self.trailers = md
            self.reason = dict(md).get(errors.METADATA_REASON)

        def abort(self, code, details):
            self.code, self.details = code, details
            raise CallAbort(code, details)

    return Transport()


def call_host(target_definition="echoers@0.2"):
    from aiops_sdk import _session

    class Echoer(echoers_v0.Echoer):
        def echo(self, ctx, msg):
            return "hi " + msg

    target = _session.Target("contribution", target_definition, Echoer(), "echoer")
    activation = SimpleNamespace(name="row", active=True, config=None, targets={1: target})
    return SimpleNamespace(
        connections={"peer": SimpleNamespace(hello=True, major=True)}, credentials=None,
        activations={"row": activation}, decls=SimpleNamespace(uses=()), log=errors.log,
        modules=(echoers_v0,),
    )


@pytest.mark.parametrize(
    "metadata",
    [
        pytest.param([], id="missing both"),
        pytest.param([(errors.METADATA_EFFECT, "1")], id="missing activation"),
        pytest.param([(errors.METADATA_ACTIVATION, "row")], id="missing effect"),
        pytest.param([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "x")], id="effect not integer"),
        pytest.param([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "-1")], id="negative effect"),
        pytest.param([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1"), (errors.METADATA_EFFECT, "2")], id="repeated effect"),
        pytest.param([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1")], id="repeated activation"),
    ],
)
@pytest.mark.xfail(strict=True, reason="expectfail: invalid call metadata is refused inactive, not protocol")
def test_a_call_metadata_that_names_no_one_activation_and_effect_is_protocol(metadata):
    """A call carries one activation and one integer effect, or it is refused protocol (ADR-041 d9, d10)."""
    handler = _calls.Calls(call_host(), 1).unary(echoers_v0.METHODS[0])
    transport = call_transport(metadata)
    with pytest.raises(CallAbort) as caught:
        handler(echoers_v0.EchoRequest(msg="x"), transport)
    assert caught.value.args[0] == grpc.StatusCode.INVALID_ARGUMENT
    assert transport.reason == errors.PROTOCOL


@pytest.mark.xfail(strict=True, reason="expectfail: a target of another definition runs the call instead of inactive")
def test_a_call_for_an_effect_of_another_definition_is_inactive():
    """The definition of the target is compared with the service's definition (ADR-041 d9)."""
    handler = _calls.Calls(call_host("stampers@0.2"), 1).unary(echoers_v0.METHODS[0])
    transport = call_transport([(errors.METADATA_ACTIVATION, "row"), (errors.METADATA_EFFECT, "1")])
    with pytest.raises(CallAbort) as caught:
        handler(echoers_v0.EchoRequest(msg="x"), transport)
    assert caught.value.args[0] == grpc.StatusCode.FAILED_PRECONDITION
    assert transport.reason == errors.INACTIVE


def test_a_base_exception_is_internal_with_no_reason(caplog):
    class Fatal(BaseException):
        pass

    with caplog.at_level(logging.ERROR, logger="aiops_sdk"):
        status = errors.status_of(Fatal("stop"))
    assert status == errors.Status(errors.INTERNAL, "", "the code of the plugin raised outside its contract")
    assert "outside its contract" in caplog.text and "Fatal" in caplog.text


def test_a_text_that_raises_is_internal_with_no_reason(caplog):
    class Bad(Exception):
        def __str__(self):
            raise RuntimeError("no text")

    with caplog.at_level(logging.ERROR, logger="aiops_sdk"):
        status = errors.status_of(Bad())
    assert status == errors.Status(errors.INTERNAL, "", "the error of the code of the plugin panicked")
    assert "no text" in caplog.text


def test_the_sdks_own_refusals_keep_code_and_reason():
    assert errors.status_of(errors.protocol("x")) == errors.Status(errors.INVALID_ARGUMENT, "protocol", "x")
    assert errors.status_of(errors.bound("y")) == errors.Status(errors.RESOURCE_EXHAUSTED, "bound", "y")
    assert errors.status_of(errors.inactive()) == errors.Status(errors.FAILED_PRECONDITION, "inactive", errors.inactive().message)
    assert errors.status_of(errors.exhausted(32)) == errors.Status(errors.RESOURCE_EXHAUSTED, "", errors.exhausted(32).message)


def test_a_result_outside_the_contract_is_internal():
    _, status = errors.attempt("the call", lambda: _calls.pack(echoers_v0.METHODS[0], ("one", "two")))
    assert status == errors.Status(errors.INTERNAL, "", "the result of Echo is outside its contract: 2 values for one field")


def test_a_result_that_the_message_refuses_is_internal():
    _, status = errors.attempt("the call", lambda: _calls.pack(echoers_v0.METHODS[0], 7))
    assert status.code == errors.INTERNAL and status.reason == ""


def test_a_result_that_is_not_valid_utf8_names_its_field():
    _, status = errors.attempt("the call", lambda: _calls.pack(echoers_v0.METHODS[0], "a\ud800b"))
    assert status.code == errors.UNKNOWN and status.reason == ""
    assert "aiops.def.echoers.v0.EchoReply.result" in status.message and "not valid UTF-8" in status.message


def test_a_good_result_is_packed():
    reply, status = errors.attempt("the call", lambda: _calls.pack(echoers_v0.METHODS[0], "hello"))
    assert status is None and reply.result == "hello"


def test_a_status_text_gets_a_replacement_character():
    assert _text.status("a\ud800b") == "a\ufffdb"
    assert _text.status("plain") == "plain"


def test_a_text_of_a_frame_is_refused_with_its_field():
    with pytest.raises(_text.Utf8Error) as caught:
        _text.check("aiops.remote.v0.Identify.version", "1\ud800")
    assert str(caught.value) == "the field aiops.remote.v0.Identify.version is not valid UTF-8"


def test_every_text_field_of_a_message_is_checked():
    from aiops_sdk._wire import remote_v0_pb2

    frame = remote_v0_pb2.Register(definition="echoers@0.2", contribution=remote_v0_pb2.Register.Contribution(name="probe"))
    _text.check_message(frame)
    assert frame.definition == "echoers@0.2"
