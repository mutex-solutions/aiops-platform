// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The release ships the profile aiops-only: the bundles of 00-decisions.md section 6.3 that the release has,
// with no row of the default telemetry stack. The gate of admission takes it, and no row of it needs a key
// that only a row of aiops-stack or of agent-base provides, so nothing of it waits for the stack that the
// profile does not have.
func TestShipsAiopsOnly(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	composed := func(profile string) boot.Composition {
		c, warnings, err := boot.Compose(boot.Sources{Profile: profile, Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%s: %v %v", profile, err, warnings)
		}
		return c
	}
	c := composed("aiops-only")
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
	if a.Refused() || len(a.Gate.Detached) > 0 {
		t.Fatalf("aiops-only: refused %v, detached %v:\n%s", a.Refused(), a.Gate.Detached, strings.Join(a.Diagnostics(), "\n"))
	}
	var bundles []string
	has := map[string]bool{} // the keys that a row of the profile provides
	for _, r := range c.Rows {
		from, _ := r.Provenance.Of("plugin")
		if name, ok := strings.CutPrefix(from.Source, "bundle:"); ok && !slices.Contains(bundles, name) {
			bundles = append(bundles, name)
		}
		for _, k := range reg.Modules[r.Plugin].Provides {
			has[k] = has[k] || r.Enabled
		}
	}
	if want := []string{"aiops-core", "aiops-base", "aiops-datasources", "aiops-pillars-mvp", "aiops-selfhost"}; !slices.Equal(bundles, want) {
		t.Errorf("aiops-only holds the rows of the bundles %v, want %v", bundles, want)
	}
	stack := map[string]string{} // the keys that the default stack brings, each with a row that provides it
	for _, r := range composed("self-host-full").Rows {
		if from, _ := r.Provenance.Of("plugin"); from.Source == "bundle:aiops-stack" || from.Source == "bundle:agent-base" {
			for _, k := range reg.Modules[r.Plugin].Provides {
				if !has[k] {
					stack[k] = r.ID
				}
			}
		}
	}
	if stack["tokens"] == "" || stack["fleet"] == "" {
		t.Fatalf("the default stack brings the keys %v, among which tokens and fleet have to be", stack)
	}
	for _, r := range c.Rows {
		for _, k := range slices.Concat(r.Inject, reg.Modules[r.Plugin].Needs) {
			if stack[k] != "" && r.Enabled {
				t.Errorf("the row %s needs %s, which only the row %s of the default stack provides", r.ID, k, stack[k])
			}
		}
	}
}
