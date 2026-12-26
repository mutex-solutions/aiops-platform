// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotecredentials "github.com/mutex-solutions/aiops-platform/sdk/remote/def/credentials/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// leases sends the callback Write of credentials with handle, and returns the credential, or the
// refusal.
func (p *peer) leases(handle []byte) string {
	n, err := p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
		Definition: remotecredentials.Definition, Method: "Write", Handle: handle, TimeoutMs: 5000}}})
	if err != nil {
		return err.Error()
	}
	f := p.await(func(f *remotev0.KernelFrame) bool { return f.GetResult() != nil && f.Re == n })
	if st := f.GetResult().GetStatus(); f == nil || st.GetCode() != 0 {
		return reason(st) + " " + st.GetMessage()
	}
	var out remotecredentials.WriteReply
	if err := proto.Unmarshal(f.GetResult().GetPayload(), &out); err != nil || out.ExpiresUnixNanos <= time.Now().UnixNano() {
		return "a credential that is over"
	}
	return string(out.Value)
}

// far is an executor whose process is the instance: its Apply gives the instance the handle of the
// call in a call of its own, and writes with the credential that the instance got back for it.
type far struct {
	calls *remotecredentials.Calls
	asks  func(ctx context.Context, handle []byte) (credential string, err error)
	keys  *credentialsfake.Keys
	mu    sync.Mutex
	used  []string
}

func (*far) Describe(context.Context) (*executors.Spec, error) {
	return &executors.Spec{Actions: []executors.ActionSpec{{Name: "scale", Title: "Scale", Params: json.RawMessage(`{"type":"object"}`), Targets: []changes.TargetKind{"workload"},
		Effects: executors.Write, Rollback: changes.Noop, Deadline: 10 * time.Second, Window: time.Second}}}, nil
}

func (*far) Plan(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
	return &executors.Plan{Resolved: json.RawMessage(`{}`), PreState: json.RawMessage(`{}`)}, nil
}

