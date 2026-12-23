# SPDX-License-Identifier: Apache-2.0
"""`serve()`: the entry of a Python remote plugin (ADR-041 decisions 2, 3, 11, 19, 21, 23,
31, 34 and 35, and the addition of 2026-12-11 under decision 35; G4-D19, G4-D20, G4-D34,
G4-D35, G4-D47 and G4-D48).

`serve()` reads the two variables of decision 23, listens in the form they name, answers
`Hello`, serves one session per connection and the calls of each definition the plugin's
decorators name, and reads `kernel.pem` once at start. It is synchronous and runs calls on
a pool of threads: it serves `calls` calls at once, and its pool and the transport's limit
hold two threads more, for the sessions of a connection and of a reconnect. On the first
SIGTERM or SIGINT it stops accepting, waits at most 5 s, logs the calls still running and
leaves through `os._exit(0)` (decision 31; the addition of 2026-12-11). The process logs to
the kernel while it holds an activation, and to stderr while it holds none (the addition of
2026-12-23 under decision 35).
"""

from __future__ import annotations

import hashlib
import importlib.metadata
import json
import logging
import os
import signal
import sys
import threading
from concurrent.futures import ThreadPoolExecutor

import grpc
from google.protobuf import empty_pb2
from google.protobuf.message import DecodeError

from . import _calls, _decl, _defs, _listen, _schema, _session, _text, errors, telemetry
from ._wire import handshake_pb2, remote_v0_pb2, zz_glue

#: The name of the distribution, which `Hello.diagnostics` carries as `sdk` (G4-D34).
DISTRIBUTION = "aiops-sdk"

#: The manifest that `aiops-sdk manifest` writes beside the plugin's package (G4-D19).
MANIFEST = "plugin.yaml"

#: The major of the remote protocol that this SDK speaks, from the generated glue (G4-D9).
MAJORS = zz_glue.MAJORS

#: The most entries whose Hello was not followed by a Session that one process keeps.
PENDING_HELLOS = 64


class Conn:
    """The state of one connection of the transport, which carries one Hello and one session (decisions 2 and 5)."""

    __slots__ = ("hello", "major", "session")

    def __init__(self):
        self.hello = False
        self.major = False
        self.session = False


