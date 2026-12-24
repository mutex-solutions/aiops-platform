// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"testing"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// condition is the case of a plugin that finds a condition by itself: one condition has one
// incident, of its tenant alone, until it is over.
func condition(t *testing.T, e *Env, v incidents.Incidents) {
	acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	disk, root := ref(t, "control:workload-04"), ref(t, "control:workload-01")
	opening := incidents.Opening{Key: disk, Pillar: "compliance", Title: "A control fails", Priority: "P3", Basis: "a finding"}
	opens := func(ctx context.Context, o incidents.Opening) string {
		t.Helper()
		id, err := v.Open(ctx, o)
		if err != nil || id == "" {
			t.Fatalf("incidents/condition: Open on %s: %q, %v", o.Key, id, err)
		}
		return id
	}
	over := func(ctx context.Context) {
		t.Helper()
		if err := v.Resolve(ctx, disk, "it is over"); err != nil {
			t.Fatalf("incidents/condition: Resolve: %v", err)
		}
	}
	over(acme) // with no incident it does nothing
	first := opens(acme, opening)
	if on, err := v.On(acme, disk); err != nil || on.ID != first {
		t.Errorf("incidents/condition: the incident on the key is %+v, %v; want %s", on, err, first)
	}
	if again := opens(acme, opening); again != first {
		t.Errorf("incidents/condition: the condition that is there still has the incident %s and then %s", first, again)
	}
	other := opening
	other.Key = root
	if opens(acme, other) == first {
		t.Error("incidents/condition: two conditions have one incident")
	}
	opens(globex, opening)
	over(globex)
	if on, err := v.On(acme, disk); err != nil || on.ID != first {
		t.Errorf("incidents/condition: another tenant resolved the incident: %+v, %v", on, err)
	}
	over(acme)
	over(acme)
	if on, err := v.On(acme, disk); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("incidents/condition: once it is over the incident on the key is %+v, %v; want ErrNotFound", on, err)
	}
	if opens(acme, opening) == first {
		t.Error("incidents/condition: a condition that comes back has the incident that is resolved")
	}
	if _, err := v.Open(acme, incidents.Opening{Key: disk}); !errors.Is(err, incidents.ErrOpening) {
		t.Errorf("incidents/condition: an opening with no title: %v, want ErrOpening", err)
	}
	each := func(ctx context.Context, want error, when string) {
		t.Helper()
		_, err := v.Open(ctx, opening)
		for _, err := range []error{err, v.Resolve(ctx, disk, "it is over")} {
			if !errors.Is(err, want) {
				t.Errorf("incidents/condition: %s: %v, want %v", when, err, want)
			}
		}
	}
	each(t.Context(), tenants.ErrNoTenant, "with no handle")
	deftest.Dispose(t, e.Root, e.Provider)
	each(acme, kernel.ErrInactive, "after the provider was disposed")
}
