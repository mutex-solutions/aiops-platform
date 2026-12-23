// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	"github.com/mutex-solutions/aiops-platform/plugins/remote/internal/proxy"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// kept is the plugin.yaml of acme/echo that install kept, as the factories of
// plugins/remote take it.
const kept = `manifestVersion: "1.0"
id: acme/echo
version: 1.2.3
title: Echo
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./echo
uses: []
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema: {type: object, properties: {greeting: {type: string}}}
durable: []
requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}
`

// idOf is an activation id as the metadata and a log write it.
func idOf(a *remotev0.ActivationId) string {
	return hex.EncodeToString(a.GetReplica()) + "/" + strconv.FormatUint(a.GetEpoch(), 10)
}

func callback(p *peer, definition, method string) *remotev0.Status {
	return p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: p.open.Activation,
		Definition: definition, Method: method, TimeoutMs: 2000}}})
}

// echoing is a value of a key of a definition marked callback with the wire form of its
// callbacks: the callback Echo answers its payload, and it has no other.
type echoing struct{}

func (echoing) ServeCallback(_ context.Context, method string, payload, _ []byte) ([]byte, error) {
	if method != "Echo" {
		return nil, fmt.Errorf("no callback %q: %w", method, errors.ErrUnsupported)
	}
	return payload, nil
}

// cbKey is a key of a definition marked callback whose value has no wire form, and
// cbHeard a hook that it owns, made in the test.
var (
	cbKey   = kernel.NewKey[any]("cb", 0)
	cbHeard = kernel.NewEvent[string]("cb/heard", kernel.OwnedBy(cbKey))
)

func listener(p *peer, definition, hook, stage string, effect uint64) *remotev0.Status {
	return p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: p.open.Activation, EffectId: effect,
		Definition: definition, Kind: &remotev0.Register_Listener_{Listener: &remotev0.Register_Listener{Hook: hook, Stage: stage}}}}})
}

// The epochs of the activations of a plugin id go from 1 in the process, up by one at
// each, whatever the activations of other ids (ADR-041 decision 12). The cases of the
// package activate acme/echo in an order that make check does not fix, so this one reads
// the epochs of an id that no case activates, new at each run of the test.
func TestTheEpochsOfAnIDGoFromOne(t *testing.T) {
	id := fmt.Sprintf("test/epochs-%d", time.Now().UnixNano())
	proxy.NextID("acme/echo")
	for _, want := range []uint64{1, 2, 3} {
		if got := proxy.NextID(id); got.Epoch != want || got.Replica != proxy.NextID("acme/echo").Replica {
			t.Errorf("the activation of %s has the epoch %d and the replica %x, want %d and the replica of the process", id, got.Epoch, got.Replica, want)
		}
	}
}

