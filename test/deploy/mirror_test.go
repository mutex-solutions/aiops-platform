// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

const (
	mirrorDir  = root + "/deploy/mirror"
	agentChart = root + "/agent/chart/aiops-agent"
)

// The list of the mirror script is that of the register: each image that a chart or a compose file
// has a user pull, by its digest (08-profiles-roadmap-adrs.md section 4.1).
func TestTheMirrorListIsThatOfTheRegister(t *testing.T) {
	out := "# What a site pulls, from tools/upstream-components.yaml: go test ./test/deploy -update writes it.\n# <role key><tab><reference by digest>\n"
	seen := map[string]bool{}
	for _, e := range register(t) {
		if !slices.Contains(texts(e.fields["modes"]), "pull") {
			continue
		}
		// An upstream whose plugin the release holds back has nothing to do at a site (ADR-003 decision 11).
		bundle, _ := e.fields["bundle"].(string)
		if _, err := fs.Stat(dist.Withheld(), "bundles/"+bundle+"/bundle.yaml"); err == nil {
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

// With the values that the script names, every image of both charts comes from the mirror, at the path
// to which the script copies it.
func TestTheMirrorServesBothCharts(t *testing.T) {
	const to = "mirror.example.org/site"
	list := read(t, mirrorDir+"/images.txt")
	under := func(chart string, all []charts.Resource) {
		t.Helper()
		n := 0
		for _, image := range charts.Images(all) {
			if strings.HasPrefix(image, "<nil>@") {
				continue // of a collector, for which the operator has the repository
			}
			n++
			path, digest, _ := strings.Cut(image, "@")
			repo, ours := strings.CutPrefix(path, to+"/")
			repo, _, _ = strings.Cut(repo, ":")
			i := strings.Index(list, digest)
			if !ours || i < 0 && !strings.HasPrefix(repo, "aiops/") || i >= 0 && !strings.Contains(list[strings.LastIndex(list[:i], "\n")+1:i], repo) {
				t.Errorf("%s pulls %s, which is not where the mirror has it", chart, image)
			}
		}
		if n < 4 {
			t.Errorf("%s has %d images", chart, n)
		}
	}
	out, err := exec.CommandContext(t.Context(), "sh", mirrorDir+"/mirror.sh", "--to", to, "--dry-run").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	h := charts.New(t, serverChart, packaged...)
	var values map[string]any
	if err := yaml.Unmarshal([]byte(read(t, serverChart+"/values.yaml")), &values); err != nil {
		t.Fatal(err)
	}
	set := "kernel.image=" + to + "/aiops/aiops@sha256:" + strings.Repeat("2", 64) + ",global.imageRegistry=" + to
	for _, role := range []string{"gateway", "metricsStore", "profilesStore", "objectStore"} {
		set += "," + role + ".image=" + to + "/" + strings.TrimPrefix(fmt.Sprint(charts.At(values, role, "image")), "docker.io/")
	}
	wait := charts.At(values, "tracesStore", "initContainers").([]any)
	wait[0].(map[string]any)["image"] = to + "/" + strings.TrimPrefix(fmt.Sprint(charts.At(values, "objectStore", "image")), "docker.io/")
	first, err := json.Marshal(wait)
	if err != nil {
		t.Fatal(err)
	}
	under("aiops", render(t, h, webhook, "--set", set, "--set-json", "tracesStore.initContainers="+string(first)))
	if !strings.Contains(string(out), "tracesStore.initContainers") {
		t.Error("the script does not name tracesStore.initContainers")
	}

	a := charts.New(t, agentChart, "k8s-monitoring-4.6.0.tgz")
	for _, key := range []string{"k8s-monitoring.global.image.registry=$to", "k8s-monitoring.global.imageRegistry=$to", "ctl.authorities=$to/grafana/alloy"} {
		key = strings.ReplaceAll(key, "$to", to)
		if !strings.Contains(string(out), key) {
			t.Errorf("the script does not name %s", key)
		}
	}
	all, err := a.Render(t, "aiops-agent", "telemetry", read(t, root+"/test/agent/testdata/cluster/all.yaml"), "--set", "enrol.tokenSecret=a,ctl.image="+to+"/aiops/aiopsctl@sha256:"+strings.Repeat("1", 64)+
		",k8s-monitoring.global.image.registry="+to+",k8s-monitoring.global.imageRegistry="+to+",ctl.authorities="+to+"/grafana/alloy")
	if err != nil {
		t.Fatal(err)
	}
	under("aiops-agent", all)
	collectors := 0
	for _, r := range all {
		if r["kind"] == "Alloy" {
			if collectors++; charts.At(r, "spec", "global", "image", "registry") != to {
				t.Errorf("the collector %v pulls from %v", charts.At(r, "metadata", "name"), charts.At(r, "spec", "global", "image", "registry"))
			}
		}
	}
	if collectors != 4 {
		t.Errorf("%d collectors, want the four", collectors)
	}
}
