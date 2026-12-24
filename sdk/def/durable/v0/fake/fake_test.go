// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func mountFake(t testing.TB) (*fake.Fake, durable.Durable, durable.Purge, *kernel.Context) {
	t.Helper()
	f, p := fake.New()
	var d durable.Durable
	var pur durable.Purge
	var reg *kernel.Context
	consumer := kernel.Define(kernel.Plugin{ID: "t/durable-consumer",
		Inject: []kernel.Dep{kernel.Need(durable.Key), kernel.Need(durable.PurgeKey)},
		Apply: func(cc *kernel.Context, _ any) error {
			d, pur = durable.Key.Of(cc), durable.PurgeKey.Of(cc)
			return nil
		}})
	registrant := kernel.Define(kernel.Plugin{ID: "t/durable-registrant", Inject: []kernel.Dep{kernel.Need(durable.Key)},
		Apply: func(cc *kernel.Context, _ any) error { reg = cc; return nil }})
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, consumer, registrant)
	return f, d, pur, reg
}

func TestFakeRecordsAppliedVersions(t *testing.T) {
	f, d, _, c := mountFake(t)
	if got := f.AppliedVersion("acme/one"); got != 0 {
		t.Fatalf("AppliedVersion = %d, want 0", got)
	}
	f.SetVersion("acme/one", 3)
	if got := f.AppliedVersion("acme/one"); got != 3 {
		t.Fatalf("AppliedVersion = %d, want 3", got)
	}
	var _ = c
	var _ = d
}

func TestFakeReconcilerReceivesOperationAndScope(t *testing.T) {
	_, d, pur, reg := mountFake(t)
	rec := func(_ context.Context, op durable.Operation, scope string) error {
		if op != durable.OpPurge || scope != "acme/one" {
			t.Fatalf("reconciler got %s %q", op, scope)
		}
		return nil
	}
	if err := d.Declare(reg, durable.KindKV, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := pur.Purge(t.Context(), "acme/one", "default"); err != nil {
		t.Fatalf("Purge = %v", err)
	}
}

func TestFakePurgeWithoutReconcilerNamesTheKind(t *testing.T) {
	f, _, pur, _ := mountFake(t)
	if err := errors.Join(f.Compose(t.Context(), fake.Row{ID: "row", Plugin: "acme/one", Kinds: []durable.Kind{durable.KindKV}}), f.Compose(t.Context())); err != nil {
		t.Fatal(err)
	}
	if _, err := pur.Purge(t.Context(), "acme/one", "default"); !errors.Is(err, durable.ErrNoReconciler) {
		t.Fatalf("Purge = %v, want ErrNoReconciler", err)
	}
}

// A reconciler is called with the handle of the tenant concerned (ADR-064 decision 9), so
// the residue case of a provider's suite runs on the fake.
func TestPurgeCarriesTheHandle(t *testing.T) {
	_, d, pur, reg := mountFake(t)
	got := ""
	if err := d.Declare(reg, durable.KindKV, func(ctx context.Context, _ durable.Operation, _ string) error {
		h, _ := tenants.FromContext(ctx)
		got = h.Tenant()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pur.Purge(t.Context(), "acme/one", "tenant-a"); err != nil || got != "tenant-a" {
		t.Errorf("Purge = %v with the handle of %q, want tenant-a", err, got)
	}
}
