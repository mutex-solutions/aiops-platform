# SPDX-License-Identifier: Apache-2.0
"""The callback clients of the call context, and the way of metrics, spans and logs (ADR-041
decisions 9, 13 and 32 and the addition of 2026-12-23 under decision 35; ADR-064 decision 39).

The cases drive a `Session` as those of test_session do, and answer its callbacks. The Go
case TestPythonCallbackClients runs the same clients against the kernel side.
"""

from __future__ import annotations

import logging
import os
import signal
import subprocess
import sys
import threading
import time
from types import SimpleNamespace

import pytest

from aiops_sdk import _calls, _decl, _session, errors, telemetry
from aiops_sdk._wire import remote_v0_pb2
from aiops_sdk.defs import blob_v0, kv_v0, metrics_v0, secrets_v0, tenants_v0, tracer_v0
from opentelemetry.proto.common.v1 import common_pb2
from opentelemetry.proto.logs.v1 import logs_pb2
from opentelemetry.proto.metrics.v1 import metrics_pb2
from opentelemetry.proto.trace.v1 import trace_pb2

from defs import probe_v0
from test_session import IDENT, NAME, REPO, FakeContext, Host, Requests, Stage, activate, answer, bare_session, Config, contributions, declarations, open_session, Echoer

USES = tuple(
    _decl.Use(key, kind, module.DEFINITION)
    for module, key, kind in (
        (blob_v0, blob_v0.BLOB, "need"),
        (kv_v0, kv_v0.KV, "need"),
        (metrics_v0, metrics_v0.METRICS, "want"),
        (probe_v0, probe_v0.PROBE, "need"),
        (secrets_v0, secrets_v0.SECRETS, "need"),
        (tenants_v0, tenants_v0.TENANTS, "need"),
        (tracer_v0, tracer_v0.TRACER, "want"),
    )
)


class CallContext(FakeContext):
    """The transport's context of one call, with a deadline."""

    def __init__(self):
        super().__init__()
        self.end = time.monotonic() + 5

    def time_remaining(self):
        return self.end - time.monotonic()

    def invocation_metadata(self):
        return ((errors.METADATA_ACTIVATION, NAME), (errors.METADATA_EFFECT, "1"))


def in_call(work):
    """in_call runs work with the context that serve() gives a call, and returns its value and the activation."""
    host = Host(declarations(uses=USES))
    host.credentials, host.connections = None, {"unix:": SimpleNamespace(hello=True, major=True)}
    session = _session.Session(host, FakeContext(), Requests())
    activation = _session.Activation(session, NAME, None)
    host.activations[NAME] = activation
    out = []

    def seen(ctx, msg):
        out.append(work(ctx))
        return msg

    activation.targets[1] = _session.Target("listener", str(probe_v0.DEFINITION), seen, "early")
    _calls.Calls(host, 1).unary(probe_v0.METHODS[0])(probe_v0.EchoRequest(msg="m"), CallContext())
    return out[0], activation


def answered(work, *replies):
    """answered runs work in a call whose callbacks get replies, and returns its value and the callbacks."""
    seen = []

    def run(ctx):
        def serve(session):
            for reply in replies:
                frame = remote_v0_pb2.PluginFrame.FromString(session.out.get(timeout=5))
                seen.append(frame.callback)
                result = remote_v0_pb2.Result(status=remote_v0_pb2.Status(), payload=reply.SerializeToString())
                session._deliver(remote_v0_pb2.PluginFrame(re=frame.id, result=result))

        thread = threading.Thread(target=serve, args=(ctx.kv._activation.session,))
        thread.start()
        try:
            return work(ctx)
        finally:
            thread.join(timeout=5)

    return in_call(run)[0], seen


def test_client_methods():
    def work(ctx):
        ctx.kv.set("k", b"v\x00", 5)
        ctx.kv.delete("k")
        ctx.blob.put("o", b"x")
        ctx.secrets.get("api-token")
        return ctx.probe.echo("hi")

    replies = (kv_v0.SetReply(), kv_v0.DeleteReply(), blob_v0.PutReply(), secrets_v0.GetReply(), probe_v0.EchoReply(result="hi"))
    value, calls = answered(work, *replies)
    assert value == "hi"
    assert [(c.definition, c.method) for c in calls] == [
        ("kv@0.2", "Set"), ("kv@0.2", "Delete"), ("blob@0.2", "Put"), ("secrets@0.2", "Get"), ("probe@0.1", "Echo"),
    ]
    assert kv_v0.SetRequest.FromString(calls[0].payload) == kv_v0.SetRequest(key="k", value=b"v\x00", ttl_nanos=5)
    assert blob_v0.PutRequest.FromString(calls[2].payload) == blob_v0.PutRequest(key="o", value=b"x")
    assert secrets_v0.GetRequest.FromString(calls[3].payload).name == "api-token"
    assert not any(c.HasField("handle") for c in calls) and all(0 < c.timeout_ms <= 5000 for c in calls)


