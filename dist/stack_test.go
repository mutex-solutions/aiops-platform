// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"maps"
	"path"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The release ships the bundle aiops-stack with the rows of 00-decisions.md section 4.4, in the roles of 03-c3-kernel.md section 9, for a server profile that lists
// agent-base too (08-profiles-roadmap-adrs.md section 1.4). Each is enabled and none required
// (04-c3-agent-fleet-gateway.md section 3). The gate of admission takes all of them, and one that
// waits does so for a row of aiops-base.
func TestAiopsStack(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	home := fstest.MapFS{"profiles/stack/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-stack, agent-base, aiops-selfhost]\n")}}
	c, warnings, err := boot.Compose(boot.Sources{Profile: "stack", Home: home, Bundles: Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%v %v", err, warnings)
	}
	all := []boot.Role{"api", "edge", "worker"}
	want := map[string][]boot.Role{"auth": all, "auth-endpoints": {"edge"}, "auth-keys": {"worker"}, "gateway-renderer": {"worker"}, "fleet": all, "fleet-agentapi": {"edge"}, "fleet-sweeper": {"worker"}, "stack-provisioning": {"worker"}}
	// The keys that a row of the profile or the loader provides, and those that a plugin of the table could: the
	// launcher and the kernel provide the others.
	provided, table := map[string]bool{}, map[string]bool{}
	for _, m := range reg.Modules {
		for _, k := range m.Provides {
			table[k] = true
		}
	}
	for _, r := range boot.WithLoader(c).Rows {
		for _, k := range reg.Modules[r.Plugin].Provides {
			provided[k] = true
		}
	}
	for _, r := range c.Rows {
		roles, ok := want[r.ID]
		if !ok {
			continue
		}
		delete(want, r.ID)
		if r.Plugin != "aiops/"+r.ID || !r.Enabled || r.Required || !slices.Equal(r.Roles, roles) {
			t.Errorf("the row %s is %+v", r.ID, r.Row)
		}
		for _, k := range reg.Modules[r.Plugin].Needs {
			if table[k] && !provided[k] {
				t.Errorf("the row %s needs %s, which no row of the profile provides", r.ID, k)
			}
		}
	}
	if len(want) > 0 {
		t.Errorf("no row of the profile is one of %v", slices.Sorted(maps.Keys(want)))
	}
	a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
	if a.Refused() || len(a.Gate.Detached) > 0 {
		t.Errorf("the gate refuses the profile or detaches %v:\n%v", a.Gate.Detached, a.Diagnostics())
	}
}

// aiops-only has no aiops-stack: no row of another bundle but agent-base, which comes with it,
// needs a key that only a plugin of the stack provides (00-decisions.md section 6.3;
// 08-profiles-roadmap-adrs.md section 7).
func TestNoOtherBundleNeedsTheStack(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string][]string{} // the plugins of each bundle
	dirs, err := embedded.ReadDir("bundles")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		b, err := embedded.ReadFile(path.Join("bundles", d.Name(), "bundle.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rowPlugin.FindAllSubmatch(b, -1) {
			rows[d.Name()] = append(rows[d.Name()], string(m[1]))
		}
	}
	own := map[string]bool{}
	for _, id := range rows["aiops-stack"] {
		for _, k := range reg.Modules[id].Provides {
			own[k] = true
		}
	}
	if got := slices.Sorted(maps.Keys(own)); !slices.Equal(got, []string{"fleet", "gateway", "tokens"}) {
		t.Errorf("aiops-stack provides %v", got)
	}
	for bundle, ids := range rows {
		for _, id := range ids {
			for _, k := range reg.Modules[id].Needs {
				if own[k] && bundle != "aiops-stack" && bundle != "agent-base" {
					t.Errorf("%s of %s needs %s", id, bundle, k)
				}
			}
		}
	}
	// Nor does the verifier of service tokens, which is in aiops-base: it takes tokens where it is there.
	if m := reg.Modules["aiops/identity-service-token"]; slices.Contains(m.Needs, "tokens") {
		t.Error("identity-service-token needs tokens")
	}
}
