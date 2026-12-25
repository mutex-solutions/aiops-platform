# SPDX-License-Identifier: Apache-2.0
"""The session of one connection: the reader off the sender (G4-D16), the activation and its
registrations, the config hand-off and the liveness check (ADR-041 decisions 4 to 19, 31, 47,
50 and 59; ADR-034 S2b cases 2 and 9).

The `Session` handler runs on its pool thread as the sender: it yields the frames of an
outbound queue. A reader thread reads the kernel's request iterator and queues the answers,
with at most one `Pong` and one `Result` of an unknown kind pending, so reading goes on
while a send waits for a kernel that does not read. The frames that change the session or
its activation run in order on a third thread, so that a `Ping` is answered while the
plugin's `Apply` runs, and the activation is disposed of from a `finally` whatever ends
that thread. The lines that the activation still holds are sent before `Deactivated` (the
addition of 2026-12-23 under decision 35). Every step of the plugin's code runs inside a guard: its exception crosses as
UNKNOWN with its text, and a `BaseException` outside that contract as INTERNAL with no
reason, logged with its traceback (G4-D17).
"""

from __future__ import annotations

import json
import math
import queue
import threading
import time

from . import _schema, _text, errors, telemetry
from ._calls import CODES
from ._wire import remote_v0_pb2

#: The value that ends the outbound queue and the queue of the changes.
END = object()


def json_value(raw: bytes):
    """json_value reads one JSON value in UTF-8 and refuses the constants that JSON does not have."""

    def reject(name: str):
        raise ValueError(f"{name} is not a JSON value")

    return json.loads(_text.decode(raw), parse_constant=reject)


class Target:
    """One registration of an activation, and the target of the calls that name its effect."""

    __slots__ = ("kind", "definition", "obj", "label")

    def __init__(self, kind: str, definition: str, obj, label: str):
        self.kind = kind
        self.definition = definition
        self.obj = obj
        self.label = label

    def call(self, ctx, method, args):
        """call runs the method of a contribution object, or the function of a listener."""
        if self.kind == "contribution":
            return getattr(self.obj, method.method)(ctx, *args)
        return self.obj(ctx, *args)


class Activation:
    """One activation of a connection (ADR-041 decision 9): its config, its registrations and its callbacks."""

    def __init__(self, session: "Session", ident: str, config):
        self.session = session
        self.name = ident
        self.config = config
        self.active = True
        self.targets: dict[int, Target] = {}
        self.next_effect = 0
        self.instances: list = []
        self.lock = threading.Lock()
        self.telemetry = telemetry.Telemetry(self)

    def callback(self, end: float, ended, definition: str, method: str, payload: bytes, handle: bytes | None) -> bytes:
        """callback sends a Callback and returns the payload of its Result (ADR-041 decision 13).

        Its `timeout_ms` is what is left of the deadline of the plugin's call, read under
        the lock of the session's sends; a callback whose deadline has passed or whose
        context has ended by the time it holds that lock is refused locally, and nothing
        is sent (decision 10, its note of 2026-12-02).
        """
        session = self.session
        if not self.active:
            raise errors.inactive()
        # The transport reports an ended context for both causes. A cancellation
        # observed while time remains wins; expiry is not a cancellation.
        left = end - time.monotonic()
        if left <= 0:
            raise errors.DeadlineExceeded()
        if ended():
            raise errors.Cancelled()
        if not session.sending.acquire(timeout=left):
            raise errors.DeadlineExceeded()
        try:
            if not self.active:
                raise errors.inactive()
            if session.done.is_set():
                raise errors.Cancelled("the session ended while the callback waited for the lock of its sends")
            left = end - time.monotonic()
            if left <= 0:
                raise errors.DeadlineExceeded()
            if ended():
                raise errors.Cancelled()
            frame = remote_v0_pb2.PluginFrame(
                callback=remote_v0_pb2.Callback(
                    activation=wire_id(self.name), definition=definition, method=method, payload=payload, timeout_ms=math.ceil(left * 1000)
                )
            )
            if handle is not None:
                frame.callback.handle = handle
            waiter = session.put(frame)
        finally:
            session.sending.release()
        answer = session.wait(frame.id, waiter, end, ended)
        if answer is None:
            raise errors.RemoteError(errors.UNAVAILABLE, "the session ended while the callback waited for its answer")
        status = read(answer.result.status)
        if not status.ok():
            raise errors.RemoteError(status.code, status.message, status.reason)
        return answer.result.payload