def test_client_reply_forms():
    """One field, a tuple of several, nothing, and a value with found; the envelope stays beside them."""
    forms = (
        (lambda ctx: ctx.kv.get("k"), kv_v0.GetReply(value=b"v", found=True), b"v"),
        (lambda ctx: ctx.kv.get("k"), kv_v0.GetReply(found=True), b""),
        (lambda ctx: ctx.kv.get("k"), kv_v0.GetReply(), None),
        (lambda ctx: ctx.secrets.get("n"), secrets_v0.GetReply(), None),
        (lambda ctx: ctx.kv.delete("k"), kv_v0.DeleteReply(), None),
        (lambda ctx: ctx.metrics.export(b"d"), metrics_v0.ExportReply(dropped=3), 3),
        (lambda ctx: probe_v0.EchoReply.FromString(ctx.probe.call("Echo", b"")).result, probe_v0.EchoReply(result="r"), "r"),
    )
    for work, reply, want in forms:
        got, _ = answered(work, reply)
        assert got == want and type(got) is type(want), reply
    several = SimpleNamespace(name="Pair", method="pair", fields=(), request=kv_v0.DeleteRequest, reply=kv_v0.SetRequest)
    got, _ = answered(lambda ctx: ctx.kv._unary(several), kv_v0.SetRequest(key="k", value=b"v", ttl_nanos=7))
    assert got == ("k", b"v", 7)


def test_the_tenant_is_read_and_never_named():
    """info() returns the record as a tuple and sends an empty request; it takes no tenant, and the
    module has an object for no other key of the definition."""
    record = tenants_v0.InfoReply(id="acme", plan="team", status="active", cohort="early")
    value, (call,) = answered(lambda ctx: ctx.tenants.info(), record)
    assert value == ("acme", "team", "active", "early")
    assert (call.definition, call.method, call.payload) == ("tenants@0.2", "Info", b"") and not call.HasField("handle")
    assert not tenants_v0.InfoRequest.DESCRIPTOR.fields

    def named(ctx):
        with pytest.raises(TypeError):
            ctx.tenants.info("globex")

    in_call(named)
    assert [v for v in vars(tenants_v0).values() if isinstance(v, type(tenants_v0.TENANTS))] == [tenants_v0.TENANTS]


def test_client_refusals():
    """A str that is not UTF-8 and a request over the frame are refused with nothing sent, and a
    refusal of the kernel keeps its text; a payload that does not decode is an error."""

    def refusal(call):
        try:
            return call()
        except Exception as exc:
            return exc

    def work(ctx):
        out = [refusal(call) for call in (lambda: ctx.kv.get("\ud800"), lambda: ctx.blob.put("big", bytes(errors.MESSAGE_BYTES)))]
        assert ctx.kv._activation.session.out.empty()
        return out

    (text, bound), _ = in_call(work)
    assert "aiops.def.kv.v0.GetRequest.key is not valid UTF-8" in str(text)
    assert bound.reason == errors.BOUND
    broken = SimpleNamespace(SerializeToString=lambda: b"\xff")
    error, _ = answered(lambda ctx: refusal(lambda: ctx.kv.get("k")), broken)
    assert isinstance(error, errors.RemoteError) and "the callback Get of kv@0.2" in str(error)


# What the telemetry clients send.


def attributes(of):
    return {a.key: a.value.string_value for a in of.attributes}