class Host:
    """The plugin process: its manifest, its declarations, its listener and its sessions."""

    def __init__(self, module, manifest: bytes, declarations, listener: _listen.Listener, calls: int):
        self.module = module
        self.manifest = manifest
        self.digest = "sha256:" + hashlib.sha256(manifest).hexdigest()
        self.plugin_id = field(_text.decode(manifest), "id")
        self.version = field(_text.decode(manifest), "version")
        self.decls = declarations
        self.listener = listener
        self.log = errors.log
        self.connections: dict[str, Conn] = {}
        self.lock = threading.Lock()
        self.activations: dict[str, _session.Activation] = {}
        self.definitions = sorted({str(c.definition) for c in declarations.contributions} | {str(l.definition) for l in declarations.listeners})
        self.modules = modules(self.definitions)
        self.volatile = _schema.volatile(declarations.config)
        self.credentials = listener.credentials
        self.calls = _calls.Calls(self, calls)

    @classmethod
    def start(cls, calls: int, environ=os.environ, module=None) -> "Host":
        """start reads the manifest, the declarations and the credentials once, and refuses a start that decision 19 refuses."""
        try:
            module = module or _decl.plugin_module()
        except Exception as exc:
            raise _listen.StartupError(f"the plugin's package: {exc}") from None
        path = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(module.__file__))), MANIFEST)
        try:
            with open(path, "rb") as f:
                manifest = f.read()
        except OSError as exc:
            raise _listen.StartupError(f"the manifest beside the plugin's package: {exc}") from None
        declarations = _decl.declarations(module)
        host = cls(module, manifest, declarations, _listen.listen(environ), calls)
        identify_bounds(host.version, host.definitions, host.plugin_id)
        return host

    def holds(self, ident: str) -> bool:
        """holds reports whether another live session of the process holds the activation."""
        return ident in self.activations

    def identify(self):
        """identify is the plugin's first message (decisions 6 and 11)."""
        return remote_v0_pb2.Identify(
            plugin=self.plugin_id, version=self.version, manifest_digest=self.digest, definitions=self.definitions, features=[]
        )

    def handlers(self) -> list:
        """handlers is the handshake's generic handlers and one of each definition that serve() serves."""
        return [*zz_glue.handlers(self.hello, self.session), *(module.handler(self.calls) for module in self.modules)]

    # The handshake and the session.

    def hello(self, raw: bytes, grpc_ctx) -> bytes:
        """hello answers the call of the handshake (decisions 2, 3 and 19)."""
        _calls.check_identity(self, grpc_ctx, "Hello")
        peer = grpc_ctx.peer()

        def refuse_duplicate():
            self.log.warning("refused a second Hello on its connection: peer %s", peer)
            _calls.abort(grpc_ctx, errors.protocol("a second Hello on its connection"))

        with self.lock:
            refused = self.credentials is not None and peer in self.connections
        if refused:
            refuse_duplicate()
        # With TLS each connection has a peer of its own, and one connection carries one
        # Hello exchange (decisions 2 and 5), so a second Hello on one connection is
        # refused, whether or not its Session opened; the entry is removed when its
        # session ends, so a later Hello from that peer string is a new connection. On a
        # Unix socket every connection has the same peer string, so two connections cannot
        # be told apart (the ceiling of G4-D48, reading 10 of the addition of 2026-12-01
        # under decision 35): a Hello there replaces the entry, and the kernel side's
        # reconnect is a new Hello. A Hello is validated before it changes any entry, so
        # an invalid Hello leaves the map as it was; a completely initialized connection
        # is published under the lock, with its common major, after the second-Hello
        # check is repeated. Entries whose Hello was not followed by a Session are bounded
        # to PENDING_HELLOS, the oldest evicted; a Session whose entry was evicted is
        # refused protocol as a session that does not follow one Hello, and the proxy
        # fails as decision 18 has it (a denial is not "not ready").
        # Check the byte limit before any decode. For a smaller message,
        # remotehost decodes the envelope as Empty before checking its fields.
        name, size = hello_bound(raw)
        try:
            if name and len(raw) <= errors.HELLO_BYTES:
                empty_pb2.Empty.FromString(raw)
            if name:
                self.log.warning("refused a Hello over a bound: peer %s, bound %s, size %d, bytes %d", grpc_ctx.peer(), name, size, len(raw))
                _calls.abort(grpc_ctx, errors.bound(f"a Hello over the bound of {name}"))
            message = handshake_pb2.Hello.FromString(raw)
        except DecodeError:
            self.log.warning("refused a Hello that does not decode: peer %s", grpc_ctx.peer())
            _calls.abort(grpc_ctx, errors.protocol("a Hello that does not decode"))
        if message.kind != handshake_pb2.KERNEL:
            self.log.warning("refused a Hello of another kind than KERNEL: peer %s, kind %d", grpc_ctx.peer(), message.kind)
            _calls.abort(grpc_ctx, errors.protocol(f"a Hello of kind {message.kind}, not KERNEL"))
        conn = Conn()
        conn.hello = True
        conn.major = any(major in message.majors for major in MAJORS)
        with self.lock:
            refused = self.credentials is not None and peer in self.connections
            if not refused:
                self.connections[peer] = conn
                pending = [p for p, c in self.connections.items() if c.hello and not c.session]
                for oldest in pending[: max(0, len(pending) - PENDING_HELLOS)]:
                    self.connections.pop(oldest, None)
        if refused:
            refuse_duplicate()
        entries = " ".join(f"{json.dumps(k)}={json.dumps(message.diagnostics[k])}" for k in sorted(message.diagnostics))
        self.log.info("accepted a Hello: peer %s, majors %s, diagnostics %s", grpc_ctx.peer(), list(message.majors), entries)
        if self.credentials is not None:
            self.log.info("the kernel: name %s, fingerprint %s", kernel_name(grpc_ctx), _calls.fingerprint(self.credentials.kernel_der))
        if not conn.major:
            self.log.warning("no common major: kernel %s, plugin %s", list(message.majors), list(MAJORS))
        answer = handshake_pb2.Hello(majors=list(MAJORS), kind=handshake_pb2.PLUGIN, diagnostics=diagnostics())
        return answer.SerializeToString()

    def session(self, requests, grpc_ctx):
        """session serves the one session of a connection (decisions 4 and 5)."""
        _calls.check_identity(self, grpc_ctx, "Session")
        peer = grpc_ctx.peer()
        with self.lock:
            conn = self.connections.get(peer)
            refusal = None
            if conn is None or not conn.hello or not conn.major:
                refusal = errors.protocol("a session that does not follow one Hello with a common major on its connection")
            elif conn.session:
                refusal = errors.protocol("a second session on its connection")
            else:
                conn.session = True
        if refusal is not None:
            _calls.abort(grpc_ctx, refusal)
        return _session.Session(self, grpc_ctx, requests, ended=lambda: self.ended(peer, conn)).run()

    def ended(self, peer: str, conn: Conn | None = None) -> None:
        """ended removes the connection of peer when its session ends (decision 5)."""
        with self.lock:
            if conn is None or self.connections.get(peer) is conn:
                self.connections.pop(peer, None)


