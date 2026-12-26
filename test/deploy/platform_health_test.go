// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

// silent is the config of plugin-inventory by which each boot says that nobody hears of a dead kernel:
// the keys of aiops-base with the word none, since a config replaces the whole one of the bundle.
func silent(t testing.TB) map[string]any {
	t.Helper()
	b, err := os.ReadFile(root + "/dist/bundles/aiops-base/bundle.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := yaml.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if config, ok := r["config"].(map[string]any); ok && r["id"] == "plugin-inventory" {
			config["platformHealth"] = "none"
			return config
		}
	}
	t.Fatal("aiops-base names no keys of the page path")
	return nil
}

// With the receiver none the kernel says at each boot that nobody hears of its end (ADR-021 decision
// 8). In aiops-only the router of the customer watches it, of which the chart knows nothing.
func TestThePagePathOfNobodyIsSaidByTheChart(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	row := func(values string) map[string]any {
		return patch(t, render(t, h, values), "chart.patch.yml")["plugin-inventory"]
	}
	if got := row(ranges + "platformHealth: {receiver: none}"); !reflect.DeepEqual(got["config"], any(silent(t))) {
		t.Errorf("with nobody to tell the row is %v, want %v", got, silent(t))
	}
	if got := row(webhook); got != nil {
		t.Errorf("with a receiver the row is %v", got)
	}
}

func TestThePagePathOfNobodyIsSaidByPrepare(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	home, state := dir+"/home", dir+"/state"
	for name, text := range map[string]string{home + "/image.yaml": "image: registry.example.com/aiops@sha256:" + strings.Repeat("2", 64) + "\n", dir + "/bootstrap.sql": "SELECT 1;\n"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	said := func(args ...string) any {
		if out, err := prepared(t, home, state, args...); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		var rows []map[string]any
		if err := yaml.Unmarshal([]byte(read(t, state+"/patch/aiops.patch.yml")), &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r["id"] == "plugin-inventory" {
				return r["config"]
			}
		}
		return nil
	}
	want := any(silent(t))
	if got := said("--bootstrap", dir+"/bootstrap.sql", "--platform-health", "none"); !reflect.DeepEqual(got, want) {
		t.Errorf("with nobody to tell the row has %v, want %v", got, want)
	}
	if got := said(); !reflect.DeepEqual(got, want) { // a later run keeps the word
		t.Errorf("a later run: the row has %v, want %v", got, want)
	}
	if got := said("--platform-health", "https://pager.example.org/x"); got != nil {
		t.Errorf("with a receiver the row has %v", got)
	}
	if s := read(t, state+"/alert-router.yaml"); !strings.Contains(s, "pager.example.org") {
		t.Errorf("the alert router has %s", s)
	}
}
