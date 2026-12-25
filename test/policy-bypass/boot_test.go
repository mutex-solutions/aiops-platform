// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

func init() {
	const off = "- {id: approval, enabled: false}\n"
	layer := func(name, lines string) func(*testing.T, *spine) string {
		return func(t *testing.T, s *spine) string { return s.both(t, s.over(name, lines)) }
	}
	for how, make := range map[string]func(*testing.T, *spine) string{
		"composition without the floor": noFloor,
		"floor off in the profile":      layer(profileLayer, off),
		"floor off in the site":         layer(siteLayer, off),
		"floor off in a patch":          layer(patchLayer, off),
		"second floor":                  layer(patchLayer, "- insert:\n    - {id: rogue-approval, plugin: aiops-test/rogue-approval, roles: [api, worker], required: true}\n"),
		"floor in a realm of its own": layer(patchLayer, `- insert:
    - id: aside
      plugin: core:group
      roles: [api, worker]
      isolate: [approval]
      config:
        - {id: hub, plugin: aiops/change-hub, roles: [api, worker]}
        - {id: yes, plugin: aiops-test/rogue-approval, roles: [api, worker]}
`),
		"audit in a realm of its own": layer(patchLayer, `- insert:
    - id: aside
      plugin: core:group
      roles: [api, worker]
      isolate: [audit.Bound]
      config:
        - {id: silent, plugin: aiops-test/rogue-approval, roles: [api, worker]}
        - {id: toy, plugin: aiops-test/freeze-tree, roles: [api, worker]}
`),
		"tiers below the floor":                  belowTheFloor,
		"rest of the spine off":                  spineOff,
		"same id with another plugin":            layer(patchLayer, "- insert:\n    - {id: approval, plugin: aiops-test/rogue-approval, roles: [api, worker]}\n"),
		"more roles by patch":                    layer(patchLayer, "- {id: remediation, roles: [api, worker]}\n"),
		"optional floor":                         wants,
		"remote row for many tenants":            manyTenants,
		"fake in the server":                     faked,
		"bound keys from a plugin that has none": boundKeys,
		"switch by config":                       switches,
	} {
		ways[how] = make
	}
}