func (x *far) Apply(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	handle, done := x.calls.Open(ctx, req.Lease)
	defer done()
	credential, err := x.asks(ctx, handle)
	if err != nil {
		return nil, err
	}
	if !x.keys.Admits(credentials.Bare([]byte(credential), time.Now().Add(time.Minute))) {
		return nil, errors.New("the far end does not take " + credential)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.used = append(x.used, credential)
	return &changes.Receipt{Ref: "r-1"}, nil
}

func (*far) Rollback(context.Context, *executors.RollbackRequest) (*changes.Receipt, error) {
	return &changes.Receipt{Ref: "r-0"}, nil
}

func (*far) Verify(context.Context, *executors.ReadbackRequest) (*executors.Readback, error) {
	return &executors.Readback{State: executors.Applied}, nil
}

// A process that executes a change gets the one lease of the call in flight, with the callback of
// credentials and the handle that the kernel gave it in the request of that call (ADR-041 decision
// 13; ADR-066 decision 11): the dispatcher of executors takes the lease for the token of an
// approved change, and the ledger, the leases and the dispatcher are the fakes of their
// definitions. The lease is of the tenant of the call, whatever the tenant of the connection. A
// handle that names no call, is another one, or outlives its call gets nothing.
func TestTheLeaseOfTheCallInFlightCrossesByItsHandle(t *testing.T) {
	w := newWorld(t)
	ledger, lp := changesfake.New()
	_, cp := credentialsfake.New()
	keys, mp := credentialsfake.NewMechanism()
	exec, ep := executorsfake.New()
	for _, p := range []kernel.Plugin{lp, cp, mp, ep} {
		w.want(w.root.Plugin(p, nil), kernel.Active)
	}

	peers := make(chan *peer, 1)
	in := &instance{}
	in.play = func(_ int, p *peer) error {
		p.activate(nil, func() bool { return p.register("echoers@0.2", "far", 1).GetCode() == 0 })
		peers <- p
		return p.hold()
	}
	got := make(chan []string, 8)
	var current *peer
	in.echo = func(context.Context) {
		handle, _ := hex.DecodeString((<-in.echoes).msg)
		other := slices.Clone(handle)
		other[31] ^= 1
		got <- []string{current.leases(handle), current.leases(other), current.leases(nil), current.leases(handle[:31]), current.leases(handle)}
	}
	w.serve(in, &w.instance, "a1")
	calls := new(remotecredentials.Calls)
	v, err := aiopsremote.Factory(w.timings, []aiopsremote.Callback{{Definition: "credentials", Of: func(*kernel.Context) any { return calls.Serve() }}})([]byte(kept), w.limits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w.want(w.root.Plugin(v, nil), kernel.Active)
	current = next(t, peers)

	var last []byte
	var answers []string
	x := &far{calls: calls, keys: keys, asks: func(ctx context.Context, handle []byte) (string, error) {
		last = handle
		if _, err := w.echo.Echo(tenantsfake.As(ctx, "default"), "far", hex.EncodeToString(handle)); err != nil {
			return "", err
		}
		answers = next(t, got)
		return answers[0], nil
	}}
	w.want(w.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/far", Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error { return executors.Key.Of(c).Register(c, "far", x) }}), nil), kernel.Active)

	ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), 30*time.Second)
	defer cancel()
	_, _, reg := consume(w, executors.Key)
	_, _, led := consume(w, changes.Key)
	plan, err := reg.Plan(ctx, &executors.PlanRequest{Executor: "far", Action: "scale", Target: credentialsfake.Target("workload")})
	if err != nil {
		t.Fatal(err)
	}
	c, err := led.Propose(ctx, identitiesfake.Caller("acme", "alice", true), plan)
	if err == nil {
		err = errors.Join(ledger.Approve("acme", c.ID), exec.Run(ctx, c.ID))
	}
	if err != nil {
		t.Fatal(err)
	}
	if made := exec.Written(); len(made) != 1 || made[0].Outcome.Result != changes.ResultApplied || len(x.used) != 1 || x.used[0] != "lease of acme "+c.ID+" false" {
		t.Fatalf("the change ended as %+v with the credentials %q", made, x.used)
	}
	const none = "9/inactive no call in flight has this handle"
	for i, a := range answers {
		if own := i == 0 || i == 4; own && a != x.used[0] || !own && !strings.HasPrefix(a, none) {
			t.Errorf("the answer %d is %q", i, a)
		}
	}
	if a := current.leases(last); !strings.HasPrefix(a, none) {
		t.Errorf("the handle of a call that returned gives %q", a)
	}

	// The lease of a target whose credential stays in a client of the kernel has nothing to hand
	// over, one that the dispatcher ended is refused with its words, and a call whose context has
	// ended is over.
	lease := func(l credentials.Lease, err error) func(context.Context) (credentials.Lease, error) {
		return func(context.Context) (credentials.Lease, error) { return l, err }
	}
	handle, done := calls.Open(ctx, lease(credentials.Through(http.DefaultTransport, time.Now().Add(time.Minute)), nil))
	if a := current.leases(handle); !strings.Contains(a, remotecredentials.ErrClient.Error()) {
		t.Errorf("a lease that is a client gives %q", a)
	}
	done()
	handle, done = calls.Open(ctx, lease(credentials.Lease{}, executors.ErrRefused))
	if a := current.leases(handle); !strings.Contains(a, executors.ErrRefused.Error()) {
		t.Errorf("a lease that is refused gives %q", a)
	}
	done()
	over, end := context.WithCancel(ctx)
	handle, done = calls.Open(over, lease(credentials.Bare([]byte("late"), time.Now().Add(time.Minute)), nil))
	defer done()
	end()
	if a := current.leases(handle); !strings.HasPrefix(a, none) {
		t.Errorf("a call whose context ended gives %q", a)
	}
}
