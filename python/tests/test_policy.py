# SPDX-License-Identifier: Apache-2.0
"""The remote side of the policy definitions in Python (ADR-066 decisions 7, 11 and 12; ADR-041
decisions 13, 14 and 31): the spec that a contribution sends with its `Register`, the listeners
of the hooks that the release marks remote, the append to the audit chain and the handle of the
call in flight.
"""

from __future__ import annotations

import time

import pytest

from aiops_sdk import _decl, _defs, errors, listens
from aiops_sdk.defs import approval_v0, audit_v0, changes_v0, credentials_v0, echoers_v0, notifiers_v0

from test_session import Echoer, Host, Stage, activate, contributions, declarations, open_session


class Channel(notifiers_v0.Notifier):
    """A notifier with threads that takes notices of an incident."""

    def registration_spec(self, config):
        return notifiers_v0.RegisterSpec(receives=["incident"], capabilities=notifiers_v0.Capabilities(threads=True))

    def send(self, ctx, notification):
        return "m-1"


class Silent(notifiers_v0.Notifier):
    """A notifier that does not say what it receives."""


class Wrong(Channel):
    def registration_spec(self, config):
        return notifiers_v0.Capabilities(threads=True)


class Garbled(Channel):
    def registration_spec(self, config):
        return {"receives": ["incident"]}


def first(cls):
    """first is the frame that answers an Activate of a plugin with the one contribution cls."""
    if cls is Echoer:
        uses = contributions(Echoer)
    else:
        uses = (_decl.Contribution(cls, notifiers_v0.DEFINITION, notifiers_v0.NOTIFIERS, None, (), ()),)
    stage = Stage(Host(declarations(contributions=uses)))
    try:
        open_session(stage)
        activate(stage)
        return stage.next()
    finally:
        stage.close()


def test_a_contribution_sends_its_spec():
    """The dispatcher reads what a notifier receives and can do from the spec of its Register."""
    frame = first(Channel)
    spec = notifiers_v0.RegisterSpec.FromString(frame.register.contribution.spec)
    assert list(spec.receives) == ["incident"]
    assert spec.capabilities.threads and not spec.capabilities.direct


def test_a_definition_with_no_spec_sends_none():
    assert first(Echoer).register.contribution.spec == b""


@pytest.mark.parametrize("cls", [Silent, Wrong, Garbled])
def test_a_contribution_with_no_spec_of_its_definition_registers_nothing(cls):
    """A class that gives no spec, or another message, fails the activation and sends no Register."""
    frame = first(cls)
    assert frame.WhichOneof("message") == "activated"
    assert frame.activated.status.code in (errors.UNKNOWN, errors.INTERNAL)


def test_the_base_class_has_no_method_for_a_hook():
    """A listener serves the call of a hook, so a contribution is not asked for it."""
    assert not hasattr(notifiers_v0.Notifier, "pre_send")
    assert [m.name for m in notifiers_v0.METHODS] == ["Send", "PreSend"]


@pytest.mark.parametrize(
    "hook, fields",
    [
        (approval_v0.APPROVAL_GATES, ("digest", "action_class", "targets", "requester", "at_unix_nanos")),
        (changes_v0.CHANGE_PRE_DISPATCH, ("digest", "action_class", "targets", "requester")),
        (notifiers_v0.NOTIFY_PRE_SEND, ("target", "severity", "incident_key")),
    ],
)
def test_each_gate_of_the_release_has_its_listener(hook, fields):
    """A listener names the hook of the generated module and one of its two stages, and takes what
    the gate asks. The key of the definition is no object of the module: nothing calls it."""
    assert hook.stages == ("window", "policy")
    module = {"approval/gates": approval_v0, "change/pre-dispatch": changes_v0, "notify/pre-send": notifiers_v0}[hook.name]
    assert module.METHODS[-1].fields == fields
    assert module is notifiers_v0 or not any(isinstance(v, _defs.Key) for v in vars(module).values())

    @listens(hook, "policy")
    def freeze(ctx, *asked):
        return "deny"

    found = vars(freeze)[_decl.MARK]
    assert (found.definition, found.hook, found.stage) == (module.DEFINITION, hook, "policy")
    with pytest.raises(_decl.UnknownStage):
        listens(hook, "default")


class Calls:
    """An activation that keeps the callbacks and answers each with reply."""

    def __init__(self, reply=b""):
        self.sent = []
        self.reply = reply

    def callback(self, end, ended, definition, method, payload, handle):
        self.sent.append((definition, method, payload, handle))
        return self.reply


def client(module, calls):
    return module.Client(calls, str(module.DEFINITION), time.monotonic() + 5, lambda: False)


def test_audit_appends():
    calls = Calls()
    assert client(audit_v0, calls).append("https://issuer.example.com#alice", "acme.synced", "job-7", {"count": "3"}) is None
    [(definition, method, payload, handle)] = calls.sent
    sent = audit_v0.AppendRequest.FromString(payload)
    assert (definition, method, handle) == ("audit@0.1", "Append", None)
    assert (sent.actor, sent.action, sent.object, dict(sent.detail)) == ("https://issuer.example.com#alice", "acme.synced", "job-7", {"count": "3"})
    assert not hasattr(audit_v0.Client, "export")


def test_the_lease_of_a_call_is_asked_with_its_handle():
    calls = Calls(credentials_v0.WriteReply(value=b"token", expires_unix_nanos=7).SerializeToString())
    leases = client(credentials_v0, calls)
    assert leases.with_handle(b"h" * 32).write() == (b"token", 7)
    leases.write()
    assert [handle for *_, handle in calls.sent] == [b"h" * 32, None]
    assert echoers_v0.DEFINITION.mark == "contrib" and credentials_v0.DEFINITION.mark == "callback"
