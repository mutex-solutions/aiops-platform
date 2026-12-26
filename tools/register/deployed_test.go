// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// says holds the findings to those of want, each a part of one of them, in any order.
func says(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) || slices.ContainsFunc(want, func(w string) bool {
		return !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, w) })
	}) {
		t.Errorf("%s: the check says\n%s\nwant %d findings with %q", what, strings.Join(got, "\n"), len(want), want)
	}
}

// composes is a dist/ with one shipped profile, whose base bundle has the provider of jobs, and an optional
// bundle that no profile lists.
func composes() composition {
	return composition{
		profiles: map[string][]string{"dev": {"aiops-core", "aiops-base"}},
		bundles:  map[string][]string{"aiops-core": {"clock"}, "aiops-base": {"jobs-river"}, "aiops-chat-like": {"chat-like"}, "aiops-chat-like-cli": {"command-like"}},
	}
}

// ADR-054 decisions 3, 10 and 12, and L22: the register agrees with what the release composes.
func TestTheRegisterAgreesWithTheProfiles(t *testing.T) {
	const river = "    bundle: aiops-jobs-river\n"
	in := baseInputs()
	in.composed = composes()
	composed := strings.Replace(base, "mark: needs-approval\n    default: false\n  - id: tool", "mark: needs-approval\n    default: true\n  - id: tool", 1)
	says(t, "a register that agrees", run(t, composed, in))
	says(t, "a composed upstream that is no default", run(t, base, in), "river-like: default is false, and dev composes jobs-river")
	says(t, "one that a plugin of the profile imports",
		run(t, strings.Replace(composed, "    default: true\n  - id: river-like", "    importers: [{dir: plugins/clock/internal/x, decision: a test}]\n    default: false\n  - id: river-like", 1), in),
		"lib: default is false, and dev composes clock")
	says(t, "one that its tests alone import",
		run(t, strings.Replace(composed, "    default: true\n  - id: river-like", "    importers: [{dir: plugins/clock, decision: a test, tests: true}]\n    default: false\n  - id: river-like", 1), in))
	says(t, "an optional upstream that a profile composes", run(t, strings.Replace(strings.Replace(composed, "verdict: ok-with-conditions", "verdict: optional-plugin-only", 1), "modes: [link]\n    conditions", "modes: [network]\n    conditions", 1), in),
		"river-like: default is true and the verdict is optional-plugin-only", "jobs-river: a row on the base provider allow-list is in the plugins of no entry")
	says(t, "a row of the allow-list in no entry", run(t, strings.Replace(composed, "baseProviders: [jobs-river]", "baseProviders: [jobs-river, blob-like]", 1), in),
		"blob-like: a row on the base provider allow-list is in the plugins of no entry whose verdict is ok")
	says(t, "a bundle that nobody has", run(t, strings.Replace(composed, river, "    bundle: aiops-rivers\n", 1), in), "river-like: the bundle aiops-rivers is neither one of dist/bundles")

	optional := strings.Replace(base, "    plugins: [jobs-river]\n"+river, "    plugins: [jobs-river, chat-like, command-like]\n    bundle: aiops-chat-like\n", 1)
	in.composed.bundles["aiops-base"] = nil
	says(t, "an optional bundle, its commands in its companion", run(t, optional, in))
	in.composed.bundles["aiops-core"] = []string{"clock", "chat-like"}
	says(t, "a row of an optional upstream in another bundle", run(t, optional, in),
		"river-like: chat-like has a row in aiops-core, and its bundle is aiops-chat-like", "river-like: default is false, and dev composes chat-like")
}

// ADR-054 decision 12: a deployed image and a packaged chart have an entry.
func TestADeploymentIsInTheRegister(t *testing.T) {
	root := t.TempDir()
	for file, text := range map[string]string{
		"deploy/compose/dev.yaml":                "services:\n  metrics-store: {image: \"example.org/store:3@sha256:" + strings.Repeat("0", 64) + "\"}\n  gateway: {image: \"example.org/other:1@sha256:" + strings.Repeat("1", 64) + "\"}\n",
		"deploy/compose/THIRD_PARTY_LICENSES/of": "example.org/none@sha256:" + strings.Repeat("2", 64) + "\n",
		"agent/chart/c/Chart.yaml":               "dependencies: [{name: held, version: 1.0.0}, {name: held, version: 2.0.0}]\n",
	} {
		put(t, root, file, text)
	}
	in := baseInputs()
	var err error
	if in.images, in.charts, err = readDeployed(root); err != nil {
		t.Fatal(err)
	}
	says(t, "a deployment", run(t, strings.Replace(base, "exceptions:", `  - id: charts
    names: [charts]
    form: content
    behind: none
    licence: Apache-2.0
    verdict: ok
    modes: [ship]
    sbom: the image SBOM
    source: the chart
    evidence:
      - {source: example.org/charts LICENSE, read: 2026-11-23, version: v1}
    mark: needs-approval
    contains:
      - {chart: held, version: 1.0.0, licence: Apache-2.0}
    default: true
exceptions:`, 1), in),
		"deploy/compose/dev.yaml: no entry holds the image example.org/other:1@sha256:1111", "agent/chart/c/Chart.yaml: no entry of the mode ship holds the chart held 2.0.0")
}

