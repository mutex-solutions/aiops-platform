// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// outside are the plugins with a schema that lack a need of the convention, and which. A plugin that
// loses one or gets one is changed here and in 03-c3-kernel.md section 3, where the reason is.
var outside = map[string][]string{
	"agent-runs":         {"audit"},
	"audit-chain":        {"sql", "tenants", "audit"},
	"chat-surface-slack": {"tenants"},
	"compliance":         {"tenants"},
	"durable":            {"sql", "tenants", "audit"},
	"events-outbox":      {"sql", "tenants", "audit"},
	"fleet":              {"tenants"},
	"jobs-queue":         {"sql", "tenants", "audit"},
	"kv-postgres":        {"sql", "tenants", "audit"},
	"paging":             {"audit"},
	"plugin-manager":     {"sql", "tenants"},
	"storm-mode":         {"audit"},
	"tenant-directory":   {"tenants"},
	"tenant-lifecycle":   {"sql", "tenants", "audit"},
	"update-check":       {"sql", "tenants", "audit"},
}

// Every plugin with a schema injects sql, tenants and audit, or 03-c3-kernel.md section 3 names it
// among those that do not, with the reason, and it lacks what outside says, no more and no less.
func TestStatefulPluginsFollowTheConvention(t *testing.T) {
	doc, err := os.ReadFile("../../docs/architecture/03-c3-kernel.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, ok := strings.Cut(string(doc), "Every stateful plugin also injects `sql`, `tenants` and `audit`")
	if !ok {
		t.Fatal("03-c3-kernel.md has no convention for a stateful plugin")
	}
	text, _, _ = strings.Cut(text, "\n")
	files, _ := filepath.Glob("../../plugins/*/plugin.yaml")
	stateful, lacks := 0, map[string][]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Uses    []struct{ Key string }
			Durable []map[string]any
		}
		if err := yaml.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if !slices.ContainsFunc(m.Durable, func(e map[string]any) bool { return e["kind"] == "schema" || e["kind"] == "definitionOwned" }) {
			continue
		}
		stateful++
		name := filepath.Base(filepath.Dir(f))
		for _, key := range []string{"sql", "tenants", "audit"} {
			if !slices.ContainsFunc(m.Uses, func(u struct{ Key string }) bool { return u.Key == key }) {
				lacks[name] = append(lacks[name], key)
			}
		}
	}
	for name := range outside {
		if !strings.Contains(text, "`"+name+"`") {
			t.Errorf("%s lacks a need of the convention, and the text does not say why", name)
		}
		if lacks[name] == nil {
			t.Errorf("%s has every need of the convention or no schema, and is held to lack %q", name, outside[name])
		}
	}
	for name, keys := range lacks {
		if !slices.Equal(keys, outside[name]) {
			t.Errorf("%s has a schema and does not inject %q, and is held to lack %q", name, keys, outside[name])
		}
	}
	if stateful < 15 {
		t.Errorf("%d plugins have a schema, fewer than there are", stateful)
	}
}
