// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// echo is the full name of a call of a definition's service.
const echo = "/aiops.def.echoers.v0.Echoer/Echo"

// serving is a plugin that serves a definition's service with answer and counts the calls.
func serving(calls *atomic.Int32, answer func(md metadata.MD, in *remotev0.Result, s grpc.ServerStream) error) *plugin {
	return &plugin{call: func(_ string, s grpc.ServerStream) error {
		calls.Add(1)
		in := new(remotev0.Result)
		if err := s.RecvMsg(in); err != nil {
			return err
		}
		md, _ := metadata.FromIncomingContext(s.Context())
		return answer(md, in, s)
	}}
}

// A call of a definition's service on the kernel side: the one call path of every
// generated stub (ADR-063 decision 9; ADR-041 decisions 9, 10 and 16).
func TestCall(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// Each call carries aiops-activation, the activation id, and aiops-effect, the
		// effect_id of the registration it is for, in decimal; the answer comes back.
		{"the metadata of a call", func(t testing.TB) {
			var calls atomic.Int32
			got := make(chan metadata.MD, 1)
			c := over(t, serving(&calls, func(md metadata.MD, in *remotev0.Result, s grpc.ServerStream) error {
				got <- md
				return s.SendMsg(&remotev0.Result{Payload: append([]byte("echo:"), in.Payload...)})
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			out := new(remotev0.Result)
			if err := c.Invoke(timeout(t, 5*time.Second), 42, echo, &remotev0.Result{Payload: []byte("hi")}, out); err != nil || string(out.Payload) != "echo:hi" {
				t.Fatalf("a call: %v, %q", err, out.Payload)
			}
			md := next(t, got)
			if a, e := md.Get(remote.MetadataActivation), md.Get(remote.MetadataEffect); len(a) != 1 || a[0] != kept.String() || len(e) != 1 || e[0] != "42" {
				t.Errorf("the metadata of a call: %v, %v; want %s and 42", a, e, kept)
			}
		}},
		// A call whose context has no deadline is refused with no RPC; with a deadline
		// the same call is made (decision 16).
		{"a call with no deadline", func(t testing.TB) {
			var calls atomic.Int32
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				return s.SendMsg(&remotev0.Result{})
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Invoke(context.Background(), 1, echo, &remotev0.Result{}, new(remotev0.Result)); !errors.Is(err, ErrNoDeadline) || calls.Load() != 0 {
				t.Errorf("a call with no deadline: %v, %d calls made; want ErrNoDeadline and none", err, calls.Load())
			}
			if err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result)); err != nil || calls.Load() != 1 {
				t.Errorf("the call with a deadline: %v, %d calls made; want one", err, calls.Load())
			}
		}},
		// Each row of the table of decision 10 that the plugin sends reads as its Go
		// value: the text of a contribution's error and of a panic as a plain error, the
		// rows with a Go value of their own as it, and the others as a *remote.Error that
		// keeps the code and the reason.
		{"the statuses that a plugin sends", func(t testing.TB) {
			for _, tc := range []struct {
				code   codes.Code
				reason string
				check  func(err error) bool
			}{
				{codes.Unknown, "", func(err error) bool { var e *remote.Error; return !errors.As(err, &e) && err.Error() == "the text %d" }},
				{codes.Internal, "", func(err error) bool { var e *remote.Error; return !errors.As(err, &e) && err.Error() == "the text %d" }},
				{codes.FailedPrecondition, remote.ReasonInactive, func(err error) bool {
					return errors.Is(err, kernel.ErrInactive) && !errors.Is(err, kernel.ErrInactiveEffect)
				}},
				{codes.Canceled, "", func(err error) bool { return errors.Is(err, context.Canceled) }},
				{codes.DeadlineExceeded, "", func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }},
				{codes.Unavailable, "", func(err error) bool { return isStatus(err, codes.Unavailable, "") }},
				{codes.ResourceExhausted, remote.ReasonBound, func(err error) bool { return isStatus(err, codes.ResourceExhausted, remote.ReasonBound) }},
				{codes.ResourceExhausted, "", func(err error) bool { return isStatus(err, codes.ResourceExhausted, "") }},
				{codes.Unimplemented, remote.ReasonUnknown, func(err error) bool { return isStatus(err, codes.Unimplemented, remote.ReasonUnknown) }},
			} {
				var calls atomic.Int32
				c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
					if tc.reason != "" {
						s.SetTrailer(metadata.Pairs(remote.MetadataReason, tc.reason))
					}
					return status.Error(tc.code, "the text %d")
				}), Timings{})
				if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
					t.Fatal(err)
				}
				if err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result)); calls.Load() != 1 || !tc.check(err) {
					t.Errorf("%v %q sent by the plugin reads as %#v (%d calls)", tc.code, tc.reason, err, calls.Load())
				}
			}
		}},
		// A call whose request or reply passes 4 MiB ends with bound, and the session stays:
		// the kernel side refuses its own request over the bound and does not send it, and
		// reads its own transport's refusal of a reply over the bound as bound (decision
		// 19 and its note of 2026-12-01).
		{"a request over the bound", func(t testing.TB) {
			var calls, read atomic.Int32
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				read.Add(1)
				return s.SendMsg(&remotev0.Result{})
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{Payload: make([]byte, remote.MessageBytes)}, new(remotev0.Result))
			if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || read.Load() != 0 || c.Err() != nil {
				t.Errorf("a request over 4 MiB: %#v, %d requests read by the plugin, the session %v; want bound, none read and the session kept", err, read.Load(), c.Err())
			}
		}},
		{"a reply over the bound", func(t testing.TB) {
			var calls atomic.Int32
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				return s.SendMsg(&remotev0.Result{Payload: make([]byte, remote.MessageBytes)})
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result))
			if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || calls.Load() != 1 || c.Err() != nil {
				t.Errorf("a reply over 4 MiB: %#v, %d calls made, the session %v; want bound and the session kept", err, calls.Load(), c.Err())
			}
		}},
		// A call in flight when the session ends, lost, closed or ended by a broken rule, is
		// UNAVAILABLE, the error that a dispatcher's breaker counts, and not CANCELLED,
		// which is the caller's context alone; so is a call made once the session has ended,
		// with no RPC, while the kernel side waits for the plugin to end its side
		// (decision 10).
		{"a call in flight when the session is lost", func(t testing.TB) {
			var calls atomic.Int32
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				<-s.Context().Done()
				return s.Context().Err()
			}), Timings{Ping: 100 * time.Millisecond, Pong: 200 * time.Millisecond})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result))
			if !isStatus(err, codes.Unavailable, "") || errors.Is(err, context.Canceled) || !errors.Is(c.Err(), ErrLost) {
				t.Errorf("a call in flight across a missing Pong: %#v, the session %v; want UNAVAILABLE and the session lost", err, c.Err())
			}
		}},
		{"a call in flight when the session is closed", func(t testing.TB) {
			var calls atomic.Int32
			read := make(chan struct{}, 1)
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				read <- struct{}{}
				<-s.Context().Done()
				return s.Context().Err()
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result)) }()
			next(t, read)
			c.Close()
			if err := next(t, done); !isStatus(err, codes.Unavailable, "") || errors.Is(err, context.Canceled) {
				t.Errorf("a call in flight when the session is closed: %#v, want UNAVAILABLE", err)
			}
		}},
		{"a call once the session has ended", func(t testing.TB) {
			var calls atomic.Int32
			p := serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				return s.SendMsg(&remotev0.Result{})
			})
			breaks := make(chan struct{})
			p.session = script(identify(), func(s session, o *remotev0.Open) error {
				<-breaks
				if err := s.Send(unasked(o)); err != nil {
					return err
				}
				return hold(s)
			})
			c := over(t, p, Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			close(breaks)
			for end := time.Now().Add(2 * time.Second); c.Err() == nil && time.Now().Before(end); time.Sleep(time.Millisecond) {
			}
			if !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) || ended(c, 0) {
				t.Fatalf("the session %v, ended: %v; want it ended with protocol, its connection not yet closed", c.Err(), ended(c, 0))
			}
			if err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result)); !isStatus(err, codes.Unavailable, "") || calls.Load() != 0 {
				t.Errorf("a call once the session has ended: %#v, %d calls made; want UNAVAILABLE and none", err, calls.Load())
			}
		}},
		// After the session has ended a call is UNAVAILABLE, with no RPC (decision 10).
		{"a call after the session", func(t testing.TB) {
			var calls atomic.Int32
			c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
				return s.SendMsg(&remotev0.Result{})
			}), Timings{})
			if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
				t.Fatal(err)
			}
			c.Close()
			if err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result)); !isStatus(err, codes.Unavailable, "") || calls.Load() != 0 {
				t.Errorf("a call after the session: %v, %d calls made; want UNAVAILABLE and none", err, calls.Load())
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

// answered makes one call to a plugin that answers it with a status and a trailer.
func answered(t testing.TB, code codes.Code, text string, trailer ...string) error {
	t.Helper()
	var calls atomic.Int32
	c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
		s.SetTrailer(metadata.Pairs(trailer...))
		return status.Error(code, text)
	}), Timings{})
	if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
		t.Fatal(err)
	}
	return c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, new(remotev0.Result))
}

