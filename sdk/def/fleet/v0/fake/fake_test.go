// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Site {
		f, p := fake.New()
		root := kerneltest.New(t)
		return conformance.Site{Root: root, Provider: root.Plugin(p, nil), Advance: f.Advance, Outage: f.Outage, Templates: f.Templates,
			Events: func(tenant string) (out []conformance.Event) {
				for _, e := range f.Events(tenant) {
					out = append(out, conformance.Event{Topic: e.Topic, Notice: fleet.Notice{Object: e.Object, Detail: e.Detail}})
				}
				return out
			}}
	})
}
