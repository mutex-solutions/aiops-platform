// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/paging has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, Tell: f.Tell, Later: f.Later, Beat: f.Beat, Lines: f.Lines, Told: func(tenant, topic string) (n int) {
			for _, e := range f.Told() {
				if e.Tenant == tenant && e.Topic == topic {
					n++
				}
			}
			return n
		}}), root
	})
}

// The pager passes the obligations half: page, acknowledge and escalate with nobody to ring.
func TestObligations(t *testing.T) {
	for name, monitor := range map[string]bool{"plain": false, "with a monitor": true} {
		t.Run(name, func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				root := kerneltest.New(t)
				steps := []string{"first", "second"}
				p, plugin := fake.NewPager("pager", monitor, map[string][]string{"night": steps})
				return conformance.Contribution(root.Plugin(plugin, nil), conformance.Known{Policy: "night", Steps: steps, Lapse: p.Lapse, Answer: p.Answer, Rang: p.Rang}), root
			})
		})
	}
}

// plugin check knows nothing of a provider: the cases that need no policy run.
func TestObligationsOfAStranger(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, plugin := fake.NewPager("pager", false, nil)
		return conformance.Contribution(root.Plugin(plugin, nil)), root
	})
}

// The generated two-tenant test asks every provider once for each tenant.
func TestDrive(t *testing.T) {
	f, p := fake.New()
	_, plugin := fake.NewPager("pager", false, map[string][]string{"driven": {"first"}})
	kerneltest.Mount(kerneltest.New(t), p, plugin)
	for _, tenant := range []string{"acme", "globex"} {
		if err := f.Drive(tenantsfake.As(t.Context(), tenant)); err != nil {
			t.Error(err)
		}
	}
}