// An error of a contribution that its definition names crosses with the name, in the trailer
// aiops-error, and the kernel half of the adapter reads it from the error of the call. A name on
// any other status is no name of an error, since only a contribution's own error has one (ADR-041
// decision 10).
func TestAnErrorOfADefinitionHasItsName(t *testing.T) {
	name := func(err error) string {
		n, _ := errors.AsType[interface {
			error
			ErrorName() string
		}](err)
		if n == nil {
			return ""
		}
		return n.ErrorName()
	}
	if err := answered(t, codes.Unknown, "no payload", "aiops-error", "payload"); name(err) != "payload" || err.Error() != "no payload" {
		t.Errorf("a named error reads as %#v with the name %q", err, name(err))
	}
	if err := answered(t, codes.Unknown, "no payload"); err == nil || name(err) != "" {
		t.Errorf("an error with no name reads as %#v with the name %q", err, name(err))
	}
	for _, code := range []codes.Code{codes.Internal, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		if err := answered(t, code, "x", "aiops-error", "payload"); err == nil || name(err) != "" {
			t.Errorf("%v with a name reads as %#v with the name %q", code, err, name(err))
		}
	}
}

// The text of a status is written by third-party code, and is logged and stored: it is cut, and
// holds no NUL and nothing that is not UTF-8, which no text column takes.
func TestTheTextOfAStatusIsBounded(t *testing.T) {
	err := answered(t, codes.Unknown, "a\x00b\xff"+strings.Repeat("\u00e9", 1<<16))
	if err == nil || len(err.Error()) > 4096 || !strings.HasPrefix(err.Error(), "a\ufffdb\ufffd\u00e9") || strings.ToValidUTF8(err.Error(), "") != err.Error() {
		t.Errorf("a text of 128 KiB reads as one of %d bytes: %.20q", len(err.Error()), err)
	}
}

