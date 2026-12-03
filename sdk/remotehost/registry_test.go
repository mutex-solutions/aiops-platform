package remotehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// testKey is the key of the definition of the tests in a plugin process, which the
// plugin half of its adapter provides.
var testKey = kernel.NewKey[*testRegistry]("remotehost.test", 0)

// testRegistry is what the adapter of the tests provides for one activation: a
// contribution and a listener, each a function of a string, registered through the
// session, and the callback Echo of the definition.
type testRegistry struct{ s remote.Session }

func (r *testRegistry) Register(c *kernel.Context, name string, fn func(string) string) error {
	return r.s.Register(c, remote.Registration{Definition: "test@0.1", Label: "test:" + name, Name: name}, fn)
}

func (r *testRegistry) Listen(c *kernel.Context, hook, stage string, fn func(string) string) error {
	return r.s.Register(c, remote.Registration{Definition: "test@0.1", Label: "test:" + hook + "/" + stage, Hook: hook, Stage: stage}, fn)
}

func (r *testRegistry) Echo(ctx context.Context, payload []byte) ([]byte, error) {
	return r.s.Callback(ctx, "test@0.1", "Echo", payload, nil)
}

// testAdapter is the adapter of the definition of the tests: it provides testKey and
// serves the unary call Call of the service aiops.test.v0.Test, a string in and out,
// on the registration that the call's metadata names.
type testAdapter struct{}

func (testAdapter) Definition() string { return "test@0.1" }
func (testAdapter) Key() kernel.AnyKey { return testKey }
func (testAdapter) Provide(c *kernel.Context, s remote.Session) error {
	return testKey.Provide(c, &testRegistry{s})
}

func (testAdapter) Serve(r grpc.ServiceRegistrar, target func(context.Context, string) (any, error)) {
	r.RegisterService(&grpc.ServiceDesc{ServiceName: "aiops.test.v0.Test", HandlerType: (*any)(nil), Metadata: "test.proto",
		Methods: []grpc.MethodDesc{{MethodName: "Call", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			in := new(wrapperspb.StringValue)
			if err := dec(in); err != nil {
				return nil, err
			}
			t, err := target(ctx, "test@0.1")
			if err != nil {
				return nil, err
			}
			return wrapperspb.String(t.(func(string) string)(in.GetValue())), nil
		}}}}, struct{}{})
}

// user is a plugin that registers through the definition of the tests what its config
// names: the contributions of "register", the listeners on the hook test/hook at the
// stages of "listen", and the contribution of "child" from a child fiber of its own.
type user struct {
	mu    sync.Mutex
	errs  []error
	reg   *testRegistry
	child *kernel.Fiber
}

func (u *user) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(testKey)},
		Apply: func(c *kernel.Context, cfg any) error {
			m, _ := cfg.(map[string]any)
			reg := testKey.Of(c)
			u.mu.Lock()
			defer u.mu.Unlock()
			u.reg = reg
			for _, n := range m["register"].([]any) {
				name := n.(string)
				u.errs = append(u.errs, reg.Register(c, name, func(s string) string { return name + ":" + s }))
			}
			for _, s := range m["listen"].([]any) {
				stage := s.(string)
				u.errs = append(u.errs, reg.Listen(c, "test/hook", stage, func(s string) string { return stage + ":" + s }))
			}
			if name, ok := m["child"].(string); ok {
				u.child = c.Plugin(kernel.Plugin{ID: "acme/echo/child", Inject: []kernel.Dep{kernel.Need(testKey)},
					Apply: func(c *kernel.Context, _ any) error {
						return testKey.Of(c).Register(c, name, func(s string) string { return name + ":" + s })
					}}, nil)
			}
			return nil
		}})
}

func (u *user) errors() []error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.errs)
}

// frames reads the plugin's frames until one that want accepts, answers each Register
// and Unregister on the way with a Result of the status that answer gives, and returns
// the frame with the Register and Unregister frames it read.
func (k *scripted) frames(answer func(*remotev0.PluginFrame) *remotev0.Status, want func(*remotev0.PluginFrame) bool) (*remotev0.PluginFrame, []*remotev0.PluginFrame) {
	k.t.Helper()
	var seen []*remotev0.PluginFrame
	for {
		f := k.recv()
		if f.GetRegister() == nil && f.GetUnregister() == nil {
			if !want(f) {
				k.t.Fatalf("an unexpected frame: %v", f)
			}
			return f, seen
		}
		seen = append(seen, f)
		k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: answer(f)}}})
	}
}

