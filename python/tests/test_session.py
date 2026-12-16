# SPDX-License-Identifier: Apache-2.0
"""`serve()` at start and on its own: the manifest beside the package, `Identify`, the
bounds of `Hello`, the pending answers of the reader, the activation and its registrations,
the count, and the exit of decision 31 (ADR-041 decisions 2, 5, 11, 19, 31, 47 and 50;
G4-D16, G4-D19, G4-D35 and G4-D47; ADR-034 S2b cases 2 and 9).

The session cases drive a `Session` directly, with the kernel's frames pushed into its
request iterator and its answers read from the sender's queue, so that a case shows the
order of the frames that one connection carries without a socket.
"""

from __future__ import annotations

import base64
import dataclasses
import hashlib
import logging
import os
import queue
import signal
import subprocess
import sys
import threading
import time
from pathlib import Path
from types import SimpleNamespace

import grpc
import pytest

try:  # the commit before serve() exists: every case is marked expected to fail
    from aiops_sdk import _decl, _defs, _listen, _schema, _session, errors
    from aiops_sdk import serve as _serve_function

    serve = sys.modules["aiops_sdk.serve"]
except ImportError:
    _decl = _listen = _schema = _session = errors = serve = None
try:
    from aiops_sdk import context as callctx
except ImportError:
    callctx = None
from aiops_sdk._wire import remote_v0_pb2
from aiops_sdk.defs import echoers_v0, stampers_v0

from defs import probe_v0

REPO = Path(__file__).resolve().parents[2]
IDENT = remote_v0_pb2.ActivationId(replica=b"1" * 16, epoch=1)
NAME = IDENT.replica.hex() + "/1"

#: Synthetic certificate fixtures: the DER bytes are never parsed by this SDK, which
#: compares the DER encoding of the PEM block with `kernel.pem` (ADR-041 decision 21).
KERNEL_DER = b"aiops-test kernel certificate"
OTHER_DER = b"aiops-test other certificate"


def cert_pem(der: bytes) -> bytes:
    return b"-----BEGIN CERTIFICATE-----\n" + base64.b64encode(der) + b"\n-----END CERTIFICATE-----\n"


KERNEL_PEM = cert_pem(KERNEL_DER)
OTHER_PEM = cert_pem(OTHER_DER)


class Abort(Exception):
    """The end of a call that the fake context refuses."""


class FakeContext:
    """Enough of the gRPC context for a session that runs without a transport."""

    def __init__(self, cert=KERNEL_PEM):
        self.code = None
        self.details = None
        self.trailers = None
        self.peer_name = "unix:"
        self.cert = cert

    def peer(self):
        return self.peer_name

    def time_remaining(self):
        return None

    def is_active(self):
        return True

    def auth_context(self):
        return {} if self.cert is None else {"x509_pem_cert": (self.cert,)}

    def set_code(self, code):
        self.code = code

    def set_details(self, text):
        self.details = text

    def set_trailing_metadata(self, metadata):
        self.trailers = metadata

    def abort(self, code, details):
        self.code, self.details = code, details
        raise Abort()


class Requests:
    """The kernel's request iterator of one session, fed by a case."""

    def __init__(self):
        self.frames = queue.Queue()

    def push(self, frame):
        self.frames.put(frame.SerializeToString())

    def end(self):
        self.frames.put(None)

    def __iter__(self):
        while True:
            raw = self.frames.get()
            if raw is None:
                return
            yield raw


class Host:
    """A host enough for a session: its declarations, its activations and its log."""

    def __init__(self, declarations, *, volatile=False):
        self.decls = declarations
        self.activations: dict = {}
        self.lock = threading.Lock()
        self.volatile = volatile
        self.log = errors.log
        self.plugin_id = "aiops-test/session"
        self.version = "0.0.1"
        self.digest = "sha256:" + "0" * 64
        self.definitions: list = []

    def identify(self):
        return remote_v0_pb2.Identify(
            plugin=self.plugin_id, version=self.version, manifest_digest=self.digest, definitions=self.definitions, features=[]
        )

    def holds(self, ident):
        return ident in self.activations


class Stage:
    """One session, driven directly: the frames in, the answers out."""

    def __init__(self, host):
        self.host = host
        self.requests = Requests()
        self.context = FakeContext()
        self.session = _session.Session(host, self.context, self.requests)
        self.out: queue.Queue = queue.Queue()
        self.iterator = self.session.run()
        self.thread = threading.Thread(target=self.pump, daemon=True)
        self.thread.start()

    def pump(self):
        try:
            for raw in self.iterator:
                self.out.put(remote_v0_pb2.PluginFrame.FromString(raw))
        finally:
            self.out.put(None)

    def push(self, **frame):
        self.requests.push(remote_v0_pb2.KernelFrame(**frame))

    def next(self, timeout=5.0):
        frame = self.out.get(timeout=timeout)
        assert frame is not None, "the session ended"
        return frame

    def quiet(self, seconds=0.2):
        """quiet asserts that no answer comes inside seconds."""
        with pytest.raises(queue.Empty):
            self.out.get(timeout=seconds)

    def close(self):
        self.requests.end()
        while self.out.get(timeout=5) is not None:
            pass
        self.thread.join(timeout=5)


class Echoer(echoers_v0.Echoer):
    def registration_name(self, config):
        return "echoer-1"

    def echo(self, ctx, msg):
        return "hi " + msg


class Second(echoers_v0.Echoer):
    def registration_name(self, config):
        return "echoer-2"

    def echo(self, ctx, msg):
        return "again " + msg


class Stamper(stampers_v0.Stamper):
    def registration_name(self, config):
        return "stamper-1"

    def stamp(self, ctx, body):
        return "stamped " + body


def contributions(*classes):
    return tuple(_decl.Contribution(cls=cls, definition=definition_of(cls), key=cls.key, config=None, needs=(), wants=()) for cls in classes)


def definition_of(cls):
    return echoers_v0.DEFINITION if cls.key is echoers_v0.ECHOERS else stampers_v0.DEFINITION


def declarations(*, contributions=(), listeners=(), config=None, uses=(), definitions=()):
    return _decl.Declarations(tuple(contributions), tuple(listeners), config, tuple(uses), tuple(definitions or (echoers_v0.DEFINITION,)))


def open_session(stage, *, features=()):
    stage.push(id=1, open=remote_v0_pb2.Open(activation=IDENT, features=list(features)))
    return stage.next()


def activate(stage, config=b"{}", ident=IDENT, re=2):
    stage.push(id=re, activate=remote_v0_pb2.Activate(activation=ident, generation="g", config=config))


def answer(stage, frame, status=None):
    stage.push(id=frame.re + 100, re=frame.id, result=remote_v0_pb2.Result(status=status or remote_v0_pb2.Status(code=0)))


# The start.


def test_the_manifest_beside_the_package_is_read_with_its_digest_id_and_version(tmp_path, monkeypatch):
    package = tmp_path / "pkg"
    package.mkdir()
    manifest = b'# written by aiops-sdk manifest from plugin.toml and the decorators\nid: "aiops-test/smoke"\nversion: 0.0.1\n'
    (tmp_path / "plugin.yaml").write_bytes(manifest)
    module = type(sys)("pkg")
    module.__file__ = str(package / "__init__.py")
    reads = []
    monkeypatch.setattr(serve._decl, "declarations", lambda m: declarations())
    real = _listen.read_credentials

    def read_credentials(directory):
        reads.append(directory)
        return real(directory)

    monkeypatch.setattr(_listen, "read_credentials", read_credentials)
    credentials = tmp_path / "creds"
    credentials.mkdir()
    for name in _listen.NAMES:
        (credentials / name).write_bytes(b"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")
    host = serve.Host.start(4, {_listen.LISTEN: "127.0.0.1:7443", _listen.CREDENTIALS: str(credentials)}, module=module)
    assert (host.plugin_id, host.version) == ("aiops-test/smoke", "0.0.1")
    assert host.digest == "sha256:" + hashlib.sha256(manifest).hexdigest()
    assert host.manifest == manifest and reads == [str(credentials)]


