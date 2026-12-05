// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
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
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value serves a callback", func(t *testing.T) {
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
	})
}

// A listener Register of the plugin puts the proxy's listener on the chain of the hook,
// which the provider owns, at its stage: the provider's dispatch of probe/seen reaches the
// listener of the earlier stage, whose answer ends the chain, and that of probe/signed the
// listener of its stage, each the answer of the plugin to the msg. A dispatch with no
// deadline makes no call (ADR-041 decision 16): each listener returns the refusal of the
// kernel side, which the kernel logs as it lets the chain go on, so the dispatch has no
// answer. Once the proxy is disposed its listeners have left the chains.
func TestTheProxyListensOnTheHooksOfProbe(t *testing.T) {
	expectfail.Test(t, "the factory of plugins/remote is a stand-in, so no proxy value listens on a hook", func(t *testing.T) {
		k, p := world(t)
		f := k.Root.Plugin(proxytest.Value(t, manifest, proxytest.Short, probeprovider.Served()),
			map[string]any{"listen": []any{"probe/seen@early", "probe/seen@late", "probe/signed@default"}})
		k.Want(f, kernel.Active)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for hook, want := range map[*kernel.Event[string]]string{probe.Seen: "probe/seen@early:x", probe.Signed: "probe/signed@default:x"} {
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
		if got, err := p.Dispatch(ctx, probe.Seen, "x"); got != nil || err != nil {
			t.Errorf("a dispatch once the proxy is disposed: %v, %v; want no listener", got, err)
		}
	})
}
