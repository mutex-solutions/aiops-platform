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
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// rows are the rows of the table of ADR-041 decision 10, each as the error that its
// sender returns, the code and the reason that cross, and the Go value that the
// receiver reads, where the row has one.
var rows = []struct {
	name   string
	err    error
	code   codes.Code
	reason string
	is     error
}{
	{"inactive-effect", kernel.ErrInactiveEffect, codes.FailedPrecondition, remote.ReasonInactiveEffect, kernel.ErrInactiveEffect},
	{"inactive", kernel.ErrInactive, codes.FailedPrecondition, remote.ReasonInactive, kernel.ErrInactive},
	{"cancelled", context.Canceled, codes.Canceled, "", context.Canceled},
	{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded, "", context.DeadlineExceeded},
	{"gate-check-9", remote.Status{Code: codes.PermissionDenied, Reason: remote.ReasonGateCheck9, Message: "outside the contribution set"}.Err(), codes.PermissionDenied, remote.ReasonGateCheck9, nil},
	{"gate-check-3", remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonGateCheck3, Message: "echoers@0.9 is not served"}.Err(), codes.FailedPrecondition, remote.ReasonGateCheck3, nil},
	{"bound", remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: "over a bound"}.Err(), codes.ResourceExhausted, remote.ReasonBound, nil},
	{"unknown", remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "no such method"}.Err(), codes.Unimplemented, remote.ReasonUnknown, nil},
	{"protocol", remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "out of order"}.Err(), codes.InvalidArgument, remote.ReasonProtocol, nil},
	{"revoked", remote.Status{Code: codes.Unauthenticated, Reason: remote.ReasonRevoked, Message: "no pin"}.Err(), codes.Unauthenticated, remote.ReasonRevoked, nil},
	{"unavailable", remote.Status{Code: codes.Unavailable, Message: "down"}.Err(), codes.Unavailable, "", nil},
	{"own error", errors.New("the contribution failed: %d"), codes.Unknown, "", nil},
	{"internal", &remote.Error{Status: remote.Status{Code: codes.Internal, Message: "outside its contract"}}, codes.Internal, "", nil},
}

// reply is what a contribution of the tests answers for in: the error of the row that in
// names, a panic for "panic", and otherwise a reply that names the contribution.
func reply(name, in string) (string, error) {
	if in == "panic" {
		panic("the contribution panics")
	}
	for _, r := range rows {
		if r.name == in {
			return "", r.err
		}
	}
	return name + ": " + in, nil
}

type echo string

func (e echo) Echo(_ context.Context, msg string) (string, error) { return reply(string(e), msg) }

type stamp string

func (s stamp) Stamp(_ context.Context, body string) (string, error) { return reply(string(s), body) }

// contributor is a plugin that registers, through the registries of echoers and
// stampers, the echoers and stampers that its config names, and one echoer more from a
// child fiber when "child" names it. It keeps what the registries answer.
type contributor struct {
	mu     sync.Mutex
	errs   []error
	echo   echoers.Registry
	stamp  stampers.Registry
	child  *kernel.Fiber
	denied [2]error // what Echo and Stamp of the registries answer
}

func (u *contributor) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(echoers.Key), kernel.Need(stampers.Key)},
		Apply: func(c *kernel.Context, cfg any) error {
			m, _ := cfg.(map[string]any)
			e, s := echoers.Key.Of(c), stampers.Key.Of(c)
			u.mu.Lock()
			defer u.mu.Unlock()
			u.echo, u.stamp = e, s
			for _, n := range m["echoers"].([]any) {
				u.errs = append(u.errs, e.Register(c, n.(string), echo(n.(string))))
			}
			for _, n := range m["stampers"].([]any) {
				u.errs = append(u.errs, s.Register(c, n.(string), stamp(n.(string))))
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, u.denied[0] = e.Echo(ctx, "a", "x")
			_, u.denied[1] = s.Stamp(ctx, "s", "x")
			if name, ok := m["child"].(string); ok {
				u.child = c.Plugin(kernel.Plugin{ID: "acme/echo/child", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
					Apply: func(c *kernel.Context, _ any) error { return echoers.Key.Of(c).Register(c, name, echo(name)) }}, nil)
			}
			return nil
		}})
}

