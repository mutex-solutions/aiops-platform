package kernelside

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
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

// callMarks are the cases of TestCall that fail until the call path is written.
var callMarks = expectfail.Set{
	"the metadata of a call":           "the call path of the kernel side is not written",
	"a call with no deadline":          "the call path of the kernel side is not written",
	"the statuses that a plugin sends": "the call path of the kernel side is not written",
	"a call after the session":         "the call path of the kernel side is not written",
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
		t.Run(tc.name, func(t *testing.T) { callMarks.Run(t, tc.name, tc.run) })
	}
}
