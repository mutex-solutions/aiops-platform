# SPDX-License-Identifier: Apache-2.0
"""The calls of each definition: the count, the routing, the guard and the reply bound
(ADR-041 decisions 9, 10, 19, 21, 31, 55 and 56; G4-D16, G4-D17, G4-D18 and G4-D48).

Every generated service handler asks `serve()` for one behavior per call, from the table
of its module. A behavior refuses a call of a connection that sent no `Hello` with a common
major, compares the dialler's certificate with `kernel.pem`, takes the activation and the
effect from the call metadata, takes one unit of the count without blocking, runs the
method of the registration, and packs its result into the message of the definition. The
count refuses call N+1 with RESOURCE_EXHAUSTED and no reason; the pool and the transport's
limit stay at N+2, and no interceptor is installed (decision 31; G4-D53 keeps the unit for
unary calls alone).
"""

from __future__ import annotations

import contextlib
import functools
import hashlib
import sys
import threading
import time

import grpc

from . import _defs, _listen, _text, errors, telemetry
from . import context as callctx

#: The status code of the transport of each number of decision 10.
CODES = {code.value[0]: code for code in grpc.StatusCode}


#: What the generator of a stream gives once it has ended.
END = object()


def deadline(grpc_ctx) -> float | None:
    """deadline is the absolute deadline of a call, or None: gRPC reports no deadline as a huge number."""
    left = grpc_ctx.time_remaining()
    if left is None or left > 1e8:
        return None
    return time.monotonic() + left