func (u *contributor) state() (errs []error, echo echoers.Registry, stamp stampers.Registry, denied [2]error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.errs), u.echo, u.stamp, u.denied
}

// invoke calls method, a call of the service of a definition, as the kernel does for the
// registration effect, and returns the reply, the trailer and the status.
func (k *scripted) invoke(method string, effect uint64, in, out proto.Message) (metadata.MD, error) {
	k.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	act, _ := idOf(actID)
	ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, act.String(), remote.MetadataEffect, fmt.Sprint(effect))
	var md metadata.MD
	err := k.cc.Invoke(ctx, method, in, out, grpc.Trailer(&md))
	return md, err
}

// echoVia and stampVia call Echo and Stamp of the effect through the scripted kernel.
func (k *scripted) echoVia(effect uint64, msg string) (string, metadata.MD, error) {
	out := new(remoteechoers.EchoReply)
	md, err := k.invoke(remoteechoers.Echoer_Echo_FullMethodName, effect, &remoteechoers.EchoRequest{Msg: msg}, out)
	return out.GetResult(), md, err
}

func (k *scripted) stampVia(effect uint64, body string) (string, metadata.MD, error) {
	out := new(remotestampers.StampReply)
	md, err := k.invoke(remotestampers.Stamper_Stamp_FullMethodName, effect, &remotestampers.StampRequest{Body: body}, out)
	return out.GetResult(), md, err
}