// The session of a proxy row against a running instance: Endpoint, the TLS dial,
// the handshake with the kept manifest and the gate's entry, Activate with the committed
// config, the registrations, the refusals of the gate, the reasons of a failure, the
// config that a commit forwards and the disposer (ADR-063 decision 11; ADR-041 decisions
// 6 to 9, 12 to 17, 19, 21, 28 and 59; rows 3 to 5 of ADR-061 decision 52 and its decision
// 61; answers G2-Q1, G2-Q6, G2-Q14, G2-QD and G2-QE).
func TestSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		// Open carries an activation id of a replica of 16 bytes and an epoch from 1, the
		// gate judges the digest that Identify sends, a feature name that the kernel does not
		// know is ignored, and Activate carries the committed config: the row is ACTIVE.
		{"a row is ACTIVE after the handshake and Activate", func(t testing.TB) {
			w := newWorld(t)
			acts := make(chan *remotev0.Activate, 1)
			in := w.serve(&instance{play: func(_ int, p *peer) error { acts <- p.activate(nil); return p.hold() }}, &w.instance, "a1")
			f := w.mount(map[string]any{"greeting": "hi"})
			w.want(f, kernel.Active)
			o, a := next(t, in.opens), next(t, acts)
			if len(o.GetActivation().GetReplica()) != 16 || o.GetActivation().GetEpoch() == 0 || o.Record != nil {
				t.Errorf("Open: %v, want a replica of 16 bytes, an epoch from 1 and no record", o)
			}
			if string(a.GetConfig()) != `{"greeting":"hi"}` || idOf(a.GetActivation()) != idOf(o.GetActivation()) {
				t.Errorf("Activate: %v, want the config {\"greeting\":\"hi\"} and the activation of Open %v", a, o.GetActivation())
			}
			if d := w.gate.digests; len(d) != 1 || d[0] != "sha256:"+strings.Repeat("ab", 32) {
				t.Errorf("the gate judged the digests %v, want the one that Identify sent", d)
			}
		}},
		// A contribution that the instance registers, before Activated or after it, is
		// registered with the dispatcher of echoers through the kernel half of the adapter, and
		// a call of the dispatcher reaches the instance with the activation and the effect
		// of its Register; a call whose context has no deadline makes no call; an Unregister
		// unwinds the registration.
		{"a registration reaches the dispatcher and an Unregister unwinds it", func(t testing.TB) {
			w := newWorld(t)
			got, drop := make(chan *remotev0.Status, 4), make(chan struct{})
			in := w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil, func() bool { got <- p.register("echoers@0.2", "a", 1); return true })
				got <- p.register("echoers@0.2", "b", 2)
				<-drop
				got <- p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Unregister{Unregister: &remotev0.Unregister{Activation: p.open.Activation, EffectId: 1}}})
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			o := next(t, in.opens)
			if a, b := next(t, got), next(t, got); reason(a) != "0/" || reason(b) != "0/" {
				t.Fatalf("the Registers got %s and %s, want OK", reason(a), reason(b))
			}
			until(t, "the dispatcher holds a and b", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a", "b"}) })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if r, err := w.echo.Echo(ctx, "a", "hi"); r != "remote:hi" || err != nil {
				t.Errorf("Echo(a, hi) = %q, %v; want remote:hi", r, err)
			}
			if c := next(t, in.echoes); c.effect != "1" || c.activation != idOf(o.GetActivation()) {
				t.Errorf("the call carried the activation %s and the effect %s, want %s and 1", c.activation, c.effect, idOf(o.GetActivation()))
			}
			if e, ok := w.echo.Contribution("b"); !ok {
				t.Error("the dispatcher holds no echoer of b")
			} else if _, err := e.Echo(context.Background(), "x"); err == nil || len(in.echoes) != 0 {
				t.Errorf("a call with no deadline: %v, with %d calls made; want an error and no call", err, len(in.echoes))
			}
			close(drop)
			if st := next(t, got); reason(st) != "0/" {
				t.Errorf("the Unregister got %s, want OK", reason(st))
			}
			until(t, "the dispatcher holds b alone", func() bool { return slices.Equal(w.echo.Inventory(), []string{"b"}) })
		}},
		// A Register, a listener Register or a Callback that the gate denies is refused with
		// the check that it names, check 9 with PERMISSION_DENIED and check 3 with
		// FAILED_PRECONDITION (ADR-041 decision 10); a callback and a listener that it admits
		// of a definition that the proxy serves no Callback of are answered unknown (answer
		// G2-Q7); the session stays.
		{"the gate refuses a registration or a callback with its check", func(t testing.TB) {
			w := newWorld(t)
			w.gate.register = func(def string) error {
				return map[string]error{"stampers@0.2": denial{9, "registers lists no key of stampers"}, "echoers@0.1": denial{3, "echoers@0.1 is not served"},
					"probe@0.1": denial{9, "probe/seen is not marked remote"}}[def]
			}
			w.gate.callback = func(def string) error {
				return map[string]error{"probe@0.1": denial{9, "uses lists no key of probe"}, "probe@0.2": denial{3, "probe@0.2 is not served"}}[def]
			}
			got := make(chan []string, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				got <- []string{reason(p.register("stampers@0.2", "s", 1)), reason(p.register("echoers@0.1", "e", 2)),
					reason(callback(p, "probe@0.1", "Echo")), reason(callback(p, "probe@0.2", "Echo")), reason(callback(p, "probe@0.3", "Echo")),
					reason(listener(p, "probe@0.3", "probe/seen", "early", 3)), reason(p.register("echoers@0.2", "ok", 4)),
					reason(listener(p, "probe@0.1", "probe/seen", "early", 5))}
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			want := []string{"7/gate-check-9", "9/gate-check-3", "7/gate-check-9", "9/gate-check-3", "12/unknown", "12/unknown", "0/", "7/gate-check-9"}
			if g := next(t, got); !slices.Equal(g, want) {
				t.Errorf("the Results: %v, want %v", g, want)
			}
			if w.state(f) != kernel.Active {
				t.Errorf("the proxy is %s, want ACTIVE", w.state(f))
			}
		}},
		// A Callback that the gate admits is served through the wire form of the value of
		// the key of its definition, and one of a method that the value does not have is
		// answered unknown, with the session kept (ADR-041 decisions 13 and 37; answer G2-Q7).
		{"a callback of a method that the value lacks is answered unknown", func(t testing.TB) {
			w := newWorld(t)
			w.callbacks = []proxy.Callback{{Definition: "probe", Of: func(*kernel.Context) any { return echoing{} }}}
			got := make(chan []string, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				got <- []string{reason(callback(p, "probe@0.1", "Nope")), reason(callback(p, "probe@0.1", "Echo"))}
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			if g := next(t, got); !slices.Equal(g, []string{"12/unknown", "0/"}) || w.state(f) != kernel.Active {
				t.Errorf("the Results %v and the proxy %s, want 12/unknown, then 0/, and ACTIVE", g, w.state(f))
			}
		}},
		// A Callback, and a listener Register on a hook of its definition, that the gate
		// admits while the value that the proxy injects for that definition has no wire form
		// are answered unknown, and the session stays (answer G2-Q7).
		{"a callback and a listener of a value with no wire form are answered unknown", func(t testing.TB) {
			w := newWorld(t)
			kerneltest.Mount(w.root, kernel.Define(kernel.Plugin{ID: "test/cb", Provides: []kernel.AnyKey{cbKey},
				Apply: func(c *kernel.Context, _ any) error { return cbKey.Provide(c, struct{}{}) }}))
			w.callbacks = []proxy.Callback{{Definition: "cb", Need: kernel.Need(cbKey), Hooks: []kernel.HookUse{cbHeard.Use(kernel.DefaultStage)},
				Of: func(*kernel.Context) any { return struct{}{} }}}
			got := make(chan []string, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				got <- []string{reason(callback(p, "cb@0.1", "Echo")), reason(listener(p, "cb@0.1", "cb/heard", kernel.DefaultStage, 1))}
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			if g := next(t, got); !slices.Equal(g, []string{"12/unknown", "12/unknown"}) || w.state(f) != kernel.Active {
				t.Errorf("the Results %v and the proxy %s, want 12/unknown twice and ACTIVE", g, w.state(f))
			}
		}},
		// A Register of another minor of a served major, which the gate admits as it reads
		// compatibleFrom, reaches the kernel half of the adapter of that major: the table
		// holds one adapter per major (answer G2-Q14).
		{"a minor that the gate admits reaches the adapter of its major", func(t testing.TB) {
			w := newWorld(t)
			got := make(chan *remotev0.Status, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				got <- p.register("echoers@0.1", "a", 1)
				return p.hold()
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			if st := next(t, got); reason(st) != "0/" {
				t.Errorf("a Register of echoers@0.1 got %s, want OK", reason(st))
			}
			until(t, "the dispatcher holds a", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a"}) })
		}},
		// The epoch of the activation id goes on from the last one across a retry, which
		// builds the activation again, and a remount, which builds the value again, so a
		// Register that carries the id of an earlier activation is refused with
		// inactive-effect (ADR-041 decisions 9 and 12).
		{"the epoch goes on across a retry and a remount", func(t testing.TB) {
			w := newWorld(t)
			old, got := make(chan *remotev0.ActivationId, 1), make(chan *remotev0.Status, 1)
			in := w.serve(&instance{play: func(n int, p *peer) error {
				p.activate(nil)
				if n == 3 {
					a := <-old
					got <- p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: a, EffectId: 1,
						Definition: "echoers@0.2", Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "a"}}}}})
				}
				return p.hold()
			}}, &w.instance, "a1")
			ctx := context.Background()
			f := w.mount(nil)
			w.want(f, kernel.Active)
			first := next(t, in.opens).GetActivation()
			if err := f.Update(ctx, nil); err != nil {
				t.Fatal(err)
			}
			second := next(t, in.opens).GetActivation()
			w.want(f, kernel.Active)
			if err := f.Dispose(ctx); err != nil {
				t.Fatal(err)
			}
			f.Await(ctx)
			g := w.mount(nil)
			third := next(t, in.opens).GetActivation()
			old <- first
			w.want(g, kernel.Active)
			if !(first.Epoch < second.Epoch && second.Epoch < third.Epoch) || string(first.Replica) != string(third.Replica) {
				t.Errorf("the epochs %d, %d and %d of one replica, want them rising", first.Epoch, second.Epoch, third.Epoch)
			}
			if st := next(t, got); reason(st) != "9/inactive-effect" {
				t.Errorf("a Register of the first activation got %s, want inactive-effect", reason(st))
			}
		}},
		// An Identify with another plugin id, or another version, than the kept manifest
		// is a broken rule: Bye with protocol, and the proxy fails (decision 6).
		{"an Identify of another id or version fails the proxy", func(t testing.TB) {
			for _, edit := range []func(*remotev0.Identify){
				func(i *remotev0.Identify) { i.Plugin = "acme/other" }, func(i *remotev0.Identify) { i.Version = "1.2.4" },
			} {
				w := newWorld(t)
				byes := make(chan *remotev0.Status, 1)
				w.serve(&instance{identify: edit, play: func(_ int, p *peer) error { byes <- p.bye(); return nil }}, &w.instance, "a1")
				said := w.failed(w.mount(nil))
				if !strings.Contains(said, "the instance of acme/echo broke a rule of the remote protocol (protocol)") {
					t.Errorf("the reason %q, want a broken rule of the protocol", said)
				}
				if b := next(t, byes); b.GetReason() != remote.ReasonProtocol {
					t.Errorf("the Bye %v, want protocol", b)
				}
			}
		}},
		// A broken rule of the protocol, a Register whose effect id does not rise, ends an
		// ACTIVE session with Bye with protocol and fails the proxy at once: no budget and no
		// second dial (ADR-041 decision 18).
		{"a broken rule fails an ACTIVE proxy with no second dial", func(t testing.TB) {
			w := newWorld(t)
			byes := make(chan *remotev0.Status, 1)
			in := w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil)
				p.register("echoers@0.2", "a", 2)
				p.send(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: p.open.Activation, EffectId: 2,
					Definition: "echoers@0.2", Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "b"}}}}})
				byes <- p.bye()
				return nil
			}}, &w.instance, "a1")
			f := w.mount(nil)
			if said := w.failed(f); said != "the instance of acme/echo broke a rule of the remote protocol (protocol)" {
				t.Errorf("the reason %q, want a broken rule", said)
			}
			if b := next(t, byes); b.GetReason() != remote.ReasonProtocol || in.opened.Load() != 1 {
				t.Errorf("the Bye %v after %d sessions, want protocol after 1", b, in.opened.Load())
			}
		}},
		// An endpoint of any other form than a host and a port fails the proxy with the
		// rule, and no connection is made (ADR-041 decision 28).
		{"an endpoint that is not a host and a port fails with no connection", func(t testing.TB) {
			for _, ep := range []string{"/run/aiops/echo.sock", "unix:///run/aiops/echo.sock", "127.0.0.1", "https://127.0.0.1:443"} {
				w := newWorld(t)
				in := w.serve(&instance{}, &w.instance, "a1")
				w.side.Set(id, ep, "a1")
				if said := w.failed(w.mount(nil)); !strings.Contains(said, "is not a host and a port") || in.accepted.Load() != 0 {
					t.Errorf("the endpoint %s: %q after %d connections, want the rule and none", ep, said, in.accepted.Load())
				}
				w.wantReason("the dial of acme/echo was refused before the handshake")
			}
		}},
		// A peer that presents another certificate than the pin, and one that listens in
		// plaintext, fail the proxy with the reason of row 4 of ADR-061 decision 52, and the
		// log names the step (answer G2-QE).
		{"another identity or plaintext fails with the reason of row 4", func(t testing.TB) {
			w := newWorld(t)
			other := newPair(t, "aiops://plugin/"+id, 0)
			w.serve(&instance{}, &other, "a1")
			want := "the peer at the endpoint of acme/echo is not the pinned instance: expected " + w.instance.fingerprint() + ", saw " + other.fingerprint()
			if said := w.failed(w.mount(nil)); said != want {
				t.Errorf("the reason %q, want %q", said, want)
			}
			w.wantReason(want)
			if l := w.logs.String(); !strings.Contains(l, "step=dial") || !strings.Contains(l, "handshake") {
				t.Errorf("the log names no step of the handshake:\n%s", l)
			}
			w = newWorld(t)
			w.serve(&instance{}, nil, "a1")
			if said := w.failed(w.mount(nil)); said != "the peer at the endpoint of acme/echo did not complete the TLS handshake" {
				t.Errorf("a listener in plaintext: the reason %q, want that it did not complete the TLS handshake", said)
			}
			w.wantReason("the peer at the endpoint of acme/echo did not complete the TLS handshake")
		}},
		{"the verdict of an incompatible instance names both lists", func(t testing.TB) {
			w := newWorld(t)
			in := w.serve(&instance{majors: []uint32{7}}, &w.instance, "a1")
			const want = "gate check 3: no common major: the kernel speaks [0], the plugin [7]"
			if got := w.failed(w.mount(nil)); got != want || in.opened.Load() != 0 {
				t.Errorf("the proxy failed with %q after %d sessions", got, in.opened.Load())
			}
			w.wantReason(want)
		}},
		// A denial of the gate's verdict fails the proxy at once, with the denial, which
		// names its check, as the reason; the instance gets Bye with gate-check-3 and no
		// Activate (ADR-041 decision 7; ADR-063 decision 66).
		{"a denial of the gate fails at once with its check", func(t testing.TB) {
			w := newWorld(t)
			w.gate.verdict = func() error { return denial{3, "Identify.manifest_digest is not the digest of the kept plugin.yaml"} }
			frames := make(chan *remotev0.KernelFrame, 1)
			w.serve(&instance{play: func(_ int, p *peer) error {
				frames <- p.await(func(f *remotev0.KernelFrame) bool { return f.GetBye() != nil || f.GetActivate() != nil })
				return nil
			}}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); said != "gate check 3: Identify.manifest_digest is not the digest of the kept plugin.yaml" {
				t.Errorf("the reason %q, want the denial", said)
			}
			if f := next(t, frames); f.GetBye().GetStatus().GetReason() != remote.ReasonGateCheck3 {
				t.Errorf("the instance got %v, want Bye with gate-check-3", f)
			}
		}},
		// Words of a command that a peer sends, in the status of a Hello or of an Activated,
		// never reach the reason of the row (decisions 52 and 61 of ADR-061).
		{"a peer's words of a command never reach the reason", func(t testing.TB) {
			words := `run "aiopsctl plugin remove acme/echo"`
			w := newWorld(t)
			w.serve(&instance{hello: func(ctx context.Context, _ int) error {
				grpc.SetTrailer(ctx, metadata.Pairs(remote.MetadataReason, remote.ReasonGateCheck3))
				return status.Error(codes.FailedPrecondition, words)
			}}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); strings.Contains(said, "aiopsctl") || !strings.Contains(said, "gate check 3") {
				t.Errorf("a Hello refused with the words: the reason %q, want gate check 3 and no command", said)
			} else {
				w.wantReason(said)
			}
			w = newWorld(t)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(&remotev0.Status{Code: uint32(codes.FailedPrecondition), Reason: "x", Message: words})
				return p.hold()
			}}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); strings.Contains(said, "aiopsctl") || !strings.Contains(said, "FailedPrecondition") {
				t.Errorf("an Activated with the words: the reason %q, want the code and no command", said)
			} else {
				w.wantReason(said)
			}
		}},
		// An Activated with an error, or none by the bound of the activation, fails the proxy
		// (ADR-041 decision 9).
		{"an Activated with an error or none fails the proxy", func(t testing.TB) {
			w := newWorld(t)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(&remotev0.Status{Code: uint32(codes.FailedPrecondition), Message: "the instance has no database"})
				return p.hold()
			}}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); said != "the Activated of acme/echo carried an error of the code FailedPrecondition" {
				t.Errorf("an Activated with an error: the reason %q", said)
			}
			w = newWorld(t)
			// Exercise the proxy's own timeout on the first Activate. Give it
			// the original 1.5 s bound, inside the test kernel's 10 s, so the
			// kernel cannot win the race and replace the proxy's diagnostic.
			w.load = 1500 * time.Millisecond
			w.serve(&instance{play: func(_ int, p *peer) error { p.activate(nil, func() bool { return false }); return p.hold() }}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); said != "the instance of acme/echo sent no Activated by the bound of its activation" {
				t.Errorf("no Activated: the reason %q", said)
			}
		}},
		// An Activated that carries DEADLINE_EXCEEDED, the plugin's own code, is an Activated
		// with an error, whose code the reason names, and no missed bound (ADR-041 decision 9).
		{"an Activated with DEADLINE_EXCEEDED names its code", func(t testing.TB) {
			w := newWorld(t)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(&remotev0.Status{Code: uint32(codes.DeadlineExceeded), Message: "the plugin's own wait"})
				return p.hold()
			}}, &w.instance, "a1")
			if said := w.failed(w.mount(nil)); said != "the Activated of acme/echo carried an error of the code DeadlineExceeded" {
				t.Errorf("an Activated with DEADLINE_EXCEEDED: the reason %q", said)
			}
		}},
		// At load the dial and the handshake have the whole of the handshake wait, 2 s with
		// the Timings of a release, under a load deadline of 10 s, whose four fifths are
		// longer (ADR-041 decision 16): an instance whose Hello takes 1.7 s is ACTIVE after
		// one Hello, and nothing is reported.
		{"the handshake at load has the whole of its wait", func(t testing.TB) {
			w := newWorld(t, kerneltest.WithDeadlines(10*time.Second, 10*time.Second, 10*time.Second))
			w.timings = kernelside.Timings{}
			in := w.serve(&instance{hello: func(ctx context.Context, _ int) error {
				select {
				case <-time.After(1700 * time.Millisecond):
				case <-ctx.Done():
				}
				return nil
			}}, &w.instance, "a1")
			f := w.mount(nil)
			w.want(f, kernel.Active)
			if in.hellos.Load() != 1 || len(w.side.Reports()) != 0 {
				t.Errorf("%d Hello calls and the reports %v, want 1 and none", in.hellos.Load(), w.side.Reports())
			}
		}},
		// The kernel's Hello carries the release of the kernel in its diagnostics, the version
		// of the module of the release that the build information of the binary records, from
		// the value of each factory of plugins/remote (ADR-041 decision 2, and answer 1 of its
		// addition of 2026-11-30 under decision 35).
		{"the kernel's Hello carries the release", func(t testing.TB) {
			bi, _ := debug.ReadBuildInfo()
			for name, factory := range map[string]func([]byte, launch.RemoteLimits, func(string)) (kernel.Plugin, error){"Proxy": aiopsremote.Proxy, "Factory": aiopsremote.Factory(short, nil)} {
				w := newWorld(t)
				in := w.serve(&instance{}, &w.instance, "a1")
				v, err := factory([]byte(kept), w.limits(), nil)
				if err != nil {
					t.Fatal(err)
				}
				w.want(w.root.Plugin(v, nil), kernel.Active)
				if got := in.heard.Load().GetDiagnostics()["release"]; got == "" || got != bi.Main.Version {
					t.Errorf("%s: the kernel's Hello carries the release %q, want %q", name, got, bi.Main.Version)
				}
			}
		}},
		// A commit hands the committed config to the proxy, which forwards it whole as
		// UpdateConfig; a ConfigUpdated with no error keeps the session, and one with an
		// error ends it with Bye (ADR-041 decisions 16 and 59; ADR-034 decision 21).
		{"a committed config is forwarded whole", func(t testing.TB) {
			for _, refuse := range []bool{false, true} {
				w := newWorld(t)
				got := make(chan []byte, 1)
				byes := make(chan *remotev0.Status, 1)
				in := w.serve(&instance{play: func(n int, p *peer) error {
					if refuse {
						p.updated.Store(&remotev0.Status{Code: uint32(codes.FailedPrecondition), Message: "no"})
					}
					p.activate(nil)
					if n == 1 {
						got <- p.await(func(f *remotev0.KernelFrame) bool { return f.GetUpdateConfig() != nil }).GetUpdateConfig().GetConfig()
						if refuse {
							byes <- p.bye()
						}
					}
					return p.hold()
				}}, &w.instance, "a1")
				f := w.mount(map[string]any{"greeting": "hi"})
				w.want(f, kernel.Active)
				if _, err := w.root.Batch(context.Background(), kernel.CommitOp(f, map[string]any{"greeting": "bye"})); err != nil {
					t.Fatal(err)
				}
				if c := next(t, got); string(c) != `{"greeting":"bye"}` {
					t.Errorf("UpdateConfig carried %s, want the committed config whole", c)
				}
				if !refuse {
					time.Sleep(3 * short.Ping)
					if w.state(f) != kernel.Active || in.opened.Load() != 1 {
						t.Errorf("after a ConfigUpdated with no error the proxy is %s with %d sessions, want ACTIVE with 1", w.state(f), in.opened.Load())
					}
				} else if b := next(t, byes); codes.Code(b.GetCode()) != codes.FailedPrecondition {
					t.Errorf("after a ConfigUpdated with an error the Bye %v, want its status", b)
				}
			}
		}},
		// The disposer sends Deactivate and ends the session with Bye, and the registrations
		// leave the dispatcher; a remote that ignores Deactivate costs the disposer the smaller
		// of Timings.Deactivate and half the dispose deadline and no more (ADR-041 decision
		// 17; ADR-063 decision 65).
		{"the disposer deactivates within its bound", func(t testing.TB) {
			w := newWorld(t)
			seen := make(chan *remotev0.KernelFrame, 2)
			w.serve(&instance{play: func(_ int, p *peer) error {
				p.activate(nil, func() bool { p.register("echoers@0.2", "a", 1); return true })
				seen <- p.await(func(f *remotev0.KernelFrame) bool { return f.GetDeactivate() != nil })
				seen <- p.await(func(f *remotev0.KernelFrame) bool { return f.GetBye() != nil })
				return nil
			}}, &w.instance, "a1")
			ctx := context.Background()
			f := w.mount(nil)
			w.want(f, kernel.Active)
			until(t, "the dispatcher holds a", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a"}) })
			f.Dispose(ctx)
			f.Await(ctx)
			if d, b := next(t, seen), next(t, seen); d.GetDeactivate() == nil || b.GetBye().GetStatus().GetMessage() != "deactivated" {
				t.Errorf("the instance got %v and %v, want Deactivate and Bye deactivated", d, b)
			}
			until(t, "the dispatcher holds nothing", func() bool { return len(w.echo.Inventory()) == 0 })

			w = newWorld(t, kerneltest.WithDeadlines(10*time.Second, 10*time.Second, time.Second))
			w.timings.Deactivate = 2 * time.Second
			var deaf atomic.Bool
			w.serve(&instance{play: func(_ int, p *peer) error { p.deaf.Store(true); p.activate(nil); deaf.Store(true); return p.hold() }}, &w.instance, "a1")
			f = w.mount(nil)
			w.want(f, kernel.Active)
			start := time.Now()
			f.Dispose(ctx)
			f.Await(ctx)
			if d := time.Since(start); !deaf.Load() || d < 400*time.Millisecond || d >= time.Second || w.snapshot(f).Leaked {
				t.Errorf("the disposer of a remote that ignores Deactivate took %v, want half the dispose deadline of 1 s and no leak", d)
			}
		}},
		// At unload the proxy cancels its calls in flight before it sends Deactivate: a call
		// that the instance holds returns at once, while the instance does not answer
		// Deactivate, and the instance sees its call cancelled (ADR-041 decision 17).
		{"the unload cancels the calls in flight", func(t testing.TB) {
			w := newWorld(t, kerneltest.WithDeadlines(10*time.Second, 10*time.Second, 10*time.Second))
			w.timings.Deactivate = 3 * time.Second
			cancelled := make(chan error, 1)
			in := w.serve(&instance{echo: func(ctx context.Context) { <-ctx.Done(); cancelled <- ctx.Err() },
				play: func(_ int, p *peer) error {
					p.deaf.Store(true)
					p.activate(nil, func() bool { p.register("echoers@0.2", "a", 1); return true })
					return p.hold()
				}}, &w.instance, "a1")
			ctx := context.Background()
			f := w.mount(nil)
			w.want(f, kernel.Active)
			until(t, "the dispatcher holds a", func() bool { return slices.Equal(w.echo.Inventory(), []string{"a"}) })
			a, _ := w.echo.Contribution("a")
			call, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := a.Echo(call, "hi"); done <- err }()
			next(t, in.echoes)
			start := time.Now()
			go f.Dispose(ctx)
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("the call in flight returned no error %v into the unload", time.Since(start))
				}
			case <-time.After(2 * time.Second):
				t.Errorf("2 s into the unload the call in flight has not returned, while Deactivate waits up to 3 s for its answer")
			}
			select {
			case err := <-cancelled:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("the instance saw its call end with %v, want it cancelled", err)
				}
			case <-time.After(2 * time.Second):
				t.Error("the instance did not see its call end")
			}
			f.Await(ctx)
		}},
		// An unload that meets the end of a dial closes the connection that the dial
		// returned, which no step of the session then uses: the dial returns its connection
		// only once the activation has ended (ADR-041 decision 17; ADR-063 decision 65).
		{"an unload at the end of a dial closes its connection", func(t testing.TB) {
			w := newWorld(t)
			w.timings.Handshake = 5 * time.Second
			conns := make(chan *kernelside.Conn, 1)
			w.dialed = func(ctx context.Context, c *kernelside.Conn) { conns <- c; <-ctx.Done() }
			in := w.serve(&instance{}, &w.instance, "a1")
			ctx := context.Background()
			f := w.mount(nil)
			c := next(t, conns)
			f.Dispose(ctx)
			f.Await(ctx)
			select {
			case <-c.Done():
			case <-time.After(3 * time.Second):
				t.Errorf("3 s after the proxy was disposed the connection of its dial is open (%v), with %d Hello calls", c.Err(), in.hellos.Load())
			}
		}},
		// A lookup that answers ErrNotReady is an instance that is not answering: the proxy
		// makes no dial, sends no report, returns no error and waits, and the row is PENDING
		// once the check of the provider refuses it; a line that comes back inside the
		// handshake wait is dialled (answers G2-Q1 and G2-QD).
		{"ErrNotReady at load", func(t testing.TB) {
			l := &lines{admit: true, ready: func(int) bool { return false }}
			w := build(t, l, nil)
			in := w.serve(&instance{}, &w.instance, "a1")
			f := w.mount(nil)
			until(t, "a lookup", func() bool { n, _ := l.count(); return n > 0 })
			l.set(false)
			w.root.Notify(context.Background(), sidecars.Key)
			w.want(f, kernel.Pending)
			if _, reports := l.count(); in.accepted.Load() != 0 || reports != 0 || slices.Contains(w.states(f), kernel.Failed) || w.snapshot(f).Error != "" {
				t.Errorf("after ErrNotReady: %d connections, %d reports, the states %v, the error %q; want none and never FAILED",
					in.accepted.Load(), reports, w.states(f), w.snapshot(f).Error)
			}

			l = &lines{admit: true}
			w = build(t, l, nil)
			in = w.serve(&instance{}, &w.instance, "a1")
			l.ready = func(n int) bool { return n > 2 }
			l.line.Address, l.line.Attempt = in.addr, "a1"
			f = w.mount(nil)
			w.want(f, kernel.Active)
			if n, _ := l.count(); n != 3 || in.opened.Load() != 1 {
				t.Errorf("%d lookups and %d sessions, want 3 and 1: the line that came back inside the handshake wait was dialled", n, in.opened.Load())
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}
