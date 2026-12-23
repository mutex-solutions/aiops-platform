// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// The numbers of the addition of 2026-12-23 under ADR-041 decision 35: the lines that wait,
// how often they are sent, and the defaults of the bounds that the kernel has for the
// attributes of one line, the bytes of the value of one and the bytes of the text.
const (
	keptLines  = 1000
	flushEvery = time.Second
	lineKeys   = 8
	lineValue  = 128
	lineText   = 32 * lineValue
)

// logBuffer holds the lines of the process that wait for the kernel: while the process holds
// an activation its lines go to the newest one, each second, and with none they go to out,
// the standard error stream (the addition of 2026-12-23 under ADR-041 decision 35). A
// logging call never waits for the network. A line that could not be sent stays in the
// buffer, and what went wrong is logged nowhere. The zero value has no activation.
type logBuffer struct {
	out     slog.Handler
	sending sync.Mutex // held by a flush, so that the lines keep their order

	mu    sync.Mutex
	acts  []*activation // the newest is the last
	lines []*logsv1.LogRecord
	lost  int // the lines that a full buffer dropped and no notice that was sent has counted
}

// to is the handler of the process, whose lines go to out where they do not go to the kernel.
func (b *logBuffer) to(out slog.Handler) slog.Handler {
	b.out = out
	return &lineHandler{b: b, out: out}
}

// hold makes a, whose Activate has come, the newest activation.
func (b *logBuffer) hold(a *activation) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acts = append(b.acts, a)
}

// release sends what is left, before the Deactivated of a, and forgets a. With no other
// activation the lines that could not be sent go to out.
func (b *logBuffer) release(a *activation) {
	b.flush()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acts = slices.DeleteFunc(b.acts, func(o *activation) bool { return o == a })
	if len(b.acts) > 0 {
		return
	}
	lines, _ := b.take()
	for _, l := range lines {
		r := slog.NewRecord(time.Unix(0, int64(l.TimeUnixNano)), slog.Level(l.SeverityNumber)-9, l.Body.GetStringValue(), 0)
		for _, kv := range l.Attributes {
			r.AddAttrs(slog.String(kv.Key, kv.Value.GetStringValue()))
		}
		_ = b.out.Handle(context.Background(), r)
	}
}

// every flushes the buffer each d until stop.
func (b *logBuffer) every(d time.Duration) (stop func()) {
	t, done := time.NewTicker(d), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-t.C:
				b.flush()
			case <-done:
				return
			}
		}
	})
	return func() { t.Stop(); close(done); wg.Wait() }
}

// take empties the buffer. A line that says how many a full buffer dropped stands in the
// place of the oldest, so that no more than the buffer holds cross. lost is
// how many were dropped before that one, 0 with no such line. The caller holds b.mu.
func (b *logBuffer) take() (lines []*logsv1.LogRecord, lost int) {
	lines = b.lines
	if b.lines = nil; b.lost > 0 {
		lost, b.lost = b.lost, 0
		lines[0] = record(slog.NewRecord(time.Now(), slog.LevelWarn, "lines of the plugin process were dropped: the buffer was full", 0),
			[]slog.Attr{slog.Int("lines", lost+1)})
	}
	return lines, lost
}

// put adds lines, before or after the ones that wait, and drops the oldest of more than the
// buffer holds. The caller holds b.mu.
func (b *logBuffer) put(lines []*logsv1.LogRecord) {
	b.lines = lines
	if n := len(lines) - keptLines; n > 0 {
		b.lines, b.lost = slices.Delete(lines, 0, n), b.lost+n
	}
}

