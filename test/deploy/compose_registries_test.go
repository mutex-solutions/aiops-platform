// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestPrepareKeepsRegistryPathsInTheServerEnvironment(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	home, state, _ := site(t)
	t.Setenv("PATH", filepath.Join(filepath.Dir(home), "bin")+":"+os.Getenv("PATH"))
	read(t, selfHost+"/prepare.sh")
	source := filepath.Join(filepath.Dir(home), "pull config.json")
	const host = "registry.example.org:5443"
	const fixture = "registry-test-value"
	config := "{\n  \"auths\": {\"" + host + "\": {\"identitytoken\": \"" + fixture + "\"}}\n}\n"
	if err := os.WriteFile(source, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare := func(args ...string) {
		t.Helper()
		out, err := prepared(t, home, state, append([]string{"--bootstrap", bootstrapFile, "--platform-health", "none"}, args...)...)
		if strings.Contains(out, fixture) {
			t.Fatal("prepare.sh showed the registry credential")
		}
		if err != nil {
			t.Fatalf("prepare.sh: %v\n%s", err, out)
		}
	}
	env, patch := filepath.Join(state, ".env"), filepath.Join(state, "patch", "aiops.patch.yml")
	const assignment = "AIOPS_REGISTRIES="
	registryEnv := func(want []map[string]string) string {
		t.Helper()
		var entries []string
		for _, line := range strings.Split(read(t, env), "\n") {
			if v, ok := strings.CutPrefix(line, assignment); ok {
				entries = append(entries, v)
			}
		}
		if len(entries) != 1 || len(entries[0]) < 2 || entries[0][0] != '\'' || entries[0][len(entries[0])-1] != '\'' {
			t.Fatal(".env must have one single-quoted registry list")
		}
		var got []map[string]string
		if err := json.Unmarshal([]byte(entries[0][1:len(entries[0])-1]), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Error(".env must name the configured registries and their credential paths")
		}
		return entries[0]
	}
	prepare()
	if strings.Contains("\n"+read(t, env), "\n"+assignment) {
		t.Error(".env should not name registries before they are configured")
	}
	prepare("--registry", host+"="+source, "--registry", "[fd00::1]")
	file := filepath.Join(state, "patch", "registries", host, "config.json")
	if got := read(t, file); got != config {
		t.Error("the registry credential was not copied byte for byte")
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("registry credential should have mode 0600: %v, %v", info, err)
	} else if other, err := os.Stat(filepath.Join(state, "db", "dashboard-password")); err != nil {
		t.Fatal(err)
	} else if got, want := info.Sys().(*syscall.Stat_t), other.Sys().(*syscall.Stat_t); got.Uid != want.Uid || got.Gid != want.Gid {
		t.Error("the registry credential should have the site's secret owner")
	}
	want := []map[string]string{{"host": host, "credentials": file}, {"host": "[fd00::1]", "credentials": ""}}
	registryList, kernelPatch := registryEnv(want), read(t, patch)
	if strings.Contains(kernelPatch+read(t, env), fixture) {
		t.Fatal("the registry credential must not appear in the patch or .env")
	}
	if strings.Contains(kernelPatch, "plugin-manager") {
		t.Error("the Compose patch must not configure the plugin manager")
	}
	if _, err := os.Stat(filepath.Join(state, "site", "registries.yml")); !os.IsNotExist(err) {
		t.Errorf("the installer should not write a registry patch fragment: %v", err)
	}
	services := mapping(t, compose+"/self-host-full.yaml")["services"].(map[string]any)
	for name, raw := range services {
		service := raw.(map[string]any)
		environment, _ := service["environment"].(map[string]any)
		v, ok := environment["AIOPS_REF_REGISTRIES"]
		if name == "kernel" && v != "§{AIOPS_REGISTRIES:-}" || name != "kernel" && ok {
			t.Errorf("%s has the wrong registry environment", name)
		}
	}
	// A site of 0.1.x that takes the new file without another run of prepare.sh has to start: each directory
	// that the kernel mounts was there then.
	volumes, _ := services["kernel"].(map[string]any)["volumes"].([]any)
	for _, v := range volumes {
		source, _, _ := strings.Cut(fmt.Sprint(v), ":")
		if dir, ok := strings.CutPrefix(source, "§{AIOPS_STATE}/"); ok && !slices.Contains([]string{"refs", "patch", "gateway", "authorities.pem"}, dir) {
			t.Errorf("the kernel mounts %s, which a site of 0.1.x does not have", dir)
		}
	}
	prepare()
	if registryEnv(want) != registryList || read(t, patch) != kernelPatch || read(t, file) != config {
		t.Error("a run without --registry changed the registry settings")
	}
	if err := os.WriteFile(source, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const other = "Registry.example.org:5443"
	prepare("--registry", host+"="+source, "--registry", other)
	registryEnv([]map[string]string{{"host": host, "credentials": file}, {"host": other, "credentials": ""}})
	if read(t, file) != "{}\n" || read(t, patch) != kernelPatch {
		t.Error("replacing the registry list should update the credential, not the patch")
	}
}

func TestPrepareRefusesMalformedOrRepeatedRegistries(t *testing.T) {
	home, state, _ := site(t)
	read(t, selfHost+"/prepare.sh")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"wildcard", []string{"--registry", "*.example.org"}, "OCI host"},
		{"URL", []string{"--registry", "https://registry.example.org"}, "OCI host"},
		{"path", []string{"--registry", "registry.example.org/repo"}, "OCI host"},
		{"parent directory", []string{"--registry", ".."}, "OCI host"},
		{"space", []string{"--registry", "registry .example.org"}, "OCI host"},
		{"double quote", []string{"--registry", `registry".example.org`}, "OCI host"},
		{"single quote", []string{"--registry", "registry'.example.org"}, "OCI host"},
		{"duplicate", []string{"--registry", "registry.example.org", "--registry", "registry.example.org"}, "twice"},
		{"file", []string{"--registry", "registry.example.org=" + filepath.Join(state, "missing")}, "cannot read the registry credentials for registry.example.org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := prepared(t, home, state, append([]string{"--platform-health", "none"}, tc.args...)...)
			if err == nil || !strings.Contains(out, tc.want) || strings.Contains(out, filepath.Join(state, "missing")) {
				t.Errorf("prepare.sh should refuse the registry: %v\n%s", err, out)
			}
		})
	}
}