// ok answers every Register and Unregister with a Result ok.
func ok(*remotev0.PluginFrame) *remotev0.Status { return &remotev0.Status{} }

// isActivated accepts Activated.
func isActivated(f *remotev0.PluginFrame) bool { return f.GetActivated() != nil }

// activateUser opens the session and activates u with config, answering each Register
// with answer, and returns the Register frames that the activation sent.
func (k *scripted) activateUser(config string, answer func(*remotev0.PluginFrame) *remotev0.Status) []*remotev0.PluginFrame {
	k.t.Helper()
	k.open()
	id := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: actID, Config: []byte(config)}}})
	f, regs := k.frames(answer, isActivated)
	if f.GetRe() != id || f.GetActivated().GetStatus().GetCode() != 0 {
		k.t.Fatalf("the answer to Activate: %v", f)
	}
	return regs
}

// call calls Call of the service of the tests as the kernel does, for the registration
// effect of the activation id, and returns the answer, the trailer and the status.
func (k *scripted) call(id *remotev0.ActivationId, effect uint64, in string) (string, metadata.MD, error) {
	k.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	act, _ := idOf(id)
	ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, act.String(), remote.MetadataEffect, fmt.Sprint(effect))
	out := new(wrapperspb.StringValue)
	var md metadata.MD
	err := k.cc.Invoke(ctx, "/aiops.test.v0.Test/Call", wrapperspb.String(in), out, grpc.Trailer(&md))
	return out.GetValue(), md, err
}

// register is the Register that a frame of the plugin carries.
func register(def string, effect uint64, name, hook, stage string) *remotev0.Register {
	r := &remotev0.Register{Activation: actID, EffectId: effect, Definition: def}
	if hook != "" {
		r.Kind = &remotev0.Register_Listener_{Listener: &remotev0.Register_Listener{Hook: hook, Stage: stage}}
	} else {
		r.Kind = &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: name}}
	}
	return r
}

