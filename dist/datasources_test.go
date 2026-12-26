// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The default connector pack has the two query rows and the three read tools, each enabled in the
// roles of tools and none required, and the gate of admission takes them in a server profile
// (00-decisions.md section 4.4). aiops-only disables what a site has no store for: a tool whose key
// nobody provides then waits, and refuses no boot.
func TestAiopsDatasources(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, patch := range map[string]string{
		"with every store": "[]\n",
		"with a metrics store alone": "- {id: metrics-query-http, config: {endpoint: \"https://metrics.example.internal\"}}\n" +
			"- {id: logs-query-http, enabled: false}\n- {id: tool-traces-query, enabled: false}\n",
	} {
		home := fstest.MapFS{"profiles/site/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-datasources, aiops-selfhost]\n")},
			"profiles/site/aiops.patch.yml": {Data: []byte(patch)}}
		c, warnings, err := boot.Compose(boot.Sources{Profile: "site", Home: home, Bundles: Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%s: %v %v", name, err, warnings)
		}
		var got []string
		for _, r := range c.Rows {
			if !slices.Contains([]string{"metrics-query-http", "logs-query-http", "tool-metrics-query", "tool-logs-query", "tool-traces-query"}, r.ID) {
				continue
			}
			got = append(got, r.ID)
			if r.Plugin != "aiops/"+r.ID || r.Required || !slices.Equal(r.Roles, []boot.Role{"api", "worker"}) {
				t.Errorf("%s: the row %s is %+v", name, r.ID, r.Row)
			}
			if off := patch != "[]\n" && (r.ID == "logs-query-http" || r.ID == "tool-traces-query"); r.Enabled == off {
				t.Errorf("%s: the row %s is enabled: %v", name, r.ID, r.Enabled)
			}
		}
		if len(got) != 5 {
			t.Errorf("%s: the profile has the rows %q of the pack, want five", name, got)
		}
		a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
		if a.Refused() || len(a.Gate.Detached) > 0 {
			t.Errorf("%s: the gate refuses the profile or detaches %v:\n%v", name, a.Gate.Detached, a.Diagnostics())
		}
	}
}

// The dump says which row covers which capability, and names for each tool of the release the signal that
// its code states (08-profiles-roadmap-adrs.md section 1.5). There is no descriptor, so this holds the two
// together.
func TestTheCoverageOfAProfileIsThatOfItsTools(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	for _, profile := range []string{"self-host-full", "aiops-only"} {
		c, _, err := boot.Compose(boot.Sources{Profile: profile, Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
		if err != nil {
			t.Fatal(err)
		}
		dump := boot.RenderDump(boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryRender, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil))
		covered := map[string]string{} // by row
		for _, line := range strings.Split(dump, "\n") {
			signal, rows, ok := strings.Cut(line, ", read by a tool: ")
			if ok {
				for _, r := range strings.Split(rows, ", ") {
					id, _, _ := strings.Cut(r, " (")
					covered[id] = signal
				}
			}
		}
		tools := 0
		for _, r := range c.Rows {
			if !r.Enabled || !slices.Contains(reg.Modules[r.Plugin].Registers, "tools") {
				continue
			}
			tools++
			want := ""
			err := fs.WalkDir(os.DirFS("../plugins/"+strings.TrimPrefix(r.Plugin, "aiops/")), ".", func(at string, e fs.DirEntry, err error) error {
				if err != nil || e.IsDir() || !strings.HasSuffix(at, ".go") || strings.HasSuffix(at, "_test.go") {
					return err
				}
				b, err := os.ReadFile("../plugins/" + strings.TrimPrefix(r.Plugin, "aiops/") + "/" + at)
				if m := regexp.MustCompile(`Signal:\s+tools\.(Metrics|Logs|Traces|Profiles)\b`).FindSubmatch(b); m != nil {
					want = strings.ToLower(string(m[1]))
				}
				return err
			})
			if err != nil || covered[r.ID] != want {
				t.Errorf("%s: the dump has the tool %s under %q and its code states %q, %v", profile, r.ID, covered[r.ID], want, err)
			}
		}
		if tools < 7 || covered["tool-metrics-query"] != "metrics" || covered["tool-logs-query"] != "logs" || covered["tool-traces-query"] != "traces" {
			t.Errorf("%s has %d tools and covers %v", profile, tools, covered)
		}
	}
}
