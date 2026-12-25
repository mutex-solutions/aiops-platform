// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"encoding/csv"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Read the files install actually wrote, not the inputs to the renderer.
// The instance's identity is the only part of the site bound into it.
func checkUnit(t *testing.T, home string, a artifact) string {
	t.Helper()
	dir := filepath.Join(home, "remote", "units", a.id)
	file := filepath.Join(dir, "compose.yaml")
	tree, err := boot.ParseConfig(file, []byte(exitenv.Read(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Name               string
		Services, Networks map[string]map[string]any
	}
	b, err := json.Marshal(tree)
	if err != nil || json.Unmarshal(b, &doc) != nil || doc.Name == "" || len(doc.Services) != 1 || len(doc.Networks) != 1 {
		t.Fatalf("invalid fragment of %s: %s, %v", a.id, b, err)
	}
	s := doc.Services["instance"]
	entry := []string{"./" + strings.TrimPrefix(a.id, "acme/")}
	var cmd []string
	if a.id == "acme/stamper-remote" {
		entry, cmd = []string{"python"}, []string{"-m", "acme_stamper_remote"}
	} else if a.id == majorID {
		entry = []string{"./echo"}
	}
	env := map[string]string{"AIOPS_REMOTE_LISTEN": "0.0.0.0:7443", "AIOPS_REMOTE_CREDENTIALS": "/aiops/identity"}
	if !exitenv.JSONEqual(s["entrypoint"], entry) || !exitenv.JSONEqual(s["command"], cmd) || !exitenv.JSONEqual(s["environment"], env) {
		t.Errorf("%s: unexpected instance command or environment", file)
	}
	if s["container_name"] != doc.Name || s["image"] != a.image || s["user"] != "65532:65532" || os.Getuid() == 65532 ||
		!exitenv.JSONEqual(s["networks"], []string{"unit"}) || !exitenv.JSONEqual(s["cap_drop"], []string{"ALL"}) ||
		!exitenv.JSONEqual(s["security_opt"], []string{"no-new-privileges:true"}) {
		t.Errorf("%s: wrong image, user or isolation in %s", a.id, file)
	}
	for _, key := range []string{"privileged", "network_mode", "ports", "pid", "ipc", "volumes_from"} {
		if _, ok := s[key]; ok {
			t.Errorf("%s must not set %s", file, key)
		}
	}
	instance := filepath.Join(home, "remote", "instances", a.id)
	vol := map[string]any{"type": "bind", "source": strings.ReplaceAll(instance, "$", "$$"), "target": "/aiops/identity",
		"read_only": true, "bind": map[string]any{"create_host_path": false}}
	if !exitenv.JSONEqual(s["volumes"], []any{vol}) {
		t.Errorf("%s must mount only the instance directory, read-only", file)
	}
	checkUnitServices(t, dir, doc.Name, a, instance, slices.Concat(entry, cmd), os.Getuid(), os.Getgid())
	n := doc.Networks["unit"]
	opts := map[string]string{"com.docker.network.bridge.gateway_mode_ipv4": "isolated", "com.docker.network.bridge.gateway_mode_ipv6": "isolated"}
	if n["name"] != doc.Name || n["driver"] != "bridge" || n["internal"] != true || n["enable_ipv6"] != false || !exitenv.JSONEqual(n["driver_opts"], opts) {
		t.Errorf("%s: expected the isolated unit network, got %v", file, n)
	}
	if got := slices.Sorted(maps.Keys(exitenv.Contents(t, dir))); !slices.Equal(got, []string{"compose.yaml", "podman/" + doc.Name + ".service", doc.Name + ".service"}) {
		t.Errorf("%s: unexpected unit files %v", a.id, got)
	}
	for path, mode := range map[string]os.FileMode{
		dir: os.ModeDir | 0o700, instance: os.ModeDir | 0o755, filepath.Dir(instance): os.ModeDir | 0o700,
		filepath.Join(instance, "cert.pem"): 0o644, filepath.Join(instance, "key.pem"): 0o644, filepath.Join(instance, "kernel.pem"): 0o644,
		filepath.Join(home, "remote", "pins", a.id, "cert.pem"): 0o600, filepath.Join(home, "remote", "kernel", "cert.pem"): 0o600,
		filepath.Join(home, "remote", "kernel", "key.pem"): 0o600,
	} {
		if info, err := os.Lstat(path); err != nil || info.Mode() != mode || !info.IsDir() && info.Size() == 0 {
			t.Errorf("%s: expected a nonempty file or directory with mode %s, got %v, %v", path, mode, info, err)
		}
	}
	type endpoint struct{ Name, Address, Attempt string }
	var table struct{ Endpoints []endpoint }
	if err := json.Unmarshal([]byte(exitenv.Read(t, filepath.Join(home, "remote", "sidecars.json"))), &table); err != nil ||
		!slices.ContainsFunc(table.Endpoints, func(e endpoint) bool { return e.Name == a.id && e.Address == doc.Name+":7443" && len(e.Attempt) == 32 }) {
		t.Errorf("no endpoint for %s at %s:7443: %v", a.id, doc.Name, err)
	}
	return doc.Name
}

// Compare both installed files with the reviewed service fixtures, changing
// only the identity of the example, the site and the signed command. In
// particular, the network setup, user and number of binds are not inputs
// from the installed file (ADR-063 decision 27, C2).
func checkUnitServices(t *testing.T, dir, name string, a artifact, instance string, entry []string, user, group int) {
	t.Helper()
	const example = "remote-plugin-acme--echo-remote-1076b3611030feea"
	const image = "registry.test/acme/echo-remote@sha256:abababababababababababababababababababababababababababababababab"
	uid, gid := strconv.Itoa(user), strconv.Itoa(group)
	var mount strings.Builder
	w := csv.NewWriter(&mount)
	if err := w.WriteAll([][]string{{"type=bind", "src=" + instance, "dst=/aiops/identity", "readonly"}}); err != nil {
		t.Fatal(err)
	}
	bind := strings.TrimSuffix(mount.String(), "\n")
	if !regexp.MustCompile(`^[a-zA-Z0-9_./:=@,+-]+$`).MatchString(bind) {
		bind = strconv.Quote(strings.NewReplacer("$", "$$", "%", "%%").Replace(bind))
	}
	replace := strings.NewReplacer(
		example, name, "plugin acme/echo-remote", "plugin "+a.id,
		"user@1001.service", "user@"+uid+".service", "User=1001", "User="+uid, "Group=1001", "Group="+gid,
		"/run/user/1001", "/run/user/"+uid,
		"type=bind,src=/site/aiops/remote/instances/acme/echo-remote,dst=/aiops/identity,readonly", bind,
		"./echo-remote "+image, strings.Join(slices.Concat(entry[:1], []string{a.image}, entry[1:]), " "),
	)
	for _, sub := range []string{"", "podman"} {
		fixture := filepath.Join("..", "..", "plugins", "operations", "internal", "unit", "testdata", "echo-remote", sub, example+".service")
		file := filepath.Join(dir, sub, name+".service")
		if got, want := exitenv.Read(t, file), replace.Replace(exitenv.Read(t, fixture)); got != want {
			t.Errorf("%s: service differs from the expected unit for %s", file, a.id)
		}
	}
}

// Use a different golden pair as the installed files, with a quoted
// instance directory and arguments following the image.
func TestCheckUnitServices(t *testing.T) {
	dir := filepath.Join("..", "..", "plugins", "operations", "internal", "unit", "testdata", "a-home-of-every-character")
	a := artifact{id: "acme/echo-remote", image: "registry.test/acme/echo-remote@sha256:" + strings.Repeat("ab", 32)}
	checkUnitServices(t, dir, "remote-plugin-acme--echo-remote-1076b3611030feea", a,
		`/site/a b,c"d$e%f\g'h;i#j/remote/instances/acme/echo-remote`, []string{"./echo-remote", "serve", "--port=7443"}, 1001, 1001)
}
