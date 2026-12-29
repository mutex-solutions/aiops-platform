// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"errors"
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
	"sync"
	"testing"

	"go.yaml.in/yaml/v3"

	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
)

const selfHost = compose + "/self-host-full"

// self-host-full is dev with what a site needs beside it, and every difference is one of these.
func TestSelfHostFullIsDevAndNoMoreThanItSays(t *testing.T) {
	doc := mapping(t, compose+"/self-host-full.yaml")
	got, dev := doc["services"].(map[string]any), services(t)
	for _, name := range []string{"alert-rules", "alert-path", "harness-sidecar", "oncall-engine"} {
		s, _ := got[name].(map[string]any)
		if s == nil {
			t.Fatalf("no service %s", name)
		}
		if optional := name != "alert-rules" && name != "alert-path"; optional != (len(texts(s["profiles"])) == 1) || s["ports"] != nil {
			t.Errorf("%s has the profiles %v and the ports %v", name, s["profiles"], s["ports"])
		}
		if name != "alert-path" { // which is on two networks, and counts there
			delete(got, name)
		}
	}
	for name, want := range dev {
		s, _ := got[name].(map[string]any)
		var differs []string
		for _, k := range slices.Sorted(maps.Keys(want)) {
			if !reflect.DeepEqual(s[k], want[k]) {
				differs = append(differs, k)
			}
		}
		may := map[string][]string{"kernel": {"command", "environment", "networks"}, "kernel-db": {"volumes"}, "metrics-store": {"command", "networks", "volumes"}, "dashboard-ui": {"environment"}}[name]
		if !slices.Equal(differs, may) || len(s) != len(want) {
			t.Errorf("%s differs from dev in %v, want %v", name, differs, may)
		}
	}
	if len(got) != len(dev)+1 {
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
		"stack": {"alert-path", "gateway", "logs-store", "metrics-store", "object-store", "profiles-store", "traces-store"}, "store": {"kernel", "kernel-db", "object-store"}, "routed": {"alert-path", "dashboard-ui", "gateway", "kernel"}} {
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
	if got := read(t, state+"/refs/platform-health"); got != "https://pager.example.org/x?a=b&c=d\n" {
		t.Errorf("the kernel is told that %q hears of its end", got)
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
	if got := read(t, state+"/refs/platform-health"); got != read(t, dir+"/mail.yaml") {
		t.Errorf("by mail the kernel is told %q", got)
	}
}

// The alert router reads its file at a start alone, and nothing of compose starts a container again for
// a file that changed. So a run that changes who hears of a dead kernel says how.
func TestPrepareTellsOfAnotherReceiver(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	home, state := dir+"/home", dir+"/state"
	for name, text := range map[string]string{home + "/image.yaml": "image: registry.example.com/aiops@sha256:" + strings.Repeat("2", 64) + "\n", dir + "/bootstrap.sql": "SELECT 1;\n"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args  []string
		again bool
	}{{[]string{"--bootstrap", dir + "/bootstrap.sql", "--platform-health", "none"}, false}, {nil, false}, {[]string{"--platform-health", "https://pager.example.org/x"}, true},
		{[]string{"--platform-health", "https://pager.example.org/x"}, false}, {[]string{"--platform-health", "none"}, true}} {
		out, err := prepared(t, home, state, c.args...)
		if err != nil || strings.Contains(out, "self-host-full.yaml up --detach --force-recreate metrics-store") != c.again {
			t.Errorf("%q: %v, want a start of metrics-store: %v\n%s", c.args, err, c.again, out)
		}
	}
}

// What prepare.sh is given for the update check reaches the server, a later run keeps it, and .env never
// stands without it (ADR-069 decision 8).
func TestPrepareKeepsTheUpdateCheck(t *testing.T) {
	_, home, state, all := answers(t)
	kernel := mapping(t, compose+"/self-host-full.yaml")["services"].(map[string]any)["kernel"].(map[string]any)["environment"].(map[string]any)
	// passed is what the server of the compose file reads, with the last line of .env for each variable, as Compose takes it.
	passed := func() (mode, method, why string) {
		env := map[string]string{}
		for _, l := range strings.Split(read(t, state+"/.env"), "\n") {
			name, value, _ := strings.Cut(l, "=")
			env[name] = value
		}
		return updatecheck.Flags(func(name string) string {
			value, _ := kernel[name].(string)
			return os.Expand(strings.ReplaceAll(value, "§", "$"), func(s string) string { s, _, _ = strings.Cut(s, ":-"); return env[s] })
		})
	}
	for i, c := range []struct{ check, track, mode, why string }{
		{"", "", "on", ""},
		{"off", "", "off", "AIOPS_UPDATE_CHECK"},
		{"", "", "off", "AIOPS_UPDATE_CHECK"},
		{"log", "", "log", ""},
		{"", "", "log", ""},
		{"on", "1", "off", "DO_NOT_TRACK"},
		{"", "", "off", "DO_NOT_TRACK"},
		{"", "0", "on", ""},
	} {
		t.Setenv("AIOPS_UPDATE_CHECK", c.check)
		t.Setenv("DO_NOT_TRACK", c.track)
		var more []string
		if i == 0 {
			more = all
		}
		out, err := prepared(t, home, state, more...)
		if err != nil || strings.Count(out, "docs/update-check.md") != 1 {
			t.Fatalf("run %d: %v: %s", i, err, out)
		}
		if mode, method, why := passed(); mode != c.mode || why != c.why || method != "compose" {
			t.Errorf("run %d with %q and %q: the server is told %s by %q, installed by %s; want %s by %q", i, c.check, c.track, mode, why, method, c.mode, c.why)
		}
	}
	// The operator may write the line into .env himself, behind the one that is there.
	t.Setenv("DO_NOT_TRACK", "")
	if err := os.WriteFile(state+"/.env", []byte(read(t, state+"/.env")+"AIOPS_UPDATE_CHECK=off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := prepared(t, home, state); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if mode, _, _ := passed(); mode != "off" {
		t.Errorf("a line of the operator in .env is lost: the check is %s", mode)
	}
	before := read(t, state+"/.env")
	t.Setenv("AIOPS_UPDATE_CHECK", "on\nAIOPS_IMAGE=another")
	if out, err := prepared(t, home, state); err == nil || !strings.Contains(out, "AIOPS_UPDATE_CHECK is ") || read(t, state+"/.env") != before {
		t.Errorf("a value of two lines is taken: %v: %s", err, out)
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

// ruler is that of the metrics store as far as alert-rules.sh asks it: it keeps the groups of the tenant
// default by namespace, and answers 404 where it has none.
type ruler struct {
	*httptest.Server
	mu   sync.Mutex
	kept map[string][]string // the names of the groups
}

func newRuler(t *testing.T) *ruler {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	r := &ruler{kept: map[string][]string{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		const at = "/prometheus/config/v1/rules"
		namespace, ok := strings.CutPrefix(q.URL.Path, at)
		namespace = strings.TrimPrefix(namespace, "/")
		if !ok || q.Header.Get("X-Scope-OrgID") != "default" {
			t.Errorf("the ruler is asked %s %s for %q", q.Method, q.URL.Path, q.Header.Get("X-Scope-OrgID"))
		}
		switch q.Method {
		case http.MethodGet:
			if len(r.kept) == 0 {
				http.Error(w, "no rule groups found", http.StatusNotFound)
				return
			}
			all := map[string]any{}
			for n, groups := range r.kept {
				var list []any
				for _, g := range groups {
					list = append(list, map[string]any{"name": g, "rules": []any{map[string]any{"alert": "A", "expr": "up\naiops-release-text: 1"}}})
				}
				all[n] = list
			}
			b, _ := yaml.Marshal(all)
			_, _ = w.Write(b)
		case http.MethodDelete:
			if r.kept[namespace] == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(r.kept, namespace)
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPost:
			var g struct{ Name string }
			b, _ := io.ReadAll(q.Body)
			if err := yaml.Unmarshal(b, &g); err != nil || g.Name == "" {
				t.Errorf("the ruler gets the group %s, %v", b, err)
			}
			r.kept[namespace] = append(r.kept[namespace], g.Name)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(r.Close)
	return r
}

// takes has the script hand over the files, by name, and returns what the ruler has then.
func (r *ruler) takes(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.CommandContext(t.Context(), "sh", serverChart+"/files/alert-rules.sh", r.URL, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return fmt.Sprint(r.kept)
}

// alert-rules.sh makes the namespaces of a release anew, for the tenant default, ends one that a release
// before had, and leaves those of the site alone.
func TestTheRulesAreHandedOver(t *testing.T) {
	r := newRuler(t)
	of := func(names ...string) map[string]string {
		out := map[string]string{}
		for _, n := range names {
			out[n] = "name: " + n + "\n"
		}
		return out
	}
	for _, c := range []struct {
		files []string
		want  string
	}{
		{[]string{"a.one", "a.two", "b.one"}, "map[aiops-release-a:[a.one a.two] aiops-release-b:[b.one]]"},
		{[]string{"a.one", "b.one"}, "map[aiops-release-a:[a.one] aiops-release-b:[b.one]]"},
		{[]string{"b.one"}, "map[aiops-release-b:[b.one]]"},
		{nil, "map[]"},
	} {
		if got := r.takes(t, of(c.files...)); got != c.want {
			t.Errorf("with the files %q the ruler has %s, want %s", c.files, got, c.want)
		}
	}
	r.kept["of-the-site"] = []string{"theirs"}
	r.takes(t, of("a.one"))
	if got, want := r.takes(t, nil), "map[of-the-site:[theirs]]"; got != want {
		t.Errorf("beside a namespace of the site the ruler has %s, want %s", got, want)
	}
}
