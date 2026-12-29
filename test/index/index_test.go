// SPDX-License-Identifier: Apache-2.0

// Package index runs the repository of a plugin index as its CI does (ADR-067 decisions 14 to 20;
// 07-c4-plugin-sdk.md section 9, "Index"): the checks of a pull request, the compat that a release
// writes, the workflows of templates/index in a local Git repository, and the reader of the kernel
// on the operations library. The artifacts are packed, signed and pushed by the aiopsctl of the
// test distribution to a registry inside the test, and its gate judges them against published
// manifests.
package index

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	servepkg "github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

const (
	// asCtl has the test binary run as aiopsctl, for the steps of a workflow.
	asCtl       = "AIOPS_INDEX_TEST_CTL"
	conformance = "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1"
	password    = "AIOPS_KEY_PASSWORD"
)

func TestMain(m *testing.M) {
	if os.Getenv(asCtl) == "" {
		code := m.Run()
		harness.Cleanup()
		os.Exit(code)
	}
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	os.Exit(aiopsctlRun(context.Background(), os.Args[1:], os.Environ(), dir, os.Stdout, os.Stderr, publicationRelease(os.Getenv(publicationKey)), servepkg.Distribution{}))
}

// out is where a stream of aiopsctl goes.
type out interface{ Write([]byte) (int, error) }

// aiopsctlRun runs the aiopsctl of the test distribution, a release binary where release is set,
// with stand-ins of the suite binaries that a release embeds (ADR-060 decision 46).
func aiopsctlRun(ctx context.Context, args, environ []string, dir string, stdout, stderr out, release *boot.Release, server servepkg.Distribution) int {
	d, err := testdist.Distribution()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	report := func(text string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("#!/bin/sh\nprintf '%s' '" + text + "' > \"$AIOPS_REPORT\"\n"), Mode: 0o755}
	}
	server.Release = release
	tools := authoring.Tools{Server: server, Progress: stderr, Suites: fstest.MapFS{
		"suites/echoers.test": report(`{"Name":"echoers","Revision":6,"Halves":["obligations"]}`),
		"suites/tools.test":   report(`{"Name":"tools","Revision":1,"Halves":["obligations"]}`),
		// The scenario passes but for a pack that says of itself that it is broken, where an index reads it.
		"suites/scenario-echo.test": &fstest.MapFile{Mode: 0o755, Data: []byte("#!/bin/sh\nfails='[]'\ncase $AIOPS_PACK in *aiops-index-*) [ -f \"$AIOPS_PACK/content/broken.md\" ] && fails='[\"the pack is broken\"]' ;; esac\n" +
			`printf '{"Name":"echo","Version":"1","Halves":["kernel"],"Failures":%s}' "$fails" > "$AIOPS_REPORT"` + "\n")}}}
	return aiopsctl.Run(ctx, args, aiopsctl.Process{In: strings.NewReader(""), Out: stdout, Err: stderr, Environ: environ, Dir: dir, Files: os.DirFS("/")},
		aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Release: release, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Tools: tools})
}

// result is what a run of aiopsctl said.
type result struct {
	code        int
	out, errOut string
}

// market is an author, an index and a site: a working directory with their keys, the home of the
// site, and a registry.
type market struct {
	t       testing.TB
	work    string
	home    string
	reg     *ocitest.Registry
	release *boot.Release
	server  servepkg.Distribution
	mu      sync.Mutex
	packs   int
}

func newMarket(t testing.TB) *market {
	t.Helper()
	m := &market{t: t, work: t.TempDir(), home: filepath.Join(t.TempDir(), "home"), reg: ocitest.New(t, ocitest.Options{})}
	if err := os.Mkdir(m.home, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, m.home, d.Signed)
	put(t, m.home, map[string]string{
		"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml": "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider}\n",
		// An executor makes keys required whose needs this distribution does not list.
		"profiles/dev/aiops.patch.yml": "- {id: \"pillar-incident:remediation-executor-kubernetes\", enabled: false}\n- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, roles: [api], config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider, roles: [api]}\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n",
	})
	for _, k := range []string{"author", "index", "other"} {
		m.do(0, "key", "generate", k)
	}
	return m
}