// flush sends the lines that wait to the newest activation, in as many frames as they need,
// each inside the bound of ADR-041 decision 19. What the session of that activation does not
// take waits on.
func (b *logBuffer) flush() {
	b.sending.Lock()
	defer b.sending.Unlock()
	b.mu.Lock()
	if len(b.acts) == 0 || len(b.lines) == 0 {
		b.mu.Unlock()
		return
	}
	a, oldest := b.acts[len(b.acts)-1], b.lines[0]
	lines, lost := b.take()
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), flushEvery)
	defer cancel()
	for len(lines) > 0 {
		n, size := 0, 1024 // for what the frame holds beside the lines
		for n < len(lines) && size < remote.MessageBytes {
			n, size = n+1, size+proto.Size(lines[n])+8
		}
		if size > remote.MessageBytes {
			n-- // no line is near the bound: record cuts each
		}
		data, err := proto.Marshal(&logsv1.LogsData{ResourceLogs: []*logsv1.ResourceLogs{{ScopeLogs: []*logsv1.ScopeLogs{{LogRecords: lines[:n]}}}}})
		if err != nil || a.s.ctx.Err() != nil || !a.s.sendBy(ctx, &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Logs{Logs: &remotev0.Logs{Activation: wireID(a.id), Data: data}}}) {
			break
		}
		lines, lost = lines[n:], 0
	}
	if lost > 0 { // the notice was not sent
		lines[0] = oldest
	}
	b.mu.Lock()
	b.lost += lost
	b.put(append(slices.Clone(lines), b.lines...))
	b.mu.Unlock()
}

// lineHandler is the slog.Handler of the process: out with the same attributes and groups for
// a line that goes there, and those attributes with the groups in their keys for a line that
// goes to the kernel.
type lineHandler struct {
	b     *logBuffer
	out   slog.Handler
	attrs []slog.Attr
	group string // the open groups, each with a "."
}

func (h *lineHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.out.Enabled(ctx, l) }

func (h *lineHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.out, c.attrs = h.out.WithAttrs(attrs), slices.Clip(h.attrs)
	for _, a := range attrs {
		c.attrs = flat(c.attrs, h.group, a)
	}
	return &c
}

func (h *lineHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.out, c.group = h.out.WithGroup(name), h.group+name+"."
	return &c
}

func (h *lineHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := slices.Clip(h.attrs)
	r.Attrs(func(a slog.Attr) bool { attrs = flat(attrs, h.group, a); return true })
	line := record(r, attrs)
	h.b.mu.Lock()
	if len(h.b.acts) == 0 {
		h.b.mu.Unlock()
		return h.out.Handle(ctx, r)
	}
	h.b.put(append(h.b.lines, line))
	h.b.mu.Unlock()
	return nil
}

// flat adds a to attrs as strings, a group as one attribute for each of its own.
func flat(attrs []slog.Attr, group string, a slog.Attr) []slog.Attr {
	v := a.Value.Resolve()
	switch {
	case v.Kind() == slog.KindGroup:
		if a.Key != "" {
			group += a.Key + "."
		}
		for _, g := range v.Group() {
			attrs = flat(attrs, group, g)
		}
		return attrs
	case a.Key == "" && v.Any() == nil:
		return attrs // the empty attribute, which a handler ignores
	case v.Kind() == slog.KindTime:
		return append(attrs, slog.String(group+a.Key, v.Time().Format(time.RFC3339Nano)))
	}
	return append(attrs, slog.String(group+a.Key, v.String()))
}

// record is the OTLP of r with attrs, whose values are strings. The kernel drops a line with
// an attribute past a bound, and a stack is past it, so an attribute that the defaults of the
// kernel refuse stands in the text, which is cut where it is too long.
func record(r slog.Record, attrs []slog.Attr) *logsv1.LogRecord {
	l := &logsv1.LogRecord{SeverityNumber: logsv1.SeverityNumber(min(max(r.Level+9, 1), 24)), SeverityText: r.Level.String()}
	if !r.Time.IsZero() {
		l.TimeUnixNano = uint64(r.Time.UnixNano())
	}
	text := valid(r.Message)
	for _, a := range attrs {
		k, v := valid(a.Key), valid(a.Value.String())
		if len(l.Attributes) == lineKeys || len(k) > lineValue || len(v) > lineValue {
			text += " " + k + "=" + v
			continue
		}
		l.Attributes = append(l.Attributes, &commonv1.KeyValue{Key: k, Value: stringValue(v)})
	}
	if len(text) > lineText {
		text = strings.ToValidUTF8(text[:lineText-3], "") + "..."
	}
	l.Body = stringValue(text)
	return l
}

func stringValue(s string) *commonv1.AnyValue {
	return &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: s}}
}
