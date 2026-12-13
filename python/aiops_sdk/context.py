# SPDX-License-Identifier: Apache-2.0
"""The call context and the callback envelope (ADR-041 decisions 13, 16 and 32; G4-D12).

The first argument of every contribution method and of every listener is the call
context. It carries the config as it stood when the call began, the time left before the
deadline and whether the call was cancelled, the activation id for logs, a logger, and one
attribute per callback key that the plugin declares, named as the key's object in lower
case, which holds the envelope of a callback of that key. The config of a call does not
change while the call runs: a call that begins after `ConfigUpdated` was sent gets the
committed config, and one in flight keeps the config it began with (G4-D50).
"""

from __future__ import annotations

import math
import time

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
    """The envelope of one callback key, bound to the activation and to the call in flight."""

    def __init__(self, activation, definition: str, deadline: float | None, cancelled):
        self._activation = activation
        self._definition = definition
        self._deadline = deadline
        self._cancelled = cancelled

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
        if len(payload) + len(handle or b"") + 1024 > errors.MESSAGE_BYTES:
            raise errors.bound(f"a callback of {len(payload)} bytes of payload, over the bound of {errors.MESSAGE_BYTES}")
        return self._activation.callback(self._deadline, self._cancelled, self._definition, method, payload, handle)


def milliseconds(deadline: float) -> int:
    """milliseconds is what is left before deadline, rounded up, as the timeout_ms of a callback."""
    return max(0, math.ceil((deadline - time.monotonic()) * 1000))