// The generated adapters of echoers and stampers in a plugin process, against a
// scripted kernel (ADR-063 decisions 8, 13 and 44; ADR-041 decisions 8 to 10, and the
// addition of 2026-11-30 under decision 35, answer 11). Each provides the registry of
// its definition: a Register crosses as a Register of the session, with the
// definition at its contrib minor and the name, and a refusing Result returns the
// error it reads as; Echo and Stamp of the registries make no call and return
// remote.ErrNotOffered; and Inventory lists the names that the activation holds, without
// one whose registration was disposed. A call of the service of a definition reaches the
// registration of that definition that it names and answers as the contribution does
// in process. Each row of the table of decision 10 crosses through sdk/remotehost both
// ways: returned by a contribution on a call whose context is live, as UNKNOWN with its
// text, the contribution's own error, so that none crosses as a refusal of the proxy or
// of the host (ADR-063 decision 30, note of 2026-12-01), and a panic as INTERNAL with the
// panic in the log, and the session stays; and answered by the kernel to a Register,
// read by the plugin as the Go value of its row.
func TestGeneratedAdapters(t *testing.T) {
	newHost := func(u *contributor) *host {
		return &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{remoteechoers.Adapter, remotestampers.Adapter}}
	}
	const config = `{"echoers":["a","b"],"stampers":["s"]}`
	t.Run("registrations and calls", func(t *testing.T) {
		t.Parallel()
		u := &contributor{}
		k := openSession(t, newHost(u))
		regs := k.activateUser(config, ok)
		want := []*remotev0.Register{register("echoers@0.2", 1, "a", "", ""), register("echoers@0.2", 2, "b", "", ""), register("stampers@0.2", 3, "s", "", "")}
		if len(regs) != len(want) {
			t.Fatalf("the Register frames: %v", regs)
		}
		for i, r := range regs {
			if !proto.Equal(r.GetRegister(), want[i]) {
				t.Errorf("Register %d: %v, want %v", i, r.GetRegister(), want[i])
			}
		}
		for effect, name := range map[uint64]string{1: "a", 2: "b"} {
			in, _ := echo(name).Echo(context.Background(), "x")
			if out, _, err := k.echoVia(effect, "x"); err != nil || out != in {
				t.Errorf("Echo of effect %d: %q, %v; in process %q", effect, out, err, in)
			}
		}
		in, _ := stamp("s").Stamp(context.Background(), "x")
		if out, _, err := k.stampVia(3, "x"); err != nil || out != in {
			t.Errorf("Stamp of effect 3: %q, %v; in process %q", out, err, in)
		}
		// A call names a registration of the service's own definition.
		if _, md, err := k.echoVia(3, "x"); !refusedWith(err, md, codes.FailedPrecondition, remote.ReasonInactive) {
			t.Errorf("Echo of the effect of a stamper: %v, %v; want inactive", err, md)
		}
		errs, e, s, denied := u.state()
		if slices.ContainsFunc(errs, func(err error) bool { return err != nil }) {
			t.Errorf("the registrations: %v", errs)
		}
		if !errors.Is(denied[0], remote.ErrNotOffered) || !errors.Is(denied[1], remote.ErrNotOffered) || denied[0].Error() != "not offered to a remote plugin" {
			t.Errorf("Echo and Stamp of the registries: %v, %v; want %v", denied[0], denied[1], remote.ErrNotOffered)
		}
		if got := e.Inventory(); !slices.Equal(got, []string{"a", "b"}) || !slices.Equal(s.Inventory(), []string{"s"}) {
			t.Errorf("the inventories: %v and %v, want [a b] and [s]", got, s.Inventory())
		}
	})
	t.Run("a refused registration and a disposed one", func(t *testing.T) {
		t.Parallel()
		u := &contributor{}
		k := openSession(t, newHost(u))
		gate9 := func(f *remotev0.PluginFrame) *remotev0.Status {
			if f.GetRegister().GetContribution().GetName() == "b" {
				return &remotev0.Status{Code: uint32(codes.PermissionDenied), Reason: remote.ReasonGateCheck9, Message: "b is outside the contribution set"}
			}
			return &remotev0.Status{}
		}
		regs := k.activateUser(`{"echoers":["a","b"],"stampers":[],"child":"c"}`, gate9)
		var e *remote.Error
		if errs, _, _, _ := u.state(); len(errs) != 2 || errs[0] != nil || !errors.As(errs[1], &e) || e.Code != codes.PermissionDenied ||
			e.Reason != remote.ReasonGateCheck9 || e.Message != "b is outside the contribution set" {
			t.Errorf("the registrations: %v; want the second refused with gate-check-9", errs)
		}
		if len(regs) < 3 { // the child may register after Activated
			f := k.recv()
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		}
		_, reg, _, _ := u.state()
		eventually(t, "the child's registration", func() bool { return slices.Equal(reg.Inventory(), []string{"a", "c"}) })
		u.mu.Lock()
		child := u.child
		u.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := child.Dispose(ctx); err != nil {
			t.Fatal(err)
		}
		if f := k.recv(); f.GetUnregister() == nil {
			t.Fatalf("the frame after the disposal: %v, want Unregister", f)
		}
		if got := reg.Inventory(); !slices.Equal(got, []string{"a"}) {
			t.Errorf("the inventory after the disposal: %v, want [a]", got)
		}
	})
	t.Run("the statuses that the kernel answers a registration with", func(t *testing.T) {
		t.Parallel()
		u := &contributor{}
		k := openSession(t, newHost(u))
		var names []string
		for _, r := range rows {
			names = append(names, `"`+r.name+`"`)
		}
		k.activateUser(`{"echoers":[`+strings.Join(names, ",")+`],"stampers":[]}`, func(f *remotev0.PluginFrame) *remotev0.Status {
			for _, r := range rows {
				if r.name == f.GetRegister().GetContribution().GetName() {
					return wireStatus(remote.StatusOf(r.err))
				}
			}
			return &remotev0.Status{}
		})
		errs, e, _, _ := u.state()
		if len(errs) != len(rows) {
			t.Fatalf("%d registrations, want %d", len(errs), len(rows))
		}
		for i, r := range rows {
			var re *remote.Error
			got, text := errs[i], remote.StatusOf(r.err).Message
			if r.code == codes.Unknown || r.code == codes.Internal {
				if got == nil || errors.As(got, &re) || got.Error() != text {
					t.Errorf("%s answered to a Register reads as %#v in the plugin, want a plain error %q", r.name, got, text)
				}
			} else if !errors.As(got, &re) || re.Code != r.code || re.Reason != r.reason || re.Message != text || r.is != nil && !errors.Is(got, r.is) {
				t.Errorf("%s answered to a Register reads as %#v in the plugin", r.name, got)
			}
		}
		if got := e.Inventory(); len(got) != 0 {
			t.Errorf("the inventory after every Register was refused: %v", got)
		}
	})
	t.Run("the statuses that a contribution returns", func(t *testing.T) {
		t.Parallel()
		k := openSession(t, newHost(&contributor{}))
		k.activateUser(config, ok)
		check := func(t testing.TB, in string, code codes.Code, reason, text string) {
			t.Helper()
			for effect, call := range map[uint64]func(uint64, string) (string, metadata.MD, error){1: k.echoVia, 3: k.stampVia} {
				_, md, err := call(effect, in)
				if s := status.Convert(err); s.Code() != code || s.Message() != text || !slices.Equal(md.Get(remote.MetadataReason), reasons(reason)) {
					t.Errorf("%s from the contribution of effect %d crosses as %v %q %v, want %v %q %q", in, effect, s.Code(), s.Message(), md, code, text, reason)
				}
			}
		}
		for _, r := range rows {
			check(t, r.name, codes.Unknown, "", r.err.Error())
		}
		check(t, "panic", codes.Internal, "", "the contribution panicked")
		if n := count(k.s.log.String(), "a call panicked", "the contribution panics", "adapters_test.go"); n != 2 {
			t.Errorf("%d log lines of a panic with its stack, want 2:\n%s", n, k.s.log.String())
		}
		k.ping()
	})
}