func (m *market) run(args ...string) result {
	m.t.Helper()
	var stdout, stderr strings.Builder
	code := aiopsctlRun(m.t.Context(), args, []string{"PWD=" + m.work, "AIOPS_HOME=" + m.home, password + "=test"}, m.work, &stdout, &stderr, m.release, m.server)
	return result{code, stdout.String(), stderr.String()}
}

// do runs args, which end with code.
func (m *market) do(code int, args ...string) result {
	m.t.Helper()
	r := m.run(args...)
	if r.code != code {
		m.t.Fatalf("aiopsctl %q: exit %d; stdout:\n%s\nstderr:\n%s", args, r.code, r.out, r.errOut)
	}
	return r
}

func (m *market) path(rel string) string { return filepath.Join(m.work, filepath.FromSlash(rel)) }

func (m *market) read(rel string) string { m.t.Helper(); return string(readFile(m.t, m.path(rel))) }

func readFile(t testing.TB, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (m *market) write(files map[string]string) {
	m.t.Helper()
	for name, data := range files {
		if err := os.MkdirAll(filepath.Dir(m.path(name)), 0o755); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(m.path(name), []byte(data), 0o644); err != nil {
			m.t.Fatal(err)
		}
	}
}

// pack is the connector pack of an author: rows of the example echoer of the test distribution.
func pack(edits ...string) map[string]string {
	files := map[string]string{
		"plugin.yaml": `manifestVersion: "1.0"
id: acme/connector-x
version: 0.1.0
title: Acme connector for X
description: Greets as X does.
license: Apache-2.0
publisher: {id: acme}
source: https://example.com/acme/connector-x
support: {url: "https://example.com/acme/help"}
stability: experimental
scope: [process]
runtimes: []
integrates: [{system: x, versions: ">=1 <2", tested: ["1.4.0"], credential: read-only, license: MIT}]
requires: {definitions: {echoers: ["0.2"]}}
`,
		"bundle.yaml":        "- insert:\n    - {id: hello, plugin: aiops/example-echoer, roles: [api], enabled: false, config: {name: hello}}\n",
		"content/README.md":  "# X\n",
		"fixtures/echo.json": "{}\n",
	}
	files["plugin.yaml"] = strings.NewReplacer(edits...).Replace(files["plugin.yaml"])
	return files
}

// y makes the pack another plugin, of the same author.
var y = []string{"id: acme/connector-x", "id: acme/connector-y", "for X", "for Y", "system: x", "system: y"}

type entry = map[string]any

// list packs files, signs the artifact with the key of the author, pushes it and returns the
// entry of an index that says what its plugin.yaml says.
func (m *market) list(files map[string]string) entry { return m.listAs(files, "", "author") }

// listAs is list with the artifact below dir and signed with another key.
func (m *market) listAs(files map[string]string, dir, key string) entry {
	m.t.Helper()
	m.mu.Lock()
	m.packs++
	dir += fmt.Sprintf("pack-%d", m.packs)
	m.mu.Unlock()
	in := map[string]string{}
	for name, data := range files {
		in[dir+"/"+name] = data
	}
	m.write(in)
	m.do(0, "plugin", "pack", dir, "--out", dir+"-out")
	m.do(0, "plugin", "sign", "--key", key+".key", "--out", dir+"-out")
	var pm map[string]any
	if err := yaml.Unmarshal([]byte(files["plugin.yaml"]), &pm); err != nil {
		m.t.Fatal(err)
	}
	owner, name, _ := strings.Cut(pm["id"].(string), "/")
	spec := strings.TrimSpace(m.do(0, "plugin", "push", m.reg.Host+"/"+owner+"/"+name, "--out", dir+"-out").out)
	v := entry{"version": pm["version"], "artifact": spec, "manifestDigest": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(files["plugin.yaml"]))),
		"attestations": []any{entry{"type": conformance, "digest": m.bundle(dir + "-out")}}}
	e := entry{"id": pm["id"], "publisher": entry{"id": owner, "keys": []any{m.read(key + ".pub")}}, "versions": []any{v}}
	for _, k := range []string{"title", "description", "source", "support"} {
		if pm[k] != nil {
			e[k] = pm[k]
		}
	}
	for _, k := range []string{"license", "runtimes", "integrates", "requires"} {
		if pm[k] != nil {
			v[k] = pm[k]
		}
	}
	return e
}

