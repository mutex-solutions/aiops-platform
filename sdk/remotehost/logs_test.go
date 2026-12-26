// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// logging is a host whose lines go to the kernel, with a plugin that has apply.
func logging(apply func(*kernel.Context, any) error) *host {
	return &host{plugin: kernel.Define(kernel.Plugin{ID: "acme/echo", Apply: apply}), version: "1.2.3", manifest: manifest,
		logs: logBuffer{out: slog.DiscardHandler}}
}

// texts is the text of each line of f, a Logs of the activation id.
func texts(t testing.TB, f *remotev0.PluginFrame, id *remotev0.ActivationId) []string {
	t.Helper()
	data := new(logsv1.LogsData)
	if err := proto.Unmarshal(f.GetLogs().GetData(), data); err != nil || f.GetLogs() == nil || f.GetRe() != 0 || !proto.Equal(f.GetLogs().GetActivation(), id) {
		t.Fatalf("the frame %v is no Logs of %v: %v", f, id, err)
	}
	var out []string
	for _, l := range data.ResourceLogs[0].ScopeLogs[0].LogRecords {
		out = append(out, l.Body.GetStringValue())
	}
	return out
}

// activated opens a session with the activation id on a connection of its own, and returns it
// with the frames that came before Activated and the status of that.
func (s *started) activated(t testing.TB, id *remotev0.ActivationId) (*scripted, []*remotev0.PluginFrame, *remotev0.Status) {
	t.Helper()
	cc := s.dial(t, nil)
	if _, err := hello(t, cc, kernelHello(0)); err != nil {
		t.Fatal(err)
	}
	k := s.session(t, cc)
	k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: id}}})
	if f := k.recv(); f.GetIdentify() == nil {
		t.Fatalf("the answer to Open: %v", f)
	}
	k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: id, Config: []byte(`{}`)}}})
	var before []*remotev0.PluginFrame
	for {
		f := k.recv()
		if f.GetActivated() != nil {
			return k, before, f.GetActivated().GetStatus()
		}
		before = append(before, f)
	}
}

// The kernel ends the session of an Activated with an error, so the lines of a step that
// fails go before its answer, a panic with its value and its stack among them.
func TestTheLinesOfAStepThatFailsGoFirst(t *testing.T) {
	var h *host
	h = logging(func(*kernel.Context, any) error { h.log.Info("begins"); panic("no room") })
	s, _ := unixHost(t, h)
	_, before, st := s.activated(t, actID)
	if len(before) != 1 || codes.Code(st.GetCode()) != codes.Internal {
		t.Fatalf("%d frames came before Activated with %v, want one before INTERNAL", len(before), st)
	}
	l := texts(t, before[0], actID)
	if len(l) != 2 || l[0] != "begins" || !strings.HasPrefix(l[1], "the code of the plugin panicked stack=goroutine ") || !strings.Contains(l[1], "logs_test.go") {
		t.Errorf("the lines before Activated are %q, want the line of the plugin and its panic with the stack", l)
	}
}

// Where two sessions overlap the lines go to the newest activation, with its end to the one
// that is left, and with none to the standard error stream. A line that waited for a session
// that was lost goes the same way. Logging does not wait for a session that takes nothing.
func TestTheLinesGoToTheNewestActivation(t *testing.T) {
	h := logging(func(*kernel.Context, any) error { return nil })
	s, _ := unixHost(t, h)
	old, _, _ := s.activated(t, actID)
	// want reads the Logs that k gets until the last of lines, but for the line of a Hello.
	want := func(k *scripted, id *remotev0.ActivationId, lines ...string) {
		t.Helper()
		var got []string
		for !slices.Contains(got, lines[len(lines)-1]) {
			got = append(got, slices.DeleteFunc(texts(t, k.recv(), id), func(l string) bool { return strings.HasPrefix(l, "accepted a Hello") })...)
		}
		if !slices.Equal(got, lines) {
			t.Errorf("the activation %d gets %q, want %q", id.Epoch, got, lines)
		}
	}
	h.log.Info("one")
	want(old, actID, "one")
	id := &remotev0.ActivationId{Replica: actID.Replica, Epoch: 2}
	newest, _, _ := s.activated(t, id)
	h.log.Info("two")
	want(newest, id, "two")

	oid, _ := idOf(id)
	h.mu.Lock()
	ss := h.acts[oid].s
	h.mu.Unlock()
	ss.sending <- struct{}{} // as a send that waits for a kernel that reads nothing
	start := time.Now()
	h.log.Info("three")
	go h.logs.flush()
	eventually(t, "the flush", func() bool { h.logs.mu.Lock(); defer h.logs.mu.Unlock(); return len(h.logs.lines) == 0 })
	h.log.Info("four")
	if d := time.Since(start); d > flushEvery {
		t.Errorf("two lines took %v while a send waited", d)
	}
	newest.end()
	eventually(t, "the end of the newest activation", func() bool { h.logs.mu.Lock(); defer h.logs.mu.Unlock(); return len(h.logs.acts) == 1 })
	<-ss.sending
	want(old, actID, "three", "four")

	old.end()
	eventually(t, "the end of the last activation", func() bool { h.logs.mu.Lock(); defer h.logs.mu.Unlock(); return len(h.logs.acts) == 0 })
	h.log.Info("five", "n", 1)
	if log := s.log.String(); count(log, "level=INFO msg=five n=1") != 1 || strings.Contains(log, "one") || strings.Contains(log, "three") {
		t.Errorf("the standard error stream holds\n%s", log)
	}
}

