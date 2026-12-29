// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that the launcher passes. Its catalog holds the
// consumer, the thirteen launch keys and sidecars, Compose returns one composition, and
// the recheck notifies sidecars on the root, as boot's does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, s conformance.Setup) (*kernel.Root, func()) {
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
			launch.ReadyKey, launch.KillSwitchesKey, launch.AppExitKey, launch.RemoteHandshakeKey, launch.SidecarsRecheckKey,
			launch.ModuleTableKey, launch.ModuleSchemasKey, launch.DrainedKey, launch.AvailabilityRecheckKey, launch.LogTapKey} {
			l.Keys[k.Name()] = k
		}
		l.Box = fake.Box{Summary: conformance.ManifestRead}
		c := launch.Composition{Rows: []launch.Row{{ID: "consumer", Plugin: s.Consumer.ID, Enabled: true, Config: map[string]any{},
			EnabledBy: launch.Layer{Number: 4, Source: "patch:conformance.patch.yml", File: "conformance.patch.yml"},
			ConfigBy:  launch.Layer{Number: 2, Source: "profile:" + s.Profile, File: "profiles/" + s.Profile + "/aiops.patch.yml"}}}, Digest: launch.Digest{1}}
		l.ComposeFn = func(context.Context) (launch.Composition, error) { return c, nil }
		root := kerneltest.New(t, kerneltest.WithConfig(func(cfg *kernel.Config) { cfg.LogHandler = l.LogHandler() }))
		l.RecheckFn = func() error { return root.Notify(context.Background(), s.Sidecars) }
		l.TableFn = func(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
			if entry == (kernel.Entry{}) {
				return launch.ModuleInfo{}, false
			}
			m := s.Module
			if origin != "" {
				m.Scope = origin
			}
			return m, true
		}
		l.ModulesFn = func() []launch.ModuleInfo { return []launch.ModuleInfo{s.Module, {ID: "acme/a"}} }
		l.SchemasFn = func(entry kernel.Entry, origin string) (launch.Schema, bool) {
			return s.Schema, entry != (kernel.Entry{})
		}
		mounted := map[string]launch.MountedModule{}
		l.MountedFn = func() map[string]launch.MountedModule { return mounted }
		apply := s.Consumer.Apply
		s.Consumer.Apply = func(c *kernel.Context, cfg any) error {
			entry, _ := kernel.EntryOf(c)
			mounted["consumer"] = launch.MountedModule{Entry: entry}
			return apply(c, cfg)
		}
		l.DrainFn = func(k kernel.AnyKey, _ launch.DrainedFunc) error {
			if k.Name() != conformance.DurableKey.Name() {
				return errors.New("drained: key " + k.Name() + " is not provided by the caller")
			}
			return nil
		}
		l.AvailabilityRecheckFn = func(k kernel.AnyKey) error {
			if k.Name() != conformance.DurableKey.Name() {
				return errors.New("availabilityRecheck: key " + k.Name() + " is not provided by the caller")
			}
			return root.Notify(context.Background(), k)
		}
		f := root.Plugin(p, nil)
		deftest.Active(t, f)
		deftest.Active(t, root.Plugin(s.Consumer, nil))
		l.Boot()
		return root, func() { deftest.Dispose(t, root, f) }
	})
}
