// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// helloBytes is a codec of the plugin's server that writes the answer to Hello as the
// bytes that it holds, as a plugin not written in Go may encode it, and any other message
// as proto does.
type helloBytes []byte

func (b helloBytes) Marshal(v any) ([]byte, error) {
	if _, ok := v.(*handshake.Hello); ok {
		return b, nil
	}
	return proto.Marshal(v.(proto.Message))
}

func (helloBytes) Unmarshal(data []byte, v any) error {
	return proto.Unmarshal(data, v.(proto.Message))
}
func (helloBytes) Name() string { return "proto" }

// stalls is a Hello that never answers.
func stalls(ctx context.Context, _ *handshake.Hello) (*handshake.Hello, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The Hello exchange of ADR-041 decisions 2, 3, 16 and 19, which opens each connection,
// on the kernel side.
func TestHello(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// The kernel sends the kind KERNEL, the majors of the module and the diagnostics
		// of the addition of 2026-11-30 under decision 35: the module path of its SDK,
		// the version of that module that the build information records, and the
		// kernel's release.
		{"the Hello of the kernel", func(t testing.TB) {
			got := make(chan *handshake.Hello, 1)
			c := over(t, &plugin{hello: func(_ context.Context, h *handshake.Hello) (*handshake.Hello, error) { got <- h; return answer(), nil }}, Timings{})
			c.Handshake(timeout(t, 5*time.Second), row(nil))
			var h *handshake.Hello
			select {
			case h = <-got:
			default:
				t.Fatal("the plugin got no Hello")
			}
			bi, _ := debug.ReadBuildInfo()
			want := map[string]string{"sdk": "github.com/mutex-solutions/aiops-platform/sdk/remote", "sdkVersion": bi.Main.Version, "release": "v0.9.0"}
			if h.Kind != handshake.Kind_KERNEL || !slices.Equal(h.Majors, remote.Majors()) || !maps.Equal(h.Diagnostics, want) || bi.Main.Version == "" {
				t.Errorf("the Hello of the kernel: %v, want the kind KERNEL, the majors %v and the diagnostics %v", h, remote.Majors(), want)
			}
		}},
		// A Hello whose kind is not PLUGIN is refused with protocol, the connection is
		// closed and no session is opened (decision 2).
		{"a Hello of the wrong kind", func(t testing.TB) {
			for _, kind := range []handshake.Kind{handshake.Kind_KERNEL, handshake.Kind_KIND_UNSPECIFIED} {
				var sessions atomic.Int32
				c := over(t, &plugin{
					hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
						h := answer()
						h.Kind = kind
						return h, nil
					},
					session: func(session) error { sessions.Add(1); return nil }}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(nil))
				if !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) || !closed(c) || sessions.Load() != 0 {
					t.Errorf("a Hello of the kind %v: %v, the connection closed: %v, sessions: %d; want protocol, closed, none", kind, err, closed(c), sessions.Load())
				}
			}
		}},
		// With no common major both lists are logged once, the connection is closed and
		// the error names check 3 (decision 3).
		{"no common major", func(t testing.TB) {
			log, l := newLog()
			var sessions atomic.Int32
			c := over(t, &plugin{
				hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
					h := answer()
					h.Majors = []uint32{1, 2}
					return h, nil
				},
				session: func(session) error { sessions.Add(1); return nil }}, Timings{})
			err := c.Handshake(timeout(t, 5*time.Second), row(log))
			lines := slices.DeleteFunc(strings.Split(l.String(), "\n"), func(s string) bool { return !strings.Contains(s, "no common major") })
			if !isStatus(err, codes.FailedPrecondition, remote.ReasonGateCheck3) || !closed(c) || sessions.Load() != 0 {
				t.Errorf("no common major: %v, the connection closed: %v, sessions: %d; want gate-check-3, closed, none", err, closed(c), sessions.Load())
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "[0]") || !strings.Contains(lines[0], "[1 2]") {
				t.Errorf("the log of no common major, want one line with both lists:\n%s", l)
			}
		}},
		// The kernel picks the highest major that both lists hold and opens the session
		// of that major (decision 3).
		{"the highest common major", func(t testing.TB) {
			for _, tc := range []struct {
				kernel, plugin []uint32
				want           uint32
				ok             bool
			}{
				{[]uint32{0, 1, 3}, []uint32{3, 1, 7}, 3, true},
				{[]uint32{0, 2}, []uint32{2, 0}, 2, true},
				{[]uint32{0}, []uint32{9, 0, 4}, 0, true},
				{[]uint32{0}, []uint32{2, 1}, 0, false},
				{[]uint32{0}, nil, 0, false},
			} {
				if got, ok := pick(tc.kernel, tc.plugin); got != tc.want || ok != tc.ok {
					t.Errorf("pick(%v, %v) = %d, %v, want %d, %v", tc.kernel, tc.plugin, got, ok, tc.want, tc.ok)
				}
			}
			methods := make(chan string, 2)
			c := over(t, &plugin{
				hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
					h := answer()
					h.Majors = []uint32{9, 0, 4}
					return h, nil
				},
				session: func(s session) error { m, _ := grpc.MethodFromServerStream(s); methods <- m; return nil }}, Timings{})
			c.Handshake(timeout(t, 5*time.Second), row(nil))
			if m := next(t, methods); m != remotev0.Remote_Session_FullMethodName || len(methods) != 0 {
				t.Errorf("the plugin of the majors [9 0 4]: a session of %s, want one session opened, of major 0", m)
			}
		}},
		// The kernel makes no call of a major before the answer to its Hello has
		// returned (decision 2).
		{"no call of a major before the Hello answer", func(t testing.TB) {
			var mu sync.Mutex
			var order []string
			note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
			opened := make(chan struct{}, 1)
			c := over(t, &plugin{
				hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
					time.Sleep(100 * time.Millisecond)
					note("hello")
					return answer(), nil
				},
				session: func(session) error { note("session"); opened <- struct{}{}; return nil }}, Timings{})
			c.Handshake(timeout(t, 5*time.Second), row(nil))
			next(t, opened)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(order, []string{"hello", "session"}) {
				t.Errorf("the calls of the plugin: %v, want the Hello answered, then the session", order)
			}
		}},
		// A Hello over each bound of decision 19 is refused with bound and the connection
		// closed; the log names the peer, the bound and the size and holds nothing of the
		// content.
		{"a Hello over a bound", func(t testing.TB) {
			for _, tc := range []struct {
				bound string
				hello func(h *handshake.Hello)
			}{
				{"4096 bytes", func(h *handshake.Hello) {
					h.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 99, protowire.BytesType), []byte(strings.Repeat("zebra", 1000))))
				}},
				{"16 majors", func(h *handshake.Hello) {
					for m := uint32(7001); m <= 7017; m++ {
						h.Majors = append(h.Majors, m)
					}
				}},
				{"8 diagnostics", func(h *handshake.Hello) {
					for i := range 8 {
						h.Diagnostics[fmt.Sprint("zebra", i)] = "zebra"
					}
				}},
				{"a key of 64 bytes", func(h *handshake.Hello) { h.Diagnostics[strings.Repeat("k", 60)+"zebra"] = "v" }},
				{"a value of 256 bytes", func(h *handshake.Hello) { h.Diagnostics["sdk"] = strings.Repeat("zebra", 52) }},
			} {
				log, l := newLog()
				var sessions atomic.Int32
				c := over(t, &plugin{
					hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
						h := answer()
						tc.hello(h)
						return h, nil
					},
					session: func(session) error { sessions.Add(1); return nil }}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || !closed(c) || sessions.Load() != 0 {
					t.Errorf("a Hello over %s: %v, the connection closed: %v, sessions: %d; want bound, closed, none", tc.bound, err, closed(c), sessions.Load())
				}
				if s := l.String(); !strings.Contains(s, "acme/echo") || !strings.Contains(s, tc.bound) || !strings.Contains(s, "size=") ||
					strings.Contains(s, "zebra") || strings.Contains(s, "7001") {
					t.Errorf("the log of a Hello over %s, want the peer, the bound and the size and nothing of the content:\n%s", tc.bound, s)
				}
			}
		}},
		// A Hello is held to its bound as encoded, the bytes that the kernel receives, and
		// not as the message that they decode to encodes again: a field repeated past 4,096
		// bytes decodes to a few, and is refused with bound (decision 19). A Hello that the
		// kernel cannot decode, as one whose diagnostics hold a string that is not valid
		// UTF-8, breaks the form of a Hello and is refused with protocol, as one of the
		// wrong kind is (decision 10). Either way the connection is closed, no session is
		// opened, and the log names the peer and nothing of the content.
		{"a Hello as the kernel receives it", func(t testing.TB) {
			valid, err := proto.Marshal(&handshake.Hello{Majors: []uint32{0}, Kind: handshake.Kind_PLUGIN, Diagnostics: map[string]string{"sdk": "zebra~"}})
			if err != nil {
				t.Fatal(err)
			}
			repeated := slices.Clone(valid)
			for len(repeated) <= remote.HelloBytes {
				repeated = protowire.AppendVarint(protowire.AppendTag(repeated, 2, protowire.VarintType), uint64(handshake.Kind_PLUGIN))
			}
			for _, tc := range []struct {
				what   string
				hello  []byte
				code   codes.Code
				reason string
				log    string
			}{
				{"its kind repeated past 4096 bytes", repeated, codes.ResourceExhausted, remote.ReasonBound, "4096 bytes"},
				{"a diagnostic that is not valid UTF-8", bytes.Replace(valid, []byte("zebra~"), []byte("zebra\xff"), 1), codes.InvalidArgument, remote.ReasonProtocol, "does not decode"},
			} {
				log, l := newLog()
				var sessions atomic.Int32
				c := over(t, &plugin{server: []grpc.ServerOption{grpc.ForceServerCodec(helloBytes(tc.hello))},
					session: func(s session) error { sessions.Add(1); return script(identify(), nil)(s) }}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				if !isStatus(err, tc.code, tc.reason) || !isStatus(c.Err(), tc.code, tc.reason) || !closed(c) || sessions.Load() != 0 {
					t.Errorf("a Hello with %s: %v, the session %v, the connection closed: %v, sessions: %d; want %v with %s, closed, none", tc.what, err, c.Err(), closed(c), sessions.Load(), tc.code, tc.reason)
				}
				if s := l.String(); !strings.Contains(s, "acme/echo") || !strings.Contains(s, tc.log) || strings.Contains(s, "zebra") {
					t.Errorf("the log of a Hello with %s, want the peer and %q and nothing of the content:\n%s", tc.what, tc.log, s)
				}
			}
		}},
		// The bounds are measured on the Hello as received: a field that the decoder keeps
		// once, as a repeated kind or a repeated key of diagnostics, counts each time it
		// was sent (decision 19, "4,096 bytes as encoded").
		{"a Hello over a bound as received", func(t testing.TB) {
			entry := func(k, v string) []byte {
				e := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), k)
				e = protowire.AppendString(protowire.AppendTag(e, 2, protowire.BytesType), v)
				return protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), e)
			}
			for _, tc := range []struct {
				bound string
				extra func() []byte
			}{
				{"4096 bytes", func() (b []byte) {
					for range 2100 {
						b = protowire.AppendVarint(protowire.AppendTag(b, 2, protowire.VarintType), uint64(handshake.Kind_PLUGIN))
					}
					return b
				}},
				{"8 diagnostics", func() (b []byte) {
					for range 8 {
						b = append(b, entry("sdk", "zebra")...)
					}
					return b
				}},
				{"a value of 256 bytes", func() []byte {
					return append(entry("sdk", strings.Repeat("zebra", 52)), entry("sdk", answer().Diagnostics["sdk"])...)
				}},
			} {
				log, l := newLog()
				var sessions atomic.Int32
				c := over(t, &plugin{
					hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
						h := answer()
						h.ProtoReflect().SetUnknown(tc.extra())
						return h, nil
					},
					session: func(session) error { sessions.Add(1); return nil }}, Timings{})
				err := c.Handshake(timeout(t, 5*time.Second), row(log))
				if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || !closed(c) || sessions.Load() != 0 {
					t.Errorf("a Hello over %s as received: %v, the connection closed: %v, sessions: %d; want bound, closed, none", tc.bound, err, closed(c), sessions.Load())
				}
				if s := l.String(); !strings.Contains(s, tc.bound) || !strings.Contains(s, "size=") || strings.Contains(s, "zebra") {
					t.Errorf("the log of a Hello over %s as received, want the bound and the size and nothing of the content:\n%s", tc.bound, s)
				}
			}
		}},
		// An accepted Hello is logged with its majors and its diagnostics, each value
		// quoted with its control characters escaped (decision 19).
		{"an accepted Hello is logged escaped", func(t testing.TB) {
			log, l := newLog()
			c := over(t, &plugin{hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) {
				h := answer()
				h.Diagnostics["sdkVersion"] = "v1\nforged=1 \x1b[31m"
				return h, nil
			}}, Timings{})
			c.Handshake(timeout(t, 5*time.Second), row(log))
			s := l.String()
			if !strings.Contains(s, "forged=1") || !strings.Contains(s, "[0]") || strings.Contains(s, "\x1b") || strings.Contains(s, "\nforged=1") {
				t.Errorf("the log of an accepted Hello, want its majors and its diagnostics, escaped:\n%q", s)
			}
		}},
		// The handshake is bounded by Timings.Handshake: a plugin that does not answer
		// Hello fails it at the bound, with the connection closed (decision 16).
		{"a Hello that does not come", func(t testing.TB) {
			c := over(t, &plugin{hello: stalls}, Timings{Handshake: 300 * time.Millisecond})
			start := time.Now()
			err := c.Handshake(context.Background(), row(nil))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took < 250*time.Millisecond || took > 2*time.Second || !closed(c) {
				t.Errorf("a Hello that does not come: %v after %v, the connection closed: %v; want the bound of 300ms passed, closed", err, took, closed(c))
			}
		}},
		// At load the bound is the smaller of Timings.Handshake and four fifths of what is
		// left of the load deadline, so the caller can still report before that deadline
		// (decision 16).
		{"at load the bound is four fifths of the load deadline", func(t testing.TB) {
			c := over(t, &plugin{hello: stalls}, Timings{})
			load := timeout(t, time.Second)
			start := time.Now()
			err := c.Handshake(load, row(nil))
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || load.Err() != nil || took < 600*time.Millisecond {
				t.Errorf("a Hello that does not come, with 1s of the load deadline left: %v after %v, the load deadline ended: %v; want the bound passed at 800ms", err, took, load.Err())
			}
		}},
		// Four fifths of what is left of a deadline that lies far ahead, past what a
		// time.Duration holds four times over, are still after it starts: the bound is
		// Timings.Handshake, and the handshake passes.
		{"a load deadline far ahead", func(t testing.TB) {
			for _, ahead := range []time.Duration{100 * 365 * 24 * time.Hour, time.Duration(math.MaxInt64)} {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(ahead))
				err := over(t, &plugin{}, Timings{}).Handshake(ctx, row(nil))
				cancel()
				if err != nil {
					t.Errorf("a handshake with a deadline %v ahead: %v, want it to pass", ahead, err)
				}
			}
		}},
		// The bound runs from the connection, which Over is given: a handshake that
		// starts late has what is left of it (decision 16; reading 8 of the addition of
		// 2026-12-01 under decision 35). The Hello call carries the end of the bound as
		// its deadline, which the case reads and compares with the time of Over, so no
		// wall-clock slack that load can pass holds it.
		{"the bound runs from Over", func(t testing.TB) {
			deadlines := make(chan time.Time, 1)
			c := over(t, &plugin{hello: stalls}, Timings{Handshake: time.Second}, grpc.WithUnaryInterceptor(
				func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
					d, _ := ctx.Deadline()
					deadlines <- d
					return invoke(ctx, method, req, reply, cc, opts...)
				}))
			time.Sleep(600 * time.Millisecond)
			err := c.Handshake(context.Background(), row(nil))
			if d, want := next(t, deadlines), c.start.Add(time.Second); !errors.Is(err, context.DeadlineExceeded) || !d.Equal(want) || time.Now().Before(d) {
				t.Errorf("a handshake 600ms after Over, with a bound of 1s: %v, the Hello call with the deadline %v; want the bound passed at %v, 1s after Over", err, d, want)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}
