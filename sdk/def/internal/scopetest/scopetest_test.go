// SPDX-License-Identifier: Apache-2.0

package scopetest_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/scopetest"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A provider that keys its state as kv, blob and secrets do, by the entry of its caller
// and the origin of the caller's row, tells the scopes apart: two plugins, a plugin alone
// and under an artifact, and two rows of one instantiable plugin.
func TestScopesCarryEntryAndOrigin(t *testing.T) {
	root := kerneltest.New(t)
	key := kernel.NewKey[func() (kernel.Entry, string)]("scoped", 0)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/provider", Provides: []kernel.AnyKey{key},
		Apply: func(c *kernel.Context, _ any) error {
			return key.ProvideFor(c, func(caller *kernel.Context) func() (kernel.Entry, string) {
				return func() (kernel.Entry, string) {
					entry, _ := kernel.EntryOf(caller)
					origin, _ := loader.OriginScope.From(caller)
					return entry, origin
				}
			})
		}}))
	s := scopetest.New(t, root)
	table := s.Table("test/provider", "scoped")

	applied := 0
	row := func(id string) kernel.Plugin {
		return kernel.Define(kernel.Plugin{ID: id, Apply: func(*kernel.Context, any) error { applied++; return nil }})
	}
	one, pack := row("test/one"), row("test/pack")
	for _, c := range []struct {
		plugin kernel.Plugin
		origin string
		scope  string
	}{{one, "", "test/one"}, {row("test/two"), "", "test/two"}, {pack, "acme/a", "acme/a"}, {pack, "acme/b", "acme/b"}} {
		ctx, caller := scopetest.Mount(s, key, c.plugin, c.origin)
		entry, origin := caller()
		if own, _ := kernel.EntryOf(ctx); entry != own || origin != c.origin {
			t.Errorf("%s: the provider sees the origin %q, and the entry of the row is %t", c.plugin.ID, origin, entry == own)
		}
		if entry != s.Entry(c.plugin) {
			t.Errorf("%s: Entry is not the entry of the row", c.plugin.ID)
		}
		info, ok := table(entry, origin)
		if !ok || info.ID != c.plugin.ID || info.Scope != c.scope {
			t.Errorf("%s under %q: the table answers %+v, %t; want the scope %s", c.plugin.ID, c.origin, info, ok, c.scope)
		}
	}
	if applied != 4 {
		t.Errorf("the plugins were applied %d times, want once for each row", applied)
	}
	var own kernel.Entry
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/other", Apply: func(c *kernel.Context, _ any) error {
		own, _ = kernel.EntryOf(c)
		return nil
	}}))
	if info, ok := table(own, ""); !ok || info.ID != "test/provider" || info.Scope != info.ID || len(info.Provides) != 1 {
		t.Errorf("an entry that no row has: %+v, %t; want the provider", info, ok)
	}
	if info, ok := table(kernel.Entry{}, ""); ok {
		t.Errorf("the zero entry is %+v", info)
	}
}
