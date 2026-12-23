# SPDX-License-Identifier: Apache-2.0
"""Metrics, spans and logs of a plugin process (ADR-041, the addition of 2026-12-23 under
decision 35; ADR-064 decision 39).

`ctx.metrics` and `ctx.tracer` are the clients below, over the `Export` of their
definitions, and `serve()` logs through `LogHandler`. Each activation has one buffer for
each of the three streams and one thread that sends them once a second, as OTLP: metrics
and spans as a callback, logs as the session's own message, which nothing answers. So no
call of a plugin waits for the network, and what the kernel or a buffer drops fails
nothing. The kernel applies the bounds on telemetry and counts what it drops.
"""

from __future__ import annotations

import bisect
import collections
import contextlib
import contextvars
import logging
import os
import sys
import threading
import time
import traceback

from opentelemetry.proto.common.v1 import common_pb2
from opentelemetry.proto.logs.v1 import logs_pb2
from opentelemetry.proto.metrics.v1 import metrics_pb2
from opentelemetry.proto.trace.v1 import trace_pb2

from . import _text, errors
from .defs import metrics_v0, tracer_v0

#: The records that a stream keeps until they are sent; a full buffer drops the oldest.
RECORDS = 1000
#: The seconds between two sends, those that one export has, and those between two lines
#: that count what was lost.
PERIOD, EXPORT, REPORT = 1.0, 2.0, 60.0
#: What the records of one frame may take of its bound, which holds the envelope too.
ROOM = errors.MESSAGE_BYTES - 1024
#: The bytes of one text, the default bound of the kernel on a log line. A longer one loses
#: its middle, so that a traceback still says what failed and where.
TEXT = 4096
#: The bytes of the attribute of a line, the default bound of the kernel, which drops the
#: whole line of a longer one.
ATTRIBUTE = 128
#: The upper bounds of a histogram, the default ones of the definition metrics.
BUCKETS = (0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10)

#: The trace and the span that the code of a call runs in, the parent of the next span.
_current: contextvars.ContextVar[tuple[bytes, bytes]] = contextvars.ContextVar("aiops_span", default=(b"", b""))


def text(value) -> str:
    """text is the str of value as telemetry carries it: valid UTF-8 of at most TEXT bytes."""
    out = _text.status(str(value))
    raw = out.encode()
    if len(raw) <= TEXT:
        return out
    end = TEXT // 2 - 32
    return f"{raw[:end].decode(errors='ignore')}\n[cut from {len(raw)} bytes]\n{raw[-end:].decode(errors='ignore')}"


def attributes(values: dict) -> list:
    """attributes are values as OTLP has them, each a string, in the order of their keys: the
    kernel reads two orders as two descriptions of one metric."""
    return [common_pb2.KeyValue(key=text(k), value=common_pb2.AnyValue(string_value=text(values[k]))) for k in sorted(values)]


class Buffer:
    """The records of one stream that are not sent yet, the newest RECORDS of them."""

    def __init__(self):
        self._records: collections.deque = collections.deque(maxlen=RECORDS)
        self._lock = threading.Lock()
        self._closed = False
        self.lost = 0  # the records that were dropped since the last line that counted them

    def __len__(self) -> int:
        return len(self._records)

    def add(self, record) -> bool:
        """add keeps record, unless no frame can hold it, and reports whether the buffer is open."""
        with self._lock:
            fits = record.ByteSize() + 8 <= ROOM
            if not self._closed:
                self.lost += not fits or len(self._records) == RECORDS
                if fits:
                    self._records.append(record)
            return not self._closed

    def take(self) -> list:
        """take empties the buffer, oldest first."""
        with self._lock:
            records = list(self._records)
            self._records.clear()
            return records

    def put_back(self, records) -> None:
        """put_back returns records that were taken and not sent, which are older than those that came since."""
        with self._lock:
            both = [*records, *self._records]
            self.lost += max(0, len(both) - RECORDS)
            self._records = collections.deque(both, RECORDS)

    def close(self) -> None:
        """close ends the buffer: what it holds stays, and nothing joins it."""
        with self._lock:
            self._closed = True


def fit(records: list) -> int:
    """fit is how many of records, from the oldest, one frame holds."""
    room = ROOM
    for n, record in enumerate(records):
        room -= record.ByteSize() + 8  # the record, its tag and its length
        if room < 0:
            return n
    return len(records)


