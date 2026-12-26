// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// TestLegD is leg D, the index and the gate (docs/architecture/00-decisions.md section 7.1), with the aiopsctl
// of the release alone: an index lists the reference pack, plugin search verifies the signature of the document
// before it parses it, and the pack is installed by its id. The gate of the release then refuses a pack that
// needs a version of a definition which the release does not serve, one with no attestation and one with that
// of another artifact, one whose manifest has an unknown major, and one whose bundle changes a row that is
// there or inserts a row of a plugin that is not instantiable.
func TestLegD(t *testing.T) {
	r := theRelease(t)
	d := newDesk(t, r, "")
	m, manifest := thePack(t), exitenv.Read(t, filepath.Join(reference(), "plugin.yaml"))
	reg := ocitest.New(t, ocitest.Options{})
	for _, key := range []string{"author", "index", "other"} {
		d.does("", "key", "generate", key)
	}
	d.does("", "trust", "add", "author.pub", "--ids", "example/*,acme/*")
	d.does(reference(), "plugin", "pack", "--out", filepath.Join(d.work, "unsigned"))
	publish := func(name string, change func(dir string)) string {
		t.Helper()
		exitenv.CopyDir(t, filepath.Join(d.work, "unsigned"), filepath.Join(d.work, name))
		change(filepath.Join(d.work, name))
		return d.does("", "plugin", "push", reg.Host+"/"+name, "--out", name)
	}
	sign := func(dir string) { d.does("", "plugin", "sign", "--key", "author.key", "--out", dir) }
	good := publish(m.name(), sign)

	t.Run("the index", func(t *testing.T) {
		defer d.forTest(t)()
		var read atomic.Int32 // of the document
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path == "/served.json" {
				read.Add(1)
			}
			http.FileServer(http.Dir(d.work)).ServeHTTP(w, q)
		}))
		defer web.Close()
		statement := ""
		for _, x := range exitenv.ReadIndex(t, filepath.Join(d.work, m.name())) {
			if of := exitenv.ManifestOf(t, filepath.Join(d.work, m.name()), x); of.Annotations[exitenv.PredicateKey] == exitenv.AttestationURI {
				statement = of.Layers[0].Digest.String()
			}
		}
		entry, err := json.Marshal(map[string]any{"id": m.ID, "publisher": map[string]any{"id": m.Publisher.ID, "keys": []string{exitenv.Read(t, filepath.Join(d.work, "author.pub"))}},
			"title": m.Title, "description": m.Description, "source": m.Source, "support": map[string]string{"url": m.Support.URL},
			"versions": []any{map[string]any{"version": m.Version, "artifact": good, "manifestDigest": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest))), "runtimes": []string{},
				"license": m.License, "integrates": m.Integrates, "requires": map[string]any{"definitions": m.Requires.Definitions}, "attestations": []any{map[string]string{"type": exitenv.AttestationURI, "digest": statement}}}}})
		if err != nil {
			t.Fatal(err)
		}
		exitenv.Write(t, filepath.Join(d.work, "repo", "plugins", m.Publisher.ID, m.name()+".yaml"), string(entry))
		exitenv.Write(t, filepath.Join(d.work, "repo", "index.yaml"), "name: project\nlifetime: 24h\n")
		// compose checks the entry as the CI of the index does, the connector scenario of the pack among it.
		d.does("", "index", "compose", "repo", "--out", "document.json", "--against", "0.1.0="+filepath.Join(r.dir, "distribution.yaml"))
		serve := func(document []byte, key string) {
			t.Helper()
			exitenv.Write(t, filepath.Join(d.work, "served.json"), string(document))
			d.does("", "index", "sign", "served.json", "--key", key)
		}
		document := []byte(exitenv.Read(t, filepath.Join(d.work, "document.json")))
		d.does("", "index", "add", "project", web.URL+"/served.json", "--key", "index.pub", "--ids", "example/*")
		// What another key signed is not parsed: a document that is no JSON behind such a signature is refused by
		// the signature, as the whole one is, and by the key of the index it is refused by its form.
		serve(document, "other.key")
		const unread = "does not verify with the key of the index, and nothing reads the document"
		if got := d.run("", "plugin", "search"); got.Code != 1 || got.Out != "" || !strings.Contains(got.ErrOut, unread) {
			t.Errorf("a search in a document of another key: exit %d, %q, %q", got.Code, got.Out, got.ErrOut)
		}
		if err := os.WriteFile(filepath.Join(d.work, "served.json"), []byte("{ no document"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := d.run("", "plugin", "search"); got.Code != 1 || !strings.Contains(got.ErrOut, unread) {
			t.Errorf("a search in a document that is none: exit %d, %q", got.Code, got.ErrOut)
		}
		serve(document, "index.key")
		if got := d.does("", "plugin", "search", m.Integrates[0]["system"].(string)); !strings.HasPrefix(got, m.ID+"@"+m.Version+": "+m.Title+" (index project)\n") || !strings.Contains(got, "spec: "+good) {
			t.Errorf("plugin search says %q", got)
		}
		if read.Load() < 3 {
			t.Errorf("the document was read %d times", read.Load())
		}
		if got := d.run("", "plugin", "install", m.ID+"@"+m.Version, "--profile", connector.Profile); got.Code != 0 || !strings.Contains(got.ErrOut, "the index project lists "+m.ID+"@"+m.Version+" at "+good) {
			t.Errorf("the install by id: exit %d\n%s", got.Code, got.ErrOut)
		}
		d.does("", "plugin", "remove", m.ID, "--profile", connector.Profile)
	})

	edited := func(layer, old, new string) map[string]func([]byte) []byte {
		return map[string]func([]byte) []byte{layer: func(b []byte) []byte {
			if !bytes.Contains(b, []byte(old)) {
				t.Fatalf("the layer %s holds no %q", layer, old)
			}
			return bytes.Replace(b, []byte(old), []byte(new), 1)
		}}
	}
	rewritten := func(edit map[string]func([]byte) []byte, defs func(map[string]any)) func(string) {
		return func(dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			exitenv.Rewrite(t, filepath.Join(d.work, "unsigned"), dir, edit, defs)
			sign(dir)
		}
	}
	const row = "    - id: logs\n      plugin: aiops/tool-mcp\n"
	for name, c := range map[string]struct {
		check  int
		change func(dir string)
	}{
		"needs-another-version": {2, rewritten(edited(exitenv.LayerManifest, `tools: ["0.1"]`, `tools: ["0.9"]`), func(defs map[string]any) { defs["tools"].(map[string]any)["version"] = "0.9" })},
		"no-attestation": {10, func(dir string) {
			sign(dir)
			index := exitenv.ReadIndex(t, dir)
			kept := index[:0]
			for _, x := range index {
				if m := exitenv.ManifestOf(t, dir, x); m.Subject == nil || m.Annotations[exitenv.PredicateKey] != exitenv.AttestationURI && m.ArtifactType != exitenv.StatementType {
					kept = append(kept, x)
				}
			}
			exitenv.WriteIndex(t, dir, kept)
		}},
		"foreign-attestation": {10, func(dir string) {
			other := filepath.Join(d.work, "another")
			rewritten(edited(exitenv.LayerManifest, "description: Offers", "description: Shows"), nil)(other)
			sign(dir)
			exitenv.SwapAttestation(t, dir, other)
		}},
		"unknown-major":    {1, rewritten(edited(exitenv.LayerManifest, `manifestVersion: "1.0"`, `manifestVersion: "2.0"`), nil)},
		"changes-a-row":    {8, rewritten(edited(exitenv.LayerBundle, "- insert:\n", "- {id: tool-logs-query, enabled: false}\n- insert:\n"), nil)},
		"no-instantiable":  {8, rewritten(edited(exitenv.LayerBundle, row, strings.Replace(row, "aiops/tool-mcp", "aiops/tool-logs-query", 1)), nil)},
		"as-it-was-packed": {0, sign},
	} {
		t.Run(name, func(t *testing.T) {
			defer d.forTest(t)()
			spec := publish(name, c.change)
			before := exitenv.HomeTree(t, d.home)
			got := d.run("", "plugin", "install", spec, "--profile", connector.Profile)
			if c.check == 0 {
				if got.Code != 0 {
					t.Errorf("the pack itself is refused:\n%s", got.ErrOut)
				}
				d.does("", "plugin", "remove", m.ID, "--profile", connector.Profile)
				return
			}
			if denied := exitenv.DeniedChecks(got.Out + got.ErrOut); got.Code != 1 || !slices.Equal(denied, []int{c.check}) {
				t.Errorf("exit %d, denied by the checks %v, want check %d alone\n%s", got.Code, denied, c.check, got.ErrOut)
			}
			if changed := exitenv.Changed(before, exitenv.HomeTree(t, d.home)); len(changed) > 0 {
				t.Errorf("the refused install changed %v", changed)
			}
		})
	}
}