def test_a_manifest_that_is_absent_is_refused_at_start(tmp_path, monkeypatch):
    package = tmp_path / "pkg"
    package.mkdir()
    module = type(sys)("pkg")
    module.__file__ = str(package / "__init__.py")
    monkeypatch.setattr(serve._decl, "declarations", lambda m: declarations())
    with pytest.raises(_listen.StartupError) as caught:
        serve.Host.start(4, {_listen.LISTEN: str(tmp_path)}, module=module)
    assert "plugin.yaml" in str(caught.value)


def test_identify_names_the_definitions_registered_and_listened_on(tmp_path, monkeypatch):
    package = tmp_path / "pkg"
    package.mkdir()
    (tmp_path / "plugin.yaml").write_bytes(b'id: "aiops-test/serve"\nversion: 0.0.1\n')
    module = type(sys)("pkg")
    module.__file__ = str(package / "__init__.py")
    listener = _decl.Listener(func=lambda ctx, msg: None, definition=probe_v0.DEFINITION, hook=probe_v0.PROBE_SEEN, stage="early", config=None, needs=(), wants=())
    monkeypatch.setattr(
        serve._decl,
        "declarations",
        lambda m: declarations(contributions=contributions(Echoer), listeners=(listener,)),
    )
    host = serve.Host.start(4, {_listen.LISTEN: str(tmp_path / "run")}, module=module)
    assert host.definitions == ["echoers@0.2", "probe@0.1"]
    assert host.identify().definitions == ["echoers@0.2", "probe@0.1"]


def test_the_hello_bounds_are_measured_on_the_raw_bytes():
    hello = remote_v0_pb2
    from aiops_sdk._wire import handshake_pb2

    assert serve.hello_bound(b"x" * 4097) == ("4096 bytes", 4097)
    packed = b"\x0a\x11" + b"\x00" * 17  # 17 majors, packed
    assert serve.hello_bound(packed) == ("16 majors", 17)
    diagnostics = handshake_pb2.Hello(majors=[0], diagnostics={f"k{i}": "v" for i in range(9)}).SerializeToString()
    assert serve.hello_bound(diagnostics)[0] == "8 diagnostics"
    long_key = handshake_pb2.Hello(majors=[0], diagnostics={"k" * 65: "v"}).SerializeToString()
    assert serve.hello_bound(long_key)[0] == "a key of 64 bytes"
    long_value = handshake_pb2.Hello(majors=[0], diagnostics={"k": "v" * 257}).SerializeToString()
    assert serve.hello_bound(long_value)[0] == "a value of 256 bytes"
    assert serve.hello_bound(handshake_pb2.Hello(majors=[0, 1]).SerializeToString()) == ("", 0)
    assert serve.hello_bound(b"\x08\x00" * 17) == ("16 majors", 17)


def test_the_hello_bounds_count_fields_as_encoded_even_duplicates():
    def varint(n):
        out = b""
        while n > 127:
            out += bytes([(n & 127) | 128])
            n >>= 7
        return out + bytes([n])

    def field(number, data):
        return varint((number << 3) | 2) + varint(len(data)) + data

    def diagnostic(key=b"k", value=b"v"):
        return field(1, key) + field(2, value)

    repeated_key = field(1, b"k" * 65) + field(1, b"k") + field(2, b"v" * 257) + field(2, b"v")
    assert serve.hello_bound(field(3, repeated_key)) == ("a key of 64 bytes", 65)
    repeated_value = field(1, b"k") + field(2, b"v" * 257) + field(2, b"v")
    assert serve.hello_bound(field(3, repeated_value)) == ("a value of 256 bytes", 257)
    duplicate_long = field(3, diagnostic(b"release", b"v" * 257)) + field(3, diagnostic(b"release", b"v"))
    assert serve.hello_bound(duplicate_long) == ("a value of 256 bytes", 257)
    same_key = b"".join(field(3, diagnostic()) for _ in range(9))
    assert serve.hello_bound(same_key) == ("8 diagnostics", 9)
    invalid_utf8 = field(3, diagnostic(b"\xff" * 65))
    assert serve.hello_bound(invalid_utf8) == ("a key of 64 bytes", 65)
    truncated_packed = field(1, b"\x00" * 17 + b"\x80")
    assert serve.hello_bound(truncated_packed) == ("16 majors", 17)


@pytest.mark.xfail(strict=True, reason="expectfail: hello_bound forgets complete records before a malformed one")
def test_the_hello_bound_keeps_complete_records_before_a_malformed_one():
    def varint(n):
        out = b""
        while n > 127:
            out += bytes([(n & 127) | 128])
            n >>= 7
        return out + bytes([n])

    def field(number, data):
        return varint((number << 3) | 2) + varint(len(data)) + data

    assert serve.hello_bound(b"\x08\x00" * 17 + b"\x80") == ("16 majors", 17)
    malformed = field(3, field(1, b"k" * 65) + b"\x80")
    assert serve.hello_bound(malformed) == ("a key of 64 bytes", 65)
    assert serve.hello_bound(b"\xff") == ("", 0)


@pytest.mark.xfail(strict=True, reason="expectfail: a Hello with a malformed diagnostic loses its exceeded bound")
def test_a_malformed_hello_refuses_its_bound_only_inside_a_decodable_message():
    def varint(n):
        out = b""
        while n > 127:
            out += bytes([(n & 127) | 128])
            n >>= 7
        return out + bytes([n])

    def field(number, data):
        return varint((number << 3) | 2) + varint(len(data)) + data

    host = serve_host()
    malformed_diagnostic = field(3, field(1, b"k" * 65) + b"\x80")
    ctx = hello_context("peer")
    with pytest.raises(Abort):
        host.hello(malformed_diagnostic, ctx)
    assert ctx.code == grpc.StatusCode.RESOURCE_EXHAUSTED
    assert ctx.details == "a Hello over the bound of a key of 64 bytes"
    assert ctx.trailers == ((errors.METADATA_REASON, errors.BOUND),)
    assert host.connections == {}
    malformed_outer = b"\x08\x00" * 17 + b"\x80"
    ctx = hello_context("peer-outer")
    with pytest.raises(Abort):
        host.hello(malformed_outer, ctx)
    assert ctx.code == grpc.StatusCode.INVALID_ARGUMENT
    assert ctx.details == "a Hello that does not decode"
    assert ctx.trailers == ((errors.METADATA_REASON, errors.PROTOCOL),)


def serve_host(credentials=None):
    """serve_host is a real Host for the handshake and connection map cases."""
    module = type(sys)("pkg")
    listener = SimpleNamespace(credentials=credentials)
    return serve.Host(module, b'id: "aiops-test/serve"\nversion: 0.0.1\n', declarations(), listener, 4)


def hello_context(peer="peer", cert=KERNEL_PEM):
    ctx = FakeContext(cert=cert)
    ctx.peer_name = peer
    return ctx


def kernel_hello():
    from aiops_sdk._wire import handshake_pb2

    return handshake_pb2.Hello(majors=[0], kind=handshake_pb2.KERNEL).SerializeToString()


class CallbackContext(FakeContext):
    """A context that runs the callbacks that the SDK adds when its Hello call ends."""

    def __init__(self, peer):
        super().__init__()
        self.peer_name = peer
        self.callbacks = []

    def add_callback(self, callback):
        self.callbacks.append(callback)
        return True

    def close(self):
        for callback in self.callbacks:
            callback()


