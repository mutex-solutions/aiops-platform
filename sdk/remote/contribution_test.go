package remote_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// registrar keeps the service that an adapter registers.
type registrar struct {
	desc *grpc.ServiceDesc
	impl any
}

func (r *registrar) RegisterService(desc *grpc.ServiceDesc, impl any) { r.desc, r.impl = desc, impl }

// contribution is an echoer and a stamper that returns the error that it gives for the
// context of the call.
type contribution func(ctx context.Context) error

func (c contribution) Echo(ctx context.Context, _ string) (string, error)  { return "", c(ctx) }
func (c contribution) Stamp(ctx context.Context, _ string) (string, error) { return "", c(ctx) }

// crossed is the status that the error of a handler crosses as, as sdk/remotehost sends
// it: a status of the transport as it is, and any other error as remote.StatusOf has it.
func crossed(err error) remote.Status {
	if s, ok := status.FromError(err); ok {
		return remote.Status{Code: s.Code(), Message: s.Message()}
	}
	return remote.StatusOf(err)
}

// The handler of a definition's service that the adapter generator writes, for echoers
// and stampers (ADR-041 decision 10; ADR-063 decision 30, note of 2026-12-01). The
// refusal of target, the host's own, is returned as it is. Every error of the
// contribution crosses as UNKNOWN with its text, a status that it read from a call of
// its own, a *remote.Error, kernel.ErrInactive and kernel.ErrInactiveEffect included, so
// that none crosses as a refusal of the proxy or of the host. Only the rows of the
// caller's context keep their code: an error that is the error of the call's context,
// which has ended, crosses as CANCELLED or DEADLINE_EXCEEDED with its text.
func TestContributionErrors(t *testing.T) {
	own := []error{
		kernel.ErrInactiveEffect,
		kernel.ErrInactive,
		fmt.Errorf("a callback: %w", kernel.ErrInactive),
		context.Canceled,
		context.DeadlineExceeded,
		remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9, Message: "outside the contribution set"}.Err(),
		remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonGateCheck3, Message: "echoers@0.9 is not served"}.Err(),
		remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: "over a bound"}.Err(),
		remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "no such method"}.Err(),
		remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "out of order"}.Err(),
		remote.Status{Code: codes.Unauthenticated, Reason: remote.ReasonRevoked, Message: "no pin"}.Err(),
		remote.Status{Code: codes.Unavailable, Message: "down"}.Err(),
		&remote.Error{Status: remote.Status{Code: codes.Internal, Message: "outside its contract"}},
		status.Error(codes.PermissionDenied, "a call of its own was refused"),
		errors.New("the contribution failed: %d"),
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	ended := []struct {
		ctx  context.Context
		err  func(ctx context.Context) error
		want remote.Status
	}{
		{cancelled, context.Context.Err, remote.Status{Code: codes.Canceled, Message: "context canceled"}},
		{cancelled, func(ctx context.Context) error { return fmt.Errorf("gave up: %w", ctx.Err()) }, remote.Status{Code: codes.Canceled, Message: "gave up: context canceled"}},
		{expired, context.Context.Err, remote.Status{Code: codes.DeadlineExceeded, Message: "context deadline exceeded"}},
		{cancelled, func(context.Context) error { return context.DeadlineExceeded }, remote.Status{Code: codes.Unknown, Message: "context deadline exceeded"}},
		{cancelled, func(context.Context) error { return kernel.ErrInactive }, remote.Status{Code: codes.Unknown, Message: kernel.ErrInactive.Error()}},
	}
	for _, a := range []remote.Adapter{remoteechoers.Adapter, remotestampers.Adapter} {
		call := func(ctx context.Context, target func(context.Context, string) (any, error)) error {
			var r registrar
			a.Serve(&r, target)
			_, err := r.desc.Methods[0].Handler(r.impl, ctx, func(any) error { return nil }, nil)
			return err
		}
		of := func(c contribution) func(context.Context, string) (any, error) {
			return func(_ context.Context, definition string) (any, error) {
				if definition != a.Definition() {
					return nil, fmt.Errorf("the target of %s, asked for %s", a.Definition(), definition)
				}
				return c, nil
			}
		}
		refused := status.Error(codes.FailedPrecondition, "no registration 7 of the activation ACTIVE on the wire")
		if err := call(context.Background(), func(context.Context, string) (any, error) { return nil, refused }); err != refused {
			t.Errorf("%s: the refusal of target is returned as %#v, want it as it is", a.Definition(), err)
		}
		if err := call(context.Background(), of(func(context.Context) error { return nil })); err != nil {
			t.Errorf("%s: a contribution that answers: %v", a.Definition(), err)
		}
		for _, e := range own {
			err := call(context.Background(), of(func(context.Context) error { return e }))
			if got, want := crossed(err), (remote.Status{Code: codes.Unknown, Message: e.Error()}); got != want {
				t.Errorf("%s: %q (%T) returned by the contribution crosses as %+v, want %+v", a.Definition(), e, e, got, want)
			}
		}
		for _, tc := range ended {
			if got := crossed(call(tc.ctx, of(tc.err))); got != tc.want {
				t.Errorf("%s: %v returned on a call whose context ended (%v) crosses as %+v, want %+v", a.Definition(), tc.err(tc.ctx), tc.ctx.Err(), got, tc.want)
			}
		}
	}
}

