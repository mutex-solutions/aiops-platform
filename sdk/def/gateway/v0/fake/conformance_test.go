// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func mount(t *testing.T) (*fake.Fake, *conformance.Env) {
	f, p := fake.New()
	root := kerneltest.New(t)
	env := &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Settle: f.Settle, SetKeys: f.SetKeys, SetReplicas: f.SetReplicas}
	deftest.Active(t, env.Provider)
	return f, env
}

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env { _, env := mount(t); return env })
}

// Requests before a render share it, and Asked says that it is not made yet.
func TestTwoRequestsRenderOnce(t *testing.T) {
	f, env := mount(t)
	_, _, v := deftest.Consume(t, env.Root, gateway.Key)
	for range 2 {
		if err := v.Render(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if !f.Asked() {
		t.Error("a render that was asked for does not wait")
	}
	f.Settle()
	f.Settle()
	if got := f.Renders(); !slices.Equal(got, []string{"render-1"}) || f.Asked() {
		t.Errorf("two requests made %q, and that one waits is %t; want one render", got, f.Asked())
	}
}
