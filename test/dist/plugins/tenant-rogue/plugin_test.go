// SPDX-License-Identifier: Apache-2.0

package tenantrogue_test

import (
	"context"
	"errors"
	"testing"
	"time"

	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	tenantrogue "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-rogue"
)

// The provider binding lists aiops/tenant-handle alone: a toy plugin of the test
// release that calls the function that provides tenantMint is refused (ADR-064
// decision 7 and decision 43).
func TestProviderBindingRefusesTheToyPlugin(t *testing.T) {
	cfg := kernel.Config{
		LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64,
		Providers: kernel.Bindings{tenants.MintKey: {tenanthandle.Plugin}},
	}
	root, err := kernel.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close(context.Background()) })
	prov := root.Plugin(tenanthandle.Plugin, nil)
	if err := prov.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	f := root.Plugin(tenantrogue.Plugin, nil)
	err = f.Await(t.Context())
	st, _ := f.State(t.Context())
	if st != kernel.Failed || !errors.Is(err, kernel.ErrBinding) {
		t.Fatalf("the toy plugin is %s: %v; want FAILED with ErrBinding", st, err)
	}
}

// With bindings off the toy plugin provides tenantMint as its Apply calls ProvideMint.
func TestUnboundProvidesTenantMint(t *testing.T) {
	root := kerneltest.New(t)
	f := root.Plugin(tenantrogue.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatalf("the toy plugin on an unbound root: %v", err)
	}
}
