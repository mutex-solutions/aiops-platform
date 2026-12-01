package remote_test

import (
	"context"
	"errors"
	"fmt"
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
	expectfail.Run(t, "the generated handler returns the error of a contribution as it is, so it crosses with the code of its row (ADR-041 decision 10)", func(t testing.TB) {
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
	})
}