def tls_host():
    """tls_host is a Host with credentials, whose peer string names one connection."""
    return serve_host(SimpleNamespace(kernel_der=KERNEL_DER))


#: The bound of the entries whose Hello was not followed by a Session.
PENDING = 64


def test_a_second_hello_on_one_tls_connection_is_refused():
    """A second Hello on one TLS connection is refused, as the cross test wants (ADR-041 d2, d5)."""
    host = tls_host()
    raw = kernel_hello()
    ctx = CallbackContext("peer")
    host.hello(raw, ctx)
    ctx.close()
    second = CallbackContext("peer")
    with pytest.raises(Abort):
        host.hello(raw, second)
    assert second.code == grpc.StatusCode.INVALID_ARGUMENT
    assert second.details == "a second Hello on its connection"
    assert second.trailers == ((errors.METADATA_REASON, errors.PROTOCOL),)


def test_a_second_hello_on_one_tls_connection_before_its_session_is_refused():
    """A second Hello is refused whether or not a Session opened on the connection (ADR-041 d2, d5)."""
    host = tls_host()
    raw = kernel_hello()
    host.hello(raw, CallbackContext("peer"))
    second = CallbackContext("peer")
    with pytest.raises(Abort):
        host.hello(raw, second)
    assert second.code == grpc.StatusCode.INVALID_ARGUMENT
    assert second.details == "a second Hello on its connection"


def test_a_closed_hello_call_leaves_its_connection_entry_for_its_session():
    """The entry outlives the Hello call, and its session removes it at its end (ADR-041 d2, d5)."""
    host = tls_host()
    raw = kernel_hello()
    ctx = CallbackContext("peer")
    host.hello(raw, ctx)
    ctx.close()
    assert "peer" in host.connections
    requests = Requests()
    iterator = host.session(requests, hello_context("peer"))
    thread = threading.Thread(target=lambda: list(iterator), daemon=True)
    thread.start()
    requests.end()
    thread.join(timeout=5)
    assert host.connections == {}


@pytest.mark.parametrize(
    "cert",
    [
        pytest.param(OTHER_PEM, id="another certificate"),
        pytest.param(None, id="no certificate"),
    ],
)
def test_a_hello_of_a_dialler_that_is_not_the_kernel_is_refused(cert, caplog):
    """Hello refuses a dialler that fails decision 21 before touching the connection map (d21, d54, d55, G4-D48)."""
    host = tls_host()
    ctx = hello_context("peer", cert=cert)
    with caplog.at_level(logging.WARNING, logger="aiops_sdk"):
        with pytest.raises(Abort):
            host.hello(kernel_hello(), ctx)
    assert ctx.code == grpc.StatusCode.UNAUTHENTICATED
    assert ctx.details == "the dialler's certificate is not the kernel's"
    assert ctx.trailers is None
    assert host.connections == {}
    assert "refused a Hello of a dialler that is not the kernel" in caplog.text
    if cert is not None:
        assert hashlib.sha256(OTHER_DER).hexdigest() in caplog.text


def test_a_refused_hello_leaves_the_connection_entry_of_its_peer_as_it_was():
    """The identity comparison runs before the connection state changes (d21, d55, G4-D48)."""
    host = tls_host()
    raw = kernel_hello()
    host.hello(raw, hello_context("peer"))
    entry = host.connections["peer"]
    second = hello_context("peer", cert=OTHER_PEM)
    with pytest.raises(Abort):
        host.hello(raw, second)
    assert second.code == grpc.StatusCode.UNAUTHENTICATED
    assert host.connections == {"peer": entry}
    assert entry.hello and not entry.session


@pytest.mark.parametrize(
    "cert",
    [
        pytest.param(OTHER_PEM, id="another certificate"),
        pytest.param(None, id="no certificate"),
    ],
)
def test_a_session_of_a_dialler_that_is_not_the_kernel_is_refused(cert, caplog):
    """Session refuses a dialler that fails decision 21 before marking the connection's session (d21, d54, d55, G4-D48)."""
    host = tls_host()
    good = hello_context("peer")
    host.hello(kernel_hello(), good)
    entry = host.connections["peer"]
    bad = hello_context("peer", cert=cert)
    requests = Requests()
    with caplog.at_level(logging.WARNING, logger="aiops_sdk"):
        with pytest.raises(Abort):
            host.session(requests, bad)
    assert bad.code == grpc.StatusCode.UNAUTHENTICATED
    assert bad.details == "the dialler's certificate is not the kernel's"
    assert bad.trailers is None
    assert host.connections == {"peer": entry}
    assert not entry.session
    assert "refused a Session of a dialler that is not the kernel" in caplog.text
    if cert is not None:
        assert hashlib.sha256(OTHER_DER).hexdigest() in caplog.text
    requests = Requests()
    iterator = host.session(requests, good)
    thread = threading.Thread(target=lambda: list(iterator), daemon=True)
    thread.start()
    requests.end()
    thread.join(timeout=5)
    assert host.connections == {}


def test_a_second_hello_on_a_unix_socket_replaces_the_entry():
    """On a Unix socket one peer string names every connection, so a Hello is a new connection (G4-D48, reading 10)."""
    host = serve_host()
    raw = kernel_hello()
    ctx = CallbackContext("unix:")
    host.hello(raw, ctx)
    entry = host.connections["unix:"]
    ctx.close()
    host.hello(raw, CallbackContext("unix:"))
    assert "unix:" in host.connections and host.connections["unix:"] is not entry


def test_the_pending_hello_entries_are_bounded_and_the_oldest_is_evicted():
    """The entries without a Session are bounded, and the oldest is evicted first (ADR-041 d5)."""
    host = tls_host()
    raw = kernel_hello()
    for i in range(PENDING):
        host.hello(raw, hello_context(f"peer-{i}"))
    assert len(host.connections) == PENDING
    host.hello(raw, hello_context("peer-new"))
    assert len(host.connections) == PENDING
    assert "peer-0" not in host.connections
    assert "peer-1" in host.connections and "peer-new" in host.connections


def test_a_session_needs_its_own_hello_after_an_evicted_or_ended_entry_is_refused():
    """No Session follows an ended or evicted entry without its own Hello (ADR-041 d2, d4, d5)."""
    host = tls_host()
    raw = kernel_hello()
    ctx = hello_context("ended")
    host.hello(raw, ctx)
    requests = Requests()
    iterator = host.session(requests, ctx)
    thread = threading.Thread(target=lambda: list(iterator), daemon=True)
    thread.start()
    requests.end()
    thread.join(timeout=5)
    assert "ended" not in host.connections
    after_end = hello_context("ended")
    with pytest.raises(Abort):
        host.session(Requests(), after_end)
    assert after_end.code == grpc.StatusCode.INVALID_ARGUMENT
    assert after_end.details == "a session that does not follow one Hello with a common major on its connection"
    for i in range(PENDING):
        host.hello(raw, hello_context(f"peer-{i}"))
    host.hello(raw, hello_context("evicts"))
    evicted = hello_context("peer-0")
    evicted_requests = Requests()
    try:
        with pytest.raises(Abort):
            host.session(evicted_requests, evicted)
    finally:
        evicted_requests.end()
    assert evicted.code == grpc.StatusCode.INVALID_ARGUMENT
    assert evicted.details == "a session that does not follow one Hello with a common major on its connection"


def test_the_connections_map_is_empty_after_the_sessions_end():
    """The connection entry is removed when its session ends (ADR-041 d5)."""
    host = serve_host()
    raw = kernel_hello()
    for _ in range(2):
        ctx = hello_context("peer")
        host.hello(raw, ctx)
        assert "peer" in host.connections
        requests = Requests()
        iterator = host.session(requests, ctx)
        thread = threading.Thread(target=lambda: list(iterator), daemon=True)
        thread.start()
        requests.end()
        thread.join(timeout=5)
        assert host.connections == {}


