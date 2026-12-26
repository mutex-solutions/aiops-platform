// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		root := kerneltest.New(t)
		f, p := fake.New()
		return &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Default: fake.Default, Compose: f.Compose,
			Receive: func(class notifiers.Class, names ...string) { f.Receive(class, names, nil) },
			Away:    func() { f.Receive(notifiers.Incident, nil, routing.ErrAway) }}
	})
}
