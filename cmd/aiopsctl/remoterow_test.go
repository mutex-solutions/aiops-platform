package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// A remote row that test/trusted.RemoteRow writes through the code of install is what
// boot admits (ADR-020 decisions 32 and 38): aiopsctl profile render, which admits a
// profile as boot does on the manifest that the binary embeds, passes every check of the
// row of examples/echoer-remote, but the clauses that need a connection or tenants.
// Under a non-reserved id its signer is the key that the writer lists in trust.yaml for
// the id and the runtime remote; under aiops/ it is the release key that the binary
// carries, the key of a test release (trusted.Sign), which the writer lists nowhere, and
// a binary that carries another release key denies the row with check 5 (ADR-020
// decision 43, reading 5; 08:503).
func TestARemoteRowWrittenThroughTheCodeOfInstall(t *testing.T) {
	expectfail.Test(t, "lane A3: the writer of a remote row is not built", func(t *testing.T) {
		example := filepath.Join("..", "..", "examples", "echoer-remote")
		manifest, err := os.ReadFile(filepath.Join(example, "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := os.ReadFile(filepath.Join(example, "bundle.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		_, pub := trusted.Sign(t, []byte("distVersion: 1\n"))
		blk, _ := pem.Decode(pub)
		if blk == nil {
			t.Fatalf("the release key of a test release is no PEM block: %s", pub)
		}
		sum := sha256.Sum256(blk.Bytes)
		release := base64.StdEncoding.EncodeToString(sum[:])
		for _, c := range []struct {
			id, key string // the id of the row's plugin, and the id of the release key of the binary
			denial  string // what check 5 says of the row, "" for none
		}{
			{"example/echoer-remote", "test-release", ""},
			{"aiops/echoer-remote", release, ""},
			{"aiops/echoer-remote", "another", "its signer " + release + " is not the release key the binary carries"},
		} {
			home := filepath.Join(t.TempDir(), "home")
			owner, _, _ := strings.Cut(c.id, "/")
			m := bytes.ReplaceAll(manifest, []byte("example/echoer-remote"), []byte(c.id))
			a := trusted.Artifact{Manifest: bytes.Replace(m, []byte("publisher: {id: example}"), []byte("publisher: {id: "+owner+"}"), 1),
				Bundle: bytes.ReplaceAll(bundle, []byte("example/echoer-remote"), []byte(c.id)), Definitions: `{"echoers": {"version": "0.2", "suite": 5}}`,
				Release: owner == "aiops"}
			if err := trusted.RemoteRow(t, home, "p", a); err != nil {
				t.Fatalf("%s: %v", c.id, err)
			}
			if err := writeFiles(home, map[string]string{"profiles/p/profile.yaml": "bundles: [" + c.id + "]\n"}); err != nil {
				t.Fatal(err)
			}
			r := doWith(t, os.DirFS("/"), map[string]string{"PWD": home}, &boot.Release{KeyID: c.key}, "profile", "render", "--profile", "p", "--home", home, "--server", "--dump")
			_, gate, _ := strings.Cut(r.out, "## gate\n")
			gate, _, _ = strings.Cut(gate, "\n\n")
			lines := strings.Split(gate, "\n")
			for _, l := range lines {
				if want := ": pass"; strings.HasPrefix(l, "check 5 ") && c.denial != "" {
					if !strings.Contains(l, "1 failed") || !strings.Contains(r.out, `row "echoer-remote:echoer-remote": the installed artifact `+c.id) || !strings.Contains(r.out, c.denial) {
						t.Errorf("%s with the release key %s: %q; want check 5 to deny the row: %s\n%s", c.id, c.key, l, c.denial, r.out)
					}
				} else if !strings.Contains(l, want) {
					t.Errorf("%s with the release key %s: %q; want every check to pass\n%s", c.id, c.key, l, r.out)
				}
			}
			if len(lines) != 10 || c.denial == "" && strings.Contains(r.out, "detached") {
				t.Errorf("%s with the release key %s: the gate %q; want ten checks and the row attached\n%s", c.id, c.key, lines, r.out)
			}
		}
	})
}