// The kernel drops a line with an attribute past one of its bounds. So with the defaults of
// those bounds each line keeps to them, and what they refuse stands in its text.
func TestALineKeepsToTheBoundsOfTheKernel(t *testing.T) {
	long := strings.Repeat("é", 100)
	many := []slog.Attr{slog.String("k0", long)}
	for n := range 9 {
		many = append(many, slog.Int("k"+strconv.Itoa(n+1), n+1))
	}
	for _, tc := range []struct {
		name, msg string
		attrs     []slog.Attr
		kept      int
		text      func(string) bool
	}{
		{"a short one", "m", []slog.Attr{slog.String("k", strings.Repeat("v", 128))}, 1, func(s string) bool { return s == "m" }},
		{"many attributes and a long value", "m", many, 8, func(s string) bool { return s == "m k0="+long+" k9=9" }},
		{"a long key", "m", []slog.Attr{slog.String(strings.Repeat("k", 129), "v")}, 0, func(s string) bool { return strings.HasSuffix(s, "k=v") }},
		{"a long text", strings.Repeat("é", 3000), nil, 0, func(s string) bool { return len(s) == lineText-1 && strings.HasSuffix(s, "é...") }},
	} {
		l := record(slog.NewRecord(time.Now(), slog.LevelInfo, tc.msg, 0), tc.attrs)
		bad := len(l.Attributes) != tc.kept || !tc.text(l.Body.GetStringValue()) || len(l.Body.GetStringValue()) > lineText
		for _, a := range l.Attributes {
			bad = bad || len(a.Value.GetStringValue()) > lineValue
		}
		if _, err := proto.Marshal(l); bad || err != nil {
			t.Errorf("%s: %d attributes and the text %q, %v", tc.name, len(l.Attributes), l.Body.GetStringValue(), err)
		}
	}
}

// A full buffer of the longest lines passes the bound of a frame, and crosses in two.
func TestTheLinesFitTheirFrames(t *testing.T) {
	h := logging(func(*kernel.Context, any) error { return nil })
	s, _ := unixHost(t, h)
	k, _, _ := s.activated(t, actID)
	h.logs.sending.Lock() // so that no flush comes between the lines
	var attrs []any
	for n := range lineKeys {
		attrs = append(attrs, strconv.Itoa(n)+strings.Repeat("k", lineValue-1), strings.Repeat("v", lineValue))
	}
	for n := range keptLines {
		h.log.Info(strconv.Itoa(n)+" "+strings.Repeat("x", lineText-10), attrs...)
	}
	h.logs.sending.Unlock()
	got, frames := 0, 0
	for ; got < keptLines; frames++ {
		f := k.recv()
		if size := proto.Size(f); size > remote.MessageBytes {
			t.Errorf("a frame of %d bytes", size)
		}
		for _, l := range texts(t, f, actID) {
			if !strings.HasPrefix(l, strconv.Itoa(got)+" ") {
				t.Fatalf("the line %d is %.10q", got, l)
			}
			got++
		}
	}
	if frames != 2 {
		t.Errorf("%d frames, want 2", frames)
	}
	k.ping()
}

// A flush that fails puts its lines back, and the count of those that the full buffer had
// dropped stays right: each line is written, or it is in the count of the last notice.
func TestAFailedFlushKeepsTheCount(t *testing.T) {
	var out bytes.Buffer
	b := &logBuffer{}
	log := slog.New(b.to(slog.NewTextHandler(&out, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &activation{s: &session{ctx: ctx}} // whose session takes nothing
	b.hold(a)
	for range 5 * keptLines {
		log.Info("x")
	}
	b.flush()
	b.flush()
	for range 10 {
		log.Info("x")
	}
	b.release(a)
	left := strings.Count(out.String(), "msg=x")
	if want := "lines=" + strconv.Itoa(5*keptLines+10-left); left != keptLines-1 || strings.Count(out.String(), "were dropped") != 1 || !strings.Contains(out.String(), want+"\n") {
		t.Errorf("%d lines are left, and the first line is %.200s, want one with %s", left, &out, want)
	}
}

// The values of a line cross as the text handler of the standard error stream writes them.
func TestTheAttributesReadAsOnStderr(t *testing.T) {
	var out bytes.Buffer
	b := &logBuffer{}
	log := slog.New(b.to(slog.NewTextHandler(&out, nil)))
	b.acts = []*activation{{}} // so that the lines wait
	at := time.Date(2026, 12, 23, 1, 2, 3, 0, time.UTC)
	log.With("a", 1).WithGroup("").WithGroup("g").With("b", errors.New("e")).Info("m", "c", at, "d", []int{1}, slog.Group("h", "i", valued{}), slog.Attr{})
	if log.Enabled(context.Background(), slog.LevelDebug) || len(b.lines) != 1 || out.Len() != 0 {
		t.Fatalf("%d lines wait, and the stream holds %q", len(b.lines), &out)
	}
	var got []string
	for _, a := range b.lines[0].Attributes {
		got = append(got, a.Key+"="+a.Value.GetStringValue())
	}
	if want := []string{"a=1", "g.b=e", "g.c=2026-12-23T01:02:03Z", "g.d=[1]", "g.h.i=resolved"}; !slices.Equal(got, want) {
		t.Errorf("the attributes are %q, want %q", got, want)
	}
	b.acts = nil
	b.lines = nil
	log.Info("m", "n", 1)
	if !strings.HasSuffix(out.String(), "level=INFO msg=m n=1\n") {
		t.Errorf("with no activation the stream holds %q", &out)
	}
}

type valued struct{}

func (valued) LogValue() slog.Value { return slog.StringValue("resolved") }