class Telemetry:
    """The three streams of one activation, and the thread that sends them."""

    def __init__(self, activation):
        self.activation = activation
        self.logs, self.points, self.spans = Buffer(), Buffer(), Buffer()
        self.stop = threading.Event()
        self._lines = threading.Lock()  # held while lines are taken and neither sent nor written
        self._reported = -REPORT  # when the last line counted what was lost
        self._thread = threading.Thread(target=self._run, name="aiops-telemetry", daemon=True)

    def start(self) -> None:
        """start starts the thread of the sends."""
        self._thread.start()

    def _run(self) -> None:
        while not self.stop.wait(PERIOD):
            try:
                self.send()
            except Exception:  # never through the log, which this thread carries
                traceback.print_exc(file=sys.stderr)

    def send(self) -> None:
        """send sends at most one frame of each stream."""
        self._send_logs()
        self._export(self.points, metrics_v0, lambda records: metrics_pb2.MetricsData(
            resource_metrics=[metrics_pb2.ResourceMetrics(scope_metrics=[metrics_pb2.ScopeMetrics(metrics=records)])]))
        self._export(self.spans, tracer_v0, lambda records: trace_pb2.TracesData(
            resource_spans=[trace_pb2.ResourceSpans(scope_spans=[trace_pb2.ScopeSpans(spans=records)])]))
        streams, now = (self.logs, self.points, self.spans), time.monotonic()
        lost = [stream.lost for stream in streams]
        if any(lost) and now - self._reported >= REPORT:
            self._reported = now
            for stream, n in zip(streams, lost, strict=True):
                stream.lost -= n
            errors.log.warning("telemetry that was dropped in the plugin process: %d lines, %d metric points, %d spans", *lost)

    def flush(self) -> None:
        """flush sends every line now, so that those of a step go before its answer."""
        while self._send_logs(now=True):
            pass

    def _send_logs(self, now: bool = False) -> bool:
        """_send_logs sends one frame of lines, and reports whether the session took it and more wait."""
        with self._lines:
            records = self.logs.take()
            n = fit(records)
            sent = n > 0 and self.activation.session.logs(self.activation.name, logs_pb2.LogsData(
                resource_logs=[logs_pb2.ResourceLogs(scope_logs=[logs_pb2.ScopeLogs(log_records=records[:n])])]).SerializeToString(), now)
            self.logs.put_back(records[n:] if sent else records)
            return sent and n < len(records)

    def _export(self, buffer: Buffer, module, wrap) -> None:
        """_export sends what one frame holds of buffer as the callback Export of module."""
        records = buffer.take()
        if not records:
            return
        n = fit(records)
        client = module.Client(self.activation, str(module.DEFINITION), time.monotonic() + EXPORT, self.stop.is_set)
        try:
            client.export(wrap(records[:n]).SerializeToString())
        except errors.RemoteError as exc:
            # The kernel read nothing of an export that it refused for one of the two reasons, as
            # while no telemetry is ACTIVE. After any other failure it may have, and a counter
            # that is sent again counts twice.
            if exc.reason in (errors.INACTIVE, errors.BOUND) or isinstance(exc, errors.Cancelled):
                n = 0
            buffer.lost += n
        buffer.put_back(records[n:])

    def end(self) -> None:
        """end ends the streams with the activation: the lines that are left go to the kernel, and
        to stderr where its session has ended. The kernel takes no export any more."""
        self.stop.set()
        if self._thread.is_alive():
            self._thread.join(timeout=1)  # an export gives up within 50 ms of the stop
        if self.spans:
            self.logs.add(line(logging.INFO, errors.log.name, f"spans not sent at the end of the activation: {len(self.spans)}"))
        self.logs.close()
        self.flush()
        self.spill()

    def spill(self) -> None:
        """spill writes the lines that are left to stderr."""
        with self._lines:
            for record in self.logs.take():
                stderr(record.severity_text, record.attributes[0].value.string_value, record.body.string_value)