// bundle is the digest of the bundle of the conformance attestation in the layout.
func (m *market) bundle(layout string) string {
	m.t.Helper()
	blobs, err := filepath.Glob(m.path(layout + "/blobs/sha256/*"))
	if err != nil {
		m.t.Fatal(err)
	}
	for _, p := range blobs {
		var im struct {
			Layers      []struct{ Digest string }
			Annotations map[string]string
		}
		if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &im) == nil && im.Annotations["dev.sigstore.bundle.predicateType"] == conformance {
			return im.Layers[0].Digest
		}
	}
	m.t.Fatalf("%s holds no conformance attestation", layout)
	return ""
}

func version(e entry) entry { return e["versions"].([]any)[0].(entry) }

// repo writes the repository dir of the project index with the entries, each in the file of its id.
func (m *market) repo(dir, settings string, es ...entry) {
	m.t.Helper()
	if err := os.RemoveAll(m.path(dir)); err != nil {
		m.t.Fatal(err)
	}
	files := map[string]string{dir + "/index.yaml": cmp.Or(settings, "{name: project, lifetime: 24h, project: true}\n")}
	for _, e := range es {
		b, err := yaml.Marshal(e)
		if err != nil {
			m.t.Fatal(err)
		}
		files[dir+"/"+file(e)] = string(b)
	}
	m.write(files)
}

func file(e entry) string { return "plugins/" + e["id"].(string) + ".yaml" }

// manifests writes the manifest of the test distribution as that of one release, and as that of a
// release that serves another minor of echoers, a definition of major 0.
func (m *market) manifests() (same, changed string) {
	m.t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "dist", "distribution.yaml"))
	if err != nil {
		m.t.Fatal(err)
	}
	var d map[string]any
	if err := yaml.Unmarshal(b, &d); err != nil {
		m.t.Fatal(err)
	}
	echoers := d["serves"].(entry)["definitions"].(entry)["echoers"].([]any)[0].(entry)
	echoers["version"], echoers["compatibleFrom"] = "0.3", "0.3"
	next, err := yaml.Marshal(d)
	if err != nil {
		m.t.Fatal(err)
	}
	m.write(map[string]string{"same.yaml": string(b), "changed.yaml": string(next)})
	return "same.yaml", "changed.yaml"
}

func dup(e entry) entry {
	b, _ := json.Marshal(e)
	var out entry
	_ = json.Unmarshal(b, &out)
	return out
}