// Registrations through an adapter, and the calls of a definition's service (ADR-041
// decisions 8, 9 and 14; ADR-063 decision 8). A registration through the adapter of a
// definition sends Register with the activation, an effect id from 1 that the plugin
// never repeats in it, the definition and the contribution or the listener; it is served
// from the send, as the kernel may call it before its Result is read, and a refusing
// Result returns the error it reads as and drops it. Disposal sends Unregister. Calls are routed by aiops-activation and aiops-effect, so two
// contributions of one definition and two listeners on one hook at two stages are each
// reached, and a call for an effect that is not registered, that was unregistered, or of
// an activation that is not ACTIVE on the wire is answered inactive (ADR-041 decision 37, the
// case on two contributions and two listeners).
func TestRegistrations(t *testing.T) {
	newHost := func(u *user) *host {
		return &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}}
	}
	inactive := func(err error, md metadata.MD) bool {
		return refusedWith(err, md, codes.FailedPrecondition, remote.ReasonInactive)
	}
	t.Run("a registration crosses", func(t *testing.T) {
		t.Parallel()
		k := openSession(t, newHost(&user{}))
		regs := k.activateUser(`{"register":["a"],"listen":[]}`, ok)
		if len(regs) != 1 || regs[0].GetId() == 0 || !proto.Equal(regs[0].GetRegister(), register("test@0.1", 1, "a", "", "")) {
			t.Errorf("the Register frames: %v", regs)
		}
		if out, _, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
			t.Errorf("a call of the registration: %q, %v", out, err)
		}
	})
	// The kernel may call a registration once it has accepted its Register, before the
	// plugin has read the Result: the proxy hands the contribution to its dispatcher in
	// Peer.Register, before the kernel side sends the Result (decision 9). The call is
	// served, and Inventory lists the registration once its Result is ok.
	t.Run("a call before the Result of its Register", func(t *testing.T) {
		t.Parallel()
		h := newHost(&user{})
		k := openSession(t, h)
		k.open()
		id := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: actID,
			Config: []byte(`{"register":["a"],"listen":[]}`)}}})
		f := k.recv()
		if !proto.Equal(f.GetRegister(), register("test@0.1", 1, "a", "", "")) {
			t.Fatalf("the frame after Activate: %v, want the Register of a", f)
		}
		act, _ := idOf(actID)
		h.mu.Lock()
		a := h.acts[act]
		h.mu.Unlock()
		if names := a.Names("test@0.1"); len(names) != 0 {
			t.Errorf("Inventory before the Result of the Register: %v, want none", names)
		}
		if out, _, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
			t.Errorf("a call before the Result of its Register: %q, %v, want it served", out, err)
		}
		k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		if f := k.recv(); f.GetRe() != id || f.GetActivated().GetStatus().GetCode() != 0 {
			t.Fatalf("the answer to Activate: %v", f)
		}
		if names := a.Names("test@0.1"); !slices.Equal(names, []string{"a"}) {
			t.Errorf("Inventory after the Result ok: %v, want [a]", names)
		}
	})
	t.Run("a refused registration", func(t *testing.T) {
		t.Parallel()
		u := &user{}
		k := openSession(t, newHost(u))
		refuse := func(*remotev0.PluginFrame) *remotev0.Status {
			return &remotev0.Status{Code: uint32(codes.ResourceExhausted), Reason: remote.ReasonBound, Message: "the 257th registration"}
		}
		k.activateUser(`{"register":["a"],"listen":[]}`, refuse)
		var e *remote.Error
		if errs := u.errors(); len(errs) != 1 || !errors.As(errs[0], &e) || e.Code != codes.ResourceExhausted || e.Reason != remote.ReasonBound ||
			e.Message != "the 257th registration" {
			t.Errorf("a refused Register returns %v, want the error of its Result", errs)
		}
		if _, md, err := k.call(actID, 1, "x"); !inactive(err, md) {
			t.Errorf("a call of a refused registration: %v, %v, want inactive", err, md)
		}
		k.ping()
	})
	t.Run("two contributions of one definition", func(t *testing.T) {
		t.Parallel()
		k := openSession(t, newHost(&user{}))
		regs := k.activateUser(`{"register":["a","b"],"listen":[]}`, ok)
		if len(regs) != 2 || !proto.Equal(regs[1].GetRegister(), register("test@0.1", 2, "b", "", "")) {
			t.Errorf("the Register frames: %v", regs)
		}
		for effect, want := range map[uint64]string{1: "a:x", 2: "b:x"} {
			if out, _, err := k.call(actID, effect, "x"); err != nil || out != want {
				t.Errorf("a call for effect %d: %q, %v, want %q", effect, out, err, want)
			}
		}
		if _, md, err := k.call(actID, 3, "x"); !inactive(err, md) {
			t.Errorf("a call for an effect that is not registered: %v, %v, want inactive", err, md)
		}
	})
	t.Run("two listeners on one hook at two stages", func(t *testing.T) {
		t.Parallel()
		k := openSession(t, newHost(&user{}))
		regs := k.activateUser(`{"register":[],"listen":["pre","post"]}`, ok)
		if len(regs) != 2 || !proto.Equal(regs[0].GetRegister(), register("test@0.1", 1, "", "test/hook", "pre")) ||
			!proto.Equal(regs[1].GetRegister(), register("test@0.1", 2, "", "test/hook", "post")) {
			t.Errorf("the Register frames: %v", regs)
		}
		for effect, want := range map[uint64]string{1: "pre:x", 2: "post:x"} {
			if out, _, err := k.call(actID, effect, "x"); err != nil || out != want {
				t.Errorf("a call for effect %d: %q, %v, want %q", effect, out, err, want)
			}
		}
	})
	t.Run("disposal sends Unregister", func(t *testing.T) {
		t.Parallel()
		u := &user{}
		k := openSession(t, newHost(u))
		regs := k.activateUser(`{"register":["a"],"listen":[],"child":"c"}`, ok)
		if len(regs) < 2 { // the child may register after Activated
			f := k.recv()
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
			regs = append(regs, f)
		}
		if len(regs) != 2 || !proto.Equal(regs[1].GetRegister(), register("test@0.1", 2, "c", "", "")) {
			t.Fatalf("the Register frames: %v", regs)
		}
		eventually(t, "the child's activation", func() bool { u.mu.Lock(); defer u.mu.Unlock(); return u.child != nil })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := u.child.Dispose(ctx); err != nil {
			t.Fatal(err)
		}
		f := k.recv()
		if !proto.Equal(f.GetUnregister(), &remotev0.Unregister{Activation: actID, EffectId: 2}) {
			t.Fatalf("the frame after the disposal of the registration: %v, want Unregister", f)
		}
		k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		if _, md, err := k.call(actID, 2, "x"); !inactive(err, md) {
			t.Errorf("a call for an effect that was unregistered: %v, %v, want inactive", err, md)
		}
		if out, _, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
			t.Errorf("a call of the registration that stays: %q, %v", out, err)
		}
		k.ping()
	})
	t.Run("a call of no activation ACTIVE on the wire", func(t *testing.T) {
		t.Parallel()
		k := openSession(t, newHost(&user{}))
		k.activateUser(`{"register":["a"],"listen":[]}`, ok)
		other := &remotev0.ActivationId{Replica: actID.GetReplica(), Epoch: 2}
		if _, md, err := k.call(other, 1, "x"); !inactive(err, md) {
			t.Errorf("a call of another activation: %v, %v, want inactive", err, md)
		}
		id := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: actID}}})
		if f, regs := k.frames(ok, func(f *remotev0.PluginFrame) bool { return f.GetDeactivated() != nil }); f.GetRe() != id || len(regs) != 0 {
			t.Errorf("the answer to Deactivate: %v, after %v, want Deactivated and no Unregister", f, regs)
		}
		if _, md, err := k.call(actID, 1, "x"); !inactive(err, md) {
			t.Errorf("a call after Deactivate: %v, %v, want inactive", err, md)
		}
	})
}

