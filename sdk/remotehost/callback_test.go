package remotehost

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// echo calls the callback Echo of the definition of the tests through the registry that
// u holds, with ctx, and sends its error on the channel it returns.
func (u *user) echo(ctx context.Context, payload []byte) <-chan error {
	u.mu.Lock()
	reg := u.reg
	u.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		out, err := reg.Echo(ctx, payload)
		if err == nil && string(out) != "pong" {
			err = fmt.Errorf("the answer %q, want pong", out)
		}
		done <- err
	}()
	return done
}

// The callback client of sdk/remotehost (ADR-041 decisions 8, 13 and 16; ADR-063
// decision 51 with the owner answers of 2026-11-30 on group 1, answer 13): a callback of
// the plugin is the session message Callback of its activation, with the definition,
// the method, the payload and, as timeout_ms, what is left of the deadline of the
// plugin's call, and the payload of the Result that answers it is the answer; a
// refusing Result is the error it reads as. A callback whose context has no deadline,
// and one over the bound of 4 MiB, are refused with no frame sent, and the session stays
// (decision 19: the SDKs apply the size bounds to what they send). After Deactivate a
// callback is refused inactive.
func TestCallbacks(t *testing.T) {
	mark := expectfail.Set{
		"a callback":                  "sdk/remotehost has no callback client yet (ADR-063 decision 30, group 1)",
		"a refused callback":          "sdk/remotehost has no callback client yet (ADR-063 decision 30, group 1)",
		"a callback with no deadline": "sdk/remotehost has no callback client yet (ADR-063 decision 30, group 1)",
		"a callback over 4 MiB":       "sdk/remotehost has no callback client yet (ADR-063 decision 30, group 1)",
		"a callback after Deactivate": "sdk/remotehost has no callback client yet (ADR-063 decision 30, group 1)",
	}
	activated := func(t testing.TB) (*user, *scripted) {
		u := &user{}
		k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
		k.activateUser(`{"register":[],"listen":[]}`, ok)
		return u, k
	}
	callback := func(k *scripted) *remotev0.PluginFrame {
		k.t.Helper()
		f := k.recv()
		if f.GetCallback() == nil {
			k.t.Fatalf("the frame of a callback: %v", f)
		}
		return f
	}
	t.Run("a callback", func(t *testing.T) {
		t.Parallel()
		mark.Run(t, "a callback", func(t testing.TB) {
			u, k := activated(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := u.echo(ctx, []byte("ping"))
			f := callback(k)
			cb := f.GetCallback()
			if !proto.Equal(cb.GetActivation(), actID) || cb.GetDefinition() != "test@0.1" || cb.GetMethod() != "Echo" ||
				string(cb.GetPayload()) != "ping" || cb.Handle != nil || cb.GetTimeoutMs() > 3000 || cb.GetTimeoutMs() < 2000 {
				t.Errorf("the Callback: %v, want Echo of test@0.1 with what is left of 3 s", cb)
			}
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	})
	t.Run("a refused callback", func(t *testing.T) {
		t.Parallel()
		mark.Run(t, "a refused callback", func(t testing.TB) {
			u, k := activated(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := u.echo(ctx, []byte("ping"))
			f := callback(k)
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{
				Status: &remotev0.Status{Code: uint32(codes.PermissionDenied), Reason: remote.ReasonGateCheck9, Message: "test outside uses"}}}})
			var e *remote.Error
			if err := <-done; !errors.As(err, &e) || e.Code != codes.PermissionDenied || e.Reason != remote.ReasonGateCheck9 {
				t.Errorf("a refused callback returns %v, want gate-check-9", err)
			}
			k.ping()
		})
	})
	t.Run("a callback with no deadline", func(t *testing.T) {
		t.Parallel()
		mark.Run(t, "a callback with no deadline", func(t testing.TB) {
			u, k := activated(t)
			if err := <-u.echo(context.Background(), []byte("ping")); err == nil || !errors.Is(err, errNoDeadline) {
				t.Errorf("a callback with no deadline: %v, want a refusal", err)
			}
			k.ping()
		})
	})
	t.Run("a callback over 4 MiB", func(t *testing.T) {
		t.Parallel()
		mark.Run(t, "a callback over 4 MiB", func(t testing.TB) {
			u, k := activated(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var e *remote.Error
			if err := <-u.echo(ctx, make([]byte, remote.MessageBytes)); !errors.As(err, &e) || e.Code != codes.ResourceExhausted || e.Reason != remote.ReasonBound {
				t.Errorf("a callback over 4 MiB returns %v, want bound", err)
			}
			k.ping()
		})
	})
	t.Run("a callback after Deactivate", func(t *testing.T) {
		t.Parallel()
		mark.Run(t, "a callback after Deactivate", func(t testing.TB) {
			u, k := activated(t)
			k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: actID}}})
			if f := k.recv(); f.GetDeactivated() == nil {
				t.Fatalf("the answer to Deactivate: %v", f)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := <-u.echo(ctx, []byte("ping")); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a callback after Deactivate returns %v, want inactive", err)
			}
			k.ping()
		})
	})
}
