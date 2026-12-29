// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

func releaseChartPackager(t *testing.T, out string) func(string) (string, error) {
	t.Helper()
	from := t.TempDir()
	for name, file := range map[string]string{"helm": os.Getenv("AIOPS_HELM_BIN"), "k8s-monitoring-4.6.0.tgz": "", packaged[0]: "", packaged[1]: "", packaged[2]: ""} {
		if file == "" {
			file = filepath.Join(os.Getenv("AIOPS_CHART_ARCHIVES"), name)
		}
		if err := os.Symlink(file, filepath.Join(from, name)); err != nil {
			t.Fatal(err)
		}
	}
	ctl := "registry.example.com/aiops/aiopsctl@sha256:" + strings.Repeat("1", 64)
	return func(server string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "deploy/helm/package.sh", from, out, server, ctl)
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
}

func TestTheChartAsADependency(t *testing.T) {
	h := charts.New(t, serverChart)
	page := read(t, root+"/docs/install/self-host-full.md")
	_, section, ok := strings.Cut(page, "\n### As a dependency of your own chart\n")
	if !ok {
		t.Fatal("the page has no section on a wrapper chart")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	section, _, _ = strings.Cut(section, "\n### ")
	blocks := strings.Split(section, "```yaml\n")
	if len(blocks) != 3 {
		t.Fatal("the wrapper section must have two YAML blocks")
	}
	manifest, _, _ := strings.Cut(blocks[1], "```")
	values, _, _ := strings.Cut(blocks[2], "```")
	type chartRef struct{ Name, Version string }
	var server chartRef
	var wrapper struct {
		Name         string
		Dependencies []chartRef
	}
	for _, file := range []struct {
		text string
		out  any
	}{{read(t, serverChart+"/Chart.yaml"), &server}, {manifest, &wrapper}} {
		if err := yaml.Unmarshal([]byte(file.text), file.out); err != nil {
			t.Fatal(err)
		}
	}
	if wrapper.Name != "site" || len(wrapper.Dependencies) != 1 || wrapper.Dependencies[0] != server {
		t.Fatalf("the page names wrapper %s with dependencies %+v, want site with %+v", wrapper.Name, wrapper.Dependencies, server)
	}
	var site struct{ Aiops map[string]any }
	if err := yaml.Unmarshal([]byte(values), &site); err != nil {
		t.Fatal(err)
	}
	alone, err := yaml.Marshal(site.Aiops)
	if err != nil {
		t.Fatal(err)
	}

	out := t.TempDir()
	if s, err := releaseChartPackager(t, out)(serverImage); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	h.Chart = filepath.Join(out, server.Name+"-"+server.Version+".tgz")
	archive, err := os.ReadFile(h.Chart)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := h
	wrapped.Chart = filepath.Join(t.TempDir(), wrapper.Name)
	if err := os.MkdirAll(filepath.Join(wrapped.Chart, "charts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"Chart.yaml": []byte(manifest), "values.yaml": []byte(values), filepath.Join("charts", filepath.Base(h.Chart)): archive} {
		if err := os.WriteFile(filepath.Join(wrapped.Chart, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	objects := func(t *testing.T, all []charts.Resource) map[string]charts.Resource {
		t.Helper()
		out := map[string]charts.Resource{}
		for _, r := range all {
			name := charts.At(r, "metadata", "name")
			id := fmt.Sprintf("%s %s %v/%v", r["apiVersion"], r["kind"], charts.At(r, "metadata", "namespace"), name)
			if strings.Contains(fmt.Sprint(name), "rollout-operator") || charts.At(r, "metadata", "labels", "app.kubernetes.io/name") == "rollout-operator" ||
				r["kind"] == "MutatingWebhookConfiguration" || r["kind"] == "ValidatingWebhookConfiguration" {
				t.Errorf("unexpected %s", id)
			}
			if _, ok := out[id]; ok {
				t.Errorf("duplicate %s", id)
			}
			out[id] = r
		}
		return out
	}
	for _, scope := range []string{"documented", "global", "aiops.global"} {
		t.Run(scope, func(t *testing.T) {
			const release, namespace = "aiops", "aiops-backends"
			var flags, wrapperFlags []string
			database, login, version := "aiops", "aiops_s_reader_login", 1600
			if scope != "documented" {
				database, login, version = "site_db", "site_s_reader_login", 1800
				for _, field := range []string{"name=site_db", "rolePrefix=site_", "majorVersion=18"} {
					flags = append(flags, "--set", "global.database."+field)
					wrapperFlags = append(wrapperFlags, "--set", scope+".database."+field)
				}
			}
			plain, err := h.Render(t, release, namespace, string(alone), flags...)
			if err != nil {
				t.Fatal(err)
			}
			all, err := wrapped.Render(t, release, namespace, "{}", wrapperFlags...)
			if err != nil {
				t.Fatal(err)
			}
			want, got := objects(t, plain), objects(t, all)
			for id, r := range want {
				if w, ok := got[id]; !ok {
					t.Errorf("the wrapper did not render %s", id)
				} else if !reflect.DeepEqual(w, r) {
					t.Errorf("the wrapper changed %s", id)
				}
			}
			for id := range got {
				if _, ok := want[id]; !ok {
					t.Errorf("only the wrapper rendered %s", id)
				}
			}
			text, _ := charts.At(charts.Named(all, "ConfigMap", "dashboard-ui"), "data", "datasources.yaml").(string)
			var data struct{ Datasources []map[string]any }
			if err := yaml.Unmarshal([]byte(text), &data); err != nil {
				t.Fatal(err)
			}
			for _, d := range data.Datasources {
				if d["name"] == "Kernel" {
					if charts.At(d, "jsonData", "database") != database || d["user"] != login || charts.At(d, "jsonData", "postgresVersion") != version {
						t.Errorf("the Kernel data source does not use %s, %s and version %d", database, login, version)
					}
					return
				}
			}
			t.Error("the wrapper rendered no Kernel data source")
		})
	}
}
