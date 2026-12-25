// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const selfHost = compose + "/self-host-full"

// self-host-full is dev with what a site needs beside it, and every difference is one of these.
func TestSelfHostFullIsDevAndNoMoreThanItSays(t *testing.T) {
	doc := mapping(t, compose+"/self-host-full.yaml")
	got, dev := doc["services"].(map[string]any), services(t)
	for _, name := range []string{"alert-rules", "harness-sidecar", "oncall-engine"} {
		s, _ := got[name].(map[string]any)
		if s == nil {
			t.Fatalf("no service %s", name)
		}
		if optional := name != "alert-rules"; optional != (len(texts(s["profiles"])) == 1) || s["ports"] != nil {
			t.Errorf("%s has the profiles %v and the ports %v", name, s["profiles"], s["ports"])
		}
		delete(got, name)
	}
	for name, want := range dev {
		s, _ := got[name].(map[string]any)
		var differs []string
		for _, k := range slices.Sorted(maps.Keys(want)) {
			if !reflect.DeepEqual(s[k], want[k]) {
				differs = append(differs, k)
			}
		}
		may := map[string][]string{"kernel": {"command", "networks"}, "kernel-db": {"networks", "volumes"}, "metrics-store": {"command", "networks", "volumes"}, "dashboard-ui": {"depends_on", "environment", "networks"}}[name]
		if !slices.Equal(differs, may) || len(s) != len(want) {
			t.Errorf("%s differs from dev in %v, want %v", name, differs, may)
		}
	}
	if len(got) != len(dev) {
		t.Errorf("the services are %v", slices.Collect(maps.Keys(got)))
	}
	// A backend is reached by the gateway and the backends, and the alert router alone gets out.
	on := map[string][]string{}
	for name, s := range got {
		for _, n := range joins(s.(map[string]any)) {
			on[n] = append(on[n], name)
		}
	}
	for n := range on {
		slices.Sort(on[n])
	}
	networks := doc["networks"].(map[string]any)
	for n, want := range map[string][]string{"outbound": {"metrics-store"}, "dashboards": {"dashboard-ui", "kernel-db"}, "optional": {"kernel"},
		"stack": {"gateway", "logs-store", "metrics-store", "object-store", "profiles-store", "traces-store"}, "store": {"kernel", "kernel-db", "object-store"}, "routed": {"dashboard-ui", "gateway", "kernel"}} {
		m, _ := networks[n].(map[string]any)
		if !slices.Equal(on[n], want) || (m["internal"] == true) != (n != "outbound" && n != "routed") {
			t.Errorf("the network %s holds %v, internal %v", n, on[n], m["internal"])
		}
	}
	if s := fmt.Sprint(got["metrics-store"]); !strings.Contains(s, "AIOPS_ALERT_ROUTER:?") {
		t.Error("the services start with nobody to hear of a dead kernel")
	}
}

