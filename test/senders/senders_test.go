// SPDX-License-Identifier: Apache-2.0

// Package senders runs the real sender of each family that a shipped row reads, and says what it
// does with the busy answer of its family: whether it sends again, when, and that nothing is lost
// where it does (07-c4-plugin-sdk.md section 8.2, "Sender retry"; 03-c3-kernel.md section 10,
// A11). Behind the listener is the recording dispatcher of signals with the shipped row, so the
// cases also show that the row reads what the sender really writes, and pairs its resolve.
//
// make sender-suite fetches each program by its sum and runs them. A case is skipped where its
// variable names no program, and there a skip fails. The results of the pinned versions are in
// ADR-047, its addition on signals.
//
// The sender of findings is a command of ours, which commands_test.go runs as its row registers it.
// sample_test.go has the sample sender of the release, which is a few lines of its own. The generic row has
// none to run: its sender is whoever writes its JSON. That file also has the way
// of the test alert through the real alert router.
package senders

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	gitopswebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-gitops-webhook"
	policyreport "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-policyreport"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The variables that name the programs: the binary of the alert router, the directory of the
// dashboard server, and the binary of testdata/gitops.
const (
	routerVar    = "AIOPS_SENDER_ROUTER"
	dashboardVar = "AIOPS_SENDER_DASHBOARD"
	gitopsVar    = "AIOPS_SENDER_GITOPS"
)

func program(t *testing.T, name string) string {
	t.Helper()
	p := os.Getenv(name)
	if p == "" {
		t.Skipf("%s names no program", name)
	}
	return p
}

const signingKey = "between us"

// site is a dispatcher with the shipped rows behind a listener of this machine, which counts what
// it answers.
type site struct {
	*testing.T
	f     *signalsfake.Fake
	reg   signals.Registry
	url   string
	token string

	mu  sync.Mutex
	got []delivery
}

// delivery is one request and its answer.
type delivery struct {
	at   time.Time
	code int
	path string
	body []byte
}

func newSite(t *testing.T, more ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t}
	root := kerneltest.New(t)
	var p kernel.Plugin
	s.f, p = signalsfake.New()
	kerneltest.Mount(root, p, alertwebhook.Plugin, gitopswebhook.Plugin, policyreport.Plugin, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = signals.Key.Of(c); return nil }}))
	kerneltest.Mount(root, more...)
	var err error
	if _, s.token, err = s.reg.CreateToken(s.acme(), "sender"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"alert-webhook/dashboard", "gitops-webhook/signed"} {
		s.f.Secret("acme", path, []byte(signingKey))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.mu.Lock()
		defer s.mu.Unlock()
		answer := s.f.Do(r)
		s.got = append(s.got, delivery{time.Now(), answer.Code, r.URL.Path, body})
		for k, v := range answer.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(answer.Code)
		_, _ = w.Write(answer.Body.Bytes())
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL + signals.Prefix
	return s
}

func (s *site) acme() context.Context { return tenantsfake.As(s.Context(), "acme") }

func (s *site) deliveries() []delivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// until waits for the sender to have done something.
func (s *site) until(what string, within time.Duration, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(within); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("%s: not within %s; the requests were %s", what, within, s.said())
		}
	}
}

func (s *site) said() string {
	var out []string
	for _, d := range s.deliveries() {
		out = append(out, fmt.Sprintf("%s %s %d %.300s", d.at.Format("05.000"), d.path, d.code, d.body))
	}
	return strings.Join(out, "\n")
}

// redelivers lets the sender meet code, the busy answer of its family, and then room. It fails
// unless the sender comes again with what it had, and says how long that took.
func (s *site) redelivers(family string, code int, within time.Duration, start func()) {
	s.Helper()
	s.f.Busy("acme", true)
	start()
	s.until("a first request", within, func() bool { return len(s.deliveries()) > 0 })
	first := s.deliveries()[0]
	if first.code != code {
		s.Fatalf("the busy answer of the family %s is %d, want %d; the requests were %s", family, first.code, code, s.said())
	}
	if n := s.f.Held("acme"); n != 0 {
		s.Fatalf("%d payloads are kept behind a busy answer", n)
	}
	s.f.Busy("acme", false)
	s.until("the request that comes after "+fmt.Sprint(code), within, func() bool { return s.f.Held("acme") > 0 })
	all := s.deliveries()
	s.Logf("the sender of %s comes again %s after a %d, with %d requests in all", family, all[len(all)-1].at.Sub(first.at).Round(10*time.Millisecond), code, len(all))
	if err := s.f.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// reads has the shipped row at path read the last request again, and returns what it says.
func (s *site) reads(path string) signals.Group {
	s.Helper()
	all := s.deliveries()
	g, err := s.f.Deliver(s.acme(), path, all[len(all)-1].body)
	if err != nil || len(g.Signals) == 0 {
		s.Fatalf("the row reads %+v of the payload %s, %v", g, all[len(all)-1].body, err)
	}
	return g
}

// port returns a free port of this machine.
func port(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// starts runs a server until the test ends.
func starts(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, append(os.Environ(), env...), &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			b := out.Bytes()
			t.Logf("%s wrote\n%s", filepath.Base(name), b[max(0, len(b)-8000):])
		}
	})
}

