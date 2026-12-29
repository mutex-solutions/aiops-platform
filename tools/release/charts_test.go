// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

const chartTag = "0.2.0"

func chartYAML(name, tag string) string {
	return "apiVersion: v2\nname: " + name + "\nversion: " + tag + `
description: A site
sources: [https://example.com/source]
annotations: {artifacthub.io/license: Apache-2.0}
`
}

func chartArchive(t *testing.T, name string, files ...[2]string) (string, []byte) {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, file := range files {
		if err := w.WriteHeader(&tar.Header{Name: file[0], Size: int64(len(file[1])), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, file[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(t.TempDir(), name)
	write(t, at, b.String())
	return at, b.Bytes()
}

func releaseCommand(t *testing.T, args ...string) error {
	t.Helper()
	return run(t.Context(), args, io.Discard, io.Discard)
}

func chartDigest(t *testing.T, dir string) string {
	t.Helper()
	_, all, err := openLayout(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Annotations[ocispec.AnnotationRefName] != chartTag {
		t.Fatalf("chart tag: %v", all)
	}
	return all[0].Digest.String()
}

func chartKey(t *testing.T) (string, string) {
	t.Helper()
	root := kerneltest.New(t)
	_, launcher := launchfake.New()
	var ops def.Operations
	kerneltest.Mount(root, launcher, operations.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/chart-key",
		Inject: []kernel.Dep{kernel.Need(def.Key)}, Apply: func(c *kernel.Context, _ any) error { ops = def.Key.Of(c); return nil }}))
	const password = "a throwaway key's password"
	t.Setenv(def.KeyPasswordVar, password)
	caller := def.Caller{Env: func(n string) (string, bool) { return password, n == def.KeyPasswordVar }}
	prefix := filepath.Join(t.TempDir(), "release")
	if _, err := ops.GenerateKey(t.Context(), def.KeyRequest{Caller: caller, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	return prefix + ".key", prefix + ".pub"
}

func TestTheChartKeepsItsArchiveVersionAndSignature(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	t.Setenv("REGISTRY_USER", "")
	t.Setenv("REGISTRY_PASSWORD", "")
	key, pub := chartKey(t)
	archive, raw := chartArchive(t, "aiops-"+chartTag+".tgz", [2]string{"aiops/Chart.yaml", chartYAML("aiops", chartTag)})
	dir, other := t.TempDir(), t.TempDir()
	for _, layout := range []string{dir, other} {
		if err := releaseCommand(t, "chart", archive, layout); err != nil {
			t.Fatal(err)
		}
	}
	digest := chartDigest(t, dir)
	if again := chartDigest(t, other); digest != again {
		t.Fatalf("the same archive gives %s and %s", digest, again)
	}
	for _, fallback := range []bool{false, true} {
		reg := ocitest.New(t, ocitest.Options{NoReferrers: fallback})
		const path = "charts/aiops"
		repo := reg.Host + "/" + path
		layout := dir
		if fallback {
			layout = other
		}
		from := layout + ":" + chartTag
		if err := releaseCommand(t, "sign-chart", from, repo, key, pub); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := releaseCommand(t, "push", "v"+chartTag, from, repo); err != nil {
				t.Fatal(err)
			}
		}
		if err := checkChart(t.Context(), chartTag, layout, repo); err != nil {
			t.Fatal(err)
		}
		b, ok := reg.Fetch(path, chartTag)
		var m ocispec.Manifest
		if err := json.Unmarshal(b, &m); !ok || err != nil || ocitest.Digest(b) != digest || m.Config.MediaType != chartConfigType ||
			m.MediaType != ocispec.MediaTypeImageManifest || m.SchemaVersion != 2 || m.ArtifactType != "" || m.Subject != nil ||
			len(m.Layers) != 1 || m.Layers[0].MediaType != chartLayerType {
			t.Fatalf("the chart manifest: %s, %v", b, err)
		}
		for k, want := range map[string]string{ocispec.AnnotationTitle: "aiops", ocispec.AnnotationVersion: chartTag,
			ocispec.AnnotationDescription: "A site", ocispec.AnnotationSource: "https://example.com/source", ocispec.AnnotationLicenses: "Apache-2.0"} {
			if m.Annotations[k] != want {
				t.Errorf("annotation %s: %q, want %q", k, m.Annotations[k], want)
			}
		}
		if _, ok := m.Annotations[ocispec.AnnotationCreated]; ok {
			t.Error("the chart has a creation time")
		}
		cfg, _ := reg.Fetch(path, m.Config.Digest.String())
		var metadata struct{ Name, Version, Description string }
		if err := json.Unmarshal(cfg, &metadata); err != nil || metadata.Name != "aiops" || metadata.Version != chartTag || metadata.Description != "A site" {
			t.Errorf("the chart config: %s, %v", cfg, err)
		}
		if b, ok := reg.Fetch(path, m.Layers[0].Digest.String()); !ok || !bytes.Equal(b, raw) {
			t.Error("the chart layer is not the original archive")
		}
		refs := reg.Referrers(path, digest)
		if len(refs) != 1 || refs[0].ArtifactType != bundleType || refs[0].Annotations[predicateKey] != signatureType {
			t.Fatalf("the chart has no signature referrer: %v", refs)
		}
		if bin := os.Getenv("AIOPS_COSIGN"); bin != "" {
			cmd := exec.CommandContext(t.Context(), bin, "verify", "--key", pub, "--insecure-ignore-tlog=true", repo+":"+chartTag)
			home := t.TempDir()
			cmd.Env = []string{"HOME=" + home, "DOCKER_CONFIG=" + home, "TUF_ROOT=" + filepath.Join(home, "tuf")}
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("cosign verify: %v\n%s", err, b)
			}
		}
	}
}

func TestTheChartRefusesInvalidArchives(t *testing.T) {
	good := [2]string{"aiops/Chart.yaml", chartYAML("aiops", chartTag)}
	for _, tc := range []struct {
		name  string
		files [][2]string
		want  string
	}{
		{"no metadata", [][2]string{{"aiops/values.yaml", "{}"}}, "has no <name>/Chart.yaml"},
		{"metadata in a subchart", [][2]string{{"aiops/charts/other/Chart.yaml", good[1]}}, "has no <name>/Chart.yaml"},
		{"another root", [][2]string{{"other/Chart.yaml", good[1]}}, "must match"},
		{"another name", [][2]string{{good[0], chartYAML("other", chartTag)}}, "must match"},
		{"another version", [][2]string{{good[0], chartYAML("aiops", "0.2.1")}}, "must match"},
		{"path outside the root", [][2]string{good, {"aiops/../outside", ""}}, "invalid chart archive path"},
		{"absolute path", [][2]string{good, {"/outside", ""}}, "invalid chart archive path"},
		{"duplicate metadata", [][2]string{good, good}, "duplicate or oversized Chart.yaml"},
		{"oversized metadata", [][2]string{{good[0], strings.Repeat("x", maxChartYAML+1)}}, "duplicate or oversized Chart.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive, _ := chartArchive(t, "aiops-"+chartTag+".tgz", tc.files...)
			if err := releaseCommand(t, "chart", archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: %v", tc.name, err)
			}
		})
	}
}

func TestBothPrivateChartsAreNamed(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	t.Setenv("REGISTRY_USER", "publisher")
	t.Setenv("REGISTRY_PASSWORD", "test")
	reg := ocitest.New(t, ocitest.Options{User: "publisher", Password: "test"})
	repo, dir := reg.Host+"/x", t.TempDir()
	key, pub := chartKey(t)
	for _, name := range []string{"aiops", "aiops-agent"} {
		archive, _ := chartArchive(t, name+"-"+chartTag+".tgz", [2]string{name + "/Chart.yaml", chartYAML(name, chartTag)})
		layout, to := filepath.Join(dir, name), repo+"/charts/"+name
		for _, args := range [][]string{{"chart", archive, layout}, {"sign-chart", layout + ":" + chartTag, to, key, pub}, {"push", "v" + chartTag, layout + ":" + chartTag, to}} {
			if err := releaseCommand(t, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	err := releaseCommand(t, "check-charts", "v"+chartTag, dir, repo)
	for _, name := range []string{"aiops", "aiops-agent"} {
		want := repo + "/charts/" + name + ":" + chartTag + " cannot be read without a login: make the package public and start this run again"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}