def invalid_hellos():
    from aiops_sdk._wire import handshake_pb2

    return [
        pytest.param(
            b"x" * (errors.HELLO_BYTES + 1),
            grpc.StatusCode.RESOURCE_EXHAUSTED,
            errors.BOUND,
            f"a Hello over the bound of {errors.HELLO_BYTES} bytes",
            id="over a bound",
        ),
        pytest.param(b"\xff\xff\xff", grpc.StatusCode.INVALID_ARGUMENT, errors.PROTOCOL, "a Hello that does not decode", id="does not decode"),
        pytest.param(
            handshake_pb2.Hello(majors=[0], kind=handshake_pb2.PLUGIN).SerializeToString(),
            grpc.StatusCode.INVALID_ARGUMENT,
            errors.PROTOCOL,
            f"a Hello of kind {handshake_pb2.PLUGIN}, not KERNEL",
            id="wrong kind",
        ),
    ]


@pytest.mark.parametrize("bad,code,reason,details", invalid_hellos())
def test_an_invalid_hello_leaves_accepted_connections_and_keeps_duplicate_precedence(bad, code, reason, details):
    """An invalid Hello changes no entry and evicts none; a second Hello on a TLS connection is still protocol first (d2, d5, d19, G4-D48)."""
    host = tls_host()
    raw = kernel_hello()
    for i in range(PENDING):
        host.hello(raw, hello_context(f"peer-{i}"))
    accepted = host.connections["peer-0"]
    before = dict(host.connections)
    duplicate = hello_context("peer-0")
    with pytest.raises(Abort):
        host.hello(bad, duplicate)
    assert duplicate.code == grpc.StatusCode.INVALID_ARGUMENT
    assert duplicate.details == "a second Hello on its connection"
    assert duplicate.trailers == ((errors.METADATA_REASON, errors.PROTOCOL),)
    assert host.connections == before
    fresh = hello_context("peer-new")
    with pytest.raises(Abort):
        host.hello(bad, fresh)
    assert fresh.code == code
    assert fresh.details == details
    assert fresh.trailers == ((errors.METADATA_REASON, reason),)
    assert host.connections == before
    assert accepted.hello and accepted.major and not accepted.session


@pytest.mark.parametrize("bad,code,reason,details", invalid_hellos())
def test_an_invalid_hello_does_not_replace_a_unix_connection(bad, code, reason, details):
    """On a Unix socket an invalid Hello leaves the accepted entry in place (d2, d5, d19, G4-D48)."""
    host = serve_host()
    raw = kernel_hello()
    host.hello(raw, hello_context("unix:"))
    entry = host.connections["unix:"]
    ctx = hello_context("unix:")
    with pytest.raises(Abort):
        host.hello(bad, ctx)
    assert ctx.code == code
    assert ctx.details == details
    assert ctx.trailers == ((errors.METADATA_REASON, reason),)
    assert host.connections == {"unix:": entry}
    assert entry.hello and entry.major and not entry.session


def test_a_hello_publishes_a_connection_only_with_its_major(monkeypatch):
    """No caller sees a Hello connection before its validation and common major are set (d2, d5, G4-D48)."""
    host = tls_host()
    real = host.log
    entered, release = threading.Event(), threading.Event()

    def info(message, *args):
        if message.startswith("accepted a Hello"):
            entered.set()
            assert release.wait(timeout=5)
        return real.info(message, *args)

    monkeypatch.setattr(host, "log", SimpleNamespace(warning=real.warning, info=info))
    outcome = []

    def call():
        try:
            outcome.append(host.hello(kernel_hello(), hello_context("peer")))
        except BaseException as exc:
            outcome.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    try:
        assert entered.wait(timeout=5)
        conn = host.connections.get("peer")
        assert conn is None or (conn.hello and conn.major and not conn.session)
    finally:
        release.set()
        thread.join(timeout=5)
    assert not thread.is_alive() and len(outcome) == 1 and isinstance(outcome[0], bytes)
    conn = host.connections["peer"]
    assert conn.hello and conn.major and not conn.session


def test_a_hello_accepted_during_validation_keeps_its_connection(monkeypatch):
    """A competing Hello wins during validation; refuse the other outside the map lock."""
    host = tls_host()
    raw, original = kernel_hello(), serve.hello_bound
    accepted = []

    def validate(data):
        monkeypatch.setattr(serve, "hello_bound", original)
        host.hello(raw, hello_context("peer"))
        accepted.append(host.connections["peer"])
        return original(data)

    ctx = hello_context("peer")
    abort = ctx.abort

    def refuse(code, details):
        assert not host.lock.locked()
        abort(code, details)

    monkeypatch.setattr(serve, "hello_bound", validate)
    monkeypatch.setattr(ctx, "abort", refuse)
    with pytest.raises(Abort):
        host.hello(raw, ctx)
    assert ctx.trailers == ((errors.METADATA_REASON, errors.PROTOCOL),)
    assert accepted == [host.connections["peer"]]


def test_a_second_session_on_a_unix_socket_is_refused():
    """One session per accepted Hello on a Unix socket too, while a fresh Hello reconnects and an old session's end keeps a newer entry (d4, d5, G4-D48)."""
    host = serve_host()
    raw = kernel_hello()
    hello = hello_context("unix:")
    host.hello(raw, hello)
    entry = host.connections["unix:"]
    requests = Requests()
    iterator = host.session(requests, hello)
    thread = threading.Thread(target=lambda: list(iterator), daemon=True)
    thread.start()
    try:
        second = hello_context("unix:")
        with pytest.raises(Abort):
            host.session(Requests(), second)
        assert second.code == grpc.StatusCode.INVALID_ARGUMENT
        assert second.details == "a second session on its connection"
        assert second.trailers == ((errors.METADATA_REASON, errors.PROTOCOL),)
        assert host.connections["unix:"] is entry
        assert entry.session
        fresh_ctx = hello_context("unix:")
        host.hello(raw, fresh_ctx)
        fresh = host.connections["unix:"]
        assert fresh is not entry and fresh.hello and fresh.major and not fresh.session
    finally:
        requests.end()
        thread.join(timeout=5)
    assert not thread.is_alive()
    assert host.connections == {"unix:": fresh}
    fresh_requests = Requests()
    fresh_iterator = host.session(fresh_requests, fresh_ctx)
    fresh_thread = threading.Thread(target=lambda: list(fresh_iterator), daemon=True)
    fresh_thread.start()
    fresh_requests.end()
    fresh_thread.join(timeout=5)
    assert not fresh_thread.is_alive()
    assert host.connections == {}
    after = hello_context("unix:")
    with pytest.raises(Abort):
        host.session(Requests(), after)
    assert after.code == grpc.StatusCode.INVALID_ARGUMENT
    assert after.details == "a session that does not follow one Hello with a common major on its connection"


# The session.


def test_open_answers_identify():
    host = Host(declarations(contributions=contributions(Echoer)))
    host.definitions = ["echoers@0.2"]
    stage = Stage(host)
    identify = open_session(stage).identify
    assert identify.plugin == "aiops-test/session" and identify.version == "0.0.1"
    assert identify.manifest_digest == host.digest and list(identify.definitions) == ["echoers@0.2"]
    assert list(identify.features) == []
    stage.close()


def test_a_second_open_is_refused_protocol():
    stage = Stage(Host(declarations()))
    open_session(stage)
    stage.push(id=2, open=remote_v0_pb2.Open(activation=IDENT))
    result = stage.next().result
    assert (result.status.code, result.status.reason) == (errors.INVALID_ARGUMENT, "protocol")
    stage.close()


