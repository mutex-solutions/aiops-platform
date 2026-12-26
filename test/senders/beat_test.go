// SPDX-License-Identifier: Apache-2.0

package senders

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
)

// TestTheBeatOfTheAlertRouter: the alert router of the pinned version takes the configuration that the
// platform writes for a tenant. With a receiver that is slow, ten looks at the beat give ten beats, at the
// ingest and at the target of an on-call provider, as the repeat interval is shorter than the group
// interval by more than a send takes. The page path goes to its receiver alone, and never to the ingest
// (ADR-021 decisions 1 and 7).
func TestTheBeatOfTheAlertRouter(t *testing.T) {
	bin := program(t, routerVar)
	const group, repeat, slow, looks = 4 * time.Second, 2 * time.Second, time.Second, 10
	var mu sync.Mutex
	got := map[string][]time.Time{} // by path, when a payload with the word of it came
	wrong := ""
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		at := time.Now()
		body, _ := io.ReadAll(r.Body)
		time.Sleep(slow)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/ingest" && (strings.Contains(string(body), "PagePathBroken") || r.Header.Get("Authorization") != "Bearer a.token") {
			wrong = r.Header.Get("Authorization") + " " + string(body)
		}
		got[r.URL.Path] = append(got[r.URL.Path], at)
	}))
	defer srv.Close()
	of := func(path string) []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Time{}, got[path]...)
	}

	text, err := oncallproviders.AlertRouter{Ingest: srv.URL + "/ingest", Token: "a.token", PlatformHealth: "webhook_configs: [{url: \"" + strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/health\", max_alerts: 50}]",
		Target: "https://monitor.example/beat", Group: group, Repeat: repeat}.Render()
	if err != nil {
		t.Fatal(err)
	}
	// The target is https by its rule, and the server of the test speaks http.
	text = strings.Replace(text, "https://monitor.example/beat", srv.URL+"/target", 1)
	dir := t.TempDir()
	config := write(t, filepath.Join(dir, "router.yml"), text)
	at := fmt.Sprintf("127.0.0.1:%d", port(t))
	starts(t, dir, nil, bin, "--config.file="+config, "--storage.path="+filepath.Join(dir, "data"), "--web.listen-address="+at, "--cluster.listen-address=")
	send := func(labels map[string]string) error {
		return call(t, http.MethodPost, "http://"+at+"/api/v2/alerts", []map[string]any{{"labels": labels, "startsAt": time.Now().UTC().Format(time.RFC3339)}})
	}
	beat := map[string]string{"alertname": oncallproviders.BeatName, "severity": "info"}
	for end := time.Now().Add(30 * time.Second); send(beat) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the alert router takes no alert")
		}
	}
	if err := send(map[string]string{"alertname": "PagePathBroken", "rule_group": "platform-page-path", "severity": "critical", "key": "sql"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(looks*group + 30*time.Second); len(of("/ingest")) < looks || len(of("/target")) < looks || len(of("/health")) == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the ingest has %d beats, the target %d, and the page path %d payloads", len(of("/ingest")), len(of("/target")), len(of("/health")))
		}
	}
	for _, path := range []string{"/ingest", "/target"} {
		beats := of(path)[:looks]
		if took := beats[looks-1].Sub(beats[0]); took > looks*group {
			t.Errorf("ten beats of %s took %s, so a look was left out; want one for each %s", path, took, group)
		}
	}
	if wrong != "" {
		t.Errorf("the ingest got %s", wrong)
	}
}
