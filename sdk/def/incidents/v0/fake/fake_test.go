// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, seeds []conformance.Seed) *conformance.Env {
		root := kerneltest.New(t)
		_, tp := tenantsfake.New()
		comp, cp := compositionfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp, cp)
		for _, s := range seeds {
			var in fake.Kept
			for _, fp := range s.Fingerprints {
				in = f.Apply(s.Tenant, signals.Placement{Key: s.Key, Fingerprint: fp, Rule: correlator.Open})
			}
			if s.Resolved {
				f.Resolve(s.Tenant, in.ID)
			}
		}
		return &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Composition: comp,
			Investigate: func(ctx context.Context, in incidents.Incident) incidents.Verdict { return f.Investigate(ctx, in) }}
	})
}

// What a test of correlate and of the page rests on: an alert that joins raises an incident and
// never lowers it, one that is over opens none, and one that is known stays where it is.
func TestApply(t *testing.T) {
	f, _ := fake.New()
	key, other := entity.Ref{}, entity.Ref{}
	key, _ = entity.New(entity.Host, "ext", "db01")
	other, _ = entity.New(entity.Storm, "now")
	for i, c := range []struct {
		p    signals.Placement
		want string // the id and the priority
	}{
		{signals.Placement{}, " "},
		{signals.Placement{Key: key, Fingerprint: "a", Rule: correlator.Ended, Priority: "P1"}, " "},
		{signals.Placement{Key: key, Fingerprint: "a", Rule: correlator.Open, Priority: "P3"}, "acme-1 P3"},
		{signals.Placement{Key: key, Fingerprint: "b", Rule: correlator.Join, Priority: "P1"}, "acme-1 P1"},
		{signals.Placement{Key: key, Fingerprint: "c", Rule: correlator.Join, Priority: "P4"}, "acme-1 P1"},
		{signals.Placement{Key: other, Fingerprint: "a", Rule: correlator.Storm, Priority: "P2"}, "acme-1 P1"},
		{signals.Placement{Key: other, Fingerprint: "d", Rule: correlator.Storm, Priority: "P2"}, "acme-2 P2"},
	} {
		if got := f.Apply("acme", c.p); got.ID+" "+got.Priority != c.want {
			t.Errorf("%d: %+v gives %+v, want %q", i, c.p, got, c.want)
		}
	}
	if len(f.Kept("globex")) != 0 {
		t.Error("another tenant has an incident")
	}
}