def test_metrics_points():
    def work(ctx):
        ctx.metrics.counter("aiops_t_calls_total", zone="b", area=1)
        ctx.metrics.counter("aiops_t_calls_total", 3)
        ctx.metrics.gauge("aiops_t_depth_count", 2.5, name="n", self="s")
        ctx.metrics.histogram("aiops_t_call_seconds", 0.3)
        for call in (ctx.metrics.gauge, ctx.metrics.histogram):
            with pytest.raises(TypeError):
                call("aiops_t_depth_count")

    _, activation = in_call(work)
    one, two, gauge, histogram = activation.telemetry.points.take()
    assert [m.name for m in (one, two, gauge, histogram)] == ["aiops_t_calls_total"] * 2 + ["aiops_t_depth_count", "aiops_t_call_seconds"]
    for counter, value in ((one, 1.0), (two, 3.0)):
        assert counter.sum.is_monotonic and counter.sum.aggregation_temporality == metrics_pb2.AGGREGATION_TEMPORALITY_DELTA
        assert [p.as_double for p in counter.sum.data_points] == [value]
    # The label keys stand sorted, so that each call declares one metric.
    assert [a.key for a in one.sum.data_points[0].attributes] == ["area", "zone"]
    assert attributes(one.sum.data_points[0]) == {"area": "1", "zone": "b"}
    assert gauge.gauge.data_points[0].as_double == 2.5 and attributes(gauge.gauge.data_points[0]) == {"name": "n", "self": "s"}
    (point,) = histogram.histogram.data_points
    assert histogram.histogram.aggregation_temporality == metrics_pb2.AGGREGATION_TEMPORALITY_DELTA
    assert (point.count, point.sum) == (1, 0.3) and len(point.bucket_counts) == len(point.explicit_bounds) + 1
    at = list(point.bucket_counts).index(1)
    assert sum(point.bucket_counts) == 1 and point.explicit_bounds[at - 1] < 0.3 <= point.explicit_bounds[at]


def test_a_value_on_a_bound_is_in_its_bucket():
    _, activation = in_call(lambda ctx: [ctx.metrics.histogram("aiops_t_call_seconds", v) for v in (0.005, 10, 11)])
    counts = [list(m.histogram.data_points[0].bucket_counts).index(1) for m in activation.telemetry.points.take()]
    assert counts == [0, 10, 11]


def test_span_parent():
    class Silent(Exception):
        def __str__(self):
            raise RuntimeError("no text")

    def work(ctx):
        with ctx.tracer.span("outer", name="n", step=1):
            with ctx.tracer.span("inner"):
                time.sleep(0.002)
            for error in (ValueError("boom"), KeyError, Silent()):
                with pytest.raises(BaseException):
                    with ctx.tracer.span("failed"):
                        raise error
        with ctx.tracer.span("next"):
            pass

    _, activation = in_call(work)
    inner, boom, bare, silent, outer, following = activation.telemetry.spans.take()
    assert [s.name for s in (inner, outer, following)] == ["inner", "outer", "next"]
    assert len(outer.trace_id) == 16 and len(outer.span_id) == 8 and outer.parent_span_id == b""
    for child in (inner, boom, bare, silent):
        assert (child.trace_id, child.parent_span_id) == (outer.trace_id, outer.span_id)
    assert following.parent_span_id == b"" and following.trace_id != outer.trace_id
    assert attributes(outer) == {"name": "n", "step": "1"}
    assert 2_000_000 <= inner.end_time_unix_nano - inner.start_time_unix_nano < 5_000_000_000
    assert inner.status.code == trace_pb2.Status.STATUS_CODE_UNSET
    assert all(s.status.code == trace_pb2.Status.STATUS_CODE_ERROR for s in (boom, bare, silent))
    assert [s.status.message for s in (boom, bare, silent)] == ["boom", "KeyError", "Silent"]


def test_a_text_of_telemetry_is_valid_and_bounded():
    """A lone surrogate becomes U+FFFD, and a long text loses its middle: a value past 4,096
    bytes is over the default of every bound on it, and a traceback keeps both ends."""
    _, activation = in_call(lambda ctx: ctx.metrics.counter("aiops_t_calls_total", a="\ud800", b="\u20ac" * 100_000))
    (metric,) = activation.telemetry.points.take()
    labels = attributes(metric.sum.data_points[0])
    assert labels["a"] == "\ufffd"
    assert len(labels["b"].encode()) <= 4096 and "300000 bytes" in labels["b"]


# The buffers and the exports.


def test_a_full_buffer_drops_the_oldest():
    buffer = telemetry.Buffer()
    items = [common_pb2.KeyValue(key=str(i)) for i in range(telemetry.RECORDS + 2)]
    for item in items[:-1]:
        assert buffer.add(item)
    taken = buffer.take()
    assert [i.key for i in taken] == [str(i) for i in range(1, telemetry.RECORDS + 1)] and len(buffer) == 0
    assert buffer.lost == 1
    buffer.add(items[-1])
    buffer.put_back(taken)  # what an export gives back is older than what came since
    assert buffer.lost == 2
    assert [i.key for i in buffer.take()] == [str(i) for i in range(2, telemetry.RECORDS + 2)]
    buffer.close()
    assert not buffer.add(items[0]) and len(buffer) == 0


