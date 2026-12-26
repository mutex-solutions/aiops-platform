// SPDX-License-Identifier: Apache-2.0

package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// In the context of a plugin process On gives the listener to the Elsewhere that the host put
// there, with the hook, the stage and the func as it is, and an error of it fails the plugin
// (ADR-041 decision 35, the addition of 2026-12-24). Outside of that context nothing changes.
func TestAListenerIsAskedElsewhere(t *testing.T) {
	type given struct {
		hook, stage string
		fn          any
	}
	plugin := kernel.Define(kernel.Plugin{ID: "acme/freeze", Hooks: []kernel.HookUse{gates.Use("policy")},
		Apply: func(c *kernel.Context, _ any) error { gates.On(c, "policy", says(deny)); return nil }})
	for _, refuses := range []error{nil, errors.New("the kernel refuses the listener")} {
		var got []given
		root := kerneltest.New(t)
		f := root.Context().Intercept(gate.ElsewhereKey, gate.Elsewhere(func(_ *kernel.Context, hook, stage string, fn any) error {
			got = append(got, given{hook, stage, fn})
			return refuses
		})).Plugin(plugin, nil)
		_ = f.Await(t.Context())
		st, _ := f.State(t.Context())
		if want := map[bool]kernel.State{true: kernel.Active, false: kernel.Failed}[refuses == nil]; st != want {
			t.Errorf("with the answer %v the plugin is %s, want %s", refuses, st, want)
		}
		if len(got) != 1 || got[0].hook != "approval/gates" || got[0].stage != "policy" {
			t.Fatalf("the host was given %+v", got)
		}
		if v, err := got[0].fn.(func(context.Context, request) (verdict, error))(t.Context(), request{}); v != deny || err != nil {
			t.Errorf("the listener answers %v, %v", v, err)
		}
		if refuses != nil {
			ss, _ := root.Snapshots(t.Context())
			if !strings.Contains(ss[len(ss)-1].Error, "gate approval/gates: the kernel refuses the listener") {
				t.Errorf("the plugin failed with %q", ss[len(ss)-1].Error)
			}
		}
	}
}