func put(t *testing.T, root, file, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ADR-054 decision 14: U1 reads the names that a deployment gives, and the scripts of the acceptance.
func TestNoNameOfADeploymentIsThatOfAnUpstream(t *testing.T) {
	root := t.TempDir()
	for file, text := range map[string]string{
		"deploy/compose/site.yaml":       "services: {river-like-db: {image: x}, kernel: {image: x}}\nnetworks: {inside: {}}\nvolumes: {tool: {}}\n",
		"deploy/compose/config/x.yaml":   "tool: {of: the configuration of the upstream itself}\n",
		"deploy/init.sh":                 "CREATE DATABASE lib OWNER lib;\n",
		"deploy/helm/c/values.yaml":      "store: {on: true}\ngateway: {}\n",
		"deploy/helm/c/Chart.yaml":       "dependencies: [{name: store, alias: logsUi, version: 1.0.0}, {name: lib, alias: lib, version: 1.0.0}]\n",
		"plugins/clock/plugin.go":        "package clock\n\nvar _ = \"aiops_tool_calls_total\"\n",
		"plugins/clock/plugin_test.go":   "package clock\n\nvar _ = \"aiops_lib_calls_total\"\n",
		"test/acceptance/legs.yaml":      "first: ask\nsecond: page with refused\n",
		"plugins/river/internal/x/x.go":  "package x\n",
		"plugins/river/testdata/ignored": "\"aiops_store_total\"\n",
	} {
		put(t, root, file, text)
	}
	r, err := parse([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := deploymentPlaces(root, "\n### 3.2 Containers\n\n| Container | What |\n|---|---|\n| `gateway` | x |\n| `store-engine` | y |\n\n### 3.3 Next\n\n| `lib` | z |\n")
	if err != nil {
		t.Fatal(err)
	}
	says(t, "the names", lint(r, ps),
		`deploy/compose/site.yaml services: river-like-db: U1: "river-like"`, `deploy/compose/site.yaml volumes: tool: U1: "tool"`, `deploy/init.sh: lib: U1: "lib"`,
		`deploy/helm/c/values.yaml: store: U1: "store"`, `deploy/helm/c/Chart.yaml: lib: U1: "lib"`, `plugins/clock/plugin.go: aiops_tool_calls_total: U1: "tool"`,
		`test/acceptance/legs.yaml:2: U1: "refused"`, "§3.2: store-engine: U1: \"store\"")
}

// The rows of a group are rows of its bundle: U1 reads their ids, and what they compose counts.
func TestTheRowsOfAGroupAreRead(t *testing.T) {
	const root = "../.."
	c, err := readComposition(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.composedBy("tool-kubernetes-read"); !slices.Equal(got, []string{"aiops-only", "dev", "self-host-full"}) {
		t.Errorf("tool-kubernetes-read of pillar-incident is composed by %q", got)
	}
	ps, err := shippedPlaces(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ps, func(p place) bool { return p.key == "ids" && p.text == "tool-kubernetes-read" }) {
		t.Error("the row tool-kubernetes-read of the group pillar-incident is no place")
	}
}

// ADR-054 decision 11: at a release the check fails on what blocks the community release, and says what the
// register leaves to the owner.
func TestTheCheckOfARelease(t *testing.T) {
	r, err := parse([]byte(strings.Replace(base, "    default: true\n  - id: river-like", "    blockers: {1: the terms are not read, 2: another use}\n    default: true\n  - id: river-like", 1)))
	if err != nil {
		t.Fatal(err)
	}
	text, bad := review(r)
	says(t, "a blocker of use 1", bad, "lib: use 1, the community release, is blocked: the terms are not read")
	for _, want := range []string{"mark to approve: lib (link)", "licence recorded by name: Python-2.0.1, for typing-extensions"} {
		if !slices.Contains(text, want) {
			t.Errorf("the check does not say %q: %q", want, text)
		}
	}
	if slices.ContainsFunc(text, func(s string) bool { return strings.Contains(s, "tool") }) {
		t.Errorf("a tool that the release does not hold is there: %q", text)
	}
}

// An upstream that the release only speaks to counts as well, where a plugin, a default or a pack of ours has it.
func TestTheCheckOfAReleaseReadsWhatItSpeaksTo(t *testing.T) {
	yes, no := true, false
	of := func(id string, e entry) entry {
		e.ID, e.Modes, e.Mark, e.Blockers = id, []string{"network"}, "needs-approval", map[int]string{1: "the terms are not read"}
		return e
	}
	text, bad := review(register{Entries: []entry{of("wrapped", entry{Plugins: []string{"chat"}, Default: &no}), of("default", entry{Default: &yes}),
		of("named", entry{Importers: []importer{{Dir: "examples/pack"}}, Default: &no}), of("tested", entry{Importers: []importer{{Dir: "examples/pack", Tests: true}, {Dir: "tools/x"}}, Default: &no})}})
	for _, id := range []string{"wrapped", "default", "named", "tested"} {
		blocked := slices.ContainsFunc(bad, func(s string) bool { return strings.HasPrefix(s, id+": use 1") })
		if marked := slices.Contains(text, "mark to approve: "+id+" (network)"); marked != (id != "tested") || blocked != marked {
			t.Errorf("%s: marked %t, blocked %t", id, marked, blocked)
		}
	}
}