def exports(activation, reply=None, status=None):
    """exports runs one round of the sender and answers its callbacks, and returns their requests."""
    session, seen, done = activation.session, [], threading.Event()

    def serve():
        while not (done.is_set() and session.out.empty()):
            try:
                frame = remote_v0_pb2.PluginFrame.FromString(session.out.get(timeout=0.05))
            except Exception:
                continue
            seen.append(frame)
            if frame.WhichOneof("message") == "callback":
                result = remote_v0_pb2.Result(status=status or remote_v0_pb2.Status(), payload=(reply or metrics_v0.ExportReply()).SerializeToString())
                session._deliver(remote_v0_pb2.PluginFrame(re=frame.id, result=result))

    thread = threading.Thread(target=serve)
    thread.start()
    try:
        activation.telemetry.send()
    finally:
        done.set()
        thread.join(timeout=5)
    return seen


def test_an_export_is_a_callback_of_two_seconds():
    def work(ctx):
        ctx.metrics.counter("aiops_t_calls_total")
        with ctx.tracer.span("s"):
            pass

    _, activation = in_call(work)
    metrics, spans = [f.callback for f in exports(activation)]
    assert (metrics.definition, metrics.method, spans.definition, spans.method) == ("metrics@0.1", "Export", "tracer@0.1", "Export")
    assert all(1000 < c.timeout_ms <= 2000 for c in (metrics, spans))
    data = metrics_pb2.MetricsData.FromString(metrics_v0.ExportRequest.FromString(metrics.payload).data)
    assert data.resource_metrics[0].scope_metrics[0].metrics[0].name == "aiops_t_calls_total"
    data = trace_pb2.TracesData.FromString(tracer_v0.ExportRequest.FromString(spans.payload).data)
    assert data.resource_spans[0].scope_spans[0].spans[0].name == "s"
    assert exports(activation) == []


def test_an_export_refused_unread_is_sent_again():
    _, activation = in_call(lambda ctx: ctx.metrics.counter("aiops_t_calls_total"))
    refused = remote_v0_pb2.Status(code=errors.FAILED_PRECONDITION, reason=errors.INACTIVE, message="metrics is away")
    for _ in range(2):
        assert len(exports(activation, status=refused)) == 1
    assert len(exports(activation)) == 1 and len(activation.telemetry.points) == 0
    assert activation.telemetry.points.lost == 0


def test_what_the_process_drops_is_counted_in_a_line(caplog):
    """An export that failed otherwise may have been read, so it is lost here; a line a minute says so."""
    _, activation = in_call(lambda ctx: ctx.metrics.counter("aiops_t_calls_total"))
    failed = remote_v0_pb2.Status(code=errors.UNKNOWN, message="it failed")
    points = activation.telemetry.points.take()
    with caplog.at_level(logging.WARNING, logger="aiops_sdk"):
        for _ in range(3):
            activation.telemetry.points.put_back(points)
            assert len(exports(activation, status=failed)) == 1 and len(activation.telemetry.points) == 0
    assert [r.getMessage() for r in caplog.records] == ["telemetry that was dropped in the plugin process: 0 lines, 1 metric points, 0 spans"]
    assert activation.telemetry.points.lost == 2


def test_what_does_not_fit_a_frame_waits_for_the_next_one():
    def work(ctx):
        for i in range(500):
            ctx.metrics.counter("aiops_t_calls_total", i=i, a="x" * 4096, b="y" * 4096, c="z" * 4096)

    _, activation = in_call(work)
    order = []
    while len(activation.telemetry.points):
        (frame,) = exports(activation)
        assert frame.ByteSize() <= errors.MESSAGE_BYTES
        data = metrics_pb2.MetricsData.FromString(metrics_v0.ExportRequest.FromString(frame.callback.payload).data)
        order.append([attributes(m.sum.data_points[0])["i"] for m in data.resource_metrics[0].scope_metrics[0].metrics])
    assert len(order) == 2 and sum(order, []) == [str(i) for i in range(500)]


def test_a_record_that_fits_no_frame_is_not_kept():
    _, activation = in_call(lambda ctx: ctx.metrics.counter("aiops_t_calls_total", **{f"k{i}": "x" * 4096 for i in range(1100)}))
    assert len(activation.telemetry.points) == 0 and activation.telemetry.points.lost == 1