// A reply under 4 MiB may still stand for millions of messages, each two bytes on the wire and
// some hundred in memory. One of more than 65,536 is over a bound, before anything is decoded, and
// the session stays.
func TestAReplyOfTooManyMessages(t *testing.T) {
	for n, ok := range map[int]bool{1 << 16: true, 1<<16 + 1: false} {
		var calls atomic.Int32
		c := over(t, serving(&calls, func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
			return s.SendMsg(&descriptorpb.FileDescriptorSet{File: make([]*descriptorpb.FileDescriptorProto, n)})
		}), Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
			t.Fatal(err)
		}
		out := new(descriptorpb.FileDescriptorSet)
		err := c.Invoke(timeout(t, 5*time.Second), 1, echo, &remotev0.Result{}, out)
		if ok && (err != nil || len(out.File) != n) || !ok && !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || c.Err() != nil {
			t.Errorf("a reply of %d messages: %v with %d of them, the session %v; want it taken: %v", n, err, len(out.File), c.Err(), ok)
		}
	}
}

// A call that is a stream has the metadata of any call, and both sides send in turn. Its end is io.EOF, or the
// error of the plugin with its name; a message has the bounds of a request and of a reply; and the end of the
// session is UNAVAILABLE, that of the caller's context alone CANCELLED (ADR-041 decisions 9, 10 and 19; decision
// 35, the addition of 2026-12-24 on a remote harness).
func TestACallThatIsAStream(t *testing.T) {
	stream := func(t testing.TB, ctx context.Context, answer func(md metadata.MD, in *remotev0.Result, s grpc.ServerStream) error, do func(c *Conn, send, recv func(any) error) error) error {
		t.Helper()
		var calls atomic.Int32
		c := over(t, serving(&calls, answer), Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
			t.Fatal(err)
		}
		return c.Stream(ctx, 42, echo, func(send, recv func(any) error) error { return do(c, send, recv) })
	}
	twice := func(md metadata.MD, in *remotev0.Result, s grpc.ServerStream) error {
		if e := md.Get(remote.MetadataEffect); len(e) != 1 || e[0] != "42" || len(md.Get(remote.MetadataActivation)) != 1 {
			return errors.New("the call names no registration")
		}
		for range 2 {
			if err := s.SendMsg(&remotev0.Result{Payload: append([]byte("echo:"), in.Payload...)}); err != nil {
				return err
			}
			if err := s.RecvMsg(in); err != nil {
				return err
			}
		}
		return nil
	}
	ask := func(send, recv func(any) error, text string) (string, error) {
		out := new(remotev0.Result)
		err := send(&remotev0.Result{Payload: []byte(text)})
		if err == nil {
			err = recv(out)
		}
		return string(out.Payload), err
	}
	if err := stream(t, timeout(t, 5*time.Second), twice, func(_ *Conn, send, recv func(any) error) error {
		for _, text := range []string{"a", "b"} {
			if got, err := ask(send, recv, text); err != nil || got != "echo:"+text {
				t.Errorf("a turn of a stream = %q, %v", got, err)
			}
		}
		_, err := ask(send, recv, "c")
		if !errors.Is(err, io.EOF) {
			t.Errorf("after its end a stream reads %v, want io.EOF", err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	if err := stream(t, context.Background(), twice, nil); !errors.Is(err, ErrNoDeadline) {
		t.Errorf("a stream with no deadline = %v", err)
	}
	one := func(_ *Conn, send, recv func(any) error) error { _, err := ask(send, recv, "a"); return err }
	err := stream(t, timeout(t, 5*time.Second), func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
		s.SetTrailer(metadata.Pairs(remote.MetadataError, "ended"))
		return status.Error(codes.Unknown, "the run has ended")
	}, one)
	if n, ok := errors.AsType[named](err); !ok || n.name != "ended" || err.Error() != "the run has ended" {
		t.Errorf("a named error of a stream reads as %#v", err)
	}
	err = stream(t, timeout(t, 5*time.Second), func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
		return s.SendMsg(&descriptorpb.FileDescriptorSet{File: make([]*descriptorpb.FileDescriptorProto, 1<<16+1)})
	}, func(_ *Conn, send, recv func(any) error) error {
		return errors.Join(send(&remotev0.Result{}), recv(new(descriptorpb.FileDescriptorSet)))
	})
	if e, ok := errors.AsType[*remote.Error](err); !ok || e.Reason != remote.ReasonBound {
		t.Errorf("a reply of too many messages = %v, want bound", err)
	}
	hold := func(_ metadata.MD, _ *remotev0.Result, s grpc.ServerStream) error {
		<-s.Context().Done()
		return s.Context().Err()
	}
	if err := stream(t, timeout(t, 5*time.Second), hold, func(c *Conn, send, recv func(any) error) error {
		if err := send(&remotev0.Result{}); err != nil {
			return err
		}
		c.Close()
		return recv(new(remotev0.Result))
	}); !isStatus(err, codes.Unavailable, "") || errors.Is(err, context.Canceled) {
		t.Errorf("a stream across the end of its session = %#v, want UNAVAILABLE", err)
	}
	ctx, cancel := context.WithCancel(timeout(t, 5*time.Second))
	if err := stream(t, ctx, hold, func(_ *Conn, send, recv func(any) error) error {
		if err := send(&remotev0.Result{}); err != nil {
			return err
		}
		cancel()
		return recv(new(remotev0.Result))
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("a stream whose caller left = %#v, want the end of its context", err)
	}
}