class Calls:
    """The behavior of every call of a definition that `serve()` serves, and the count of decision 31."""

    def __init__(self, host, calls: int):
        self.host = host
        self.limit = calls
        self.slots = threading.BoundedSemaphore(calls)
        self._lock = threading.Lock()
        self.in_flight = 0
        # The client of each callback key that the plugin declares, with its attribute.
        self.clients = [(callctx.attribute(use.key), str(use.definition), client(use.definition)) for use in host.decls.uses]

    def unary(self, method):
        """unary is the behavior of one call of a generated module's table."""
        return functools.partial(self._call, method)

    def stream(self, method):
        """stream is the behavior of one that is a stream in both directions (ADR-041 decision 35, the
        addition of 2026-12-24 on a remote harness): the first request has what the call is about, and
        each later one answers a reply."""
        return functools.partial(self._stream, method)

    def _call(self, method, request, grpc_ctx):
        activation, target = self._target(method, grpc_ctx)
        with self._unit(grpc_ctx):
            return self._serve(method, request, grpc_ctx, activation, target)

    def _stream(self, method, requests, grpc_ctx):
        activation, target = self._target(method, grpc_ctx)
        with self._unit(grpc_ctx):
            first = next(requests, None)
            if first is None:
                abort(grpc_ctx, errors.protocol("a stream with no request"))
            call, args, what, ended = self._begin(method, first, grpc_ctx, activation, target)
            replies, status = errors.attempt(what, lambda: iter(target.call(call, method, args)), ended)
            refused = None
            while status is None:
                value, status = errors.attempt(what, functools.partial(following, replies, refused), ended)
                if value is END:
                    return
                if status is None:
                    yield self._reply(method, what, value, grpc_ctx)
                    answer, _ = errors.attempt(what, functools.partial(next, requests, None))
                    if answer is None:
                        return  # the kernel has ended the call
                    refused = refusal(target, answer)
            self._abort(grpc_ctx, status, target)

    @contextlib.contextmanager
    def _unit(self, grpc_ctx):
        """_unit holds one unit of the count while a call runs, or refuses the call."""
        if not self.slots.acquire(blocking=False):
            grpc_ctx.abort(grpc.StatusCode.RESOURCE_EXHAUSTED, "")
        with self._lock:
            self.in_flight += 1
        try:
            yield
        finally:
            with self._lock:
                self.in_flight -= 1
            self.slots.release()

    def _target(self, method, grpc_ctx):
        """_target is the activation and the registration that a call names, or its refusal."""
        host = self.host
        conn = host.connections.get(grpc_ctx.peer())
        if conn is None or not conn.hello or not conn.major:
            abort(grpc_ctx, errors.protocol("a call before a Hello with a common major on its connection"))
        check_identity(host, grpc_ctx, "call")
        metadata: dict[str, list] = {}
        for key, value in grpc_ctx.invocation_metadata() or ():
            metadata.setdefault(key if isinstance(key, str) else key.decode("ascii", "replace"), []).append(value)
        activations = metadata.get(errors.METADATA_ACTIVATION, ())
        effect = _effect_id(metadata.get(errors.METADATA_EFFECT, ()))
        if len(activations) != 1 or not isinstance(activations[0], str) or not activations[0] or effect is None:
            abort(grpc_ctx, errors.protocol("a call before Hello, or whose metadata names no activation and effect"))
        activation = host.activations.get(activations[0])
        if activation is None or not activation.active:
            abort(grpc_ctx, errors.inactive())
        target = activation.targets.get(effect)
        if target is None or not self._same_definition(method, target.definition):
            abort(grpc_ctx, errors.inactive())
        return activation, target

    def _same_definition(self, method, definition: str) -> bool:
        """_same_definition reports whether target's definition is the service's definition."""
        for module in getattr(self.host, "modules", ()):
            if any(m.path == method.path for m in getattr(module, "METHODS", ())):
                return definition == str(module.DEFINITION)
        parts = method.path.strip("/").split("/")
        if len(parts) != 2 or "." not in parts[0]:
            return False
        package = parts[0].rsplit(".", 1)[0].split(".")
        if len(package) < 2 or not package[-1].startswith("v") or not package[-1][1:].isdigit() or not package[-2]:
            return False
        name, _, version = definition.partition("@")
        return name == package[-2] and version.partition(".")[0] == package[-1][1:]

    def _begin(self, method, request, grpc_ctx, activation, target):
        """_begin is the call context of a call, its arguments, its name and whether it has ended."""
        end = deadline(grpc_ctx)

        def ended():
            left = grpc_ctx.time_remaining()
            return not grpc_ctx.is_active() or (left is not None and left <= 0)

        callbacks = {name: kind(activation, definition, end, ended) for name, definition, kind in self.clients}
        call = callctx.Context(activation.config, activation.name, self.host.log, end, ended, callbacks)
        return call, [getattr(request, f) for f in method.fields], f"{method.name} of the registration {target.label}", ended

    def _abort(self, grpc_ctx, status, target):
        """_abort ends the call with status, an error of the contribution, by its name where it has one."""
        module = sys.modules.get(status.error.__module__) if status.error else None
        own = str(getattr(module, "DEFINITION", "")) == target.definition
        abort(grpc_ctx, status, status.error.name if own else "")

    def _serve(self, method, request, grpc_ctx, activation, target):
        call, args, what, ended = self._begin(method, request, grpc_ctx, activation, target)
        value, status = errors.attempt(what, lambda: target.call(call, method, args), ended)
        if status is not None:
            self._abort(grpc_ctx, status, target)
        if target.kind == "listener" and value is None:
            # A listener that answers nothing answers the empty reply of its call: its answer
            # is the payload of the chain, and None is no answer (ADR-041 decision 14).
            return method.reply()
        return self._reply(method, what, value, grpc_ctx)

    def _reply(self, method, what, value, grpc_ctx):
        """_reply is value as the message of a reply, within its bound."""
        reply, status = errors.attempt(what + "'s result", lambda: pack(method, value))
        if status is not None:
            abort(grpc_ctx, status)
        size = len(reply.SerializeToString())
        if size > errors.MESSAGE_BYTES:
            abort(grpc_ctx, errors.bound(f"a reply of {size} bytes, over the bound of {errors.MESSAGE_BYTES}"))
        return reply


def following(replies, refused):
    """following is the next reply of a generator, which gets refused, what went wrong with the last
    one, where it stands, or END."""
    try:
        return next(replies) if refused is None else replies.throw(refused)
    except StopIteration:
        return END