# The logs.


@pytest.fixture
def logged():
    """logged is the handler of serve() alone on the logger of the SDK."""
    handler, log = telemetry.LogHandler(), logging.getLogger("aiops_sdk")
    level, log.propagate = log.level, False
    log.addHandler(handler)
    log.setLevel(logging.INFO)
    yield handler
    log.removeHandler(handler)
    log.setLevel(level)
    log.propagate = True


def records(frame):
    """records are the log records of one Logs frame."""
    assert frame.WhichOneof("message") == "logs", frame
    assert frame.logs.activation == IDENT
    return list(logs_pb2.LogsData.FromString(frame.logs.data).resource_logs[0].scope_logs[0].log_records)


def test_logs_go_to_the_kernel(logged, capfd):
    """The lines of Apply, of the activation and of the unload cross, the last before Deactivated."""

    class Loud(Echoer):
        def registration_name(self, config):
            errors.log.info("registers %s", "loud")
            return "loud"

    host = Host(declarations(contributions=contributions(Loud)))
    logged.activations = host.activations
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    register = stage.next()  # Activated waits for its Result, and the line does not
    (line,) = records(stage.next())
    assert (line.severity_text, line.severity_number, line.body.string_value) == ("INFO", 9, "registers loud")
    assert attributes(line) == {"logger": "aiops_sdk"}
    answer(stage, register)
    assert stage.next().WhichOneof("message") == "activated"
    activation = host.activations[NAME]
    activation.telemetry.stop.set()  # what follows is what the unload finds
    try:
        raise ValueError("boom")
    except ValueError:
        errors.log.exception("it failed")
    errors.log.debug("below the level")
    errors.log.critical("the last")
    with telemetry.Tracer(activation, "tracer@0.1", None, lambda: False).span("left"):
        pass
    stage.push(id=9, deactivate=remote_v0_pb2.Deactivate(activation=IDENT))
    frames = [stage.next()]
    while frames[-1].WhichOneof("message") != "deactivated":
        frames.append(stage.next())
    lines = [r for f in frames[:-1] for r in records(f)]
    assert [(r.severity_number, r.body.string_value.split("\n")[0]) for r in lines] == [
        (17, "it failed"), (21, "the last"), (9, "spans not sent at the end of the activation: 1"),
    ]
    assert "ValueError: boom" in lines[0].body.string_value and "Traceback" in lines[0].body.string_value
    errors.log.info("after the end")
    stage.close()
    err = capfd.readouterr().err
    assert err == "INFO aiops_sdk: after the end\n"


def test_the_lines_of_a_step_go_before_its_answer(logged, monkeypatch):
    """An answer with an error ends the session, so the lines that say why go first, at once."""
    monkeypatch.setattr(telemetry, "PERIOD", 60)

    class Failing(Echoer):
        def registration_name(self, config):
            errors.log.info("registers")
            return super().registration_name(config)

        def config_updated(self, config):
            errors.log.error("no such value")
            raise ValueError("no")

    host = Host(declarations(contributions=contributions(Failing), config=Config), volatile=True)
    logged.activations = host.activations
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    answer(stage, stage.next())
    assert [r.body.string_value for r in records(stage.next())] == ["registers"]
    assert stage.next().activated.status.code == errors.OK
    stage.push(id=8, update_config=remote_v0_pb2.UpdateConfig(activation=IDENT, config=b"{}"))
    assert [r.body.string_value for r in records(stage.next())] == ["no such value"]
    assert stage.next().config_updated.status.message == "no"
    stage.close()


def test_a_long_name_of_a_logger_keeps_its_line(logged):
    session, activation = bare_session()
    logged.activations = {NAME: activation}
    log = errors.log.getChild("\u20ac" * 100)
    log.info("a line")
    (record,) = activation.telemetry.logs.take()
    name = attributes(record)["logger"]
    assert len(name.encode()) <= 128 and log.name.startswith(name)


def test_logs_with_no_session_use_stderr(logged, capfd):
    errors.log.warning("no session %d", 1)
    host = Host(declarations())
    logged.activations = host.activations
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    assert stage.next().activated.status.code == errors.OK
    assert capfd.readouterr().err == "WARNING aiops_sdk: no session 1\n"
    errors.log.warning("held\nin two lines")
    assert capfd.readouterr().err == ""
    stage.close()  # with no Deactivate: what the session did not carry is not lost
    assert host.activations == {}
    assert capfd.readouterr().err == "WARNING aiops_sdk: held\nin two lines\n"


