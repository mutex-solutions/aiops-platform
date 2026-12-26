// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// realSuites is the suites/ that a release build of the test distribution embeds in its
// aiopsctl, as far as a pack of echoers runs it: the binaries are compiled from what the
// builder writes for example-scoped.
func realSuites(t *testing.T) fs.FS {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "examples/scoped"
	data, err := os.ReadFile(filepath.Join(repo, pkg, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := boot.ReadManifest("plugin.yaml", data, boot.ManifestLenient)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	for p, src := range builder.SuitesGo(map[string]int{"echoers": 6},
		[]builder.SuitePlugin{builder.SuitePluginOf("github.com/mutex-solutions/aiops-platform/"+pkg, "Plugin", m)}) {
		name := filepath.Base(filepath.Dir(p))
		if name != "echoers" && name != "scenario-echo" {
			continue
		}
		// The file enters the module as an overlay, in a directory of its own.
		file, overlay := filepath.Join(out, name+"_test.go"), filepath.Join(out, name+".json")
		replace, err := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(repo, "test", "dist", "zz-"+name, "zz_test.go"): file}})
		if err != nil {
			t.Fatal(err)
		}
		for f, b := range map[string][]byte{file: src, overlay: replace} {
			if err := os.WriteFile(f, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("go", "test", "-c", "-vet=off", "-overlay", overlay, "-o", filepath.Join(out, "suites", name+".test"), "./test/dist/zz-"+name)
		cmd.Dir = repo
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go test -c of %s: %v\n%s", name, err, b)
		}
	}
	return os.DirFS(out)
}

// The two packs of the residue case are packed, signed, pushed and admitted by the gate with
// the suites of a release, which mount the plugin of their row with a fake of each
// definition that it needs (ADR-060 decision 46; ADR-064 decisions 33 and 42).
func TestVaultPacksPassTheSuitesOfARelease(t *testing.T) {
	if apart(t) {
		return
	}
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home, work, suites := t.TempDir(), t.TempDir(), realSuites(t)
	trusted.Write(t, home, d.Signed)
	if err := installPurged(home, ""); err != nil {
		t.Fatal(err)
	}
	against, err := filepath.Abs("distribution.yaml")
	if err != nil {
		t.Fatal(err)
	}
	reg := ocitest.New(t, ocitest.Options{}).Host
	ctl := func(dir string, args ...string) string {
		var out, errOut bytes.Buffer
		if code := aiopsctl.Run(t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errOut, Dir: dir, Files: os.DirFS("/"),
			Environ: []string{"PWD=" + dir, "AIOPS_HOME=" + home, "AIOPS_KEY_PASSWORD=test"}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Release: d.Release, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: suites}); code != 0 {
			t.Fatalf("aiopsctl %q: exit %d\n%s", args, code, errOut.String())
		}
		return strings.TrimSpace(out.String())
	}
	ctl(work, "key", "generate", "author")
	ctl(work, "trust", "add", "author.pub", "--ids", "acme/*")
	for _, id := range []string{vaultOne, vaultTwo} {
		name := filepath.Base(id)
		src, err := filepath.Abs(filepath.Join("..", "infra", "testdata", "packs", name))
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(work, name)
		ctl(src, "plugin", "pack", "--out", out)
		ctl(work, "plugin", "sign", "--key", "author.key", "--out", out)
		spec := ctl(work, "plugin", "push", reg+"/"+name, "--out", out)
		ctl(work, "plugin", "gate", spec, "--against", against)
	}
}
