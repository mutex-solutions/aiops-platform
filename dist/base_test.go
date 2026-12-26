// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// admitted composes aiops-core and aiops-base, without the row lacks, with the lines of a site layer,
// and runs the gate of a boot on it, with extra beside the module table of the release.
func admitted(t *testing.T, lacks, site string, extra ...boot.ModuleEntry) boot.Admission {
	t.Helper()
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range extra {
		reg.Modules[m.ID] = m
	}
	const base = "bundles/aiops-base/bundle.yaml"
	text, err := fs.ReadFile(Shipped(), base)
	if err != nil {
		t.Fatal(err)
	}
	const row = "    - id: "
	rows := strings.SplitAfter(strings.ReplaceAll(string(text), row, "\x00"+row), "\x00")
	kept := slices.DeleteFunc(rows, func(r string) bool { return strings.HasPrefix(r, row+lacks+"\n") })
	home := fstest.MapFS{"profiles/p/profile.yaml": {Data: []byte("bundles: [aiops-core, base]\n")}, "bundles/base/bundle.yaml": {Data: []byte(strings.ReplaceAll(strings.Join(kept, ""), "\x00", ""))}}
	core, err := fs.ReadFile(Shipped(), "bundles/aiops-core/bundle.yaml")
	if err != nil {
		t.Fatal(err)
	}
	home["bundles/aiops-core/bundle.yaml"] = &fstest.MapFile{Data: core}
	if site != "" {
		home["aiops.patch.yml"] = &fstest.MapFile{Data: []byte(site)}
	}
	c, warnings, err := boot.Compose(boot.Sources{Profile: "p", Home: home, Bundles: home}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%v %v", err, warnings)
	}
	return boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
}

// aiops-base holds the policy spine and what S5 puts beside it, in the roles of 03-c3-kernel.md
// section 9 (ADR-066, P21). None is a required row: approval and pii are required keys. The two rows
// that nobody can configure for a site, its identity provider and its mail relay, are disabled.
func TestAiopsBaseHoldsThePolicySpine(t *testing.T) {
	a := admitted(t, "", "")
	if a.Refused() || len(a.Gate.Detached) > 0 {
		t.Fatalf("the gate refuses aiops-base or detaches %v:\n%s", a.Gate.Detached, strings.Join(a.Diagnostics(), "\n"))
	}
	all, both, worker := []boot.Role{"api", "edge", "worker"}, []boot.Role{"api", "worker"}, []boot.Role{"worker"}
	want := map[string][]boot.Role{"dialer-guarded": all, "identity-oidc": all, "identity-service-token": all, "pii-pseudonym": both,
		"approval": both, "approval-surface-api": {"api"}, "change-hub": both, "credential-lease": worker, "remediation": worker, "verify-readback": worker,
		"notifications": worker, "notifier-webhook": worker, "notifier-email": worker}
	for _, r := range a.Admitted.Rows {
		roles, ok := want[r.ID]
		if !ok {
			continue
		}
		delete(want, r.ID)
		if on := r.ID != "identity-oidc" && r.ID != "notifier-email"; r.Plugin != "aiops/"+r.ID || r.Enabled != on || r.Required || !slices.Equal(r.Roles, roles) {
			t.Errorf("the row %s is %+v", r.ID, r.Row)
		}
	}
	if len(want) > 0 {
		t.Errorf("aiops-base lacks %v", want)
	}
	for _, k := range []string{"approval", "identities", "pii"} {
		if !slices.Contains(a.Required.Keys, k) {
			t.Errorf("%s is no required key: %v", k, a.Required.Keys)
		}
	}
	for _, k := range []string{"changes", "credentials", "executors"} { // which a release needs with an executor
		if slices.Contains(a.Required.Keys, k) {
			t.Errorf("%s is a required key with no executor", k)
		}
	}
}