class Session:
    """The session of one connection."""

    def __init__(self, host, grpc_ctx, requests, ended=None):
        self.host = host
        self.grpc = grpc_ctx
        self.requests = requests
        self.out: queue.Queue = queue.Queue()
        self.marks: queue.Queue = queue.Queue()
        self.work: queue.Queue = queue.Queue()
        self.sending = threading.Lock()
        self.reply_lock = threading.Lock()
        self.waiting: set[str] = set()
        self.next_id = 0
        self.pending: dict[int, queue.Queue] = {}
        self._ended = ended
        self.done = threading.Event()
        self.status: errors.Status | None = None
        self.open: str | None = None
        self.activation: Activation | None = None
        self.activated = False
        self.reader = threading.Thread(target=self._read, name="aiops-reader", daemon=True)
        self.changer = threading.Thread(target=self._change, name="aiops-changes", daemon=True)

    def run(self):
        """run starts the reader and the thread of the changes and returns the sender's iterator."""
        self.reader.start()
        self.changer.start()
        return self._send()

    def _send(self):
        try:
            while True:
                item = self.out.get()
                if item is END:
                    break
                mark = self.marks.get()
                yield item
                if mark is not None:
                    with self.reply_lock:
                        self.waiting.discard(mark)
        finally:
            self._finish()

    # The frames in.

    def _read(self) -> None:
        try:
            for raw in self.requests:
                if self.done.is_set():
                    return
                try:
                    frame = remote_v0_pb2.KernelFrame.FromString(raw)
                except Exception:
                    self.host.log.warning("refused a frame that does not decode: peer %s", self.grpc.peer())
                    self._end(errors.Status(errors.INVALID_ARGUMENT, errors.PROTOCOL, "a frame that does not decode"))
                    return
                kind = frame.WhichOneof("message")
                if kind == "ping":
                    self._reply("pong", remote_v0_pb2.PluginFrame(re=frame.id, pong=remote_v0_pb2.Pong()))
                elif kind == "bye":
                    status = read(frame.bye.status)
                    self.host.log.info("the kernel ended the session: code %s, reason %r, text %r", status.code, status.reason, status.message)
                    self._end(None)
                    return
                elif kind == "result":
                    self._deliver(frame)
                elif kind in ("open", "activate", "update_config", "deactivate"):
                    self.work.put(frame)
                else:
                    self._reply("unknown", answer(frame.id, errors.Status(errors.UNIMPLEMENTED, errors.UNKNOWN_REASON, "a frame of a kind that this plugin does not know")))
        except Exception as exc:
            if not self.done.is_set():
                self.host.log.info("the session's stream ended: %s", exc)
        finally:
            if not self.done.is_set():
                self._end(None)

    def _reply(self, kind: str, frame) -> None:
        """_reply sends an answer of the reader, with at most one of its kind pending (decision 19)."""
        with self.reply_lock:
            if kind in self.waiting:
                return
            self.waiting.add(kind)

        def send():
            try:
                self.emit(frame, reply=kind)
            except BaseException:
                with self.reply_lock:
                    self.waiting.discard(kind)
                raise
            if self.done.is_set():
                with self.reply_lock:
                    self.waiting.discard(kind)

        threading.Thread(target=send, name="aiops-reply", daemon=True).start()

    def _deliver(self, frame) -> None:
        with self.sending:
            waiter = self.pending.pop(frame.re, None)
        if waiter is not None:
            waiter.put(frame)

    # The changes.

    def _change(self) -> None:
        try:
            while True:
                frame = self.work.get()
                if frame is END:
                    break
                self._change_one(frame)
        finally:
            self._dispose()

    def _change_one(self, frame) -> None:
        kind = frame.WhichOneof("message")
        if kind == "open":
            self._open(frame)
        elif kind == "activate":
            self._activate(frame)
        elif kind == "update_config":
            self._update(frame)
        elif kind == "deactivate":
            self._deactivate(frame)

    def _open(self, frame) -> None:
        ident = parse(frame.open.activation)
        if ident is None or self.open is not None:
            self._result(frame.id, errors.protocol("an Open that is not the first, or whose activation id is not 16 bytes and an epoch"))
            return
        self.open = ident
        self.emit(remote_v0_pb2.PluginFrame(re=frame.id, identify=self.host.identify()))

    def _activate(self, frame) -> None:
        message = frame.activate
        ident = parse(message.activation)
        if self.open is None or self.activated or ident is None or ident != self.open:
            self._activated(frame.id, message.activation, errors.protocol("an Activate before Open, after an Activate, or of another activation than Open's"))
            return
        try:
            tree = json_value(message.config)
        except (UnicodeDecodeError, ValueError) as exc:
            self._activated(frame.id, message.activation, errors.protocol(f"an Activate whose config is not one JSON value in UTF-8: {exc}"))
            return
        with self.host.lock:
            held = ident in self.host.activations
            if not held:
                activation = Activation(self, ident, None)
                self.host.activations[ident] = activation
        if held:
            self._activated(frame.id, message.activation, errors.protocol(f"an Activate of the activation {ident}, which another session holds"))
            return
        self.activation, self.activated = activation, True
        activation.telemetry.start()
        status = self._mount(activation, tree)
        if not status.ok():
            self._dispose()
        self._activated(frame.id, message.activation, status)

    def _mount(self, activation: Activation, tree) -> errors.Status:
        """_mount builds the instances, registers each contribution and listener, and waits for each Result."""
        decls = self.host.decls
        if decls.config is not None:
            config, status = errors.attempt("the decode of the activation's config", lambda: _schema.decode(decls.config, tree))
            if status is not None:
                return status
            activation.config = config
        for decl in decls.contributions:
            instance, status = errors.attempt(f"the constructor of {decl.cls.__name__}", decl.cls)
            if status is not None:
                return status
            what = f"the registration_name of {decl.cls.__name__}"

            def name_of():
                name = instance.registration_name(activation.config)
                if not isinstance(name, str):
                    raise errors.Panicked(f"{what} returned {type(name).__name__}, not a str")
                return _text.check("aiops.remote.v0.Register.Contribution.name", str.__str__(name))

            name, status = errors.attempt(what, name_of)
            if status is not None:
                return status
            spec, status = errors.attempt(f"the registration_spec of {decl.cls.__name__}", lambda: spec_of(instance, decl.definition, activation.config))
            if status is not None:
                return status
            status = self._register(activation, Target("contribution", str(decl.definition), instance, name), spec=spec)
            if not status.ok():
                return status
            activation.instances.append((decl, instance))
        for decl in decls.listeners:
            status = self._register(activation, Target("listener", str(decl.definition), decl.func, decl.stage), decl.hook.name, decl.stage)
            if not status.ok():
                return status
        return errors.Status()

    def _register(self, activation: Activation, target: Target, hook: str = "", stage: str = "", spec: bytes = b"") -> errors.Status:
        """_register sends a Register and waits for its Result, which G4-D47 requires before Activated."""
        register = remote_v0_pb2.Register(activation=wire_id(activation.name), definition=target.definition)
        if hook:
            register.listener.hook, register.listener.stage = hook, stage
        else:
            register.contribution.name, register.contribution.spec = target.label, spec
        try:
            _text.check_message(register)
        except _text.Utf8Error as exc:
            return errors.status_of(exc)
        effect = 0
        status = None
        waiter = None
        with self.sending:
            if self.done.is_set():
                return errors.Status(errors.UNAVAILABLE, "", "the session ended during the activation")
            with activation.lock:
                if not activation.active:
                    return errors.status_of(errors.inactive(errors.INACTIVE_EFFECT))
                activation.next_effect += 1
                effect = activation.next_effect
                activation.targets[effect] = target
            register.effect_id = effect
            frame = remote_v0_pb2.PluginFrame(register=register)
            try:
                waiter = self.put(frame)
            except errors.RemoteError as refusal:
                # No frame left the SDK. Only a refusal in a peer's Result becomes UNKNOWN.
                status = errors.status_of(refusal)
        if status is None:
            try:
                answer = self.wait(frame.id, waiter)
            except errors.RemoteError as refusal:
                status = errors.status_of(refusal)
            else:
                if answer is None:
                    return errors.Status(errors.UNAVAILABLE, "", "the session ended during the activation")
                status = read(answer.result.status)
                if not status.ok():
                    status = errors.Status(errors.UNKNOWN, "", status.message)
        if not status.ok():
            with activation.lock:
                activation.targets.pop(effect, None)
        return status

    def _update(self, frame) -> None:
        message = frame.update_config
        activation = self.activation
        if activation is None or not activation.active or parse(message.activation) != activation.name:
            self._config_updated(frame.id, message.activation, errors.protocol("an UpdateConfig of an activation that this session does not hold"))
            return
        if not self.host.volatile:
            self._config_updated(
                frame.id, message.activation, errors.protocol("an UpdateConfig for a plugin with no hand-off: its config class holds no Volatile or Tenant field")
            )
            return
        try:
            tree = json_value(message.config)
        except (UnicodeDecodeError, ValueError) as exc:
            self._config_updated(frame.id, message.activation, errors.protocol(f"an UpdateConfig whose config is not one JSON value in UTF-8: {exc}"))
            return
        config, status = errors.attempt("the decode of the committed config", lambda: _schema.decode(self.host.decls.config, tree))
        if status is None:
            activation.config = config
            for decl, instance in activation.instances:
                _, status = errors.attempt(f"the config_updated of {decl.cls.__name__}", lambda: instance.config_updated(config))
                if status is not None:
                    break
        self._config_updated(frame.id, message.activation, status or errors.Status())

    def _deactivate(self, frame) -> None:
        message = frame.deactivate
        if self.activation is None or parse(message.activation) != self.open:
            self._result(frame.id, errors.protocol("a Deactivate of an activation that this session does not hold"))
            return
        self._dispose()
        self.emit(remote_v0_pb2.PluginFrame(re=frame.id, deactivated=remote_v0_pb2.Deactivated(activation=message.activation)))

    def _dispose(self) -> None:
        activation = self.activation
        if activation is None:
            return
        activation.active = False
        activation.telemetry.end()  # before it leaves the host, so that an exit of the process finds its lines
        with self.host.lock:
            self.host.activations.pop(activation.name, None)
        self.activation = None

    # The frames out.

    def put(self, frame) -> queue.Queue:
        """put gives frame the next id and queues it; its caller holds the lock of the sends."""
        frame.id = self.next_id + 1
        encoded = frame.SerializeToString()
        if len(encoded) > errors.MESSAGE_BYTES:
            raise errors.bound(f"a frame of {len(encoded)} bytes over the bound of {errors.MESSAGE_BYTES}")
        self.next_id = frame.id
        waiter: queue.Queue = queue.Queue(maxsize=1)
        self.pending[frame.id] = waiter
        self.out.put(encoded)
        self.marks.put(None)
        return waiter

    def wait(self, frame_id: int, waiter: queue.Queue, end: float | None = None, ended=None):
        """wait waits for the Result that answers frame_id, until end or an ended context when given,
        and returns None when the session ends first."""
        while not self.done.is_set():
            if end is not None:
                left = end - time.monotonic()
                if left <= 0:
                    self._drop(frame_id)
                    raise errors.DeadlineExceeded()
            if ended is not None and ended():
                self._drop(frame_id)
                raise errors.Cancelled()
            timeout = 0.05 if end is None else min(0.05, max(0.0, end - time.monotonic()))
            try:
                return waiter.get(timeout=timeout)
            except queue.Empty:
                continue
        self._drop(frame_id)
        return None

    def _drop(self, frame_id: int) -> None:
        """_drop removes the pending entry of frame_id, whose Result is dropped when it arrives."""
        with self.sending:
            self.pending.pop(frame_id, None)

    def ask(self, frame):
        """ask sends frame, with the lock of the sends held, and waits for the Result that answers it."""
        with self.sending:
            if self.done.is_set():
                return None
            waiter = self.put(frame)
        return self.wait(frame.id, waiter)

    def logs(self, activation: str, data: bytes, now: bool) -> bool:
        """logs queues the log records data of activation and reports whether it did: not after the
        end of the session, and unless now not while the transport holds an earlier frame of them, so
        that a kernel that does not read costs one frame."""
        with self.reply_lock:
            if "logs" in self.waiting and not now:
                return False
            self.waiting.add("logs")
        return self.emit(remote_v0_pb2.PluginFrame(logs=remote_v0_pb2.Logs(activation=wire_id(activation), data=data)), reply="logs")

    def emit(self, frame, fit: bool = False, reply: str | None = None) -> bool:
        """emit gives frame the next id and queues it, and reports whether it did: not after the end of the session."""
        with self.sending:
            if self.done.is_set():
                return False
            self.next_id += 1
            frame.id = self.next_id
            if fit:
                fit_status(frame)
            self.out.put(frame.SerializeToString())
            self.marks.put(reply)
            return True

    def _result(self, re: int, status: errors.Status) -> None:
        self.emit(answer(re, status))

    def _activated(self, re: int, activation, status: errors.Status) -> None:
        self._flush()
        self.emit(remote_v0_pb2.PluginFrame(re=re, activated=remote_v0_pb2.Activated(activation=activation, status=wire(status))), fit=True)

    def _config_updated(self, re: int, activation, status: errors.Status) -> None:
        self._flush()
        self.emit(remote_v0_pb2.PluginFrame(re=re, config_updated=remote_v0_pb2.ConfigUpdated(activation=activation, status=wire(status))), fit=True)

    def _flush(self) -> None:
        """_flush sends the lines of a step before its answer: one with an error ends the session."""
        if self.activation is not None:
            self.activation.telemetry.flush()

    def _end(self, status: errors.Status | None) -> None:
        if self.done.is_set():
            return
        self.status = status
        self.done.set()
        self.out.put(END)
        self.work.put(END)

    def _finish(self) -> None:
        """_finish ends the session's threads, disposes the activation and sets the status of the stream."""
        self._end(None)
        self.changer.join(timeout=5)
        self._dispose()
        if self._ended is not None:
            self._ended()
        status = self.status
        if status is not None and not status.ok():
            if status.reason:
                self.grpc.set_trailing_metadata(((errors.METADATA_REASON, _text.status(status.reason)),))
            self.grpc.set_code(CODES.get(status.code))
            self.grpc.set_details(_text.status(status.message))


