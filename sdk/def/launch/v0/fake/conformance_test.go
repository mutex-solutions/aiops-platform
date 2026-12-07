// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// marked are the cases of the suite that fail on the fake, by name (ADR-063 decision 29).
var marked = expectfail.Set{
	"launch.O14 the parts that reach a container runtime answer ErrNotCarried where the launcher carries none": "D3's next commit: the parts of launch 0.5 are stand-ins that answer not built",
}

// The fake passes the suite that the launcher passes. Its catalog holds the
// consumer, the eight launch keys and sidecars, Compose returns one composition, and
// the recheck notifies sidecars on the root, as boot's does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, s conformance.Setup) (*kernel.Root, func()) {
		marked.Case(t)
		l, p := fake.New()
		l.ProfileName, l.RoleName, l.Argv, l.Flags, l.Environment = s.Profile, s.Role, s.Args, s.Flags, s.Env
		l.In, l.Out, l.ErrOut, l.WorkDir = s.Stdin, s.Stdout, s.Stderr, s.Dir
		l.Switches = map[string]bool{}
		for _, n := range s.Switches {
			l.Switches[n] = true
		}
		l.Modules = []launch.CatalogEntry{{ID: s.Consumer.ID}}
		l.Keys = map[string]kernel.AnyKey{s.Sidecars.Name(): s.Sidecars}
		for _, k := range []kernel.AnyKey{launch.ProfileContextKey, launch.CatalogKey, launch.CmdlineKey,
			launch.ReadyKey, launch.KillSwitchesKey, launch.AppExitKey, launch.RemoteHandshakeKey, launch.SidecarsRecheckKey} {
			l.Keys[k.Name()] = k
		}
		c := launch.Composition{Rows: []launch.Row{{ID: "a", Plugin: s.Consumer.ID, Enabled: true}}, Digest: launch.Digest{1}}
		l.ComposeFn = func(context.Context) (launch.Composition, error) { return c, nil }
		root := kerneltest.New(t)
		l.RecheckFn = func() error { return root.Notify(context.Background(), s.Sidecars) }
		f := root.Plugin(p, nil)
		deftest.Active(t, f)
		l.Boot()
		return root, func() { deftest.Dispose(t, root, f) }
	})
}
