// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

// Chains is a namespace that a provider can declare, its SQL names one schema and the constants
// of the package, and a provider executes each function and writes no table.
func TestChainsIsADeclarableNamespace(t *testing.T) {
	entries, err := durable.Spec{DefinitionOwned: []durable.DefinitionOwned{{Key: audit.Key, Namespace: audit.Chains}}}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if e := entries[0].(map[string]any); e["key"] != "audit" || e["name"] != "audit_chain" || e["version"] != int64(1) {
		t.Errorf("the manifest entry is %v", e)
	}
	last := audit.Chains.Steps[len(audit.Chains.Steps)-1].Functions
	for _, c := range []string{audit.Sealed, audit.Platform} {
		if !strings.Contains(last, "'"+c+"'") {
			t.Errorf("no function names %q", c)
		}
	}
	var made, granted []string
	for _, m := range regexp.MustCompile(`CREATE OR REPLACE FUNCTION (\w+)\.(\w+)\(`).FindAllStringSubmatch(last, -1) {
		if m[1] != audit.ChainsName {
			t.Errorf("function %s is made in the schema %s", m[2], m[1])
		}
		made = append(made, m[2])
	}
	for _, f := range audit.Chains.Caller.Execute {
		name, _, _ := strings.Cut(f, "(")
		granted = append(granted, name)
	}
	slices.Sort(made)
	slices.Sort(granted)
	if !slices.Equal(made, granted) {
		t.Errorf("the SQL makes %v and a provider executes %v", made, granted)
	}
	if rights := slices.Compact(slices.Sorted(maps.Values(audit.Chains.Caller.Tables))); !slices.Equal(rights, []string{"SELECT"}) || audit.Chains.Maintain.Tables != nil {
		t.Errorf("a provider has the rights %q on the tables, and its maintenance role %v", rights, audit.Chains.Maintain.Tables)
	}
}