// A pull request to the project index is refused for each rule that it breaks, by a finding that
// names the rule and the file, and one that breaks none passes (07-c4-plugin-sdk.md section 9;
// 08-profiles-roadmap-adrs.md section 2.5; ADR-067 decision 16).
func TestPullRequestChecks(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	same, changed := m.manifests()
	good := m.list(pack())
	const at = "plugins/acme/connector-x.yaml"
	packed := func(files map[string]string, edits map[string]string) func() []entry {
		return func() []entry { maps.Copy(files, edits); return []entry{m.list(files)} }
	}
	edited := func(f func(e entry)) func() []entry {
		return func() []entry { e := dup(good); f(e); return []entry{e} }
	}
	tools := `{"tools": [{"name": "query", "description": "Runs a query.", "inputSchema": {"type": "object"}}]}`
	for name, c := range map[string]struct {
		rule    string
		entries func() []entry
		// edit changes the repository of the case after it is written; at is the file of the
		// finding, that of the entry where it is "".
		edit     func(dir string)
		at       string
		settings string
		args     []string
	}{
		"nothing":                        {entries: edited(func(entry) {})},
		"a field that the format has no": {rule: "schema", entries: edited(func(e entry) { e["downloads"] = 7 })},
		"a word that is no status": {rule: "compat", entries: edited(func(e entry) {
			version(e)["compat"] = []any{entry{"release": "0.1.0", "status": "gate-passed", "checked": "2026-12-23T00:00:00Z"}}
		})},
		"the file of another id": {rule: "path", entries: edited(func(entry) {}), at: "plugins/acme/other.yaml", edit: func(dir string) {
			if err := os.Rename(m.path(dir+"/"+at), m.path(dir+"/plugins/acme/other.yaml")); err != nil {
				t.Error(err)
			}
		}},
		"an artifact by tag": {rule: "digest", entries: edited(func(e entry) { version(e)["artifact"] = "oci://" + m.reg.Host + "/acme/connector-x:0.1.0" })},
		"a reserved owner in another index": {rule: "reserved-owner", settings: "{name: site, lifetime: 24h}\n", at: "plugins/contrib/connector-x.yaml",
			entries: edited(func(e entry) { e["id"] = "contrib/connector-x"; e["publisher"].(entry)["id"] = "contrib" })},
		"no source":                        {rule: "source", entries: packed(pack("source: https://example.com/acme/connector-x\n", ""), nil)},
		"no support":                       {rule: "support", entries: packed(pack("support: {url: \"https://example.com/acme/help\"}\n", ""), nil)},
		"a broader credential":             {rule: "credential", entries: packed(pack("credential: read-only", "credential: broader"), nil)},
		"a closed plugin":                  {rule: "licence", entries: packed(pack("license: Apache-2.0", "license: LicenseRef-acme"), nil)},
		"a closed driven process":          {rule: "driven-licence", entries: packed(pack("license: MIT", "license: LicenseRef-commercial"), nil)},
		"a mark":                           {rule: "mark", entries: edited(func(e entry) { e["title"] = "Acme " + authoring.Lint().Marks[0] + " for X" })},
		"a tier":                           {rule: "tier", entries: edited(func(e entry) { e["title"] = "Acme official connector for X" })},
		"a title that is the system's":     {rule: "name", entries: edited(func(e entry) { e["title"] = "X logs" })},
		"a plugin of the dashboard server": {rule: "dashboard-plugin", entries: packed(pack(), map[string]string{"content/app/plugin.json": "{}\n"})},
		"one among its fixtures":           {rule: "dashboard-plugin", entries: packed(pack(), map[string]string{"fixtures/app/plugin.json": "{}\n"})},
		"two entries of one group": {rule: "group", at: "plugins/beta/connector-x.yaml", entries: func() []entry {
			b := dup(good)
			b["id"], b["publisher"].(entry)["id"] = "beta/connector-x", "beta"
			return []entry{good, b}
		}},
		"a rename to nothing": {rule: "renamed-to", entries: edited(func(e entry) { e["renamedTo"] = "acme/none" })},
		"an artifact that is not there": {rule: "artifact", entries: edited(func(e entry) {
			version(e)["artifact"] = "oci://" + m.reg.Host + "/acme/connector-x@sha256:" + strings.Repeat("ab", 32)
		})},
		"the digest of another plugin.yaml":    {rule: "artifact", entries: edited(func(e entry) { version(e)["manifestDigest"] = "sha256:" + strings.Repeat("0", 64) })},
		"another licence than plugin.yaml":     {rule: "manifest", entries: edited(func(e entry) { version(e)["license"] = "MIT" })},
		"another description than plugin.yaml": {rule: "manifest", entries: edited(func(e entry) { e["description"] = "Greets better than X does." })},
		"a key that did not sign":              {rule: "signature", entries: edited(func(e entry) { e["publisher"].(entry)["keys"] = []any{m.read("other.pub")} })},
		"an attestation that is not there": {rule: "attestation", entries: edited(func(e entry) {
			version(e)["attestations"] = []any{entry{"type": conformance, "digest": "sha256:" + strings.Repeat("cd", 32)}}
		})},
		"no attestation": {rule: "attestation", entries: edited(func(e entry) { version(e)["attestations"] = []any{} })},
		"recorded tool text of a server with no licence": {rule: "tool-text",
			entries: packed(pack(", license: MIT", ""), map[string]string{"fixtures/x-1.4.0/tools.json": tools})},
		"recorded tool text under an open licence": {entries: packed(pack(), map[string]string{"fixtures/x-1.4.0/tools.json": tools})},
		"a scenario that fails":                    {rule: "scenario", entries: packed(pack(), map[string]string{"content/broken.md": "# Broken\n"})},
		"a definition that no release serves":      {rule: "gate", entries: edited(func(entry) {}), args: []string{"--against", "0.2.0=" + changed}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := "repo-" + strings.ReplaceAll(name, " ", "-")
			m.repo(dir, c.settings, c.entries()...)
			if c.edit != nil {
				c.edit(dir)
			}
			r := m.run(append([]string{"index", "compose", dir, "--check"}, append(slices.Clone(c.args), map[bool][]string{true: {"--against", "0.1.0=" + same}}[c.args == nil]...)...)...)
			var refused []string
			for _, l := range strings.Split(strings.TrimSpace(r.out), "\n") {
				if l != "" && !strings.HasPrefix(l, "warning: ") {
					refused = append(refused, l)
				}
			}
			if c.rule == "" {
				if r.code != 0 || len(refused) != 0 {
					t.Errorf("exit %d, findings %q; stderr:\n%s", r.code, r.out, r.errOut)
				}
				if w := "the previous minor release is not evaluated: none"; !strings.Contains(r.errOut, w) {
					t.Errorf("stderr says no %q:\n%s", w, r.errOut)
				}
				return
			}
			if want := cmp.Or(c.at, at) + ": " + c.rule + ": "; r.code != 1 || !slices.ContainsFunc(refused, func(l string) bool { return strings.HasPrefix(l, want) }) {
				t.Errorf("exit %d, findings:\n%s\nstderr:\n%s\nwant one that starts %q", r.code, r.out, r.errOut, want)
			}
		})
	}
}

