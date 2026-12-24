// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		launcher, lp := launchfake.New()
		root := kerneltest.New(t)
		kerneltest.Mount(root, lp)
		env := &conformance.Env{Root: root, Drained: launcher.Registration()}
		env.Provider = root.Plugin(launchfake.Registers(p, kek.Key, f.Drained), nil)
		deftest.Active(t, env.Provider)
		return env
	})
}
