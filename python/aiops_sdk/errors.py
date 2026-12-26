# SPDX-License-Identifier: Apache-2.0
"""The statuses of the remote protocol, and the readings of a Python exception (ADR-041
decisions 10 and 19 and their additions of 2026-12-02 to 2026-12-05; G4-D17 and G4-D18).

An error crosses the boundary as a status: a code, a reason of the closed list and a text.
A status that the SDK itself refuses keeps the code and the reason it was built with; one
that the plugin's code raises crosses as UNKNOWN with its text, whatever its chain holds,
so that plugin code can forge no refusal of the host or of the proxy. A `BaseException`
that is not an `Exception`, an exception raised while the text is read, and a result
outside the contract are read as a panic: INTERNAL with no reason, and the traceback in
the log (``docs/adr/ADR-041-remote-protocol.md``, the addition of 2026-12-11).
"""

from __future__ import annotations

import logging
import traceback
from collections.abc import Callable
from typing import NamedTuple

from ._defs import DefinitionError

#: The log of the SDK writes to the standard error stream (ADR-041 decision 31).
log = logging.getLogger("aiops_sdk")

# The status codes of the transport, by number (ADR-041 decision 10).
OK = 0
CANCELLED = 1
UNKNOWN = 2
INVALID_ARGUMENT = 3
DEADLINE_EXCEEDED = 4
PERMISSION_DENIED = 7
RESOURCE_EXHAUSTED = 8
FAILED_PRECONDITION = 9
UNIMPLEMENTED = 12
INTERNAL = 13
UNAVAILABLE = 14
UNAUTHENTICATED = 16

# The reasons of the closed list of decision 10.
PROTOCOL = "protocol"
BOUND = "bound"
UNKNOWN_REASON = "unknown"
INACTIVE = "inactive"
INACTIVE_EFFECT = "inactive-effect"
GATE_CHECK_3 = "gate-check-3"
GATE_CHECK_9 = "gate-check-9"
REVOKED = "revoked"

# The metadata of a call and of a status (decision 9 and 10).
METADATA_ACTIVATION = "aiops-activation"
METADATA_EFFECT = "aiops-effect"
METADATA_REASON = "aiops-reason"
METADATA_ERROR = "aiops-error"

# The bounds of decision 19.
MESSAGE_BYTES = 4 << 20
HELLO_BYTES = 4096
HELLO_MAJORS = 16
HELLO_DIAGNOSTICS = 8
DIAGNOSTIC_KEY = 64
DIAGNOSTIC_VALUE = 256
IDENTIFY_VERSION = 64
IDENTIFY_DEFINITIONS = 64
IDENTIFY_NAME = 128
REGISTRATIONS = 256
CALLBACKS = 64


class Status(NamedTuple):
    """The status of decision 10: a code, a reason and a text, and of an error that the proto of a
    definition declares its class, which a call of that definition names."""

    code: int = OK
    reason: str = ""
    message: str = ""
    error: type | None = None

    def ok(self) -> bool:
        """ok reports whether the status is OK."""
        return self.code == OK


class RemoteError(Exception):
    """A refusal, or a code that a plugin raises.

    The legacy ``sdk`` keyword is accepted for compatibility, not as evidence of
    origin. An exception escaping plugin code crosses as UNKNOWN (G4-D17).
    """

    def __init__(self, code: int, message: str = "", reason: str = "", *, sdk: bool = False):
        super().__init__(message)
        self.code = code
        self.message = message
        self.reason = reason

    def __str__(self) -> str:
        return self.message


class _Refusal(RemoteError):
    """A local SDK decision, distinct from an exception caught at the plugin boundary."""


class Cancelled(RemoteError):
    """The call's own context was cancelled."""

    def __init__(self, message: str = "the call was cancelled"):
        super().__init__(CANCELLED, message)


class DeadlineExceeded(RemoteError):
    """The deadline of the call passed."""

    def __init__(self, message: str = "the deadline of the call passed"):
        super().__init__(DEADLINE_EXCEEDED, message)


class Panicked(Exception):
    """Code of the plugin outside its contract: INTERNAL with no reason, logged with its traceback."""


class NoDeadline(Exception):
    """A callback of a call whose context has no deadline (ADR-041 decision 16)."""


class AttributeClash(ValueError):
    """A callbacks dict names a member of the call context (ADR-041 decisions 16 and 32; G4-D12)."""


def protocol(message: str) -> RemoteError:
    """protocol is the refusal of a message that breaks an order or a form of ADR-041."""
    return _Refusal(INVALID_ARGUMENT, message, PROTOCOL)


def bound(message: str) -> RemoteError:
    """bound is the refusal of a message over a bound of decision 19."""
    return _Refusal(RESOURCE_EXHAUSTED, message, BOUND)


def inactive(reason: str = INACTIVE, message: str = "the activation is not ACTIVE on the wire, or holds no such registration") -> RemoteError:
    """inactive is the refusal of a call, or of a registration, of an activation that is not ACTIVE."""
    return _Refusal(FAILED_PRECONDITION, message, reason)


def exhausted(calls: int) -> RemoteError:
    """exhausted is the refusal of the call that would be number calls+1, with no reason."""
    return _Refusal(RESOURCE_EXHAUSTED, f"the call would be number {calls + 1}, and serve() serves {calls} at once")


def status_of(exc: BaseException, ended: bool = False, what: str = "the code of the plugin") -> Status:
    """status_of reads exc as the status that it crosses as (G4-D17).

    An Exception is the plugin's own error and crosses as UNKNOWN with its text, whatever
    its chain holds; the SDK's ``Cancelled`` and ``DeadlineExceeded`` keep their codes only
    when the call's own context has ended; a ``BaseException`` that is not an ``Exception``,
    and an exception raised while the text is read, are read as a panic.
    """
    if isinstance(exc, _Refusal):
        return Status(exc.code, exc.reason, exc.message)
    return _plugin_status(exc, ended, what)


def _plugin_status(exc: BaseException, ended: bool, what: str) -> Status:
    """A plugin can raise even the error returned by an SDK helper."""
    try:
        if isinstance(exc, Panicked):
            log.error("%s\n%s", exc, "".join(traceback.format_exception(exc)))
            return Status(INTERNAL, "", str(exc))
        if ended and isinstance(exc, (Cancelled, DeadlineExceeded)):
            return Status(CANCELLED if isinstance(exc, Cancelled) else DEADLINE_EXCEEDED, "", str(exc))
        if isinstance(exc, Exception):
            named = [c for c in type(exc).__mro__ if DefinitionError in c.__bases__]
            return Status(UNKNOWN, "", str(exc), named[0] if named else None)
        log.error("%s raised outside its contract\n%s", what, "".join(traceback.format_exception(exc)))
    except BaseException:  # an exception of the text or of the chain is a panic of the code
        log.error("an error of %s panicked as its status was read\n%s", what, traceback.format_exc())
        return Status(INTERNAL, "", f"the error of {what} panicked")
    return Status(INTERNAL, "", f"{what} raised outside its contract")


def attempt(what: str, fn, ended: Callable[[], bool] | None = None):
    """attempt runs fn, the code of the plugin, and returns its value and the status it crosses as.

    Read the exception and the call's current state on the thread that ran the code.
    Cancellation and deadlines can arrive while fn runs (ADR-041 decision 35).
    """
    try:
        return fn(), None
    except BaseException as exc:
        return None, _plugin_status(exc, ended is not None and ended(), what)