def fit_status(frame) -> None:
    """fit_status cuts an Activated or a ConfigUpdated that would pass 4 MiB, with bound (decision 19, note of 2026-12-04)."""
    if len(frame.SerializeToString()) <= errors.MESSAGE_BYTES:
        return
    status = frame.activated.status if frame.WhichOneof("message") == "activated" else frame.config_updated.status
    replacement = wire(errors.bound(f"a frame over the bound of {errors.MESSAGE_BYTES}: {status.message[:1024]}"))
    status.code, status.reason, status.message = replacement.code, replacement.reason, replacement.message


def answer(re: int, status: errors.Status):
    """answer is the Result of status that answers the kernel's frame re."""
    return remote_v0_pb2.PluginFrame(re=re, result=remote_v0_pb2.Result(status=wire(status)))


def spec_of(instance, definition, config) -> bytes:
    """spec_of is the RegisterSpec that instance gives for its Register, encoded, and nothing
    where its definition declares none (ADR-041 decision 8)."""
    if not hasattr(instance, "registration_spec"):
        return b""
    spec, want = instance.registration_spec(config), f"aiops.def.{definition.name}.v{definition.major}.RegisterSpec"
    if getattr(getattr(spec, "DESCRIPTOR", None), "full_name", "") != want:
        raise errors.Panicked(f"the registration_spec of {type(instance).__name__} returned {type(spec).__name__}, not a {want}")
    _text.check_message(spec)
    return spec.SerializeToString()


def read(status) -> errors.Status:
    """read is the status of decision 10 that a message of the protocol carries."""
    return errors.Status(status.code, status.reason, status.message)


def wire(status: errors.Status):
    """wire is the message Status of a status, each text made valid UTF-8."""
    return remote_v0_pb2.Status(code=status.code, reason=_text.status(status.reason), message=_text.status(status.message))


def parse(activation) -> str | None:
    """parse reads an activation id of decision 12: 16 bytes of replica and an epoch."""
    if len(activation.replica) != 16:
        return None
    return f"{activation.replica.hex()}/{activation.epoch}"


def wire_id(ident: str):
    """wire_id is the message ActivationId of the id that parse reads."""
    replica, epoch = ident.split("/")
    return remote_v0_pb2.ActivationId(replica=bytes.fromhex(replica), epoch=int(epoch))
