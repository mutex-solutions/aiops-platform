// SPDX-License-Identifier: Apache-2.0

package content_test

import (
	"testing"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{content.Key}, Provide: func(c *kernel.Context) error { return content.Key.Provide(c, nil) }})
}

// A runbook is for an alert that has one of the values of every label that it names, and the values
// of two alerts do not add up.
func TestWhichAlertsARunbookIsFor(t *testing.T) {
	b := content.Runbook{Match: map[string][]string{"service": {"cart", "shop"}, "cluster": {"prod"}}}
	for what, c := range map[string]struct {
		alerts []map[string]string
		want   bool
	}{
		"both labels":                  {[]map[string]string{{"service": "shop", "cluster": "prod", "env": "x"}}, true},
		"the second alert":             {[]map[string]string{{"service": "pay"}, {"service": "cart", "cluster": "prod"}}, true},
		"one label":                    {[]map[string]string{{"service": "cart"}}, false},
		"another value":                {[]map[string]string{{"service": "cart", "cluster": "dev"}}, false},
		"one label of each of two":     {[]map[string]string{{"service": "cart"}, {"cluster": "prod"}}, false},
		"no alert":                     {nil, false},
		"an alert that has no labels":  {[]map[string]string{nil}, false},
		"an empty value of both sides": {[]map[string]string{{"service": "", "cluster": "prod"}}, false},
	} {
		if got := b.For(c.alerts); got != c.want {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
	}
	for name, want := range map[string]bool{"b/runbooks/x.md": true, "p/n/runbooks/deep/x.md": true, "source:docs/x.md": true, "b/personas/x.md": false, "b/runbooks/x.yaml": false, "source:docs/x.yaml": false, "": false} {
		if got := content.IsRunbook(name); got != want {
			t.Errorf("IsRunbook(%q) = %v", name, got)
		}
	}
	if (content.Runbook{}).For([]map[string]string{{"service": "cart"}}) {
		t.Error("a runbook that names no label is for an alert")
	}
}