def test_an_exit_waits_for_the_lines_of_an_activation_that_ends(logged, capfd):
    """The process may leave while the thread of a session holds the last lines of its activation."""
    host = Host(declarations())
    logged.activations = host.activations
    stage = Stage(host)
    open_session(stage)
    activate(stage)
    assert stage.next().activated.status.code == errors.OK
    entered, go = threading.Event(), threading.Event()

    def held(*args):
        entered.set()
        go.wait(timeout=5)
        return False

    stage.session.logs = held
    errors.log.info("the last words")
    stage.requests.end()
    assert entered.wait(timeout=5)
    threading.Timer(0.1, go.set).start()
    logged.flush()
    assert "INFO aiops_sdk: the last words\n" in capfd.readouterr().err
    stage.thread.join(timeout=5)


def test_the_newest_activation_takes_the_line(logged):
    session, _ = bare_session()
    old, new = _session.Activation(session, NAME, None), _session.Activation(session, "31" * 16 + "/2", None)
    logged.activations = {NAME: old, new.name: new}
    errors.log.info("to the newest")
    assert (len(old.telemetry.logs), len(new.telemetry.logs)) == (0, 1)
    new.telemetry.logs.close()  # it ends as the line is written
    errors.log.info("to the one that is left")
    assert len(old.telemetry.logs) == 1


def test_a_logging_call_waits_for_no_send(logged):
    """A kernel that reads nothing gets one Logs frame, and the buffer keeps the newest lines."""
    session, activation = bare_session()
    logged.activations = {NAME: activation}
    for i in range(3 * telemetry.RECORDS):
        errors.log.info("%d", i)
        if i % telemetry.RECORDS == 0:
            activation.telemetry.send()
    assert session.out.qsize() == 1
    with session.sending:  # a call that waited for it would never return
        errors.log.info("beside a send")
    held = activation.telemetry.logs.take()
    assert len(held) == telemetry.RECORDS and held[-1].body.string_value == "beside a send"


def test_a_failure_to_send_a_line_is_not_logged(logged, capfd, monkeypatch):
    monkeypatch.setattr(telemetry, "PERIOD", 0.01)
    session, activation = bare_session()
    logged.activations = {NAME: activation}
    monkeypatch.setattr(session, "logs", lambda *a: 1 / 0)
    activation.telemetry.start()
    deadline = time.monotonic() + 5
    err = ""
    while err.count("ZeroDivisionError") < 2 and time.monotonic() < deadline:
        errors.log.info("a line")
        err += capfd.readouterr().err
        time.sleep(0.01)
    activation.telemetry.stop.set()
    assert err.count("ZeroDivisionError") >= 2
    assert not any("ZeroDivisionError" in r.body.string_value for r in activation.telemetry.logs.take())


def test_the_lines_of_a_plugin_that_stops(tmp_path):
    """serve() sends every line of its process with no activation to stderr, those of other loggers too."""
    package = tmp_path / "smoke"
    package.mkdir()
    (package / "__init__.py").write_text("")
    (package / "__main__.py").write_text(
        "import logging\nfrom aiops_sdk import serve\n\nlogging.basicConfig(filename='own.log')\n"
        "logging.getLogger('mine').warning('before')\nserve()\n"
    )
    (tmp_path / "plugin.yaml").write_text('id: "aiops-test/smoke"\nversion: 0.0.1\n')
    run = tmp_path / "run"
    run.mkdir(mode=0o700)
    env = dict(os.environ, AIOPS_REMOTE_LISTEN=str(run / "s.sock"), PYTHONPATH=str(REPO / "python" / "tests"))
    env.pop("AIOPS_REMOTE_CREDENTIALS", None)
    child = subprocess.Popen([sys.executable, "-B", "-m", "smoke"], cwd=tmp_path, env=env, stderr=subprocess.PIPE, text=True)
    try:
        deadline = time.monotonic() + 20
        while not (run / "s.sock").exists() and time.monotonic() < deadline:
            time.sleep(0.02)
        child.send_signal(signal.SIGTERM)
        _, err = child.communicate(timeout=10)
    finally:
        child.kill()
    assert child.returncode == 0 and "INFO aiops_sdk: stopping on signal 15" in err, err
    assert "before" in (tmp_path / "own.log").read_text()
