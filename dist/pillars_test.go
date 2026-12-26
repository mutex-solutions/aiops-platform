// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// aiops-pillars-mvp holds each pillar as a group that waits for the registry which feeds it, with the
// rows that it alone uses, and the release admits them under its bindings (00-decisions.md section
// 2.1 row 12; 05-c3-pillars.md section 2).
func TestThePillarsAreGroupsOfRows(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	home := fstest.MapFS{"profiles/site/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-pillars-mvp]\n")}}
	c, _, err := boot.Compose(boot.Sources{Profile: "site", Home: home, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range c.Rows {
		if !strings.HasPrefix(r.ID, "pillar-") {
			continue
		}
		got = append(got, r.ID)
		group, roles, waits := r.Parent == "", []boot.Role{"api", "worker"}, []string{"signals"}
		if incident := strings.HasPrefix(r.ID, "pillar-incident"); incident && group {
			waits = []string{"signals", "tools"}
		} else if incident {
			roles = roles[1:] // its tools and its executor work for a job
		}
		if !r.Enabled || r.Required || !slices.Equal(r.Roles, roles) || group != (r.Plugin == "core:group") || group != slices.Equal(r.Inject, waits) {
			t.Errorf("the row %s is %+v", r.ID, r.Row)
		}
	}
	if want := []string{"pillar-incident", "pillar-incident:tool-change-lookup", "pillar-incident:tool-runbook-fetch", "pillar-incident:tool-kubernetes-read", "pillar-incident:remediation-executor-kubernetes", "pillar-incident:lease-kubernetes", "pillar-change", "pillar-change:signal-ingest-gitops-webhook", "pillar-compliance", "pillar-compliance:signal-ingest-policyreport", "pillar-compliance:compliance"}; !slices.Equal(got, want) {
		t.Errorf("the bundle holds %v, want %v", got, want)
	}
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
	if a.Refused() {
		t.Fatalf("the profile is refused:\n%s", strings.Join(a.Diagnostics(), "\n"))
	}
	for _, r := range a.Admitted.Rows {
		if strings.HasPrefix(r.ID, "pillar-") && r.Denied {
			t.Errorf("the gate turned %s off:\n%s", r.ID, strings.Join(a.Diagnostics(), "\n"))
		}
	}
}

// Every notice that the loop or one of its rows says has words in each pillar that has runs, since the model
// reads bare facts where there are none, and no pillar has words that nobody says.
func TestThePillarsHaveWordsForEachNotice(t *testing.T) {
	says, said := regexp.MustCompile(`\.Say\(("[^"]+"|\w+)`), map[string]bool{}
	for _, dir := range []string{"../plugins", "../sdk/def/agentloop/v0"} {
		if err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}
			b, err := os.ReadFile(name)
			for _, m := range says.FindAllSubmatch(b, -1) {
				what := string(m[1])
				if !strings.HasPrefix(what, `"`) { // a constant of the file
					is := regexp.MustCompile(`(?m)^\s*` + what + `\s*= ("[^"]+")`).FindSubmatch(b)
					if is == nil {
						t.Errorf("%s says a notice by %s, whose text is not in the file", name, what)
						continue
					}
					what = string(is[1])
				}
				said[strings.Trim(what, `"`)] = true
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := slices.Sorted(maps.Keys(said))
	if len(want) < 6 {
		t.Fatalf("the sources say the notices %v alone", want)
	}
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	home := fstest.MapFS{"profiles/site/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-pillars-mvp]\n")}}
	c, _, err := boot.Compose(boot.Sources{Profile: "site", Home: home, Bundles: Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	pillars := 0
	for _, r := range c.Rows {
		if !strings.HasPrefix(r.ID, "pillar-") || field(r.Config, "kinds").Map == nil {
			continue
		}
		var got []string
		for _, f := range field(field(r.Config, "loop"), "notices").Map {
			if strings.TrimSpace(f.Value.Str) != "" {
				got = append(got, f.Key)
			}
		}
		slices.Sort(got)
		if pillars++; !slices.Equal(got, want) {
			t.Errorf("%s has words for %v, want them for %v", r.ID, got, want)
		}
	}
	if pillars != 2 {
		t.Errorf("%d pillars have runs, want 2", pillars)
	}
}

// field is the value of v under key, the zero one where it has none.
func field(v boot.Value, key string) boot.Value {
	for _, f := range v.Map {
		if f.Key == key {
			return f.Value
		}
	}
	return boot.Value{}
}
