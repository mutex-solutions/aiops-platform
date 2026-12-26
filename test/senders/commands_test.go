// SPDX-License-Identifier: Apache-2.0

package senders

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	commandfindings "github.com/mutex-solutions/aiops-platform/plugins/command-findings"
	commandplatformhealth "github.com/mutex-solutions/aiops-platform/plugins/command-platform-health"
	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	commandsfake "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// ctl runs one command of aiopsctl as its row registers it, with the config cfg and the dialer that the
// bundle aiops-stack-cli composes for it. TestWhatComesInOnTheBinaryOnDSN of cmd/aiopsctl/smokeboot
// runs the push in the launcher.
func ctl(t *testing.T, row kernel.Plugin, cfg map[string]any, args ...string) (code int, out, errOut string) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := commandsfake.New()
	kerneltest.Mount(root, p, dialerguarded.Plugin)
	if err := errors.Join(root.Plugin(row, cfg).Await(t.Context()), root.Settle(t.Context())); err != nil {
		t.Error(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), args, commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// TestTheFindingsPush: the push of the agent chart waits as Retry-After says and tries again, so a
// busy answer loses no scope, and the row reads each payload that it writes, of both report groups,
// with the same findings (ADR-018 decision 5).
func TestTheFindingsPush(t *testing.T) {
	const fixtures = "../../plugins/signal-ingest-policyreport/testdata/"
	for format, c := range map[string]struct{ file, list, namespaced string }{
		"openreports": {"openreports.json", "/apis/openreports.io/v1alpha1/clusterreports", "/apis/openreports.io/v1alpha1/namespaces/shop/reports"},
		"wgpolicy":    {"wgpolicy-fail.json", "/apis/wgpolicyk8s.io/v1alpha2/clusterpolicyreports", "/apis/wgpolicyk8s.io/v1alpha2/namespaces/shop/policyreports"},
	} {
		t.Run(format, func(t *testing.T) {
			s := newSite(t)
			b, err := os.ReadFile(fixtures + c.file)
			if err != nil {
				t.Fatal(err)
			}
			var recorded struct {
				Scope string
				Items []json.RawMessage
			}
			if err := json.Unmarshal(b, &recorded); err != nil {
				t.Fatal(err)
			}
			at := map[string]string{"_cluster": c.list, "shop": c.namespaced}[recorded.Scope]
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				items := []json.RawMessage{}
				switch r.URL.Path {
				case "/api/v1/namespaces":
					items = append(items, json.RawMessage(`{"metadata": {"name": "shop"}}`))
				case at:
					items = recorded.Items
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"resourceVersion": "1"}, "items": items})
			}))
			t.Cleanup(api.Close)
			account := t.TempDir()
			write(t, filepath.Join(account, "token"), "the-account")
			write(t, filepath.Join(account, "ca.crt"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw})))
			token := write(t, filepath.Join(t.TempDir(), "token"), s.token)
			done := make(chan string, 1)
			s.redelivers("findings in "+format, 429, time.Minute, func() {
				go func() {
					code, out, errOut := ctl(t, commandfindings.Plugin, map[string]any{"apiUrl": api.URL, "account": account},
						"findings", "push", "--url", s.url+"policyreport", "--cluster", "prod", "--scanner", "kyverno", "--format", format, "--token-file", token)
					done <- fmt.Sprintf("%d %s%s", code, out, errOut)
				}()
			})
			if got := <-done; got != "0 prod: 2 scopes of kyverno are sent, and the index is complete\n" {
				t.Fatalf("the push says %q", got)
			}
			if err := s.f.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			want, err := s.f.Deliver(s.acme(), "policyreport", b)
			if err != nil || len(want.Signals) == 0 {
				t.Fatalf("the row reads %+v of its own fixture, %v", want, err)
			}
			read := map[string]signals.Group{}
			for _, d := range s.deliveries() {
				if d.code != http.StatusOK {
					continue
				}
				g, err := s.f.Deliver(s.acme(), "policyreport", d.body)
				if err != nil || g.Snapshot == nil || !g.CompleteSnapshot {
					t.Fatalf("the row reads %+v of %s, %v", g, d.body, err)
				}
				read[g.Snapshot.Scope] = g
			}
			if len(read) != 3 || fmt.Sprint(read[signals.IndexScope].Snapshot.Scopes) != "[_cluster shop]" {
				t.Errorf("the row reads the scopes %v", read)
			}
			ids := func(g signals.Group) (out string) {
				for _, x := range g.Signals {
					out += fmt.Sprintln(x.SourceID, x.State, *x.Finding)
				}
				return out
			}
			if got := ids(read[recorded.Scope]); got != ids(want) {
				t.Errorf("the findings of the push are\n%s\nand of the fixture\n%s", got, ids(want))
			}
		})
	}
}

