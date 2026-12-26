// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The Slack bundles are for an operator to enable: no shipped profile lists one, no other bundle has a row
// of one, and the plugin of each row is in the release table (00-decisions.md section 2.4, W13;
// 08-profiles-roadmap-adrs.md L22).
func TestTheSlackBundlesAreOptional(t *testing.T) {
	rows := map[string][]string{
		"aiops-chatops-slack":     {"approval-surface-slack", "chat-commands-slack", "chat-surface-slack", "identity-link-slack", "notifier-slack"},
		"aiops-chatops-slack-cli": {"command-slack"},
	}
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	read := func(pattern string) map[string]string {
		t.Helper()
		out := map[string]string{}
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %q, %v", pattern, files, err)
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out[filepath.Base(filepath.Dir(f))] = string(raw)
		}
		return out
	}
	for name, text := range read("profiles/*/profile.yaml") {
		if strings.Contains(text, "slack") {
			t.Errorf("the profile %s names Slack", name)
		}
	}
	bundles, plugins := read("bundles/*/bundle.yaml"), regexp.MustCompile(`(?m)^[^#\n]*\bplugin: aiops/([a-z0-9-]*slack[a-z0-9-]*)`)
	for name := range rows {
		if bundles[name] == "" {
			t.Errorf("there is no bundle %s", name)
		}
	}
	for name, text := range bundles {
		var got []string
		for _, m := range plugins.FindAllStringSubmatch(text, -1) {
			got = append(got, m[1])
			if _, ok := reg.Modules["aiops/"+m[1]]; !ok {
				t.Errorf("%s: aiops/%s is not in the release table", name, m[1])
			}
		}
		if slices.Sort(got); !slices.Equal(got, rows[name]) {
			t.Errorf("the bundle %s has the rows %q of Slack, want %q", name, got, rows[name])
		}
	}
}

// A site that lists the bundle behind the others has every row of it up: aiops-base holds what they need.
func TestTheSlackBundleWaitsForNothing(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	home := fstest.MapFS{"profiles/site/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-datasources, aiops-pillars-mvp, aiops-selfhost, aiops-chatops-slack]\n")}}
	c, _, err := boot.Compose(boot.Sources{Profile: "site", Home: home, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
	if a.Refused() {
		t.Fatalf("the site is refused:\n%s", strings.Join(a.Diagnostics(), "\n"))
	}
	for _, id := range []string{"chat-surface-slack", "chat-commands-slack", "notifier-slack", "approval-surface-slack", "identity-link-slack"} {
		if !slices.Contains(a.Graph.Active, id) {
			t.Errorf("the row %s is not active", id)
		}
	}
	for _, w := range a.Warnings {
		if len(w.Rows) > 0 {
			t.Errorf("rows wait: %s", w.Msg)
		}
	}
}