class Metrics(metrics_v0.Client):
    """`ctx.metrics`: the metrics of the plugin, whose series live in the kernel.

    A name is `aiops_<area>_<name>_<unit>`, and that of a counter, and of nothing else, ends
    in `_total`. A label has few values: each combination is a series. Every call of one
    metric gives the same label names.
    """

    def counter(self, name: str, /, value: float = 1, **labels) -> None:
        """counter adds value to the series of labels."""
        self._add(name, sum=metrics_pb2.Sum(is_monotonic=True, aggregation_temporality=metrics_pb2.AGGREGATION_TEMPORALITY_DELTA,
            data_points=[self._number(value, labels)]))

    def gauge(self, name: str, /, value: float, **labels) -> None:
        """gauge sets the series of labels to value."""
        self._add(name, gauge=metrics_pb2.Gauge(data_points=[self._number(value, labels)]))

    def histogram(self, name: str, /, value: float, **labels) -> None:
        """histogram counts value in its bucket of the series of labels."""
        counts = [0] * (len(BUCKETS) + 1)
        counts[bisect.bisect_left(BUCKETS, value)] = 1
        point = metrics_pb2.HistogramDataPoint(attributes=attributes(labels), time_unix_nano=time.time_ns(),
            count=1, sum=value, bucket_counts=counts, explicit_bounds=BUCKETS)
        self._add(name, histogram=metrics_pb2.Histogram(aggregation_temporality=metrics_pb2.AGGREGATION_TEMPORALITY_DELTA, data_points=[point]))

    def _add(self, name: str, **data) -> None:
        self._activation.telemetry.points.add(metrics_pb2.Metric(name=text(name), **data))

    @staticmethod
    def _number(value: float, labels: dict):
        return metrics_pb2.NumberDataPoint(attributes=attributes(labels), time_unix_nano=time.time_ns(), as_double=value)


class Tracer(tracer_v0.Client):
    """`ctx.tracer`: the spans of the plugin."""

    @contextlib.contextmanager
    def span(self, name: str, /, **attrs):
        """span is one span around the body of the `with`, the child of the span that is open
        there; an exception of the body is its error, and goes on."""
        trace, parent = _current.get()
        trace, ident = trace or os.urandom(16), os.urandom(8)
        token = _current.set((trace, ident))
        start, clock = time.time_ns(), time.monotonic_ns()
        status = None
        try:
            yield
        except BaseException as exc:
            status = trace_pb2.Status(code=trace_pb2.Status.STATUS_CODE_ERROR, message=_message(exc))
            raise
        finally:
            _current.reset(token)
            self._activation.telemetry.spans.add(trace_pb2.Span(trace_id=trace, span_id=ident, parent_span_id=parent, name=text(name),
                start_time_unix_nano=start, end_time_unix_nano=start + time.monotonic_ns() - clock, attributes=attributes(attrs), status=status))


def _message(exc: BaseException) -> str:
    """_message is the text of exc, and the name of its class where it has none."""
    try:
        return text(exc) or type(exc).__name__
    except Exception:
        return type(exc).__name__


#: The clients that have a form of their own, by definition.
CLIENTS = {metrics_v0.DEFINITION: Metrics, tracer_v0.DEFINITION: Tracer}


def line(level: int, logger: str, body: str):
    """line is one log line as OTLP has it."""
    number = next((n for least, n in ((50, 21), (40, 17), (30, 13), (20, 9)) if level >= least), 5)
    return logs_pb2.LogRecord(time_unix_nano=time.time_ns(), severity_number=number, severity_text=logging.getLevelName(level),
        body=common_pb2.AnyValue(string_value=text(body)), attributes=attributes({"logger": logger.encode(errors="replace")[:ATTRIBUTE].decode(errors="ignore")}))


def stderr(level: str, logger: str, body: str) -> None:
    """stderr writes one log line to the standard error stream."""
    sys.stderr.write(f"{level} {logger}: {body}\n")
    sys.stderr.flush()


class LogHandler(logging.Handler):
    """The handler of `serve()`: a line goes to the newest activation that the process holds, and
    to stderr where it holds none, as before the first session."""

    def __init__(self):
        super().__init__()
        self.activations: dict = {}  # those of the host, in the order of their Activate

    def install(self) -> None:
        """install adds the handler to the root logger, beside those of the plugin's own."""
        root = logging.getLogger()
        if not root.handlers:
            root.setLevel(logging.INFO)
        if errors.log.level == logging.NOTSET:
            errors.log.setLevel(logging.INFO)
        root.addHandler(self)

    def emit(self, record: logging.LogRecord) -> None:
        try:
            body = self.format(record)
            held = line(record.levelno, record.name, body)
            if not any(a.telemetry.logs.add(held) for a in reversed(list(self.activations.values()))):
                stderr(record.levelname, record.name, _text.status(body))
        except Exception:
            self.handleError(record)

    def flush(self) -> None:
        """flush runs at the exit of the process, and writes the lines that no session carried."""
        for activation in list(self.activations.values()):
            activation.telemetry.spill()
