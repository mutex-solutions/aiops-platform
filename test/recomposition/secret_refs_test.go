// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/loader"
	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	refsdef "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The loader and config-refs read what the launcher puts in a row with a secret reference
// (ADR-064 decision 38): the row that a generation without a resolver refused is FAILED
// with the launcher's reason, and in the one that composes the resolver it waits, as does
// a row of an artifact, until the resolver's own row registers, and then runs. The loader,
// config-refs and the kernel are the real ones; what the launcher makes is pinned in boot.
func TestRowsWithSecretRefsWaitForTheComposedResolver(t *testing.T) {
	got := make(chan string, 8)
	asked := make(chan string, 8)
	entries := map[string]kernel.Entry{}
	reader := kernel.Define(kernel.Plugin{ID: "t/reader", Apply: func(c *kernel.Context, cfg any) error {
		got <- cfg.(map[string]any)["password"].(string)
		return nil
	}})
	resolver := kernel.Define(kernel.Plugin{ID: "t/secrets", Inject: []kernel.Dep{kernel.Need(refsdef.ResolversKey)}, Apply: func(c *kernel.Context, _ any) error {
		return refsdef.ResolversKey.Of(c).Register(c, "secret", func(_ context.Context, e kernel.Entry, origin, name string) (string, error) {
			asked <- fmt.Sprintf("%t %s/%s", e == entries["t/reader"], origin, name)
			return "value-of-" + name, nil
		})
	}})
	root := kerneltest.New(t)
	// The entry of a plugin, as the launcher reads it: from a copy of its value.
	probe := reader
	probe.Apply = func(c *kernel.Context, _ any) error { entries["t/reader"], _ = kernel.EntryOf(c); return nil }
	kerneltest.Mount(root, probe)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}

	l, launcher := launchfake.New()
	l.RoleName = launch.RoleAll
	l.Keys = map[string]kernel.AnyKey{configrefs.ReadyKey.Name(): configrefs.ReadyKey}
	l.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return root.Notify(context.Background(), k) }
	row := func(id, parent, origin, refused string) loaderdef.EntrySpec {
		s := loaderdef.EntrySpec{ID: id, Plugin: "t/reader", Parent: parent, Enabled: true, Inject: []string{"configRefsReady"},
			Config: map[string]any{"password": launch.Ref{Scheme: "secret", Name: id, Entry: entries["t/reader"], Origin: origin, Refused: refused}}}
		if refused == "" {
			s.Intercept = map[string]any{"configRefsReady": map[string]any{"secret": true}}
		}
		return s
	}
	var ld loaderdef.Loader
	user := kernel.Define(kernel.Plugin{ID: "t/user", Inject: []kernel.Dep{kernel.Need(loaderdef.Key)},
		Apply: func(c *kernel.Context, _ any) error { ld = loaderdef.Key.Of(c); return nil }})
	const reason = "no resolver of `secret` is composed"
	for _, m := range []struct {
		p   kernel.Plugin
		cfg any
	}{
		{launcher, nil}, {configrefs.Plugin, map[string]any{"maxFileBytes": int64(64)}},
		{loader.New(), loader.Config{Rows: []loaderdef.EntrySpec{row("own", "", "", reason)}, Batch: root.Batch,
			Plugins: map[string]kernel.Plugin{"t/reader": reader, "t/secrets": resolver}}},
		{user, nil},
	} {
		if err := root.Plugin(m.p, m.cfg).Await(t.Context()); err != nil {
			t.Fatalf("%s: %v", m.p.ID, err)
		}
	}
	state := func(id string, want kernel.State) {
		t.Helper()
		_ = root.Settle(t.Context()) // the error of a row that failed
		if e, ok := ld.Locate(id); !ok || e.State != want {
			t.Fatalf("row %q is %v, want %s", id, e.State, want)
		}
	}
	state("own", kernel.Failed)
	ins, err := root.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if text := fmt.Sprintf("%+v", ins.Fibers); !strings.Contains(text, reason) {
		t.Errorf("no fiber failed with the launcher's reason: %s", text)
	}

	pack := loaderdef.EntrySpec{ID: "pack", Plugin: loaderdef.GroupPlugin, Origin: "acme/pack", Enabled: true}
	apply := func(ops ...loaderdef.Op) {
		t.Helper()
		if _, err := ld.Apply(t.Context(), ops); err != nil {
			t.Fatal(err)
		}
	}
	apply(loaderdef.Op{Kind: loaderdef.OpUpdate, Entry: row("own", "", "", "")},
		loaderdef.Op{Kind: loaderdef.OpCreate, Entry: pack}, loaderdef.Op{Kind: loaderdef.OpCreate, Entry: row("pack:in", "pack", "acme/pack", "")})
	state("own", kernel.Pending)
	state("pack:in", kernel.Pending)
	apply(loaderdef.Op{Kind: loaderdef.OpCreate, Entry: loaderdef.EntrySpec{ID: "secrets", Plugin: "t/secrets", Enabled: true}})
	state("own", kernel.Active)
	state("pack:in", kernel.Active)
	have := map[string]bool{<-got: true, <-got: true, <-asked: true, <-asked: true}
	for _, want := range []string{"value-of-own", "value-of-pack:in", "true /own", "true acme/pack/pack:in"} {
		if !have[want] {
			t.Errorf("the rows got and the resolver was asked %v, without %q", have, want)
		}
	}
}
