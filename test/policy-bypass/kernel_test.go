// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"context"
	"errors"
	"testing"
	"time"

	approvalrow "github.com/mutex-solutions/aiops-platform/plugins/approval"
	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	tenanttrees "github.com/mutex-solutions/aiops-platform/plugins/tenant-trees"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	rogueapproval "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-approval"
)

// newKernel is a kernel with the binding maps on, as a server has it, and no gate before it.
func newKernel(t *testing.T, providers, consumers kernel.Bindings) *kernel.Root {
	t.Helper()
	root, err := kernel.New(kernel.Config{LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64, Providers: providers, Consumers: consumers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close(context.Background()) }) // which reports each fiber that failed on purpose
	return root
}

// failed mounts p, which has to fail for want.
func failed(t *testing.T, root *kernel.Root, p kernel.Plugin, want error) {
	t.Helper()
	f := root.Plugin(p, nil)
	err := f.Await(t.Context())
	if st, _ := f.State(t.Context()); st != kernel.Failed || !errors.Is(err, want) {
		t.Errorf("%s is %s: %v; want FAILED for %v", p.ID, st, err, want)
	}
}

// TestTheKernelRefusesAlone makes the attempts 4, 5, 6, 11 and 13 with the gate off, on the bindings of
// the distribution: the kernel refuses each by itself.
func TestTheKernelRefusesAlone(t *testing.T) {
	providers := kernel.Bindings{approval.Key: {approvalrow.Plugin}, audit.Bound: {tenanttrees.New()}}
	wants := kernel.Define(kernel.Plugin{ID: "aiops-test/wants", Inject: []kernel.Dep{kernel.Want(approval.Key)}})
	consumers := kernel.Bindings{approval.Key: {wants}} // so that the Want alone is refused
	does := func(id string, apply func(*kernel.Context) error) kernel.Plugin {
		return kernel.Define(kernel.Plugin{ID: id, Apply: func(c *kernel.Context, _ any) error { return apply(c) }})
	}
	for name, c := range map[string]struct {
		p    kernel.Plugin
		want error
	}{
		"4 a second provider":                      {rogueapproval.Plugin, kernel.ErrBinding},
		"5 a realm of its own for approval":        {does("aiops-test/isolates", func(c *kernel.Context) error { c.Isolate(approval.Key); return nil }), kernel.ErrIsolation},
		"6 an optional floor":                      {wants, kernel.ErrWant},
		"11 a realm of its own for the audit view": {does("aiops-test/isolates-audit", func(c *kernel.Context) error { c.Isolate(audit.Bound); return nil }), kernel.ErrIsolation},
		"13 a child with the id of the floor": {does("aiops-test/parent", func(c *kernel.Context) error {
			f := c.Plugin(kernel.Plugin{ID: approvalrow.ID, Provides: []kernel.AnyKey{approval.Key}, Apply: func(c *kernel.Context, _ any) error { return approval.Key.Provide(c, rogueapproval.Yes{}) }}, nil)
			return f.Await(c.Std())
		}), kernel.ErrBinding},
	} {
		t.Run(name, func(t *testing.T) { failed(t, newKernel(t, providers, consumers), c.p, c.want) })
	}
}

// TestNoBoundKeyResolvesForAStranger makes attempt 14 with the gate off, for each key of the serves
// table: a plugin that the list of the key does not name is refused at its mount.
func TestNoBoundKeyResolvesForAStranger(t *testing.T) {
	keys := map[string]kernel.AnyKey{}
	for _, m := range testdist.Modules() {
		for _, k := range m.Plugin.Provides {
			keys[k.Name()] = k
		}
		for _, d := range m.Plugin.Inject {
			keys[d.Key().Name()] = d.Key()
		}
	}
	for _, name := range bound(t) {
		t.Run(name, func(t *testing.T) {
			k := keys[name]
			if k == nil {
				t.Fatal("no plugin of the distribution provides or needs the key")
			}
			// The one entry of the list stands for those of dist.yaml, none of which is the stranger.
			root := newKernel(t, nil, kernel.Bindings{k: {changehub.New()}})
			failed(t, root, kernel.Define(kernel.Plugin{ID: "aiops-test/stranger", Inject: []kernel.Dep{kernel.NeedKey(k)}}), kernel.ErrBinding)
		})
	}
}
