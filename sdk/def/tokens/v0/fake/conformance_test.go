// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, role string) *conformance.Site {
		f, p := fake.New()
		if role == "edge" {
			f, p = fake.NewOnEdge()
		}
		root := kerneltest.New(t)
		s := &conformance.Site{Root: root, Provider: root.Plugin(p, nil), Advance: f.Advance, Suspend: f.Suspend, Raised: func(topic string) (out []string) {
			for _, r := range f.Raised() {
				if r.Topic == topic {
					out = append(out, r.Tenant+" "+r.Object)
				}
			}
			return out
		}}
		deftest.Active(t, s.Provider)
		return s
	})
}
