// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const mirrorDir = root + "/deploy/mirror"

// The list of the mirror script is that of the register: each image that a chart or a compose file
// has a user pull, by its digest (08-profiles-roadmap-adrs.md section 4.1).
func TestTheMirrorListIsThatOfTheRegister(t *testing.T) {
	out := "# What a site pulls, from tools/upstream-components.yaml: go test ./test/deploy -update writes it.\n# <role key><tab><reference by digest>\n"
	seen := map[string]bool{}
	for _, e := range register(t) {
		if !slices.Contains(texts(e.fields["modes"]), "pull") {
			continue
		}
		l, _ := e.fields["images"].([]any)
		for _, im := range l {
			ref := im.(map[string]any)["ref"].(string)
			role, _ := e.fields["role"].(string)
			if !seen[ref] {
				out += role + "\t" + ref + "\n"
			}
			seen[ref] = true
		}
	}
	kept(t, mirrorDir+"/images.txt", out)
	for _, f := range []string{compose + "/dev.yaml", compose + "/self-host-full.yaml", serverChart + "/values.yaml", root + "/plugins/command-agent/internal/cluster/cluster.go"} {
		for _, d := range regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindAllString(read(t, f), -1) {
			if !strings.Contains(out, d) {
				t.Errorf("%s pulls %s, which the list lacks", f, d)
			}
		}
	}
}

// The script copies by digest alone, and a release with the images that its artifact names.
func TestTheMirrorScript(t *testing.T) {
	dir := t.TempDir()
	digest := func(n string) string { return "sha256:" + strings.Repeat(n, 64) }
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"%s"},"subject":{"mediaType":"m","digest":"%s","size":3},"annotations":{"vnd.aiops.builder.image":"%s","vnd.aiops.ctl.image":"%s"}}`,
		digest("0"), digest("a"), digest("b"), digest("c"))
	release := fmt.Sprintf("registry.example.com/aiops/release@sha256:%x", sha256.Sum256([]byte(manifest)))
	for name, text := range map[string]string{"manifest.json": manifest,
		"crane": "#!/bin/sh\nif [ \"$1\" = manifest ]; then cat " + dir + "/manifest.json; exit; fi\necho \"$@\" >> " + dir + "/calls\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		_ = os.Remove(dir + "/calls")
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{mirrorDir + "/mirror.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		b, err := cmd.CombinedOutput()
		calls, _ := os.ReadFile(dir + "/calls")
		return string(b) + string(calls), err
	}
	out, err := run("--to", "mirror.example.org/site", "--with", "crane", "--only", "metrics-store", "--release", release)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var calls []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "copy ") {
			calls = append(calls, l)
		}
	}
	const mimir = "e4ff85d922c7c0a5131576d2659a1b98b3abfd73c92448dccf8ad3a6049a7ed8"
	want := []string{"copy grafana/mimir@sha256:" + mimir + " mirror.example.org/site/grafana/mimir:3.2.4"}
	for _, n := range []string{"a", "c", "b"} {
		want = append(want, "copy registry.example.com/aiops/release@"+digest(n)+" mirror.example.org/site/aiops/release:"+strings.Repeat(n, 16))
	}
	_, d, _ := strings.Cut(release, "@sha256:")
	want = append(want, "copy "+release+" mirror.example.org/site/aiops/release:"+d[:16])
	if !slices.Equal(calls, want) {
		t.Errorf("the script made\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	if out, err := run("--to", "m.example.org", "--dry-run"); err != nil || strings.Contains(out, "\ncopy ") || strings.Count(out, " -> m.example.org/") != strings.Count(read(t, mirrorDir+"/images.txt"), "\t") {
		t.Errorf("a dry run: %v\n%s", err, out)
	}
	for args, says := range map[string]string{"--with crane": "--to", "--to m --with podman": "podman", "--to m --with crane --only nothing-like-it": "--only",
		"--to m --with crane --only metrics-store --release registry.example.com/aiops:1": "by digest", "--to m --with crane --only metrics-store --release r.example.com/a@" + digest("9"): "another digest"} {
		if out, err := run(strings.Fields(args)...); err == nil || !strings.Contains(out, says) {
			t.Errorf("%s: %v: %s", args, err, out)
		}
	}
}