def test_an_activate_before_open_is_refused_protocol():
    stage = Stage(Host(declarations()))
    activate(stage)
    frame = stage.next()
    assert frame.activated.status.code == errors.INVALID_ARGUMENT and frame.activated.status.reason == "protocol"
    stage.close()


def test_each_register_is_awaited_before_activated():
    host = Host(declarations(contributions=contributions(Echoer, Second), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    first = stage.next()
    assert first.register.effect_id == 1 and first.register.contribution.name == "echoer-1"
    assert first.register.definition == "echoers@0.2"
    stage.quiet()
    answer(stage, first)
    second = stage.next()
    assert second.register.effect_id == 2 and second.register.contribution.name == "echoer-2"
    answer(stage, second)
    activated = stage.next()
    assert activated.activated.status.code == errors.OK
    assert host.activations[NAME].targets[1].label == "echoer-1"
    stage.close()


def test_two_listeners_register_at_their_two_stages():
    listeners = (
        _decl.Listener(func=lambda ctx, msg: None, definition=probe_v0.DEFINITION, hook=probe_v0.PROBE_SEEN, stage="early", config=None, needs=(), wants=()),
        _decl.Listener(func=lambda ctx, msg: None, definition=probe_v0.DEFINITION, hook=probe_v0.PROBE_SEEN, stage="late", config=None, needs=(), wants=()),
    )
    host = Host(declarations(listeners=listeners, definitions=(probe_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    for stage_name, effect in (("early", 1), ("late", 2)):
        frame = stage.next()
        register = frame.register
        assert (register.effect_id, register.definition, register.listener.hook, register.listener.stage) == (
            effect,
            "probe@0.1",
            "probe/seen",
            stage_name,
        )
        answer(stage, frame)
    assert stage.next().activated.status.code == errors.OK
    stage.close()


def test_a_refused_register_gives_activated_unknown_with_its_text_and_disposes():
    host = Host(declarations(contributions=contributions(Echoer), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    register = stage.next()
    refused = remote_v0_pb2.Status(code=errors.RESOURCE_EXHAUSTED, reason="bound", message="a registration over the bound of 256")
    answer(stage, register, refused)
    activated = stage.next()
    assert activated.activated.status.code == errors.UNKNOWN
    assert activated.activated.status.message == "a registration over the bound of 256"
    assert host.activations == {}
    stage.close()


def test_a_register_over_the_bound_is_refused_locally_and_the_session_stays():
    # The bound of decision 19 holds the frame itself: a name under 4 MiB whose frame is
    # over the bound is refused by the SDK before it is sent, with the bound of the table
    # of decision 10. The kernel answers no Register, so the reading of a refused Register
    # (G4-D47) does not apply, and the session stays.
    class Huge(echoers_v0.Echoer):
        def registration_name(self, config):
            return "n" * (errors.MESSAGE_BYTES - 16)

    host = Host(declarations(contributions=contributions(Huge), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    frame = stage.next()
    assert frame.WhichOneof("message") == "activated"
    assert frame.activated.status.code == errors.RESOURCE_EXHAUSTED
    assert frame.activated.status.reason == "bound"
    assert "over the bound of 4194304" in frame.activated.status.message
    assert host.activations == {}
    stage.push(id=7, ping=remote_v0_pb2.Ping())
    assert stage.next().WhichOneof("message") == "pong"
    stage.close()


def test_a_registration_name_that_is_not_a_str_is_a_panic_and_the_session_stays(caplog):
    # A result outside the contract (G4-D17): a registration_name that returns no str is
    # read as a panic, INTERNAL with no reason and the traceback in the log; the thread of
    # the changes survives it, and the activation is disposed of.
    class Numbered(echoers_v0.Echoer):
        def registration_name(self, config):
            return 123

    host = Host(declarations(contributions=contributions(Numbered), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    with caplog.at_level(logging.ERROR, logger="aiops_sdk"):
        activate(stage)
        frame = stage.next()
    assert frame.WhichOneof("message") == "activated"
    assert frame.activated.status.code == errors.INTERNAL and frame.activated.status.reason == ""
    assert "the registration_name of Numbered" in frame.activated.status.message
    assert "not a str" in caplog.text
    assert host.activations == {}
    stage.push(id=7, ping=remote_v0_pb2.Ping())
    assert stage.next().WhichOneof("message") == "pong"
    stage.close()


def test_a_deactivate_of_an_unknown_activation_is_refused_protocol():
    stage = Stage(Host(declarations()))
    open_session(stage)
    stage.push(id=5, deactivate=remote_v0_pb2.Deactivate(activation=IDENT))
    frame = stage.next()
    assert frame.result.status.code == errors.INVALID_ARGUMENT and frame.result.status.reason == "protocol"
    stage.close()


def test_activate_register_activated_deactivate():
    host = Host(declarations(contributions=contributions(Echoer), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    assert stage.next().activated.status.code == errors.OK
    stage.push(id=6, deactivate=remote_v0_pb2.Deactivate(activation=IDENT))
    assert stage.next().WhichOneof("message") == "deactivated"
    assert host.activations == {}
    stage.close()


def test_an_update_config_without_a_hand_off_is_refused_protocol():
    host = Host(declarations(contributions=contributions(Echoer), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    stage.next()
    stage.push(id=7, update_config=remote_v0_pb2.UpdateConfig(activation=IDENT, config=b"{}"))
    updated = stage.next().config_updated
    assert (updated.status.code, updated.status.reason) == (errors.INVALID_ARGUMENT, "protocol")
    assert "no hand-off" in updated.status.message
    stage.close()


@dataclasses.dataclass
class Config:
    name: str = "echoer-1"
    note: str = "a"


def test_an_update_calls_config_updated_with_the_whole_config(monkeypatch):
    seen = []

    class Watched(Echoer):
        def config_updated(self, config):
            seen.append(config)

    host = Host(declarations(contributions=contributions(Watched), config=Config, definitions=(echoers_v0.DEFINITION,)), volatile=True)
    monkeypatch.setattr(_session._schema, "decode", lambda cls, tree: Config(**tree))
    stage = Stage(host)
    open_session(stage)
    activate(stage, b'{"name": "echoer-1", "note": "a"}')
    answer(stage, stage.next())
    stage.next()
    stage.push(id=8, update_config=remote_v0_pb2.UpdateConfig(activation=IDENT, config=b'{"name": "echoer-1", "note": "b"}'))
    updated = stage.next().config_updated
    assert updated.status.code == errors.OK and seen == [Config(name="echoer-1", note="b")]
    assert host.activations[NAME].config.note == "b"
    stage.close()


def test_an_update_of_an_activation_the_session_does_not_hold_is_refused_protocol():
    host = Host(declarations(contributions=contributions(Echoer), definitions=(echoers_v0.DEFINITION,)), volatile=True)
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    stage.next()
    other = remote_v0_pb2.ActivationId(replica=b"2" * 16, epoch=9)
    stage.push(id=9, update_config=remote_v0_pb2.UpdateConfig(activation=other, config=b"{}"))
    updated = stage.next().config_updated
    assert (updated.status.code, updated.status.reason) == (errors.INVALID_ARGUMENT, "protocol")
    stage.close()


def test_an_error_of_config_updated_ends_with_its_status(monkeypatch):
    class Fails(Echoer):
        def config_updated(self, config):
            raise RuntimeError("no hand-off here")

    host = Host(declarations(contributions=contributions(Fails), config=Config, definitions=(echoers_v0.DEFINITION,)), volatile=True)
    monkeypatch.setattr(_session._schema, "decode", lambda cls, tree: Config())
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    stage.next()
    stage.push(id=10, update_config=remote_v0_pb2.UpdateConfig(activation=IDENT, config=b"{}"))
    updated = stage.next().config_updated
    assert updated.status.code == errors.UNKNOWN and updated.status.message == "no hand-off here"
    stage.close()


def test_effect_ids_increase_under_concurrent_registration():
    host = Host(declarations(contributions=contributions(Echoer, Second), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    first = stage.next()
    answer(stage, first)
    second = stage.next()
    answer(stage, second)
    stage.next()
    activation = host.activations[NAME]
    real = stage.session.sending
    arrived = threading.Event()
    release = threading.Event()
    holder = {}

    class PausedLock:
        """A lock of the sends that holds the chosen thread until release."""

        def acquire(self, timeout=None):
            if threading.current_thread() is holder.get("first"):
                arrived.set()
                assert release.wait(timeout=5)
            return real.acquire() if timeout is None else real.acquire(timeout=timeout)

        def release(self):
            real.release()

        def __enter__(self):
            self.acquire()
            return self

        def __exit__(self, *exc):
            self.release()

    stage.session.sending = PausedLock()
    seen = {}
    first_thread = threading.Thread(
        target=lambda: seen.__setitem__("first", stage.session._register(activation, _session.Target("contribution", "echoers@0.2", Echoer(), "x")))
    )
    holder["first"] = first_thread
    second_thread = threading.Thread(
        target=lambda: seen.__setitem__("second", stage.session._register(activation, _session.Target("contribution", "echoers@0.2", Second(), "x")))
    )
    first_thread.start()
    assert arrived.wait(timeout=5), "the first registration did not reach the lock of the sends"
    second_thread.start()
    registers = []
    frame = stage.next()
    registers.append(frame.register.effect_id)
    answer(stage, frame)
    second_thread.join(timeout=5)
    assert not second_thread.is_alive()
    release.set()
    frame = stage.next()
    registers.append(frame.register.effect_id)
    answer(stage, frame)
    first_thread.join(timeout=5)
    assert not first_thread.is_alive()
    assert registers == [3, 4]
    assert all(status is not None and status.ok for status in seen.values())
    stage.close()


def test_one_pong_and_one_unknown_result_are_pending():
    host = Host(declarations())
    stage = Stage(host)
    blocked = threading.Event()
    real = stage.session.emit
    calls = []

    def slow(frame, fit=False, reply=None):
        calls.append(frame.WhichOneof("message"))
        blocked.wait(timeout=5)
        real(frame, fit=fit, reply=reply)

    stage.session.emit = slow
    for i in range(5):
        stage.push(id=20 + i, ping=remote_v0_pb2.Ping())
    for i in range(5):
        stage.push(id=30 + i)
    deadline = time.time() + 5
    while len([c for c in calls if c == "pong"]) < 1 and time.time() < deadline:
        time.sleep(0.01)
    assert [c for c in calls if c == "pong"] == ["pong"]
    assert [c for c in calls if c == "result"] == ["result"]
    blocked.set()
    stage.close()


class HeldRequests(Requests):
    """Requests that signals once count frames have been read, then waits before the rest."""

    def __init__(self, count):
        super().__init__()
        self.count = count
        self.read = threading.Event()
        self.held = threading.Event()

    def __iter__(self):
        for _ in range(self.count):
            yield self.frames.get()
        self.read.set()
        self.held.wait(timeout=5)
        yield from super().__iter__()


def test_a_pong_and_an_unknown_result_stay_pending_while_the_sender_does_not_drain():
    requests = HeldRequests(10)
    session = _session.Session(Host(declarations()), FakeContext(), requests)
    iterator = session.run()
    # The sender is not drained, so the answers that the reader queues stay unsent.
    for i in range(5):
        requests.push(remote_v0_pb2.KernelFrame(id=20 + i, ping=remote_v0_pb2.Ping()))
    for i in range(5):
        requests.push(remote_v0_pb2.KernelFrame(id=30 + i))
    try:
        assert requests.read.wait(timeout=5), "the reader did not read the frames"
        deadline = time.monotonic() + 5
        while any(thread.name == "aiops-reply" and thread.is_alive() for thread in threading.enumerate()):
            assert time.monotonic() < deadline, "the reply threads did not finish"
            time.sleep(0.005)
        frames = []
        while not session.out.empty():
            frames.append(remote_v0_pb2.PluginFrame.FromString(session.out.get_nowait()))
        pongs = [frame for frame in frames if frame.WhichOneof("message") == "pong"]
        results = [frame for frame in frames if frame.WhichOneof("message") == "result"]
        assert len(frames) == 2, [frame.WhichOneof("message") for frame in frames]
        assert len(pongs) == 1 and pongs[0].re == 20
        assert len(results) == 1 and results[0].re == 30
        assert results[0].result.status.reason == errors.UNKNOWN_REASON
    finally:
        session._end(None)
        requests.held.set()
        requests.end()
        session.reader.join(timeout=5)
        session.changer.join(timeout=5)
        iterator.close()


def test_the_count_is_the_pool_and_the_transport_limit_beside_it():
    calls = serve._calls.Calls(Host(declarations()), 4)
    assert isinstance(calls.slots, threading.BoundedSemaphore) and calls.limit == 4
    transport = serve.server(Host(declarations()), 4)
    assert transport._state.maximum_concurrent_rpcs == 6
    assert transport._state.thread_pool._max_workers == 6
    assert transport._state.interceptor_pipeline is None


def test_serve_handles_sigterm_as_soon_as_the_socket_is_visible(tmp_path):
    # Signal at the bind boundary, rather than racing the parent against server startup.
    (tmp_path / "smoke").mkdir()
    (tmp_path / "smoke" / "__init__.py").touch()
    (tmp_path / "smoke" / "__main__.py").write_text('''
import os
import signal
from aiops_sdk import _listen, serve

bind = _listen.Listener.add
def bind_and_signal(listener, server):
    bind(listener, server)
    os.kill(os.getpid(), signal.SIGTERM)

_listen.Listener.add = bind_and_signal
serve()
''')
    (tmp_path / "plugin.yaml").write_text('id: "aiops-test/smoke"\nversion: 0.0.1\n')
    run = tmp_path / "run"
    run.mkdir(mode=0o700)
    env = dict(os.environ, AIOPS_REMOTE_LISTEN=str(run / "s.sock"))
    env.pop("AIOPS_REMOTE_CREDENTIALS", None)
    result = subprocess.run([sys.executable, "-B", "-m", "smoke"], cwd=tmp_path, env=env, capture_output=True, timeout=5)
    assert result.returncode == 0, result.stderr


def test_serve_exits_zero_within_five_seconds_on_sigterm(tmp_path):
    package = tmp_path / "smoke"
    package.mkdir()
    (package / "__init__.py").write_text("")
    (package / "__main__.py").write_text('if __name__ == "__main__":\n    from aiops_sdk.serve import serve\n\n    serve()\n')
    (tmp_path / "plugin.yaml").write_bytes(b'# written by aiops-sdk manifest from plugin.toml and the decorators\nid: "aiops-test/smoke"\nversion: 0.0.1\n')
    run = tmp_path / "run"
    run.mkdir(mode=0o700)
    socket = run / "s.sock"
    env = dict(os.environ, AIOPS_REMOTE_LISTEN=str(socket), PYTHONPATH=str(REPO / "python" / "tests"))
    env.pop("AIOPS_REMOTE_CREDENTIALS", None)
    child = subprocess.Popen([sys.executable, "-B", "-m", "smoke"], cwd=tmp_path, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    try:
        deadline = time.time() + 20
        while not socket.exists() and time.time() < deadline:
            time.sleep(0.02)
        assert socket.exists(), child.communicate(timeout=5)
        started = time.time()
        child.send_signal(signal.SIGTERM)
        output, _ = child.communicate(timeout=5)
        assert child.returncode == 0 and time.time() - started < 5, output
    finally:
        if child.poll() is None:
            child.kill()
            child.communicate()


def test_serve_waits_for_the_transport_to_stop_before_it_exits(monkeypatch):
    order = []

    fired = False

    class Event:
        def wait(self, timeout=None):
            nonlocal fired
            order.append(("wait", timeout))
            if not fired:
                fired = True
                installed[signal.SIGTERM](signal.SIGTERM, None)
            return True

    class Transport:
        def add_generic_rpc_handlers(self, handlers):
            order.append(("handlers", len(tuple(handlers))))

        def start(self):
            order.append(("start", None))

        def stop(self, grace):
            order.append(("stop", grace))
            return Event()

    transport = Transport()

    class Log:
        def info(self, *args):
            pass

        def warning(self, *args):
            pass

    class Calls:
        in_flight = 1

    class Listener:
        address = "unix:/run/s.sock"

        def add(self, server):
            pass

    class FakeHost:
        log = Log()
        calls = Calls()
        plugin_id = "acme/echo"
        listener = Listener()

        def handlers(self):
            return ()

        @classmethod
        def start(cls, calls):
            return cls()

    installed = {}

    def capture(signum, handler):
        installed[signum] = handler

    class Stopped(Exception):
        pass

    class Signals:
        SIGTERM, SIGINT = signal.SIGTERM, signal.SIGINT

        @staticmethod
        def signal(signum, handler):
            capture(signum, handler)

    class Threading:
        @staticmethod
        def Event():
            return Event()

    class Logging:
        INFO = logging.INFO

        @staticmethod
        def basicConfig(**kwargs):
            pass

        @staticmethod
        def shutdown():
            pass

    class OS:
        @staticmethod
        def _exit(code):
            order.append(("exit", code))
            raise Stopped

    monkeypatch.setattr(serve, "Host", FakeHost)
    monkeypatch.setattr(serve, "server", lambda host, calls: transport)
    monkeypatch.setattr(serve, "signal", Signals)
    monkeypatch.setattr(serve, "threading", Threading)
    monkeypatch.setattr(serve, "logging", Logging)
    monkeypatch.setattr(serve, "os", OS)
    with pytest.raises(Stopped):
        serve.serve()
    assert order == [("handlers", 0), ("start", None), ("wait", None), ("stop", 5), ("wait", 5), ("exit", 0)]


# The callbacks, which commit 7 serves.


def envelope(activation, deadline, ended=lambda: False, definition="probe@0.1"):
    return callctx.CallbackEnvelope(activation, definition, deadline, ended)


class SignalledLock:
    """A lock that sets entered when acquire is called, and delegates to the lock it wraps."""

    def __init__(self, real, entered):
        self.real = real
        self.entered = entered

    def acquire(self, timeout=None):
        self.entered.set()
        if timeout is None:
            return self.real.acquire()
        return self.real.acquire(timeout=timeout)

    def release(self):
        self.real.release()

    def __enter__(self):
        self.acquire()
        return self

    def __exit__(self, *exc):
        self.release()


def bare_session():
    session = _session.Session(Host(declarations()), FakeContext(), Requests())
    return session, _session.Activation(session, NAME, None)


def test_the_attribute_of_a_callback_key_is_its_object_in_lower_case():
    assert callctx.attribute(probe_v0.PROBE) == "probe"
    assert callctx.attribute(_defs.Key(name="probe/seen", major=0, attribute="probe_seen")) == "probe_seen"
    assert callctx.attribute(_defs.Key(name="appExit", major=0, attribute="app_exit")) == "app_exit"


def test_the_context_refuses_a_callback_attribute_that_names_a_member_of_its_own():
    with pytest.raises(errors.AttributeClash) as caught:
        callctx.Context(None, "activation", None, None, lambda: False, {"config": object()})
    assert str(caught.value) == "the callback attribute config is a member of the call context"


def test_a_callback_with_no_deadline_is_refused_locally():
    session, activation = bare_session()
    with pytest.raises(errors.NoDeadline):
        envelope(activation, None).call("Echo", b"x")
    assert session.out.empty()


def test_a_callback_whose_deadline_has_passed_is_refused_locally():
    session, activation = bare_session()
    with pytest.raises(errors.DeadlineExceeded):
        envelope(activation, time.monotonic() - 1.0).call("Echo", b"x")
    assert session.out.empty()


def test_an_expired_callback_is_not_a_cancellation(monkeypatch):
    session, activation = bare_session()
    clock = {"now": 100.0}

    class Clock:
        @staticmethod
        def monotonic():
            return clock["now"]

    monkeypatch.setattr(_session, "time", Clock)
    # The context reports ended for both cancellation and deadline expiry.
    end = 105.0
    real = session.sending
    entered = threading.Event()
    session.sending = SignalledLock(real, entered)
    real.acquire()
    answers = []

    def call():
        try:
            answers.append(envelope(activation, end, ended=lambda: clock["now"] >= end).call("Echo", b"x"))
        except BaseException as exc:
            answers.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    released = False
    try:
        assert entered.wait(timeout=5), "the callback did not reach the lock of the sends"
        clock["now"] = end + 1
        real.release()
        released = True
        thread.join(timeout=5)
    finally:
        if not released:
            real.release()
        if thread.is_alive():
            session._end(None)
            thread.join(timeout=5)
    assert len(answers) == 1 and isinstance(answers[0], errors.DeadlineExceeded), answers
    assert session.out.empty()


def test_a_callback_cancelled_at_the_send_lock_is_refused_locally():
    session, activation = bare_session()
    real = session.sending
    entered = threading.Event()
    session.sending = SignalledLock(real, entered)
    real.acquire()
    cancelled = threading.Event()
    answers = []

    def call():
        try:
            answers.append(envelope(activation, time.monotonic() + 5, cancelled.is_set).call("Echo", b"x"))
        except BaseException as exc:
            answers.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    released = False
    try:
        assert entered.wait(timeout=5), "the callback did not reach the lock of the sends"
        cancelled.set()
        real.release()
        released = True
        thread.join(timeout=2)
        alive = thread.is_alive()
    finally:
        if not released:
            real.release()
        if thread.is_alive():
            session._end(None)
            thread.join(timeout=5)
    assert not alive, "the callback did not read its ended context after the lock"
    assert len(answers) == 1 and isinstance(answers[0], errors.Cancelled), answers
    assert session.out.empty()


def test_a_callback_over_the_bound_is_refused_locally():
    session, activation = bare_session()
    with pytest.raises(errors.RemoteError) as caught:
        envelope(activation, time.monotonic() + 5).call("Echo", b"x" * errors.MESSAGE_BYTES)
    assert caught.value.reason == "bound"
    assert session.out.empty()


def test_a_callback_rounds_its_timeout_up_and_returns_the_payload():
    session, activation = bare_session()
    deadline = time.monotonic() + 1.2
    answers = []

    def call():
        answers.append(envelope(activation, deadline).call("Echo", b"x", handle=b"h"))

    thread = threading.Thread(target=call)
    thread.start()
    raw = session.out.get(timeout=5)
    frame = remote_v0_pb2.PluginFrame.FromString(raw)
    assert frame.callback.definition == "probe@0.1" and frame.callback.method == "Echo"
    assert frame.callback.handle == b"h"
    assert 1150 <= frame.callback.timeout_ms <= 1200
    session._deliver(remote_v0_pb2.PluginFrame(id=frame.id, re=frame.id, result=remote_v0_pb2.Result(status=remote_v0_pb2.Status(code=0), payload=b"answer")))
    thread.join(timeout=5)
    assert answers == [b"answer"]


def test_a_callback_gives_up_at_its_deadline_while_it_waits_for_the_result():
    session, activation = bare_session()
    deadline = time.monotonic() + 0.2
    answers = []

    def call():
        try:
            answers.append(envelope(activation, deadline).call("Echo", b"x"))
        except BaseException as exc:
            answers.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    frame = remote_v0_pb2.PluginFrame.FromString(session.out.get(timeout=5))
    thread.join(timeout=2)
    alive = thread.is_alive()
    if alive:
        session._end(None)
        thread.join(timeout=5)
    assert not alive, "the callback ignored its deadline while it waited for its Result"
    assert len(answers) == 1 and isinstance(answers[0], errors.DeadlineExceeded), answers
    assert frame.id not in session.pending


def test_a_callback_gives_up_when_its_context_ends_while_it_waits_for_the_result():
    session, activation = bare_session()
    cancelled = threading.Event()
    answers = []

    def call():
        try:
            answers.append(envelope(activation, time.monotonic() + 5, cancelled.is_set).call("Echo", b"x"))
        except BaseException as exc:
            answers.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    frame = remote_v0_pb2.PluginFrame.FromString(session.out.get(timeout=5))
    cancelled.set()
    thread.join(timeout=2)
    alive = thread.is_alive()
    if alive:
        session._end(None)
        thread.join(timeout=5)
    assert not alive, "the callback ignored its ended context while it waited for its Result"
    assert len(answers) == 1 and isinstance(answers[0], errors.Cancelled), answers
    assert frame.id not in session.pending
    assert session.out.empty()


def test_a_callback_after_deactivate_is_refused_inactive():
    host = Host(declarations(contributions=contributions(Echoer), definitions=(echoers_v0.DEFINITION,)))
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    assert stage.next().activated.status.code == errors.OK
    activation = host.activations[NAME]
    stage.push(id=6, deactivate=remote_v0_pb2.Deactivate(activation=IDENT))
    assert stage.next().WhichOneof("message") == "deactivated"
    with pytest.raises(errors.RemoteError) as caught:
        envelope(activation, time.monotonic() + 0.2).call("Echo", b"x")
    assert (caught.value.code, caught.value.reason) == (errors.FAILED_PRECONDITION, errors.INACTIVE)
    assert stage.out.empty()
    stage.close()


def test_a_callback_of_an_inactive_activation_is_refused_before_the_send_lock():
    session, activation = bare_session()
    activation.active = False
    session.sending.acquire()
    try:
        with pytest.raises(errors.RemoteError) as caught:
            envelope(activation, time.monotonic() + 0.2).call("Echo", b"x")
    finally:
        session.sending.release()
    assert (caught.value.code, caught.value.reason) == (errors.FAILED_PRECONDITION, errors.INACTIVE)
    assert session.out.empty()


def test_a_callback_whose_activation_deactivates_at_the_send_lock_is_refused_inactive():
    session, activation = bare_session()
    real = session.sending
    entered = threading.Event()
    session.sending = SignalledLock(real, entered)
    real.acquire()
    answers = []

    def call():
        try:
            answers.append(envelope(activation, time.monotonic() + 0.5).call("Echo", b"x"))
        except BaseException as exc:
            answers.append(exc)

    thread = threading.Thread(target=call, daemon=True)
    thread.start()
    assert entered.wait(timeout=5), "the callback did not reach the lock of the sends"
    activation.active = False
    real.release()
    thread.join(timeout=5)
    assert len(answers) == 1 and isinstance(answers[0], errors.RemoteError)
    assert (answers[0].code, answers[0].reason) == (errors.FAILED_PRECONDITION, errors.INACTIVE)
    assert session.out.empty()


def test_a_callback_bound_is_measured_on_the_encoded_frame():
    # Decision 19 bounds the message as encoded: a payload of MESSAGE_BYTES-512 fits
    # its Callback frame, although len(payload)+1024 is over the bound.
    session, activation = bare_session()
    payload = b"x" * (errors.MESSAGE_BYTES - 512)
    deadline = time.monotonic() + 5
    answers = []

    def call():
        try:
            answers.append(envelope(activation, deadline).call("Echo", payload))
        except Exception as exc:
            answers.append(exc)

    thread = threading.Thread(target=call)
    thread.start()
    try:
        raw = session.out.get(timeout=5)
    except queue.Empty:
        thread.join(timeout=5)
        pytest.fail(f"the callback sent no frame: {answers!r}")
    assert len(raw) <= errors.MESSAGE_BYTES
    assert len(raw) > errors.MESSAGE_BYTES - 1024
    frame = remote_v0_pb2.PluginFrame.FromString(raw)
    assert frame.callback.payload == payload
    session._deliver(remote_v0_pb2.PluginFrame(id=frame.id, re=frame.id, result=remote_v0_pb2.Result(status=remote_v0_pb2.Status(code=0), payload=b"answer")))
    thread.join(timeout=5)
    assert answers == [b"answer"]

    session, activation = bare_session()
    with pytest.raises(errors.RemoteError) as caught:
        envelope(activation, time.monotonic() + 5).call("Echo", b"x" * (errors.MESSAGE_BYTES - 8))
    assert caught.value.reason == "bound"
    assert session.out.empty()


@pytest.mark.parametrize("constant", ["NaN", "Infinity", "-Infinity"])
def test_activate_refuses_a_non_json_constant(constant):
    host = Host(declarations())
    stage = Stage(host)
    open_session(stage)
    activate(stage, constant.encode())
    activated = stage.next().activated
    assert (activated.status.code, activated.status.reason) == (errors.INVALID_ARGUMENT, "protocol")
    assert "one JSON value" in activated.status.message
    assert host.activations == {}
    stage.close()


@pytest.mark.parametrize("constant", ["NaN", "Infinity", "-Infinity"])
def test_update_config_refuses_a_non_json_constant(monkeypatch, constant):
    host = Host(declarations(contributions=contributions(Echoer), config=Config, definitions=(echoers_v0.DEFINITION,)), volatile=True)
    monkeypatch.setattr(_session._schema, "decode", lambda cls, tree: Config())
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    assert stage.next().activated.status.code == errors.OK
    stage.push(id=11, update_config=remote_v0_pb2.UpdateConfig(activation=IDENT, config=constant.encode()))
    updated = stage.next().config_updated
    assert (updated.status.code, updated.status.reason) == (errors.INVALID_ARGUMENT, "protocol")
    assert "one JSON value" in updated.status.message
    assert host.activations[NAME].config == Config()
    stage.close()


class BarrierActivations(dict):
    """Activations whose membership check lets both sessions pass before either inserts when
    the host lock is not held."""

    def __init__(self, lock):
        super().__init__()
        self.lock = lock
        self.barrier = threading.Barrier(2)

    def __contains__(self, ident):
        present = super().__contains__(ident)
        if not self.lock.locked():
            self.barrier.wait(timeout=5)
        return present


class BarrieredHost(Host):
    """A host whose activations wait for both sessions when the membership check is unlocked."""

    def __init__(self, declarations):
        super().__init__(declarations)
        self.activations = BarrierActivations(self.lock)


def test_two_sessions_activating_the_same_id_leave_one_holder():
    host = BarrieredHost(declarations())
    first, second = Stage(host), Stage(host)
    open_session(first)
    open_session(second)
    activate(first)
    activate(second)
    frames = [first.next(), second.next()]
    statuses = sorted((frame.activated.status.code, frame.activated.status.reason) for frame in frames)
    assert statuses == [(errors.OK, ""), (errors.INVALID_ARGUMENT, "protocol")]
    assert len(host.activations) == 1
    first.close()
    second.close()