// call sends JSON to an API of the sender and fails unless it is taken.
func call(t *testing.T, method, url string, body any) error {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if raw, _ := io.ReadAll(res.Body); res.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s answers %d %s", method, url, res.StatusCode, raw)
	}
	return nil
}

func write(t *testing.T, name, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// TestTheAlertRouter: a 429 is not tried again at once, and the group comes with the next
// group_interval while its alert fires. The end of the alert is lost to no busy answer either.
func TestTheAlertRouter(t *testing.T) {
	bin := program(t, routerVar)
	s := newSite(t)
	dir := t.TempDir()
	config := write(t, filepath.Join(dir, "router.yml"), fmt.Sprintf(`route:
  receiver: aiops
  group_by: [cluster]
  group_wait: 100ms
  group_interval: 3s
  repeat_interval: 4h
receivers:
  - name: aiops
    webhook_configs:
      - url: %salert-webhook
        send_resolved: true
        max_alerts: 1
        http_config: {authorization: {type: Bearer, credentials: %q}}
`, s.url, s.token))
	at := fmt.Sprintf("127.0.0.1:%d", port(t))
	starts(t, dir, nil, bin, "--config.file="+config, "--storage.path="+filepath.Join(dir, "data"), "--web.listen-address="+at, "--cluster.listen-address=")
	send := func(ends time.Time) error {
		var alerts []map[string]any
		for _, name := range []string{"cart", "shop"} {
			a := map[string]any{"labels": map[string]string{"alertname": "Down", "service": name, "cluster": "prod", "severity": "critical"}, "annotations": map[string]string{"summary": name + " is down"},
				"startsAt": time.Unix(1767323045, 0).UTC().Format(time.RFC3339)}
			if !ends.IsZero() {
				a["endsAt"] = ends.UTC().Format(time.RFC3339)
			}
			alerts = append(alerts, a)
		}
		return call(t, http.MethodPost, "http://"+at+"/api/v2/alerts", alerts)
	}
	s.redelivers("alert-router", 429, 30*time.Second, func() {
		s.until("the alert router takes an alert", 30*time.Second, func() bool { return send(time.Time{}) == nil })
	})
	g := s.reads("alert-webhook")
	firing := g.Signals[0]
	if firing.State != signals.Firing || firing.Canonical["cluster"] != "prod" || firing.Severity != "critical" || g.Truncated != 1 {
		t.Fatalf("what the row reads of the payload is %+v", g)
	}
	// The resolve meets a busy answer too.
	s.f.Busy("acme", true)
	before := len(s.deliveries())
	if err := send(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	s.until("the resolve", 30*time.Second, func() bool { return len(s.deliveries()) > before })
	s.f.Busy("acme", false)
	s.until("the resolve after a busy answer", 30*time.Second, func() bool {
		if err := s.f.Settle(s.Context()); err != nil {
			t.Fatal(err)
		}
		v, err := s.reg.Latest(s.acme(), "alert-webhook", firing.SourceID)
		return err == nil && v.State == signals.Resolved && v.IdempotencyKey == firing.IdempotencyKey
	})
}

// TestTheDashboardServer: the server of the pinned version with a contact point that signs, as
// senders/dashboard.yaml of the row provisions it.
func TestTheDashboardServer(t *testing.T) {
	home := program(t, dashboardVar)
	s := newSite(t)
	dir := t.TempDir()
	b, err := os.ReadFile("../../plugins/signal-ingest-alert-webhook/senders/dashboard.yaml")
	if err != nil {
		t.Fatal(err)
	}
	shipped := "https://aiops.example.com/v1/ingest/signal-ingest-alert-webhook/dashboard"
	if !strings.Contains(string(b), shipped) {
		t.Fatal("senders/dashboard.yaml has another address")
	}
	provisioning := filepath.Join(dir, "provisioning")
	write(t, filepath.Join(provisioning, "alerting", "contact.yaml"), strings.Replace(string(b), shipped, s.url+"alert-webhook/dashboard", 1)+`policies:
  - {orgId: 1, receiver: aiops, group_by: [grafana_folder, alertname], group_wait: 1s, group_interval: 10s, repeat_interval: 4h}
`)
	at := port(t)
	api := fmt.Sprintf("http://admin:admin@127.0.0.1:%d/api/", at)
	starts(t, home, []string{"GF_PATHS_DATA=" + filepath.Join(dir, "data"), "GF_PATHS_LOGS=" + filepath.Join(dir, "logs"), "GF_PATHS_PLUGINS=" + filepath.Join(dir, "plugins"), "GF_PATHS_PROVISIONING=" + provisioning,
		"GF_SERVER_HTTP_ADDR=127.0.0.1", fmt.Sprintf("GF_SERVER_HTTP_PORT=%d", at), "GF_ANALYTICS_REPORTING_ENABLED=false", "GF_ANALYTICS_CHECK_FOR_UPDATES=false", "GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false",
		"GF_PLUGINS_PREINSTALL_DISABLED=true", "GF_SECURITY_ADMIN_PASSWORD=admin", "AIOPS_INGEST_TOKEN=" + s.token, "AIOPS_SIGNING_KEY=" + signingKey}, filepath.Join(home, "bin", "grafana"), "server", "--homepath", home)
	rule := func(expression string) map[string]any {
		return map[string]any{"uid": "queue", "orgID": 1, "folderUID": "shop", "ruleGroup": "shop", "title": "Queue is long", "condition": "A", "for": "0s", "noDataState": "NoData", "execErrState": "Error",
			"labels": map[string]string{"service_name": "orders", "severity": "high"}, "annotations": map[string]string{"summary": "More than 1,000 orders wait"},
			"data": []map[string]any{{"refId": "A", "datasourceUid": "__expr__", "relativeTimeRange": map[string]int{"from": 0, "to": 0}, "model": map[string]any{"refId": "A", "type": "math", "expression": expression}}}}
	}
	s.redelivers("dashboard-alerting", 429, 3*time.Minute, func() {
		s.until("the dashboard server is up", 2*time.Minute, func() bool {
			return call(t, http.MethodPost, api+"folders", map[string]string{"uid": "shop", "title": "shop"}) == nil
		})
		if err := call(t, http.MethodPost, api+"v1/provisioning/alert-rules", rule("1 == 1")); err != nil {
			t.Fatal(err)
		}
		if err := call(t, http.MethodPut, api+"v1/provisioning/folder/shop/rule-groups/shop", map[string]any{"title": "shop", "folderUid": "shop", "interval": 10, "rules": []any{rule("1 == 1")}}); err != nil {
			t.Fatal(err)
		}
	})
	firing := s.reads("alert-webhook/dashboard").Signals[0]
	if firing.State != signals.Firing || firing.Canonical["service"] != "orders" || firing.Severity != "high" || !strings.HasPrefix(firing.SourceID, "1/") {
		t.Fatalf("what the row reads of the payload is %+v", firing)
	}
	if err := call(t, http.MethodPut, api+"v1/provisioning/alert-rules/queue", rule("1 == 0")); err != nil {
		t.Fatal(err)
	}
	s.until("the resolve", 3*time.Minute, func() bool {
		if err := s.f.Settle(s.Context()); err != nil {
			t.Fatal(err)
		}
		v, err := s.reg.Latest(s.acme(), "alert-webhook", firing.SourceID)
		return err == nil && v.State == signals.Resolved
	})
}

// TestTheGitOpsSenders: the code of both controllers tries a busy answer again by itself, for as
// long as its settings say.
func TestTheGitOpsSenders(t *testing.T) {
	bin := program(t, gitopsVar)
	const where = "[workload:prod/shop/Deployment/cart-web namespace:prod/shop cluster:prod]"
	for name, c := range map[string]struct {
		route string
		args  func(s *site) []string
	}{
		"template": {"gitops-webhook", func(s *site) []string {
			return []string{"template", "../../plugins/signal-ingest-gitops-webhook/senders/template.yaml", "testdata/application.json", s.url + "gitops-webhook", s.token}
		}},
		"controller": {"gitops-webhook/signed", func(s *site) []string {
			return []string{"controller", "../../plugins/signal-ingest-gitops-webhook/testdata/event-applied.json", s.url + "gitops-webhook/signed", s.token, signingKey}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			done := make(chan error, 1)
			s.redelivers("gitops by a "+name, 429, 2*time.Minute, func() {
				cmd := exec.CommandContext(t.Context(), bin, c.args(s)...)
				var out bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &out
				go func() {
					err := cmd.Run()
					if err != nil {
						err = fmt.Errorf("%w: %s", err, out.String())
					}
					done <- err
				}()
				select {
				case err := <-done:
					t.Fatalf("the sender ends before it posts: %v", err)
				case <-time.After(500 * time.Millisecond):
				}
			})
			if err := <-done; err != nil {
				t.Errorf("the sender says %v", err)
			}
			got := s.reads(c.route).Signals
			if len(got) != 1 || got[0].Change.Outcome != signals.Synced || fmt.Sprint(got[0].Targets) != where || got[0].Change.Revision == "" {
				t.Errorf("the row reads %+v; want one change on %s", got, where)
			}
		})
	}
}