// invoker is the call path of the kernel side for a kernel half, which counts its calls.
type invoker struct{ calls int }

func (i *invoker) Invoke(context.Context, uint64, string, any, any) error { i.calls++; return nil }

// answer is an echoer and a stamper whose result is the string.
type answer string

func (a answer) Echo(context.Context, string) (string, error)  { return string(a), nil }
func (a answer) Stamp(context.Context, string) (string, error) { return string(a), nil }

// A string of a contribution, a field of type string of a definition's messages, holds
// valid UTF-8, which the encoder of the transport refuses with INTERNAL, so the code that
// the adapter generator writes checks each such field before it sends (ADR-041 decision
// 10, its note of 2026-12-02): the kernel half returns an error that names the field and
// makes no call, and the handler answers a result that is not valid UTF-8 as the
// contribution's own error, UNKNOWN with a text that names the field. A string that is
// valid UTF-8 passes, whatever its letters.
func TestContributionStrings(t *testing.T) {
	marks := expectfail.Set{
		"the kernel half": "the kernel half calls with a parameter that is not valid UTF-8",
		"the handler":     "the handler answers with a result that is not valid UTF-8",
	}
	const good, bad = "café", "caf\xe9"
	halves := []struct {
		a             remote.Adapter
		call          func(i remote.Invoker, s string) error
		param, result string // the full names of the field of the parameter and of the result
	}{
		{remoteechoers.Adapter, func(i remote.Invoker, s string) error {
			_, err := remoteechoers.NewEchoer(i, 7).Echo(context.Background(), s)
			return err
		}, "aiops.def.echoers.v0.EchoRequest.msg", "aiops.def.echoers.v0.EchoReply.result"},
		{remotestampers.Adapter, func(i remote.Invoker, s string) error {
			_, err := remotestampers.NewStamper(i, 7).Stamp(context.Background(), s)
			return err
		}, "aiops.def.stampers.v0.StampRequest.body", "aiops.def.stampers.v0.StampReply.result"},
	}
	marks.Run(t, "the kernel half", func(t testing.TB) {
		for _, h := range halves {
			var i invoker
			if err := h.call(&i, good); err != nil || i.calls != 1 {
				t.Errorf("%s: a parameter %q: %v and %d calls, want one call", h.a.Definition(), good, err, i.calls)
			}
			i.calls = 0
			if err := h.call(&i, bad); err == nil || !strings.Contains(err.Error(), h.param) || i.calls != 0 {
				t.Errorf("%s: a parameter that is not valid UTF-8: %v and %d calls, want an error that names %s and no call", h.a.Definition(), err, i.calls, h.param)
			}
		}
	})
	marks.Run(t, "the handler", func(t testing.TB) {
		for _, h := range halves {
			call := func(result string) error {
				var r registrar
				h.a.Serve(&r, func(context.Context, string) (any, error) { return answer(result), nil })
				_, err := r.desc.Methods[0].Handler(r.impl, context.Background(), func(any) error { return nil }, nil)
				return err
			}
			if err := call(good); err != nil {
				t.Errorf("%s: a result %q: %v", h.a.Definition(), good, err)
			}
			if s := crossed(call(bad)); s.Code != codes.Unknown || s.Reason != "" || !strings.Contains(s.Message, h.result) {
				t.Errorf("%s: a result that is not valid UTF-8 crosses as %+v, want UNKNOWN with a text that names %s", h.a.Definition(), s, h.result)
			}
		}
	})
}