def modules(definitions: list) -> list:
    """modules is the generated module of each definition that serve() serves, found in the process."""
    found = {}
    for module in list(sys.modules.values()):
        definition = getattr(module, "DEFINITION", None)
        if isinstance(definition, _defs.Definition) and hasattr(module, "handler") and hasattr(module, "METHODS"):
            found.setdefault(str(definition), module)
    missing = [d for d in definitions if d not in found]
    if missing:
        raise _listen.StartupError(f"no generated module of the definition {missing[0]} is imported")
    return [found[d] for d in definitions]


def diagnostics() -> dict:
    """diagnostics are the entries of a plugin's Hello (decision 2; G4-D34)."""
    try:
        version = importlib.metadata.version(DISTRIBUTION)
    except importlib.metadata.PackageNotFoundError:
        version = ""
    return {"sdk": DISTRIBUTION, "sdkVersion": version, "release": ""}


def hello_bound(raw: bytes) -> tuple[str, int]:
    """hello_bound is the bound of decision 19 that a Hello passes, and the size it passed, or ("", 0).

    It reads the fields as encoded until a record does not parse, as remote.HelloBound does:
    complete records before a malformed one still reach the bounds.
    """
    if len(raw) > errors.HELLO_BYTES:
        return f"{errors.HELLO_BYTES} bytes", len(raw)
    majors = entries = key = value = 0

    for field_number, wire_type, data in _records(raw):
        if field_number == 1 and wire_type == 0:
            majors += 1
        elif field_number == 1 and wire_type == 2:
            majors += _packed_majors(data)
        elif field_number == 3 and wire_type == 2:
            entries += 1
            for number, kind, part in _records(data):
                if kind == 2 and number == 1:
                    key = max(key, len(part))
                elif kind == 2 and number == 2:
                    value = max(value, len(part))

    if majors > errors.HELLO_MAJORS:
        return f"{errors.HELLO_MAJORS} majors", majors
    if entries > errors.HELLO_DIAGNOSTICS:
        return f"{errors.HELLO_DIAGNOSTICS} diagnostics", entries
    if key > errors.DIAGNOSTIC_KEY:
        return f"a key of {errors.DIAGNOSTIC_KEY} bytes", key
    if value > errors.DIAGNOSTIC_VALUE:
        return f"a value of {errors.DIAGNOSTIC_VALUE} bytes", value
    return "", 0


def _records(data: bytes):
    """Yield complete fields until the first malformed record, skipping nested groups."""
    groups: list[int] = []
    i, end = 0, len(data)
    while i < end:
        tag, i = _varint(data, i)
        if i < 0:
            return
        number, wire_type = tag >> 3, tag & 7
        if number < 1 or number > 0x7FFFFFFF:
            return
        if wire_type == 0:
            _, next_i = _varint(data, i)
            if next_i < 0:
                return
            value, i = data[i:next_i], next_i
        elif wire_type in (1, 5):  # fixed-width fields are not used by Hello
            i += 8 if wire_type == 1 else 4
            continue
        elif wire_type == 2:
            length, next_i = _varint(data, i)
            if next_i < 0 or length > end - next_i:
                return
            value, i = data[next_i : next_i + length], next_i + length
        elif wire_type == 3:
            groups.append(number)
            continue
        elif wire_type == 4:
            if not groups or groups[-1] != number:
                return
            groups.pop()
            continue
        else:
            return
        if not groups:
            yield number, wire_type, value


def _varint(data: bytes, i: int) -> tuple[int, int]:
    """_varint reads the varint of data at i and returns it with the next index, or (0, -1)."""
    value = 0
    for n in range(10):
        if i + n >= len(data):
            return 0, -1
        byte = data[i + n]
        if n == 9:
            return (value | (byte << 63), i + 10) if byte <= 1 else (0, -1)
        if byte < 0x80:
            return value | (byte << (7 * n)), i + n + 1
        value |= (byte & 0x7F) << (7 * n)
    return 0, -1


