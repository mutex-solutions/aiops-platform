// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The path of an index on the test distribution, from its repository to the row of a site: the
// author packs, signs and pushes, the CI of the index composes against the release and signs, and
// the operator adds the index, finds the pack in it and installs it by its id, which locks the
// digest that the index lists. The gate of the release then judges the record: with the index gone
// from trust.yaml, the row is denied by check 5 (ADR-061 decision 88; ADR-067 decisions 14 to 19;
// the first half of leg D).
func TestAnIndexFromItsRepositoryToAProfile(t *testing.T) {
	work, home := t.TempDir(), filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, d.Signed)
	if err := writeFiles(home, map[string]string{
		"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml": "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider}\n",
		"profiles/dev/aiops.patch.yml": "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, roles: [api], config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider, roles: [api]}\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n",
	}); err != nil {
		t.Fatal(err)
	}
	files := maps.Clone(echoPack)
	files["plugin.yaml"] += "source: https://example.com/src\nsupport: {url: \"https://example.com/help\"}\n"
	if err := writeFiles(work, files); err != nil {
		t.Fatal(err)
	}
	reg := ocitest.New(t, ocitest.Options{})
	served := httptest.NewServer(http.FileServer(http.Dir(work)))
	defer served.Close()
	url := served.URL + "/index-v1.json"
	env := map[string]string{"PWD": work, "AIOPS_HOME": home, "AIOPS_KEY_PASSWORD": "test"}
	do := func(code int, args ...string) result {
		t.Helper()
		r := doTest(t, env, standIns, args...)
		if r.code != code {
			t.Fatalf("%q: exit %d, stdout %q; stderr:\n%s", args, r.code, r.out, r.errOut)
		}
		return r
	}
	for _, args := range [][]string{{"key", "generate", "author"}, {"key", "generate", "index"}, {"key", "generate", "other"}, {"trust", "add", "author.pub", "--ids", "acme/*"},
		{"plugin", "pack", "--out", "out"}, {"plugin", "sign", "--key", "author.key", "--out", "out"}} {
		do(0, args...)
	}
	spec := strings.TrimSpace(do(0, "plugin", "push", reg.Host+"/echo-pack", "--out", "out").out)
	author, err := os.ReadFile(filepath.Join(work, "author.pub"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := json.Marshal(map[string]any{"id": "acme/echo-pack", "publisher": map[string]any{"id": "acme", "keys": []string{string(author)}}, "title": "Acme echo pack",
		"source": "https://example.com/src", "support": map[string]string{"url": "https://example.com/help"},
		"versions": []any{map[string]any{"version": "0.1.0", "artifact": spec, "manifestDigest": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(files["plugin.yaml"]))), "runtimes": []string{},
			"license": "Apache-2.0", "requires": map[string]any{"definitions": map[string]any{"echoers": []string{"0.2"}}}, "attestations": []any{map[string]string{"type": attestationType, "digest": attestationIn(t, filepath.Join(work, "out"))}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFiles(work, map[string]string{"repo/index.yaml": "name: project\nlifetime: 24h\n", "repo/plugins/acme/echo-pack.yaml": string(entry)}); err != nil {
		t.Fatal(err)
	}
	against, err := filepath.Abs(filepath.Join("..", "..", "test", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if r := do(0, "index", "compose", "repo", "--out", "index-v1.json", "--against", "0.1.0="+against); r.out != "" || !strings.Contains(r.errOut, "index project: serial 1") {
		t.Errorf("index compose: stdout %q, stderr %q", r.out, r.errOut)
	}
	do(0, "index", "sign", "index-v1.json", "--key", "other.key")
	do(0, "index", "add", "project", url, "--key", "index.pub", "--ids", "acme/*")
	if r := do(1, "plugin", "search"); r.out != "" || !strings.Contains(r.errOut, "does not verify with the key of the index, and nothing reads the document") {
		t.Errorf("plugin search on a document that another key signed: stdout %q, stderr %q", r.out, r.errOut)
	}
	do(0, "index", "sign", "index-v1.json", "--key", "index.key")
	do(0, "index", "verify", url, "--key", "index.pub", "--name", "project")
	if r := do(0, "plugin", "search", "echo"); !strings.HasPrefix(r.out, "acme/echo-pack@0.1.0: Acme echo pack (index project)\n") || !strings.Contains(r.out, "checked against: 0.1.0 gate-passed\n") || !strings.Contains(r.out, "spec: "+spec+"\n") {
		t.Errorf("plugin search: %q", r.out)
	}
	if r := do(0, "plugin", "install", "acme/echo-pack@0.1.0", "--profile", "dev"); !strings.Contains(r.errOut, "the index project lists acme/echo-pack@0.1.0 at "+spec) {
		t.Errorf("plugin install by id: stderr %q", r.errOut)
	}
	_, digest, _ := strings.Cut(spec, "@")
	if b, err := os.ReadFile(filepath.Join(home, "profiles", "dev", "plugins.lock")); err != nil || !strings.Contains(string(b), "{id: acme/echo-pack, digest: "+digest+",") {
		t.Errorf("plugins.lock: %q, %v; want the digest %s", b, err, digest)
	}
	denied := `row "echo-pack:hello"`
	if r := doTest(t, env, standIns, "profile", "render", "--profile", "dev", "--home", home); strings.Contains(r.errOut, "came through the index") {
		t.Errorf("profile render with the index: %s", r.errOut)
	}
	b, err := os.ReadFile(filepath.Join(home, "trust.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	signers, _, ok := strings.Cut(string(b), "indexes:")
	if !ok || os.WriteFile(filepath.Join(home, "trust.yaml"), []byte(signers), 0o600) != nil {
		t.Fatalf("trust.yaml: %s", b)
	}
	if r := doTest(t, env, standIns, "profile", "render", "--profile", "dev", "--home", home); !strings.Contains(r.errOut, denied) || !strings.Contains(r.errOut, "it came through the index project, which indexes of trust.yaml does not name") {
		t.Errorf("profile render with no index in trust.yaml: exit %d, stdout %q, stderr %s", r.code, r.out[:min(len(r.out), 300)], r.errOut)
	}
}

const attestationType = "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1"

// attestationIn is the digest of the bundle of the conformance attestation in the layout.
func attestationIn(t *testing.T, layout string) string {
	t.Helper()
	blobs, err := filepath.Glob(filepath.Join(layout, "blobs", "sha256", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range blobs {
		var m struct {
			Layers      []struct{ Digest string }
			Annotations map[string]string
		}
		if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &m) == nil && m.Annotations["dev.sigstore.bundle.predicateType"] == attestationType {
			return m.Layers[0].Digest
		}
	}
	t.Fatalf("%s holds no conformance attestation", layout)
	return ""
}