// prepared runs prepare.sh of self-host-full and returns what it says.
func prepared(t *testing.T, home, state string, more ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{selfHost + "/prepare.sh", "--home", home, "--state", state}, more...)...)
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func TestPrepareWritesTheStateOfSelfHostFull(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	home, state := dir+"/home", dir+"/state"
	image := "registry.example.com/aiops@sha256:" + strings.Repeat("2", 64)
	for name, text := range map[string]string{home + "/image.yaml": "image: " + image + "\n", dir + "/bootstrap.sql": "SELECT 1;\n", dir + "/token": "a.service.token\n",
		dir + "/mail.yaml": "email_configs:\n  - to: ops@example.com\n    from: aiops@example.com\n    smarthost: smtp.example.com:587\n"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for args, says := range map[string]string{
		"--bootstrap " + dir + "/bootstrap.sql":                                         "--platform-health",
		"--platform-health https://kernel:8080/x --bootstrap " + dir + "/bootstrap.sql": "address of the kernel",
		"--platform-health /nothing/is/here --bootstrap " + dir + "/bootstrap.sql":      "no file",
		"--platform-health none": "--bootstrap",
	} {
		if out, err := prepared(t, home, state, strings.Fields(args)...); err == nil || !strings.Contains(out, says) {
			t.Errorf("%s: %v: %s", args, err, out)
		}
		if _, err := os.Stat(state); err == nil {
			t.Fatalf("%s left a state", args)
		}
	}
	out, err := prepared(t, home, state, "--bootstrap", dir+"/bootstrap.sql", "--platform-health", "https://pager.example.org/x?a=b&c=d")
	if err != nil || !strings.Contains(out, "self-host-full.yaml up --detach") || strings.Contains(out, "dev.yaml") || !strings.Contains(out, "NOT WATCHED YET") {
		t.Fatalf("%v: %s", err, out)
	}
	router := func() (cfg map[string]any) {
		if err := yaml.Unmarshal([]byte(read(t, state+"/alert-router.yaml")), &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if s := fmt.Sprint(router()); !strings.Contains(s, "url:https://pager.example.org/x?a=b&c=d") || !strings.Contains(s, `rule_group="platform-page-path"`) {
		t.Errorf("the alert router has %s", s)
	}
	db := read(t, state+"/dashboard-ui/database-url")
	if password := read(t, state+"/db/dashboard-password"); len(password) != 48 || db != "postgres://dashboard:"+password+"@kernel-db:5432/dashboard?sslmode=disable" {
		t.Error("the dashboards have another password than the database")
	}
	if !strings.Contains(read(t, state+"/.env"), "AIOPS_ALERT_ROUTER="+state+"/alert-router.yaml") || strings.Contains(read(t, state+"/patch/aiops.patch.yml"), "telemetry-otlp") {
		t.Error("the state names no alert router, or the kernel exports with no token")
	}

	// A later run keeps the secrets and the receiver, and takes the token.
	if out, err = prepared(t, home, state, "--telemetry-token", dir+"/token"); err != nil || strings.Contains(out, "NOT WATCHED") {
		t.Fatalf("%v: %s", err, out)
	}
	if read(t, state+"/dashboard-ui/database-url") != db || read(t, state+"/refs/telemetry-authorization") != "Bearer a.service.token" || !strings.Contains(read(t, state+"/patch/aiops.patch.yml"), "telemetry-otlp") {
		t.Error("a later run made another secret, or did not take the token")
	}
	var file struct{ Groups []map[string]any }
	if err := yaml.Unmarshal([]byte(read(t, serverChart+"/files/platform-page-path.yaml")), &file); err != nil {
		t.Fatal(err)
	}
	var group map[string]any
	if err := yaml.Unmarshal([]byte(read(t, state+"/rules/platform-page-path.platform-page-path")), &group); err != nil || !reflect.DeepEqual(group, file.Groups[0]) {
		t.Errorf("the group for the ruler is %v, %v; want %v", group, err, file.Groups[0])
	}
	if _, err := prepared(t, home, state, "--platform-health", dir+"/mail.yaml"); err != nil || !strings.Contains(fmt.Sprint(router()), "smarthost:smtp.example.com:587") {
		t.Errorf("%v: by mail the alert router has %v", err, router())
	}
}

// The rule files of the release are split for the ruler as they are read.
func TestEachRuleFileIsSplitIntoItsGroups(t *testing.T) {
	files, _ := filepath.Glob(root + "/dist/bundles/aiops-stack/rules/*.yaml")
	for _, f := range files {
		var doc struct{ Groups []map[string]any }
		if err := yaml.Unmarshal([]byte(read(t, f)), &doc); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count("\n"+read(t, f), "\n  - name: "); got != len(doc.Groups) {
			t.Errorf("%s has %d groups, and prepare.sh finds %d: each begins with \"  - name: \"", f, len(doc.Groups), got)
		}
	}
}

// alert-rules.sh makes each namespace of the ruler anew, for the tenant default.
func TestTheRulesAreHandedOver(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, fmt.Sprintf("%s %s %s %s", r.Method, r.URL.Path, r.Header.Get("X-Scope-OrgID"), strings.TrimSpace(string(b))))
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	dir := t.TempDir()
	for _, n := range []string{"a.one", "a.two", "b.one"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("name: "+n+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.CommandContext(t.Context(), "sh", serverChart+"/files/alert-rules.sh", srv.URL, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	const at = " /prometheus/config/v1/rules/"
	if want := []string{"DELETE" + at + "a default ", "POST" + at + "a default name: a.one", "POST" + at + "a default name: a.two", "DELETE" + at + "b default ", "POST" + at + "b default name: b.one"}; !slices.Equal(asked, want) {
		t.Errorf("the ruler was asked %q, want %q", asked, want)
	}
}