// TestAnExceptionOfAScan: Kubescape calls a control passed that somebody excepted, and says so beside it.
// The push leaves that in the payload, so the row reads an exception and no pass (ADR-018 decision 15).
func TestAnExceptionOfAScan(t *testing.T) {
	s := newSite(t)
	dir := t.TempDir()
	token := write(t, filepath.Join(dir, "token"), s.token)
	file := write(t, filepath.Join(dir, "scan.json"), `{"generationTime": "2026-01-02T03:04:05Z", "metadata": {"scanMetadata": {}}, "results": [{"resourceID": "/v1/shop/Pod/a", "controls": [
		{"controlID": "C-0048", "status": {"status": "passed", "subStatus": "w/exceptions"}}, {"controlID": "C-0016", "status": {"status": "passed", "subStatus": ""}}]}]}`)
	if code, _, errOut := ctl(t, commandfindings.Plugin, nil, "findings", "push", "--url", s.url+"policyreport", "--cluster", "prod", "--scanner", "kubescape", "--format", "kubescape",
		"--file", file, "--token-file", token); code != 0 {
		t.Fatalf("the push ends with %d: %s", code, errOut)
	}
	got := map[string]string{}
	for _, d := range s.deliveries() {
		g, err := s.f.Deliver(s.acme(), "policyreport", d.body)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range g.Signals {
			got[x.Finding.Rule] = fmt.Sprint(x.Finding.Result, " ", x.Finding.Excepted)
		}
	}
	if len(got) != 2 || got["C-0048"] != "skip true" || got["C-0016"] != "pass false" {
		t.Errorf("the row reads %v of the push, want an exception of C-0048 and a pass of C-0016", got)
	}
}

// TestThePlatformHealthTest: the alert of the command takes the route that the chart and the compose
// file write, reaches the receiver behind it, and does so again at once for a second test (ADR-021
// decision 9).
func TestThePlatformHealthTest(t *testing.T) {
	bin := program(t, routerVar)
	var mu sync.Mutex
	var told []string
	sink := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		told = append(told, string(b))
	}))
	t.Cleanup(sink.Close)
	for receiver, reaches := range map[string]bool{"platform-health": true, "nobody": false} {
		dir := t.TempDir()
		config := write(t, filepath.Join(dir, "router.yml"), fmt.Sprintf(`route:
  receiver: nobody
  routes:
    - receiver: %s
      matchers: ['rule_group="platform-page-path"']
      group_by: [alertname, key]
      group_wait: 100ms
      group_interval: 5m
      repeat_interval: 1h
receivers:
  - name: nobody
  - name: platform-health
    webhook_configs: [{url: %q, send_resolved: true, max_alerts: 50}]
`, receiver, sink.URL))
		at := fmt.Sprintf("127.0.0.1:%d", port(t))
		starts(t, dir, nil, bin, "--config.file="+config, "--storage.path="+filepath.Join(dir, "data"), "--web.listen-address="+at, "--cluster.listen-address=")
		for end := time.Now().Add(30 * time.Second); call(t, http.MethodGet, "http://"+at+"/api/v2/status", nil) != nil; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the alert router does not start")
			}
		}
		for range 2 {
			code, out, errOut := ctl(t, commandplatformhealth.Plugin, nil, "platform-health", "test", "--url", "http://"+at)
			if !reaches {
				if code != 1 || !strings.Contains(errOut, "to nobody") {
					t.Errorf("with no receiver: exit %d, %q, %q", code, out, errOut)
				}
				continue
			}
			word := regexp.MustCompile(`for the word (test-\S+):`).FindStringSubmatch(errOut)
			if code != 0 || !strings.Contains(out, `"platform-health"`) || word == nil {
				t.Fatalf("exit %d, %q, %q", code, out, errOut)
			}
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				mu.Lock()
				got := strings.Join(told, "\n")
				mu.Unlock()
				if strings.Contains(got, word[1]) && strings.Contains(got, `"status":"firing"`) {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("the receiver heard nothing of %s: %s", word[1], got)
				}
			}
		}
	}
	if len(told) != 2 {
		t.Errorf("the receiver heard %d times, want of the two tests that have one: %s", len(told), told)
	}
}
