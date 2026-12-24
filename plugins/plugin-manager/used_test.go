// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"errors"
	"strings"
	"testing"

	manager "github.com/mutex-solutions/aiops-platform/plugins/plugin-manager"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// An approval is for one purge, whichever process asks: a manager that knows nothing of the one
// before it, as after a restart, finds the ticket used although its time is not over.
func TestAUsedApprovalStaysUsedAcrossARestart(t *testing.T) {
	s := newSite(t)
	ctx, it := as(t.Context(), "ann"), def.PurgeRequest{Scope: conformance.Scope}
	_, _ = s.manager().Purge(ctx, it)
	s.approve()
	if _, err := s.manager().Purge(ctx, it); err != nil {
		t.Fatal(err)
	}
	s.must(errors.Join(s.row.Dispose(t.Context()), s.row.Await(t.Context()))) // Dispose does not wait
	s.must(s.stores.Compose(t.Context(), durablefake.Row{ID: "ledger", Plugin: conformance.Scope, Kinds: []durable.Kind{durable.KindKV}}))
	s.must(s.stores.Compose(t.Context()))
	s.plugin = manager.New() // the value of another process
	s.row = s.root.Plugin(s.plugin, nil)
	if p, err := s.manager().Purge(ctx, it); !errors.Is(err, def.ErrApproval) {
		t.Errorf("the same purge after a restart = %+v, %v; want that it waits for an approval of its own", p, err)
	}
}

// The use of an approval is held from before the purge until its end is known. A purge that failed
// gives it back for the same purge, another one at that time does not get it, and a process that
// ends in between has used it.
func TestTheUseOfAnApprovalIsHeldDuringThePurge(t *testing.T) {
	s := newSite(t)
	ctx, it := as(t.Context(), "ann"), def.PurgeRequest{Scope: conformance.Scope}
	m := s.manager()
	_, _ = m.Purge(ctx, it)
	s.approve()
	name := "plugin-manager/approval/" + s.floor.Tickets("default")[0].ID
	s.must(s.stores.Compose(t.Context(), durablefake.Row{ID: "ledger", Plugin: conformance.Scope, Kinds: []durable.Kind{durable.KindKV}}))
	if _, err := m.Purge(ctx, it); !errors.Is(err, operations.ErrRefused) {
		t.Fatalf("a purge of a scope in use: %v", err)
	}
	if n := s.uses.Held("default", name); n != 0 {
		t.Errorf("a purge that failed holds %d uses of its approval", n)
	}
	s.must(s.stores.Compose(t.Context()))
	if _, err := m.Purge(ctx, it); err != nil {
		t.Errorf("the same purge once the row is gone: %v", err)
	}
	if n := s.uses.Held("default", name); n != 1 {
		t.Errorf("the purge holds %d uses of its approval; want the one", n)
	}

	// The peer is another process, which has the ticket and is not at its end.
	s = newSite(t)
	m = s.manager()
	_, _ = m.Purge(ctx, it)
	s.approve()
	_, p := s.uses.Peer()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/other", Inject: []kernel.Dep{kernel.Need(limiter.Key)}, Apply: func(c *kernel.Context, _ any) error {
		_, err := limiter.Key.Of(c).Acquire(c, tenantsfake.As(t.Context(), "default"), limiter.Request{Name: "plugin-manager/approval/" + s.floor.Tickets("default")[0].ID, Amount: 1, Limit: 1, Keep: true})
		return err
	}}))
	if _, err := m.Purge(ctx, it); !errors.Is(err, def.ErrApproval) {
		t.Errorf("a purge beside the one of another process: %v; want ErrApproval", err)
	}

	s = newSite(t, "limiter")
	m = s.manager()
	_, _ = m.Purge(ctx, it)
	if _, err := m.Purge(ctx, it); !errors.Is(err, def.ErrApproval) || !strings.Contains(err.Error(), "serves limiter") {
		t.Errorf("a purge with no limiter: %v", err)
	}
}
