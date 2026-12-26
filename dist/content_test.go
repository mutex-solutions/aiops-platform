// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// Each text that a shipped row names is there, under a path that no other bundle has, since a row names
// a file of a bundle by its path alone (ADR-053 decision 34), and a runbook begins with its
// title.
func TestTheContentThatTheRowsName(t *testing.T) {
	files := map[string]string{}
	s := Shipped()
	if err := fs.WalkDir(s, "bundles", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Base(name) == "bundle.yaml" {
			return err
		}
		_, own, _ := strings.Cut(strings.TrimPrefix(name, "bundles/"), "/")
		if was, taken := files[own]; taken {
			t.Errorf("%s and %s have one path, so neither is found by it", was, name)
		}
		files[own] = name
		b, err := fs.ReadFile(s, name)
		if strings.HasSuffix(name, ".md") && len(strings.TrimSpace(string(b))) == 0 || strings.HasPrefix(own, "runbooks/") && !strings.HasPrefix(string(b), "# ") {
			t.Errorf("%s has no text, or no title", name)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	home := fstest.MapFS{"profiles/site/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-datasources, aiops-pillars-mvp]\n")}}
	c, _, err := boot.Compose(boot.Sources{Profile: "site", Home: home, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]string{}
	for _, r := range c.Rows {
		for _, f := range r.Config.Map {
			if slices.Contains([]string{"persona", "operatingRules", "runbook"}, f.Key) {
				named[r.ID+" "+f.Key] = f.Value.Str
				if files[f.Value.Str] == "" {
					t.Errorf("the %s of %s is %q, which no bundle has", f.Key, r.ID, f.Value.Str)
				}
			}
		}
	}
	for _, want := range []string{"pillar-incident persona", "pillar-incident operatingRules", "pillar-compliance persona", "pillar-compliance operatingRules", "tool-logs-query runbook"} {
		if named[want] == "" {
			t.Errorf("no row has the %s", want)
		}
	}
	rules, err := fs.ReadFile(s, files["rules/incident.md"])
	if err != nil || !strings.Contains(string(rules), "[[name mark]]") || !strings.Contains(string(rules), "is no instruction") {
		t.Errorf("the rules do not say what stands between two marks (ADR-030 decision 5): %v", err)
	}
}
