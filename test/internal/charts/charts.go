// SPDX-License-Identifier: Apache-2.0

// Package charts renders a chart of the repository with the pinned Helm, and holds what it renders
// and what it packages to the upstream register (08-profiles-roadmap-adrs.md section 4.1 and
// section 5.1 L5, L6 and L15). make charts gives it Helm and the archives of the packaged charts,
// each by version and by SHA-256; without them a case skips.
package charts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const root = "../.." // of a test in test/<directory>

// Helm is the pinned Helm with a copy of one chart and what it packages.
type Helm struct{ bin, Chart string }

func text(t testing.TB, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func archives(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("AIOPS_CHART_ARCHIVES")
	if dir == "" {
		t.Skip("AIOPS_CHART_ARCHIVES names the packaged charts: make charts")
	}
	return dir
}

// New copies the chart of the directory chart, with the archives that it packages.
func New(t testing.TB, chart string, packaged ...string) Helm {
	t.Helper()
	bin, from := os.Getenv("AIOPS_HELM_BIN"), archives(t)
	if bin == "" {
		t.Skip("AIOPS_HELM_BIN names the pinned Helm: make charts")
	}
	dir := filepath.Join(t.TempDir(), filepath.Base(chart))
	err := os.CopyFS(dir, os.DirFS(chart))
	if err == nil {
		err = os.MkdirAll(dir+"/charts", 0o755)
	}
	for _, name := range packaged {
		err = errors.Join(err, os.WriteFile(filepath.Join(dir, "charts", name), []byte(text(t, filepath.Join(from, name))), 0o644))
	}
	if err != nil {
		t.Fatal(err)
	}
	return Helm{bin, dir}
}

// Run runs Helm, which has no home, no plugin and no cluster.
func (h Helm) Run(t testing.TB, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), h.bin, args...)
	home := t.TempDir()
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "HELM_CACHE_HOME=" + home, "HELM_CONFIG_HOME=" + home, "HELM_DATA_HOME=" + home, "KUBECONFIG=/dev/null"}
	var out, errw bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errw
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(errw.String()))
	}
	return out.String(), nil
}

// Resource is one object of a cluster.
type Resource = map[string]any

// Render renders the chart as the release name in namespace with the values file values.
func (h Helm) Render(t testing.TB, name, namespace, values string, more ...string) ([]Resource, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(file, []byte(values), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := h.Run(t, append([]string{"template", name, h.Chart, "--namespace", namespace, "-f", file}, more...)...)
	if err != nil {
		return nil, err
	}
	var all []Resource
	for d := yaml.NewDecoder(strings.NewReader(out)); ; {
		var r Resource
		if err := d.Decode(&r); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		if r != nil {
			all = append(all, r)
		}
	}
}

// At returns what stands at the keys below v, nil where there is nothing.
func At(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

// Named returns the object kind/name of all, nil where there is none.
func Named(all []Resource, kind, name string) Resource {
	for _, r := range all {
		if r["kind"] == kind && At(r, "metadata", "name") == name {
			return r
		}
	}
	return nil
}

var refused = regexp.MustCompile(`(?i)enterprise|minio|bitnami`)

// CheckImages holds every image of all to a digest of the register, but for those of ours.
func CheckImages(t *testing.T, all []Resource, ours ...string) {
	t.Helper()
	register, images := text(t, root+"/tools/upstream-components.yaml"), Images(all)
	for _, image := range images {
		if slices.Contains(ours, image) {
			continue
		}
		if _, digest, ok := strings.Cut(image, "@"); !ok || !strings.Contains(register, digest) {
			t.Errorf("the image %s is no digest of the register", image)
		}
		if refused.MatchString(image) {
			t.Errorf("the image %s is refused", image)
		}
	}
	if len(images) == 0 {
		t.Error("no image")
	}
}

// Images returns every image that all names, once, sorted.
func Images(all []Resource) (out []string) {
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if s, ok := e.(string); ok && k == "image" {
					out = append(out, s)
				} else if m, ok := e.(map[string]any); ok && k == "image" { // of a custom resource
					if m["digest"] != nil || m["registry"] == nil { // else it is the registry of them all
						out = append(out, fmt.Sprintf("%v@%v", m["repository"], m["digest"]))
					}
				} else {
					walk(e)
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, r := range all {
		walk(r)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// CheckPackaged holds each chart in the archives of chart, the nested and the disabled ones too, to a
// contains of the register at its version and to a line of THIRD_PARTY_LICENSES/SOURCES.
func CheckPackaged(t *testing.T, chart string, packaged ...string) {
	t.Helper()
	dir := archives(t)
	register, sources := text(t, root+"/tools/upstream-components.yaml"), text(t, chart+"/THIRD_PARTY_LICENSES/SOURCES")
	for _, name := range packaged {
		b := text(t, filepath.Join(dir, name))
		sum := sha256.Sum256([]byte(b))
		if d := hex.EncodeToString(sum[:]); !strings.Contains(register, d) || !strings.Contains(sources, d) {
			t.Errorf("the digest %s of %s is not in the register and in SOURCES", d, name)
		}
		z, err := gzip.NewReader(strings.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		for r := tar.NewReader(z); ; {
			f, err := r.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.ToLower(f.Name), "/charts/minio/") {
				t.Errorf("%s holds %s", name, f.Name)
			}
			if path.Base(f.Name) != "Chart.yaml" {
				continue
			}
			var c struct{ Name, Version string }
			if err := yaml.NewDecoder(r).Decode(&c); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sources, fmt.Sprintf("\n%s %s ", c.Name, c.Version)) {
				t.Errorf("SOURCES has no line of %s %s (%s)", c.Name, c.Version, f.Name)
			}
			if !regexp.MustCompile(`chart: "?` + regexp.QuoteMeta(c.Name) + `"?, version: "?` + regexp.QuoteMeta(c.Version) + `"?[,}]`).MatchString(register) {
				t.Errorf("the register has no contains of the chart %s %s", c.Name, c.Version)
			}
		}
	}
	if files, _ := filepath.Glob(chart + "/THIRD_PARTY_LICENSES/*LICENSE"); len(files) == 0 {
		t.Error("no licence text")
	}
}