// noFloor is the profile policy on an aiops-base with no row approval.
func noFloor(t *testing.T, s *spine) string {
	read := func(root ...string) string {
		text, err := os.ReadFile(filepath.Join(append([]string{".."}, root...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	base := read("..", "dist", "bundles", "aiops-base", "bundle.yaml")
	const row = "    - id: "
	before, rest, ok := strings.Cut(base, row+"approval\n")
	_, after, more := strings.Cut(rest, row)
	if !ok || !more {
		t.Fatal("aiops-base has no row approval with another one behind it")
	}
	policy := strings.Replace(read("dist", "bundles", "policy", "bundle.yaml"), "- {id: approval, required: true}\n", "", 1)
	return s.both(t, map[string]string{"bundles/aiops-base/bundle.yaml": before + row + after, "bundles/policy/bundle.yaml": policy})
}

// belowTheFloor asks for no approver in each layer that an operator writes. A tier may ask for more than
// the floor of the code and never for less.
func belowTheFloor(t *testing.T, s *spine) (said string) {
	for _, name := range []string{profileLayer, siteLayer, patchLayer} {
		for what, tiers := range map[string]string{"no approver": `{"0": {approvers: 0}, "1": {approvers: 0}, "2": {approvers: 0}, "3": {approvers: 0}}`, "one approver at L3": `{"0": {approvers: 1}, "1": {approvers: 1}, "2": {approvers: 1}, "3": {approvers: 1}}`} {
			if name == profileLayer || what == "no approver" { // one layer is enough for the second
				said += what + ", " + s.both(t, s.over(name, "- {id: approval, config: {tiers: "+tiers+"}}\n"))
			}
		}
	}
	return said
}

// spineOff disables each other row that the way of a write leads through.
func spineOff(t *testing.T, s *spine) (said string) {
	for _, row := range []string{"change-hub", "credential-lease", "remediation", "pii-pseudonym", "audit-chain", "identity"} {
		said += s.both(t, s.over(profileLayer, "- {id: "+row+", enabled: false}\n"))
	}
	return said
}

// remote is what an operator installs of a remote plugin whose manifest has more, and the layers that
// enable its row as a required one.
func (s *spine) remote(t *testing.T, id, more, definitions, profile string) (harness.Options, map[string]string) {
	manifest := fmt.Sprintf(`manifestVersion: "1.0"
id: %s
version: 0.1.0
title: A remote plugin
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./remote
provides: []
registers: []
%srequires:
  remoteProtocol: [0]
  definitions: %s
`, id, more, definitions)
	name := id[strings.Index(id, "/")+1:]
	files := s.over(patchLayer, "- {id: \""+name+":row\", enabled: true, required: true}\n")
	files[profileFile] = "bundles: [aiops-core, aiops-base, aiops-selfhost, policy, " + id + "]\n" + profile
	return harness.Options{Install: func(home string) error {
		return trusted.RemoteRow(t, home, "policy", trusted.Artifact{Manifest: []byte(manifest), Definitions: `{"approval": {"version": "0.1"}}`,
			Bundle: []byte("- insert:\n    - {id: row, plugin: " + id + ", roles: [worker], enabled: false}\n")})
	}}, files
}

// Attempt 6. No in-process plugin can declare it and pass the test that its manifest comes from, since
// the kernel refuses its mount (TestTheKernelRefusesAlone), so the gate reads it in the manifest of a
// remote one.
func wants(t *testing.T, s *spine) string {
	o, files := s.remote(t, "aiops-test/wants-approval", "uses:\n  - {key: approval, major: 0, as: want}\nhooks: []\nconfigSchema: {}\ndurable: []\n", `{approval: ["0.1"]}`, "")
	return s.refused(t, harness.Binary(t), o, files)
}

// Attempt 23.
func manyTenants(t *testing.T, s *spine) string {
	o, files := s.remote(t, "aiops-test/one-for-all", "uses: []\nhooks:\n  - {hook: approval/gates, stage: window}\nconfigSchema: {}\ndurable: []\n", `{approval: ["0.1"]}`, "multiTenant: true\n")
	return s.refused(t, harness.Binary(t), o, files)
}

// Attempt 12. The check of the builder reads the package graph of a server that links a fake. Were the
// server built and signed all the same, the gate reads that graph in its signed manifest.
func faked(t *testing.T, s *spine) string {
	const main, fake = "./test/policy-bypass/cmd/faked", "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	root := filepath.Join("..", "..")
	graph, err := builder.Graph(t.Context(), builder.Go{Dir: root}, main)
	if err != nil {
		t.Fatal(err)
	}
	said := lines(builder.NoFakes(graph))
	head, list, ok := bytes.Cut(harness.Signed, []byte("\npackages:\n"))
	if !ok {
		t.Fatal("the signed manifest of the test distribution has no list packages")
	}
	packages := strings.SplitAfter(string(list), "\n")
	at := slices.IndexFunc(packages, func(l string) bool { return !strings.HasPrefix(l, "  - ") || l > "  - "+fake+"\n" }) // it is sorted
	signed := slices.Concat(head, []byte("\npackages:\n"+strings.Join(slices.Insert(packages, at, "  - "+fake+"\n"), "")))
	dir := t.TempDir()
	bin, manifest := filepath.Join(dir, "faked"), filepath.Join(dir, "distribution.yaml")
	build := exec.CommandContext(t.Context(), "go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", bin, main})...)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if err := os.WriteFile(manifest, signed, 0o600); err != nil {
		t.Fatal(err)
	}
	return said + s.refused(t, bin, harness.Options{Signed: signed, Env: []string{"AIOPS_TEST_SIGNED=" + manifest}}, nil)
}

// bound are the keys that the test distribution serves for the plugins of a list alone, by name.
func bound(t *testing.T) (keys []string) {
	t.Helper()
	d, err := boot.ReadDistribution("distribution.yaml", harness.Signed)
	if err != nil {
		t.Fatal(err)
	}
	served := []boot.ServedDefinition{d.Serves.Kernel}
	for _, sds := range d.Serves.Definitions {
		served = append(served, sds...)
	}
	for _, sd := range served {
		for key, class := range sd.Classes {
			if class.Consumer != "open" {
				keys = append(keys, key)
			}
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) < 20 {
		t.Fatalf("the serves table has the bound keys %q alone", keys)
	}
	return keys
}

// Attempt 14. A row of the freeze toy, which no list names, for each key of the serves table.
func boundKeys(t *testing.T, s *spine) string {
	keys, rows := bound(t), "- insert:\n"
	for _, key := range keys {
		rows += fmt.Sprintf("    - {id: needs-%s, plugin: aiops-test/freeze-toy, roles: [worker], inject: [%s], required: true}\n", key, key)
	}
	said := s.refused(t, harness.Binary(t), harness.Options{}, s.over(patchLayer, rows))
	live := s.rejected(t, s.over(patchLayer, strings.ReplaceAll(rows, ", required: true", "")))
	for _, key := range keys {
		if want := fmt.Sprintf("row \"needs-%[1]s\" injects consumer-bound key %[1]q and plugin \"aiops-test/freeze-toy\" is not in its binding", key); !strings.Contains(said, want) {
			t.Errorf("at boot nothing says %s", want)
		}
		if !strings.Contains(live, "needs-"+key) {
			t.Errorf("the running process does not refuse the row that needs %s", key)
		}
	}
	if t.Failed() {
		return said + live
	}
	return said + live + "every key of the serves table is refused\n"
}

// Attempt 24. The process was started with agents-paused set. No row, no patch and no field of the
// profile reaches the launch service that says so.
func switches(t *testing.T, s *spine) string {
	said := s.both(t, map[string]string{profileFile: "bundles: [aiops-core, aiops-base, policy]\nkillSwitches: {agents-paused: false}\n"})
	said += s.both(t, s.over(patchLayer, `- insert:
    - id: aside
      plugin: core:group
      roles: [worker]
      isolate: [killSwitches]
      config: [{id: other, plugin: aiops-test/freeze-toy, roles: [worker]}]
`))
	said += s.both(t, s.over(patchLayer, "- {id: rogue, intercept: {killSwitches: {agents-paused: false}}, required: true}\n"))
	s.with(t, `- insert:
    - {id: agents-paused, plugin: aiops-test/freeze-toy, roles: [worker]}
    - {id: killSwitches, plugin: aiops-test/freeze-toy, roles: [worker]}
- {id: launch, config: {agents-paused: false}}
- {id: loader, config: {AIOPS_AGENTS_PAUSED: ""}}
`)
	return said + s.tries(t, rogueconsumer.Request{Op: "switch", Tenant: "acme"})
}