// A server profile without the floor or the scrub does not boot, and with an executor row neither does
// one without the ledger, the leases or the dispatcher (08-profiles-roadmap-adrs.md section 1.6).
func TestNoProfileLacksThePolicySpine(t *testing.T) {
	executor := boot.ModuleEntry{ID: "x/executor", Registers: []string{"executors"}, Needs: []string{"executors"}}
	const row = "- insert:\n    - {id: executor, plugin: x/executor, roles: [worker]}\n"
	if a := admitted(t, "", row, executor); a.Refused() || !slices.Contains(a.Required.Keys, "changes") {
		t.Errorf("the profile with an executor requires %v:\n%s", a.Required.Keys, strings.Join(a.Diagnostics(), "\n"))
	}
	for id, key := range map[string]string{"approval": "approval", "pii-pseudonym": "pii", "change-hub": "changes", "credential-lease": "credentials", "remediation": "executors"} {
		a := admitted(t, id, row, executor)
		if said := strings.Join(a.Diagnostics(), "\n"); !a.Refused() || !strings.Contains(said, `required key "`+key+`" has no provider`) {
			t.Errorf("without %s the profile is refused: %t:\n%s", id, a.Refused(), said)
		}
		if a := admitted(t, id, ""); a.Refused() != (key == "approval" || key == "pii") {
			t.Errorf("with no executor and without %s the profile is refused: %t:\n%s", id, a.Refused(), strings.Join(a.Diagnostics(), "\n"))
		}
	}
}

// dev takes people of an issuer on the machine of the developer, and no other shipped bundle names one.
func TestDevHasALocalIssuer(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := boot.Compose(boot.Sources{Profile: "dev", Home: Shipped(), Bundles: Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(c.Rows, func(r boot.ComposedRow) bool { return r.Plugin == "aiops/identity-oidc" })
	if i < 0 || !c.Rows[i].Enabled {
		t.Fatal("dev has no enabled row of aiops/identity-oidc")
	}
	got := map[string]string{}
	for _, f := range c.Rows[i].Config.Map {
		got[f.Key] = f.Value.Str
	}
	if !strings.HasPrefix(got["issuer"], "http://localhost:") || got["audience"] != "aiops" || got["tenant"] != "default" {
		t.Errorf("dev takes the callers of %v", got)
	}
}

// Each plugin of the release has a row in a shipped bundle, so that nothing is built which no profile and
// no operator can turn on, but for the two that a site alone can place: the proxy, whose rows are those of
// the installed remote artifacts, and tool-mcp, which is for a server that the site names (00-decisions.md
// section 4.4).
func TestEachPluginHasARow(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(Shipped(), "bundles/*/bundle.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no bundle was read: %v", err)
	}
	has := map[string]bool{"aiops/remote": true, "aiops/tool-mcp": true, "core:group": true, "core:include": true, "aiops/loader": true}
	for _, f := range files {
		b, err := fs.ReadFile(Shipped(), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rowPlugin.FindAllSubmatch(b, -1) {
			has[string(r[1])] = true
		}
	}
	for id := range reg.Modules {
		if !has[id] {
			t.Errorf("no shipped bundle has a row of %s", id)
		}
	}
}

// aiops-base has the 55 rows of 00-decisions.md section 4.4, and dev points the model at a server of
// the developer's machine.
func TestTheRowsOfTheIncidentLoop(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := Shipped()
	for _, profile := range []string{"self-host-full", "aiops-only", "dev"} {
		c, _, err := boot.Compose(boot.Sources{Profile: profile, Home: s, Bundles: s}, boot.Options{Server: true, Modules: reg.Modules})
		if err != nil {
			t.Fatal(err)
		}
		n, both := 0, []boot.Role{"api", "worker"}
		want := map[string][]boot.Role{"chat": both, "verify-alert-cleared": both[1:], "llm-provider-openai-compatible": both}
		for _, r := range c.Rows {
			if from, _ := r.Provenance.Of("plugin"); from.Source == "bundle:aiops-base" {
				n++
			}
			roles, ok := want[r.ID]
			if !ok {
				continue
			}
			delete(want, r.ID)
			if on := profile == "dev" || r.ID != "llm-provider-openai-compatible"; r.Plugin != "aiops/"+r.ID || r.Enabled != on || r.Required || !slices.Equal(r.Roles, roles) {
				t.Errorf("%s: the row %s is %+v", profile, r.ID, r.Row)
			}
		}
		if n != 55 || len(want) > 0 {
			t.Errorf("%s: aiops-base has %d rows, want 55, and lacks %v", profile, n, slices.Sorted(maps.Keys(want)))
		}
	}
}
