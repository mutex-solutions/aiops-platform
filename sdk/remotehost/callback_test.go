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
	t.Run("a refused callback", func(t *testing.T) {
		t.Parallel()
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
	t.Run("a callback with no deadline", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		if err := <-u.echo(context.Background(), []byte("ping")); err == nil || !errors.Is(err, errNoDeadline) {
			t.Errorf("a callback with no deadline: %v, want a refusal", err)
		}
		k.ping()
	})
	t.Run("a callback over 4 MiB", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var e *remote.Error
		if err := <-u.echo(ctx, make([]byte, remote.MessageBytes)); !errors.As(err, &e) || e.Code != codes.ResourceExhausted || e.Reason != remote.ReasonBound {
			t.Errorf("a callback over 4 MiB returns %v, want bound", err)
		}
		k.ping()
	})
	t.Run("a callback after Deactivate", func(t *testing.T) {
		t.Parallel()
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
}

// boundMarks are the cases of TestFramesAtTheBound that fail until the size of a frame is
// measured with the id that it is sent with.
var boundMarks = expectfail.Set{
	"a callback":     "the frame of a callback is measured before its id is set, and sent over the bound",
	"a registration": "the frame of a registration is measured before its id is set, and sent over the bound",
}

// A Register and a Callback whose frame is at the bound of 4 MiB before its id is set
// are over it with the id that they are sent with: each is refused with bound and not
// sent, and the session stays (ADR-041 decision 19, its note of 2026-12-01: sdk/remotehost
// sends no Register and no Callback over the bound).
func TestFramesAtTheBound(t *testing.T) {
	// fill is the length n for which the frame that frame(n) returns, with no id, is at
	// the bound as encoded.
	fill := func(t testing.TB, frame func(n int) *remotev0.PluginFrame) int {
		n := remote.MessageBytes
		for range 4 {
			n += remote.MessageBytes - proto.Size(frame(n))
		}
		if proto.Size(frame(n)) != remote.MessageBytes {
			t.Fatalf("no frame of %d bytes", remote.MessageBytes)
		}
		return n
	}
	bound := func(err error) bool {
		var e *remote.Error
		return errors.As(err, &e) && e.Code == codes.ResourceExhausted && e.Reason == remote.ReasonBound
	}
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		{"a callback", func(t testing.TB) {
			n := fill(t, func(n int) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: actID, Definition: "test@0.1", Method: "Echo",
					Payload: make([]byte, n), TimeoutMs: 3000}}}
			})
			u := &user{}
			k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			k.activateUser(`{"register":[],"listen":[]}`, ok)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := <-u.echo(ctx, make([]byte, n)); !bound(err) {
				t.Errorf("a callback whose frame is 4 MiB before its id returns %v, want bound", err)
			}
			k.ping()
		}},
		{"a registration", func(t testing.TB) {
			n := fill(t, func(n int) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: actID, EffectId: 1, Definition: "test@0.1",
					Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "big", Spec: make([]byte, n)}}}}}
			})
			registered := make(chan error, 1)
			p := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(testKey)},
				Apply: func(c *kernel.Context, _ any) error {
					registered <- testKey.Of(c).s.Register(c, remote.Registration{Definition: "test@0.1", Name: "big", Spec: make([]byte, n)}, func(s string) string { return s })
					return nil
				}})
			k := openSession(t, &host{plugin: p, version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			if regs := k.activateUser(`{}`, ok); len(regs) != 0 {
				t.Errorf("a registration whose frame is 4 MiB before its id sent %d frames", len(regs))
			}
			if err := <-registered; !bound(err) {
				t.Errorf("a registration whose frame is 4 MiB before its id returns %v, want bound", err)
			}
			k.ping()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { boundMarks.Run(t, tc.name, tc.run) })
	}
}
