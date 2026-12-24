// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	probeprovider "github.com/mutex-solutions/aiops-platform/test/dist/plugins/probe-provider"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// The proxy serves the test definition probe through the provider of its key in
// test/dist (ADR-063 decision 51; ADR-041 decisions 13 and 14; the owner answers of
// 2026-12-05 on group 2, answers G2-Q7 and G2-QA): the plugin process of aiops-test/probe
// runs as the instance, in the TLS form, and the proxy value is that of the factory of
// plugins/remote, with probe as what it may serve, on a kernel with sidecars-static, the
// provider and boot's handshake entry on the signed manifest of the test distribution.

// world is the home with the instance of aiops-test/probe and its line, and a kernel
// with the provider of probe.
func world(t *testing.T) (*proxytest.Kernel, *probeprovider.Provider) {
	h := proxytest.NewHome(t)
	h.Line("aiops-test/probe", h.Instance("aiops-test/probe", ""), proxytest.Attempt(1))
	p, pp := probeprovider.Dispatching()
	return h.Kernel(t, pp), p
}

// A Callback of the plugin is answered by the value of the provider through its wire
// method: the Apply of the plugin calls Echo of probe, which crosses as a Callback, and
// fails unless the answer is what it wants. The provider answers the msg itself, so the
// row is ACTIVE when the plugin wants that msg back, and FAILED with the plugin's error
// when it wants another.
func TestTheProxyServesACallbackThroughTheProvider(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		st         kernel.State
	}{
		{"answered", "ping", kernel.Active},
		{"another answer", "pong", kernel.Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, _ := world(t)
			f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short, probeprovider.Served()), map[string]any{"echo": "ping", "want": tc.want})
			k.Want(f, tc.st)
		})
	}
}

// A listener Register of the plugin puts the proxy's listener on the chain of the hook,
// which the provider owns, at its stage: the provider's dispatch of probe/seen reaches the
// listener of the earlier stage, whose answer ends the chain, and those of probe/signed and
// of probe/raw, which crosses with no scrub, the listener of their stage, each the answer of the plugin to the msg. A dispatch with no
// deadline makes no call (ADR-041 decision 16): each listener returns the refusal of the
// kernel side, which the kernel logs as it lets the chain go on, so the dispatch has no
// answer. Once the proxy is disposed its listeners have left the chains: a dispatch calls
// none of them, so none adds a line that the kernel logs for the error of a listener, as a
// listener of an ended activation would.
func TestTheProxyListensOnTheHooksOfProbe(t *testing.T) {
	k, p := world(t)
	f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short, probeprovider.Served()),
		map[string]any{"listen": []any{"probe/seen@early", "probe/seen@late", "probe/signed@default", "probe/raw@default"}})
	k.Want(f, kernel.Active)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for hook, want := range map[*kernel.Event[string]]string{probe.Seen: "probe/seen@early:x", probe.Signed: "probe/signed@default:x", probe.Raw: "probe/raw@default:x"} {
		if got, err := p.Dispatch(ctx, hook, "x"); err != nil || got != want {
			t.Errorf("the dispatch of %s: %v, %v; want %s", hook.Name(), got, err, want)
		}
	}
	if got, err := p.Dispatch(context.Background(), probe.Seen, "x"); got != nil || err != nil || !strings.Contains(k.Logs(), kernelside.ErrNoDeadline.Error()) {
		t.Errorf("a dispatch with no deadline: %v, %v; want no answer, and the error of each listener, %v, logged", got, err, kernelside.ErrNoDeadline)
	}
	if err := f.Dispose(ctx); err != nil {
		t.Fatal(err)
	}
	f.Await(ctx)
	const called = "observer: listener aiops-test/probe "
	before := strings.Count(k.Logs(), called)
	if before == 0 {
		t.Fatalf("the log holds no line of a listener of the proxy, which the dispatch with no deadline gives")
	}
	if got, err := p.Dispatch(ctx, probe.Seen, "x"); got != nil || err != nil || strings.Count(k.Logs(), called) != before {
		t.Errorf("a dispatch once the proxy is disposed: %v, %v, with %d listeners of the proxy called; want none", got, err, strings.Count(k.Logs(), called)-before)
	}
}

// A listener of the plugin that answers after the deadline of the dispatch, as a gate
// dispatches probe/signed, is no answer and never an allow: the proxy's listener returns
// DEADLINE_EXCEEDED to the owner, which the kernel logs as it lets the chain go on, so the
// dispatch has no answer, and a gate that denies when no listener answers denies (ADR-041
// decisions 15 and 37).
func TestALateListenerOnAGateIsNoAnswer(t *testing.T) {
	k, p := world(t)
	f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short, probeprovider.Served()), map[string]any{"listen": []any{"probe/signed@default"}, "late": "1s"})
	k.Want(f, kernel.Active)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	got, err := p.Dispatch(ctx, probe.Signed, "x")
	line := ""
	for _, l := range strings.Split(k.Logs(), "\n") {
		if strings.HasPrefix(l, `observer: listener aiops-test/probe probe@0.1 "probe/signed@default"`) {
			line = l
		}
	}
	if got != nil || !strings.Contains(line, "DeadlineExceeded") {
		t.Errorf("a dispatch whose listener answers after its deadline: %v, %v, and the line of the listener %q; want no answer, and DEADLINE_EXCEEDED", got, err, line)
	}
}

// The proxy puts a listener at the stage that its Register names (ADR-041 decision 14):
// with the plugin listening on probe/seen at late alone, a listener of the test at early
// gives no answer and runs first, and the dispatch goes on to the plugin's listener at
// late. The kernel orders the listeners of one stage by the id of their fiber, and the id
// of the test's listener sorts after that of the proxy's, so a listener of the proxy put
// at early would answer before the test's listener ran.
func TestTheProxyPutsAListenerAtItsStage(t *testing.T) {
	k, p := world(t)
	f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short, probeprovider.Served()), map[string]any{"listen": []any{"probe/seen@late"}})
	k.Want(f, kernel.Active)
	var ran atomic.Bool
	early := k.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/zz-early", Inject: []kernel.Dep{kernel.Need(probe.Key)},
		Hooks: []kernel.HookUse{probe.Seen.Use("early")},
		Apply: func(c *kernel.Context, _ any) error {
			probe.Seen.On(c, "early", func(context.Context, string) (any, error) { ran.Store(true); return nil, nil })
			return nil
		}}), nil)
	k.Want(early, kernel.Active)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if got, err := p.Dispatch(ctx, probe.Seen, "x"); err != nil || got != "probe/seen@late:x" || !ran.Load() {
		t.Errorf("the dispatch of probe/seen: %v, %v, with the listener of the test at early run %v; want probe/seen@late:x after it", got, err, ran.Load())
	}
}
