// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	core "github.com/mutex-solutions/aiops-platform/plugins/durable/internal/core"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// outboxEntries are the manifest entries of a provider of events.
func outboxEntries(t testing.TB) []any {
	t.Helper()
	entries, err := sd.Spec{DefinitionOwned: []sd.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// ADR-064 decisions 12 and 28: a provider holds the namespace of its definition from the
// time that its row is mounted until the commit that takes the row out of the composition.
func TestAProviderHoldsTheNamespaceUntilItsRowIsGone(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "acme/relay", Provides: []string{"events"}, Durable: launch.Durable{Entries: outboxEntries(t)}})
	want := func(what string, states ...string) {
		t.Helper()
		var got []string
		for _, o := range l.mem.Owned() {
			got = append(got, fmt.Sprintf("%s %s %s", o.Key, o.PluginID, o.State))
		}
		if !slices.Equal(got, states) {
			t.Errorf("%s: %q, want %q", what, got, states)
		}
	}
	want("before a provider is mounted")
	l.operate(reload.RolledBack, l.mount(""))
	want("after a restoration", "events acme/relay detached")
	l.operate(reload.Passed, l.mount(""))
	want("after a commit", "events acme/relay active")
	disabled := l.mount("")
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: disabled})
	l.operate(reload.RolledBack, nil)
	want("while the row is disabled", "events acme/relay active")
	l.operate(reload.Passed, nil)
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	l.operate(reload.RolledBack, nil)
	want("after the row is gone", "events acme/relay detached")
	l.operate(reload.Passed, l.mount(""))
	want("after the row is back", "events acme/relay active")
}

// ADR-064 decision 28: a scope that no row has is detached. Of an artifact that did not compose nobody
// can read the rows, which are of its own plugin or of an instantiable one of the distribution (ADR-047
// decision 11), so those two scopes stay, and no other: a plugin that is gone loses its rights at once.
// What a restored candidate brought is detached whatever did not compose.
func TestAnUncomposedArtifactKeepsOnlyTheScopesOfItsRows(t *testing.T) {
	relay := func(id string) launch.ModuleInfo {
		return launch.ModuleInfo{ID: id, Provides: []string{"events"}, Durable: launch.Durable{Entries: outboxEntries(t)}}
	}
	scoped := launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")}
	for name, c := range map[string]struct {
		plugin     launch.ModuleInfo
		uncomposed []string
		restored   bool // the operation that mounted the row is rolled back
		want       string
	}{
		"of its own plugin":                     {relay("acme/pack"), []string{"acme/pack"}, false, "active"},
		"of its own plugin, once it is removed": {relay("acme/pack"), nil, false, "detached"},
		"of its own plugin, restored":           {relay("acme/pack"), []string{"acme/pack"}, true, "detached"},
		"of another artifact":                   {relay("acme/relay"), []string{"acme/pack"}, false, "detached"},
		"of a provider of the distribution":     {relay("aiops/relay"), []string{"acme/pack"}, false, "detached"},
		"of a plugin that it may instantiate":   {scoped, []string{"acme/pack"}, false, "active"},
		"of one, restored":                      {scoped, []string{"acme/pack"}, true, "detached"},
		"of one, with nothing broken":           {scoped, nil, false, "detached"},
	} {
		t.Run(name, func(t *testing.T) {
			l := leadRows(t, c.plugin)
			committed := composition.Generation{Scope: composition.ScopeProcess, Uncomposed: c.uncomposed}
			l.comp.Commit(committed)
			if c.restored {
				l.operate(reload.RolledBack, l.mount(""))
			} else {
				l.operate(reload.Passed, l.mount(""))
				l.comp.Commit(committed)
				l.operate(reload.RolledBack, nil)
			}
			other := map[string]string{"active": "detached", "detached": "active"}[c.want]
			if !l.mem.Holds(c.plugin.ID, c.want) || l.mem.Holds(c.plugin.ID, other) {
				t.Errorf("the scope %s is not %s", c.plugin.ID, c.want)
			}
			for _, o := range l.mem.Owned() {
				if o.State != c.want {
					t.Errorf("%+v, want it %s", o, c.want)
				}
			}
		})
	}
}

// A declaration names the namespace that this binary holds, or nothing is made for it.
func TestDefinitionOwnedDeclarationIsHeldToTheDefinition(t *testing.T) {
	entry := outboxEntries(t)[0].(map[string]any)
	if _, err := core.ParseDeclarations("acme/relay", "", "", "site_", []any{entry}); err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]any{"key": "kv", "name": "other", "version": int64(2), "digest": "x"} {
		forged := maps.Clone(entry)
		forged[field] = value
		if d, err := core.ParseDeclarations("acme/relay", "", "", "site_", []any{forged}); err == nil {
			t.Errorf("%s %v was accepted: %+v", field, value, d)
		}
	}
}
