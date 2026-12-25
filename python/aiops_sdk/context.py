# SPDX-License-Identifier: Apache-2.0
"""The call context and the callback envelope (ADR-041 decisions 13, 16 and 32, and the
addition of 2026-12-23 under decision 35; G4-D12).

The first argument of every contribution method and of every listener is the call
context. It carries the config as it stood when the call began, the time left before the
deadline and whether the call was cancelled, the activation id for logs, a logger, and one
attribute per callback key that the plugin declares, named as the key's object in lower
case, which holds the client of that key: the envelope of a callback, with one method per
call of the definition. The config of a call does not
change while the call runs: a call that begins after `ConfigUpdated` was sent gets the
committed config, and one in flight keeps the config it began with (G4-D50).
"""

from __future__ import annotations

import math
import time

from google.protobuf.message import DecodeError

from . import _text, errors

#: The names that the call context holds, which a callbacks dict may not take (G4-D12).
MEMBERS = frozenset({"config", "activation", "log", "time_remaining", "cancelled"})


def attribute(key) -> str:
    """attribute is the name of the call-context attribute of a callback key, which the key carries."""
    return key.attribute


class Context:
    """The call context of decision 32."""

    def __init__(self, config, activation: str, log, deadline: float | None, cancelled, callbacks: dict):
        self.config = config
        self.activation = activation
        self.log = log
        self._deadline = deadline
        self._cancelled = cancelled
        for name, envelope in callbacks.items():
            if name in MEMBERS:
                raise errors.AttributeClash(f"the callback attribute {name} is a member of the call context")
            setattr(self, name, envelope)

    def time_remaining(self) -> float | None:
        """time_remaining is what is left before the deadline of the call, in seconds, or None."""
        if self._deadline is None:
            return None
        return max(0.0, self._deadline - time.monotonic())

    def cancelled(self) -> bool:
        """cancelled reports whether the call's context has ended."""
        return self._cancelled()


class CallbackEnvelope:
    """The envelope of one callback key, bound to the activation and to the call in flight.

    The generated `Client` of each definition marked callback derives from it.
    """

    def __init__(self, activation, definition: str, deadline: float | None, cancelled):
        self._activation = activation
        self._definition = definition
        self._deadline = deadline
        self._cancelled = cancelled
        self._handle: bytes | None = None

    def with_handle(self, handle: bytes) -> "CallbackEnvelope":
        """with_handle is the client of the call in flight that handle names: what the kernel put
        into the request of that call, which each callback of the returned client carries."""
        client = type(self)(self._activation, self._definition, self._deadline, self._cancelled)
        client._handle = handle
        return client

    def call(self, method: str, payload: bytes, *, handle: bytes | None = None) -> bytes:
        """call makes the callback and returns the payload of the answer.

        Its `timeout_ms` is what is left of the deadline of the plugin's own call, rounded
        up. A call whose context has no deadline, or whose deadline has passed or whose
        context has ended by the time it holds the lock of the session's sends, is refused
        locally and nothing is sent (ADR-041 decision 10, its note of 2026-12-02).
        """
        _text.check("aiops.remote.v0.Callback.method", method)
        if self._deadline is None:
            raise errors.NoDeadline("a callback needs a deadline: its timeout is what is left of the deadline of the plugin's call")
        return self._activation.callback(self._deadline, self._cancelled, self._definition, method, payload, self._handle if handle is None else handle)

    def _unary(self, method, *args):
        """_unary makes the call method of the generated table with args, the fields of its
        request in the order of their numbers, and returns what the reply holds."""
        fields = dict(zip(method.fields, args, strict=True))
        for name, value in fields.items():
            if isinstance(value, str):
                _text.check(f"{method.request.DESCRIPTOR.full_name}.{name}", value)
        raw = self.call(method.name, method.request(**fields).SerializeToString())
        try:
            return unpack(method.reply.FromString(raw))
        except DecodeError as exc:
            raise errors.RemoteError(errors.INTERNAL, f"the answer of the callback {method.name} of {self._definition}: {exc}") from None


def unpack(reply):
    """unpack is the one field of reply, a tuple of several in the order of their numbers, or
    None for none; where they are a value and found, the value, or None where it is not found."""
    fields = sorted(reply.DESCRIPTOR.fields, key=lambda f: f.number)
    values = tuple(getattr(reply, f.name) for f in fields)
    if len(fields) == 2 and fields[1].name == "found":
        return values[0] if values[1] else None
    return values if len(values) > 1 else next(iter(values), None)


def milliseconds(deadline: float) -> int:
    """milliseconds is what is left before deadline, rounded up, as the timeout_ms of a callback."""
    return max(0, math.ceil((deadline - time.monotonic()) * 1000))