// held is an echoer that says it was called and then waits for release, and watches no
// context.
type held struct{ called, release chan struct{} }

func (h held) Echo(context.Context, string) (string, error) {
	h.called <- struct{}{}
	<-h.release
	return "", nil
}

// A call of a definition's service whose contribution does not return, and watches no
// context, holds neither the call past its context nor the host past the end of its run:
// the run returns when its context ends, while the contribution still runs (the doc of
// Serve; ADR-041 decision 10).
func TestACallThatDoesNotReturn(t *testing.T) {
	expectfail.Run(t, "the server waits for the handler of a call whose contribution does not return, so the run does not return", func(t testing.TB) {
		called, release := make(chan struct{}, 1), make(chan struct{})
		p := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
			Apply: func(c *kernel.Context, _ any) error { return echoers.Key.Of(c).Register(c, "a", held{called, release}) }})
		k := openSession(t, &host{plugin: p, version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{remoteechoers.Adapter}})
		t.Cleanup(func() { close(release) })
		k.activateUser(`{}`, ok)
		act, _ := idOf(actID)
		go k.cc.Invoke(metadata.AppendToOutgoingContext(context.Background(), remote.MetadataActivation, act.String(), remote.MetadataEffect, "1"),
			remoteechoers.Echoer_Echo_FullMethodName, &remoteechoers.EchoRequest{Msg: "x"}, new(remoteechoers.EchoReply))
		select {
		case <-called:
		case <-time.After(5 * time.Second):
			t.Fatal("the contribution was not called")
		}
		k.s.stop()
		select {
		case err := <-k.s.done:
			k.s.done <- err
		case <-time.After(5 * time.Second):
			t.Fatal("the run of the host did not return 5 s after its context ended, while a contribution that watches no context runs")
		}
	})
}

// reasons is the trailer aiops-reason of a status of reason.
func reasons(reason string) []string {
	if reason == "" {
		return nil
	}
	return []string{reason}
}