def _packed_majors(data: bytes) -> int:
    """_packed_majors counts the varints of a packed majors field until its bytes end or one does not parse."""
    count = i = 0
    while i < len(data):
        _, i = _varint(data, i)
        if i < 0:
            break
        count += 1
    return count


def kernel_name(grpc_ctx) -> str:
    """kernel_name is the common name of the certificate that a dialler presented."""
    for value in (grpc_ctx.auth_context() or {}).get("x509_common_name", ()):
        return value.decode("utf-8") if isinstance(value, bytes) else value
    return ""


def identify_bounds(version: str, definitions: list, plugin: str = "") -> None:
    """identify_bounds refuses, at start, an Identify field not valid UTF-8 or over a bound of decision 19
    (ADR-041 decisions 10 and 19, and their additions of 2026-12-02 and 2026-12-03; G4-D18 and G4-D19)."""

    def checked(field: str, value: str) -> None:
        try:
            _text.check(field, value)
        except _text.Utf8Error as exc:
            raise _listen.StartupError(str(exc)) from None

    checked("aiops.remote.v0.Identify.version", version)
    checked("aiops.remote.v0.Identify.plugin", plugin)
    for definition in definitions:
        checked("aiops.remote.v0.Identify.definitions", definition)
    if len(version.encode("utf-8")) > errors.IDENTIFY_VERSION:
        raise _listen.StartupError(f"the version of {MANIFEST} is of {len(version.encode('utf-8'))} bytes, over the bound of {errors.IDENTIFY_VERSION}")
    if len(definitions) > errors.IDENTIFY_DEFINITIONS:
        raise _listen.StartupError(f"the plugin names {len(definitions)} definitions, over the bound of {errors.IDENTIFY_DEFINITIONS}")
    for definition in definitions:
        if len(definition.encode("utf-8")) > errors.IDENTIFY_NAME:
            raise _listen.StartupError(f"the definition {definition} is over the bound of {errors.IDENTIFY_NAME} bytes")


def server(host: "Host", calls: int):
    """server is the transport of serve(): a pool of calls+2 threads, the same limit on calls at once, and no interceptor."""
    return grpc.server(
        ThreadPoolExecutor(max_workers=calls + 2),
        maximum_concurrent_rpcs=calls + 2,
        options=(("grpc.max_receive_message_length", errors.MESSAGE_BYTES), ("grpc.max_send_message_length", errors.MESSAGE_BYTES)),
    )


def field(text: str, name: str) -> str:
    """field reads one top-level string of the closed shape that `aiops-sdk manifest` writes (G4-D19)."""
    prefix = name + ": "
    for line in text.split("\n"):
        if line.startswith(prefix):
            value = line[len(prefix) :]
            return json.loads(value) if value.startswith('"') else value
    raise _listen.StartupError(f"{MANIFEST} has no {name}")


def serve(calls: int = 32) -> None:
    """serve listens, authenticates, answers Hello and serves the plugin until it is terminated.

    `calls` is the number of calls that serve() serves at once (ADR-041 decision 31; G4-D35).
    """
    if calls < 1:
        raise ValueError(f"serve() needs at least one call, not {calls}")
    handler = telemetry.LogHandler()
    handler.install()
    host = Host.start(calls)
    handler.activations = host.activations
    transport = server(host, calls)
    transport.add_generic_rpc_handlers(tuple(host.handlers()))
    started = False
    pending = None

    def stop(signum, frame):
        nonlocal pending
        if pending is not None:
            return
        pending = signum
        if started:
            shutdown(signum)

    def shutdown(signum):
        host.log.info("stopping on signal %d: no call is accepted, and the calls in flight have 5 s", signum)
        transport.stop(5).wait(5)
        host.log.warning("the calls still running at the end: %d", host.calls.in_flight)
        logging.shutdown()
        sys.stderr.flush()
        os._exit(0)

    # Binding publishes the socket. Remember a signal during bind/start without
    # calling into a transport that has not finished starting or still holds its lock.
    previous = {sig: signal.signal(sig, stop) for sig in (signal.SIGTERM, signal.SIGINT)}
    try:
        host.listener.add(transport)
        transport.start()
    except BaseException:
        for sig, handler in previous.items():
            signal.signal(sig, handler)
        raise
    started = True
    if pending is not None:
        shutdown(pending)
    host.log.info("serving %s at %s", host.plugin_id, host.listener.address)
    threading.Event().wait()