// The effect ids of an activation reach the wire in order (ADR-041 decision 8, its note
// of 2026-12-01, and the addition of that date under decision 35): registrations that
// tracked work makes at the same time each send a Register whose effect_id is greater
// than that of every Register before it on the wire. The plugin holds the activation
// while its workers start, so that their registrations queue behind it and take their
// turns one after another once it lets go, which is when a Register that has taken its
// id can be overtaken before it is sent.
func TestRegistrationsInTheOrderOfTheirIDs(t *testing.T) {
	const workers, rounds = 16, 16
	h := &host{version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}}
	h.plugin = kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(testKey)},
		Apply: func(c *kernel.Context, _ any) error {
			reg := testKey.Of(c)
			a := reg.s.(*activation)
			for r := range rounds {
				var started sync.WaitGroup
				a.mu.Lock()
				for w := range workers {
					started.Add(1)
					name := fmt.Sprintf("r%dw%d", r, w)
					c.Go(name, func(context.Context) error {
						started.Done()
						return reg.Register(c, name, func(s string) string { return s })
					})
				}
				started.Wait()
				time.Sleep(5 * time.Millisecond)
				// Let go and take the activation once more at once, so that the workers,
				// which have waited for more than a millisecond, are then handed it in
				// turn.
				a.mu.Unlock()
				a.mu.Lock()
				time.Sleep(2 * time.Millisecond)
				a.mu.Unlock()
			}
			return nil
		}})
	k := openSession(t, h)
	k.open()
	id := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: actID, Config: []byte(`{}`)}}})
	var effects []uint64
	for activated := false; !activated || len(effects) < workers*rounds; {
		switch f := k.recv(); {
		case f.GetRegister() != nil:
			effects = append(effects, f.GetRegister().GetEffectId())
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		case f.GetActivated() != nil && f.GetRe() == id && f.GetActivated().GetStatus().GetCode() == 0:
			activated = true
		default:
			t.Fatalf("an unexpected frame: %v", f)
		}
	}
	for i := 1; i < len(effects); i++ {
		if effects[i] <= effects[i-1] {
			t.Fatalf("the effect ids in the order of the wire: %v, want each greater than the one before it", effects)
		}
	}
}

// A name that the code of a plugin gives a Register, its definition, name, hook or
// stage, or a Callback, its definition or method, is a string field of the frame, which
// holds valid UTF-8 alone. One that is not valid UTF-8 is refused locally with an error
// that names the field: no effect id is taken, nothing is sent, and the session stays
// (ADR-041 decision 10, its second note of 2026-12-02).
func TestNamesNotValidUTF8(t *testing.T) {
	registration := func(r remote.Registration) func(*kernel.Context, remote.Session) error {
		return func(c *kernel.Context, s remote.Session) error {
			return s.Register(c, r, func(s string) string { return s })
		}
	}
	callback := func(definition, method string) func(*kernel.Context, remote.Session) error {
		return func(_ *kernel.Context, s remote.Session) error {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, err := s.Callback(ctx, definition, method, nil, nil)
			return err
		}
	}
	for _, tc := range []struct {
		name, field string
		send        func(*kernel.Context, remote.Session) error
	}{
		{"the definition of a Register", "aiops.remote.v0.Register.definition", registration(remote.Registration{Definition: "test@0.1\xff", Name: "a"})},
		{"the name of a Register", "aiops.remote.v0.Register.Contribution.name", registration(remote.Registration{Definition: "test@0.1", Name: "a\xff"})},
		{"the hook of a Register", "aiops.remote.v0.Register.Listener.hook", registration(remote.Registration{Definition: "test@0.1", Hook: "test/hook\xff", Stage: "s"})},
		{"the stage of a Register", "aiops.remote.v0.Register.Listener.stage", registration(remote.Registration{Definition: "test@0.1", Hook: "test/hook", Stage: "s\xff"})},
		{"the definition of a Callback", "aiops.remote.v0.Callback.definition", callback("test@0.1\xff", "Echo")},
		{"the method of a Callback", "aiops.remote.v0.Callback.method", callback("test@0.1", "Echo\xff")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refused := make(chan error, 1)
			p := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(testKey)},
				Apply: func(c *kernel.Context, _ any) error {
					s := testKey.Of(c).s
					refused <- tc.send(c, s)
					return s.Register(c, remote.Registration{Definition: "test@0.1", Name: "after"}, func(s string) string { return s })
				}})
			k := openSession(t, &host{plugin: p, version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			if regs := k.activateUser(`{}`, ok); len(regs) != 1 || !proto.Equal(regs[0].GetRegister(), register("test@0.1", 1, "after", "", "")) {
				t.Errorf("the frames before Activated: %v, want the Register of after alone, with effect id 1", regs)
			}
			if err := <-refused; err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("%s that is not valid UTF-8: %v, want an error that names %s", tc.name, err, tc.field)
			}
			k.ping()
		})
	}
}

