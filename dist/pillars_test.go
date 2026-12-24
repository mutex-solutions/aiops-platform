// SPDX-License-Identifier: Apache-2.0

package dist

import (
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
		group := r.Parent == ""
		if !r.Enabled || r.Required || !slices.Equal(r.Roles, []boot.Role{"api", "worker"}) || group != (r.Plugin == "core:group") || group != slices.Equal(r.Inject, []string{"signals"}) {
			t.Errorf("the row %s is %+v", r.ID, r.Row)
		}
	}
	if want := []string{"pillar-change", "pillar-change:signal-ingest-gitops-webhook", "pillar-compliance", "pillar-compliance:signal-ingest-policyreport", "pillar-compliance:compliance"}; !slices.Equal(got, want) {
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
