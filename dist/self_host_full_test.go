// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The release ships the profile self-host-full: the bundles of 00-decisions.md section 6.3, in
// that order, as far as the release has them. It admits under the server rule, with no provider of
// a required key outside the required set.
func TestShipsSelfHostFull(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	man, err := boot.ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	c, _, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: man.Bindings()}, nil)
	if a.Refused() || len(a.Gate.Detached) > 0 {
		t.Fatalf("self-host-full: refused %v, detached %v:\n%s", a.Refused(), a.Gate.Detached, strings.Join(a.Diagnostics(), "\n"))
	}
	var bundles []string
	for _, r := range c.Rows {
		from, _ := r.Provenance.Of("plugin")
		if name, ok := strings.CutPrefix(from.Source, "bundle:"); ok && !slices.Contains(bundles, name) {
			bundles = append(bundles, name)
		}
	}
	if want := []string{"aiops-core", "aiops-base", "aiops-datasources", "aiops-stack", "aiops-dashboards", "agent-base", "aiops-pillars-mvp", "aiops-selfhost"}; !slices.Equal(bundles, want) {
		t.Errorf("self-host-full holds the rows of the bundles %v, want %v", bundles, want)
	}
}
