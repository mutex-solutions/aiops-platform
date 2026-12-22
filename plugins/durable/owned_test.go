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