def refusal(target, answer) -> Exception | None:
    """refusal is what the answer to a reply of a stream says went wrong with it, or None: the error of
    the definition that it names, or else a RemoteError. The generator that yielded the reply gets it."""
    kept = getattr(answer, answer.DESCRIPTOR.fields[1].name)
    if not kept.failed:
        return None
    for module in list(sys.modules.values()):
        if str(getattr(module, "DEFINITION", "")) == target.definition:
            for own in list(vars(module).values()):
                if isinstance(own, type) and issubclass(own, _defs.DefinitionError) and own.name == kept.failed:
                    return own(kept.text)
    return errors.RemoteError(errors.UNKNOWN, "the kernel did not take it: " + kept.text)


def client(definition) -> type:
    """client is the class of the client of a callback definition: that of its generated module,
    which the declaration of its key imported, or the form that metrics and tracer have."""
    generated = (m.Client for m in list(sys.modules.values()) if getattr(m, "DEFINITION", None) == definition and hasattr(m, "Client"))
    return telemetry.CLIENTS.get(definition) or next(generated, callctx.CallbackEnvelope)


def abort(grpc_ctx, status, error: str = "") -> None:
    """abort ends the call with status: its code and its text, and in the trailer its reason, or
    the name that the definition of the call gives the error of its contribution."""
    if status.reason:
        grpc_ctx.set_trailing_metadata(((errors.METADATA_REASON, _text.status(status.reason)),))
    elif error:
        grpc_ctx.set_trailing_metadata(((errors.METADATA_ERROR, error),))
    code = CODES.get(status.code, grpc.StatusCode.UNKNOWN)
    grpc_ctx.abort(code, _text.status(status.message))


def check_identity(host, grpc_ctx, what: str) -> None:
    """check_identity refuses a dialler whose presented certificate is not the kernel's
    (ADR-041 decisions 21, 54 and 55; G4-D48); a Unix socket has no credentials and no check."""
    if host.credentials is None:
        return
    der = certificate(grpc_ctx)
    if der != host.credentials.kernel_der:
        host.log.warning("refused a %s of a dialler that is not the kernel: %s", what, fingerprint(der))
        abort(grpc_ctx, errors.Status(errors.UNAUTHENTICATED, "", "the dialler's certificate is not the kernel's"))


def _effect_id(values) -> int | None:
    """_effect_id reads the one decimal uint64 of aiops-effect, or None."""
    if len(values) != 1 or not isinstance(values[0], str) or not values[0]:
        return None
    if any(ch < "0" or ch > "9" for ch in values[0]):
        return None
    effect = int(values[0], 10)
    return effect if effect <= (1 << 64) - 1 else None


def pack(method, value):
    """pack builds the reply of one call from the value that its method returned."""
    names = [f.name for f in method.reply.DESCRIPTOR.fields]
    n = len(names)
    if n == 1:
        values = value if isinstance(value, tuple) else (value,)
        if len(values) != 1:
            raise errors.Panicked(f"the result of {method.name} is outside its contract: {len(values)} values for one field")
    elif not isinstance(value, tuple) or len(value) != n:
        raise errors.Panicked(f"the result of {method.name} is outside its contract: a tuple of {n} values")
    else:
        values = value
    for name, value in zip(names, values, strict=True):
        if isinstance(value, str):
            _text.check(f"{method.reply.DESCRIPTOR.full_name}.{name}", value)
    try:
        reply = method.reply(**dict(zip(names, values, strict=True)))
    except Exception as exc:
        raise errors.Panicked(f"the result of {method.name} is outside its contract: {exc}") from None
    _text.check_message(reply)
    return reply


def certificate(grpc_ctx) -> bytes | None:
    """certificate is the DER encoding of the certificate that a dialler presented, or None."""
    for value in (grpc_ctx.auth_context() or {}).get("x509_pem_cert", ()):
        try:
            return _listen.pem_der(value if isinstance(value, bytes) else value.encode("ascii"))
        except ValueError:
            return None
    return None


def fingerprint(der: bytes | None) -> str:
    """fingerprint is how a log names a certificate: the SHA-256 of its DER encoding."""
    return "" if der is None else hashlib.sha256(der).hexdigest()