// What was published does not change, and what a pull request does not touch is not read again: a
// new version is held to its artifact, and an artifact that is gone stops no index.
func TestAnIndexGoesOn(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	same, _ := m.manifests()
	good, other := m.list(pack()), m.list(pack(y...))
	m.repo("repo", "", good, other)
	m.do(0, "index", "compose", "repo", "--out", "v1.json", "--against", "0.1.0="+same)
	m.do(0, "index", "sign", "v1.json", "--key", "index.key")
	next := func(args ...string) result {
		return m.run(append([]string{"index", "compose", "repo", "--previous", "v1.json", "--key", "index.pub", "--against", "0.1.1=" + same}, args...)...)
	}
	moved := dup(good)
	version(moved)["artifact"] = version(other)["artifact"]
	m.repo("repo", "", moved, other)
	if r := next("--check"); r.code != 1 || !strings.Contains(r.out, "plugins/acme/connector-x.yaml: immutable: ") {
		t.Errorf("a published version that changed: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	keys := dup(good)
	keys["publisher"].(entry)["keys"] = []any{m.read("other.pub")}
	m.repo("repo", "", keys, other)
	if r := next("--check"); r.code != 1 || !strings.Contains(r.out, "plugins/acme/connector-x.yaml: signature: 0.1.0: ") || !strings.Contains(r.out, "warning: plugins/acme/connector-x.yaml: review: ") {
		t.Errorf("another key of the publisher: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	keys["publisher"].(entry)["keys"] = []any{m.read("other.pub"), m.read("author.pub")}
	m.repo("repo", "", keys, other)
	if r := next("--check"); r.code != 0 || !strings.Contains(r.out, "warning: plugins/acme/connector-x.yaml: review: ") {
		t.Errorf("one more key of the publisher: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	m.repo("repo", "", good, other)
	m.reg = ocitest.New(t, ocitest.Options{}) // no artifact is where the entries say
	gone := dup(good)
	version(gone)["artifact"] = "oci://" + m.reg.Host + "/away@" + strings.SplitN(version(good)["artifact"].(string), "@", 2)[1]
	m.repo("repo", "", gone, other)
	if r := next("--check"); r.code != 1 || !strings.Contains(r.out, "plugins/acme/connector-x.yaml: artifact: 0.1.0: ") {
		t.Errorf("a version that moved to where it is not: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
}

// On every release compose writes compat for the latest version of every plugin: gate-passed on
// one that serves what the pack was attested on, and incompatible on one that serves another
// minor of a definition of major 0, which refuses nothing (08-profiles-roadmap-adrs.md section
// 2.5; ADR-040).
func TestReleaseWritesCompat(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	same, changed := m.manifests()
	x, other := m.list(pack()), m.list(pack(y...))
	compat := func(doc string) map[string][]string {
		t.Helper()
		var d struct {
			Serial  int
			Plugins []struct {
				ID       string
				Versions []struct {
					Compat []struct{ Release, Status string }
				}
			}
		}
		if err := json.Unmarshal([]byte(m.read(doc)), &d); err != nil {
			t.Fatal(err)
		}
		out := map[string][]string{}
		for _, p := range d.Plugins {
			for _, c := range p.Versions[0].Compat {
				out[p.ID] = append(out[p.ID], c.Release+" "+c.Status)
			}
		}
		return out
	}
	is := func(doc string, want map[string][]string) {
		t.Helper()
		if got := compat(doc); !maps.EqualFunc(got, want, slices.Equal[[]string]) {
			t.Errorf("compat of %s is %v; want %v", doc, got, want)
		}
	}
	m.repo("repo", "", x, other)
	m.do(0, "index", "compose", "repo", "--out", "v1.json", "--against", "0.1.0="+same)
	m.do(0, "index", "sign", "v1.json", "--key", "index.key")
	is("v1.json", map[string][]string{"acme/connector-x": {"0.1.0 gate-passed"}, "acme/connector-y": {"0.1.0 gate-passed"}})
	r := m.do(0, "index", "compose", "repo", "--out", "v2.json", "--previous", "v1.json", "--key", "index.pub", "--against", "0.1.0="+same, "--against", "0.2.0="+changed)
	if !strings.Contains(r.out, "warning: plugins/acme/connector-x.yaml: gate: 0.1.0: the release 0.2.0 denies it by check 2 ") {
		t.Errorf("the findings of the release:\n%s", r.out)
	}
	if strings.Contains(r.errOut, "previous minor release is not evaluated") {
		t.Errorf("two minors, and stderr says:\n%s", r.errOut)
	}
	is("v2.json", map[string][]string{"acme/connector-x": {"0.2.0 incompatible", "0.1.0 gate-passed"}, "acme/connector-y": {"0.2.0 incompatible", "0.1.0 gate-passed"}})

	// A new version that one of the two releases admits is listed, and says so.
	x2 := m.list(pack("version: 0.1.0", "version: 0.2.0"))
	x2["versions"] = append(x2["versions"].([]any), version(x))
	m.do(0, "index", "sign", "v2.json", "--key", "index.key")
	m.repo("repo", "", x2, other)
	m.do(0, "index", "compose", "repo", "--out", "v3.json", "--previous", "v2.json", "--key", "index.pub", "--against", "0.1.0="+same, "--against", "0.2.0="+changed)
	is("v3.json", map[string][]string{"acme/connector-x": {"0.2.0 incompatible", "0.1.0 gate-passed"}, "acme/connector-y": {"0.2.0 incompatible", "0.1.0 gate-passed"}})
}

// The key that a release binary carries signs what is under a reserved owner, and no other key
// does: a pack under contrib/ that the project index lists is checked, found, installed and
// admitted by the gate with no signer in trust.yaml (ADR-067 decision 20; ADR-020 decision 49).
func TestTheReleaseKeySignsContribPacks(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	same, _ := m.manifests()
	m.do(0, "key", "generate", "release")
	// A contrib id packs in this repository alone (ADR-048 decision 23).
	m.write(map[string]string{"go.mod": "module github.com/mutex-solutions/aiops-platform\n"})
	m.release = trusted.ReleaseKey(t, []byte(m.read("release.pub")))
	ours := func(key, version string) entry {
		return m.listAs(pack("id: acme/connector-x", "id: contrib/connector-x", "{id: acme}", "{id: contrib}", "version: 0.1.0", "version: "+version), "contrib/"+key+"-", key)
	}
	e, stranger := ours("release", "0.1.0"), ours("author", "0.2.0")
	m.repo("repo", "", stranger)
	if r := m.run("index", "compose", "repo", "--check", "--against", "0.1.0="+same); r.code != 1 || !strings.Contains(r.out, "plugins/contrib/connector-x.yaml: signature: 0.2.0: ") {
		t.Errorf("a contrib pack that another key signed: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	m.repo("repo", "", e)
	m.do(0, "index", "compose", "repo", "--out", "index-v1.json", "--against", "0.1.0="+same)
	m.do(0, "index", "sign", "index-v1.json", "--key", "release.key")
	served := httptest.NewServer(http.FileServerFS(fstest.MapFS{
		"index-v1.json":               {Data: readFile(t, m.path("index-v1.json"))},
		"index-v1.json.sigstore.json": {Data: readFile(t, m.path("index-v1.json.sigstore.json"))},
	}))
	defer served.Close()
	m.do(0, "index", "add", "project", served.URL+"/index-v1.json", "--key", "release", "--ids", "contrib/*")
	if r := m.do(0, "plugin", "search", "x"); !strings.HasPrefix(r.out, "contrib/connector-x@0.1.0: ") {
		t.Errorf("plugin search: %q", r.out)
	}
	if r := m.run("plugin", "install", version(stranger)["artifact"].(string), "--profile", "dev"); r.code != 1 || !strings.Contains(r.errOut, "check 5") {
		t.Errorf("a contrib pack that another key signed: exit %d, %s", r.code, r.errOut)
	}
	m.do(0, "plugin", "install", "contrib/connector-x@0.1.0", "--profile", "dev")
	if r := m.run("profile", "render", "--profile", "dev"); strings.Contains(r.errOut, "contrib/connector-x") {
		t.Errorf("profile render denies the pack: %s", r.errOut)
	}
	if r := m.run("plugin", "verify", "contrib/connector-x@0.1.0"); r.code != 0 {
		t.Errorf("plugin verify: exit %d, %s", r.code, r.errOut)
	}
	m.release = nil
	if r := m.run("profile", "render", "--profile", "dev"); !strings.Contains(r.errOut, "is not the release key the binary carries") {
		t.Errorf("a binary that carries no release key: exit %d, %s", r.code, r.errOut)
	}
}

func TestTheIndexReplaysAReleaseSignedContribPackOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset: the connector scenario boots the server on PostgreSQL")
	}
	m := newMarket(t)
	reg, signed, lim, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	m.server = servepkg.Distribution{Registry: reg, Signed: signed, Limits: lim, Shipped: dist.Shipped()}
	m.write(map[string]string{"same.yaml": string(signed)})
	m.do(0, "key", "generate", "release")
	// A contrib id packs in this repository alone (ADR-048 decision 23).
	m.write(map[string]string{"go.mod": "module github.com/mutex-solutions/aiops-platform\n"})
	m.release = trusted.ReleaseKey(t, []byte(m.read("release.pub")))
	files := map[string]string{}
	ref := os.DirFS("../../examples/reference-pack")
	if err := fs.WalkDir(ref, ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, err := fs.ReadFile(ref, name)
			files[name] = string(b)
			return err
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const id = "contrib/connector-logs"
	const at = "plugins/" + id + ".yaml"
	ours := func(key, version string) entry {
		pack := maps.Clone(files)
		pack["plugin.yaml"] = strings.NewReplacer("example/connector-victorialogs", id, "{id: example}", "{id: contrib}",
			"title: Example connector for VictoriaLogs", "title: Recorded logs connector", "version: 0.1.0", "version: "+version).Replace(pack["plugin.yaml"])
		return m.listAs(pack, "contrib/"+key+"-", key)
	}
	// Both drafts and the indexed artifact replay from the same distribution.
	e, stranger := ours("release", "0.1.0"), ours("author", "0.2.0")
	m.repo("repo", "", stranger)
	if r := m.run("index", "compose", "repo", "--check", "--against", "0.1.0=same.yaml"); r.code != 1 || !strings.Contains(r.out, at+": signature: 0.2.0: ") {
		t.Errorf("a contrib pack that another key signed: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	pretender := dup(stranger)
	pretender["publisher"].(entry)["keys"] = []any{m.read("release.pub")}
	m.repo("repo", "", pretender)
	if r := m.run("index", "compose", "repo", "--check", "--against", "0.1.0=same.yaml"); r.code != 1 || !strings.Contains(r.out, at+": signature: 0.2.0: ") {
		t.Errorf("listing the release key did not prove the signature: exit %d, %q, %s", r.code, r.out, r.errOut)
	}
	m.repo("repo", "", e)
	if r := m.do(0, "index", "compose", "repo", "--check", "--against", "0.1.0=same.yaml"); !strings.Contains(r.errOut, "connector scenario: replay passed for "+id) {
		t.Errorf("compose did not finish the connector replay: %s", r.errOut)
	}
}

func put(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

// realGit is a git that makes a repository.
func realGit(t testing.TB) string {
	t.Helper()
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if exec.Command(filepath.Join(d, "git"), "init", "--quiet", "--bare", filepath.Join(t.TempDir(), "probe")).Run() == nil {
			return filepath.Join(d, "git")
		}
	}
	t.Fatal("no git on PATH makes a repository, and the workflows of an index run git")
	return ""
}