// Each call of a definition's service names one registration: one value of
// aiops-activation and one of aiops-effect (ADR-041 decision 9). A call whose metadata
// holds two values of either is refused with protocol, and the activation and the session
// stay.
func TestCallMetadataNamesOneRegistration(t *testing.T) {
	act, _ := idOf(actID)
	for _, tc := range []struct {
		name string
		md   []string
	}{
		{"two values of aiops-effect", []string{remote.MetadataActivation, act.String(), remote.MetadataEffect, "1", remote.MetadataEffect, "2"}},
		{"two values of aiops-activation", []string{remote.MetadataActivation, act.String(), remote.MetadataActivation, act.String(), remote.MetadataEffect, "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := openSession(t, &host{plugin: (&user{}).plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			k.activateUser(`{"register":["a","b"],"listen":[]}`, ok)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var md metadata.MD
			err := k.cc.Invoke(metadata.AppendToOutgoingContext(ctx, tc.md...), "/aiops.test.v0.Test/Call", wrapperspb.String("x"), new(wrapperspb.StringValue), grpc.Trailer(&md))
			if !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
				t.Errorf("a call with %s: %v, %v, want protocol", tc.name, err, md)
			}
			if out, _, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
				t.Errorf("a call after it: %q, %v, want the registration served", out, err)
			}
			k.ping()
		})
	}
}

// unknownMarks are the cases of TestUnknownCall that fail until the host answers a call
// that it does not serve with the reason unknown.
var unknownMarks = expectfail.Set{
	"a method that the service does not have": "grpc-go answers a call of a method that the service does not have with UNIMPLEMENTED and no trailer aiops-reason",
	"a service that is not registered":        "grpc-go answers a call of a service that is not registered with UNIMPLEMENTED and no trailer aiops-reason",
}

// A call that the plugin does not serve, of a method that the service of a definition
// does not have or of a service that is not registered, is answered UNIMPLEMENTED with
// the reason unknown in the trailer aiops-reason, the row of decision 10 for a call that
// the receiver does not know, and the activation and the session stay (ADR-041 decision
// 8; ADR-063 decisions 5 and 28).
func TestUnknownCall(t *testing.T) {
	act, _ := idOf(actID)
	for _, tc := range []struct{ name, method string }{
		{"a method that the service does not have", "/aiops.test.v0.Test/Later"},
		{"a service that is not registered", "/aiops.def.other.v0.Other/Call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unknownMarks.Run(t, tc.name, func(t testing.TB) {
				k := openSession(t, &host{plugin: (&user{}).plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
				k.activateUser(`{"register":["a"],"listen":[]}`, ok)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, act.String(), remote.MetadataEffect, "1")
				var md metadata.MD
				err := k.cc.Invoke(ctx, tc.method, wrapperspb.String("x"), new(wrapperspb.StringValue), grpc.Trailer(&md))
				if !refusedWith(err, md, codes.Unimplemented, remote.ReasonUnknown) {
					t.Errorf("a call of %s: %v, %v, want UNIMPLEMENTED with the reason unknown", tc.method, err, md)
				}
				if out, _, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
					t.Errorf("a call after it: %q, %v, want the registration served", out, err)
				}
				k.ping()
			})
		})
	}
}
