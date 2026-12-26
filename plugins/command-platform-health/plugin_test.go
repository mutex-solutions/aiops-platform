// SPDX-License-Identifier: Apache-2.0

package commandplatformhealth_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-platform-health"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// router is the part of the API v2 of an alert router that the command asks.
// TestThePlatformHealthTest of test/senders runs the command against the real one.
type router struct {
	srv *httptest.Server

	mu        sync.Mutex
	receivers string // of what it is handed, "" for a router that lists nothing
	code      int
	tenant    string
	alerts    []struct {
		Labels, Annotations map[string]string
		StartsAt, EndsAt    time.Time
	}
}

func newRouter(t *testing.T) *router {
	a := &router{receivers: `[{"name": "platform-health"}]`, code: 200}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.tenant = r.Header.Get("X-Scope-OrgID")
		switch {
		case r.URL.Path != "/alertmanager/api/v2/alerts":
			w.WriteHeader(http.StatusNotFound)
		case a.code != 200:
			http.Error(w, "the store is away", a.code)
		case r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&a.alerts); err != nil {
				w.WriteHeader(http.StatusBadRequest)
			}
		case a.receivers == "" || r.URL.Query().Get("filter") != `key="`+a.alerts[0].Labels["key"]+`"`:
			_, _ = fmt.Fprint(w, "[]")
		default:
			_, _ = fmt.Fprintf(w, `[{"receivers": %s, "labels": {}}]`, a.receivers)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func mountRow(t *testing.T, cfg map[string]any) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	_, p := dialerfake.New()
	kerneltest.Mount(root, p)
	return root, root.Plugin(row.Plugin, cfg)
}

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root, f := mountRow(t, map[string]any{"url": newRouter(t).srv.URL + "/alertmanager"})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061
// decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of the command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

func dispatch(t *testing.T, env map[string]string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, nil)
	rec, p := fake.New()
	rec.Env = env
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), append([]string{"platform-health", "test"}, argv...), commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// The alert has every label that the rules of the group platform-page-path put on theirs, so that it
// takes their route, and a key of its own, so that a second test is not held back by the first.
func TestTheAlertHasTheLabelsOfTheGroup(t *testing.T) {
	b, err := os.ReadFile("../../deploy/helm/aiops/files/platform-page-path.yaml")
	if err != nil {
		t.Fatal(err)
	}
	groups := regexp.MustCompile(`(?m)^ +labels: \{(.*)\}$`).FindAllStringSubmatch(string(b), -1)
	if len(groups) == 0 {
		t.Fatalf("the group has no rule with labels: %s", b)
	}
	a := newRouter(t)
	keys := map[string]bool{}
	for range 2 {
		code, _, errOut := dispatch(t, map[string]string{"AIOPS_ALERT_ROUTER_URL": a.srv.URL + "/alertmanager/"}, "--tenant", "acme")
		if code != 0 || len(a.alerts) != 1 || a.tenant != "acme" {
			t.Fatalf("exit %d, %s; the router of %q has %+v", code, errOut, a.tenant, a.alerts)
		}
		got := a.alerts[0]
		for _, r := range groups {
			for _, l := range strings.Split(r[1], ", ") {
				if k, v, _ := strings.Cut(l, ": "); got.Labels[k] != v {
					t.Errorf("the label %s is %q, and that of the group %q", k, got.Labels[k], v)
				}
			}
		}
		key := got.Labels["key"]
		if key == "" || !strings.Contains(errOut, key) || !strings.Contains(got.Annotations["summary"], key) || !strings.Contains(got.Annotations["summary"], "nothing is broken") {
			t.Errorf("the word %q is not in %q and %q", key, errOut, got.Annotations)
		}
		if d := got.EndsAt.Sub(got.StartsAt); d < 2*time.Minute || time.Until(got.EndsAt) > 10*time.Minute {
			t.Errorf("the alert ends by itself after %s", d)
		}
		keys[key] = true
		time.Sleep(2 * time.Millisecond)
	}
	if len(keys) != 2 {
		t.Errorf("two tests have the keys %v", keys)
	}
}

// A test that reaches nobody fails, and says so.
func TestAWayToNobodyFails(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*router)
		want string
	}{
		"a receiver that is none":  {func(a *router) { a.receivers = `[{"name": "nobody"}]` }, "to nobody"},
		"no receiver":              {func(a *router) { a.receivers = `[]` }, "to nobody"},
		"a router that has it not": {func(a *router) { a.receivers = "" }, "does not list it"},
		"a router that is away":    {func(a *router) { a.code = 503 }, "503 Service Unavailable"},
	} {
		a := newRouter(t)
		c.set(a)
		if code, out, errOut := dispatch(t, nil, "--url", a.srv.URL+"/alertmanager"); code != 1 || out != "" || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: exit %d, %q, %q; want %q", name, code, out, errOut, c.want)
		}
	}
	if code, _, errOut := dispatch(t, nil); code != 2 || !strings.Contains(errOut, "names the alert router") {
		t.Errorf("no address: exit %d, %q", code, errOut)
	}
	if _, err := row.Plugin.Decode(map[string]any{"url": "metrics-store"}); err == nil {
		t.Error("the row takes a url that is none")
	}
}
