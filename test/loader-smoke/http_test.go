// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	nethttp "net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// TestHTTPFailsClosed runs the row http-server in the built binary beside a row that
// registers a route (ADR-064 decision 17): 401 while the row is ACTIVE, 503 while it waits
// for a provider that failed, 401 once that one is back, and 404 once the row is removed.
// Its handler, which writes a file, never runs. A generation cannot take the provider away
// instead: reload rolls one back that leaves an ACTIVE row PENDING.
func TestHTTPFailsClosed(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	dir := t.TempDir()
	ran, live := filepath.Join(dir, "ran"), filepath.Join(dir, "live.yml")
	const server = "- insert:\n    - {id: tenant-handle, plugin: aiops/tenant-handle, roles: [api]}\n    - {id: identity, plugin: aiops/identity, roles: [api]}\n    - {id: http-server, plugin: aiops/http-server, roles: [api], config: {listen: {public: \"127.0.0.1:0\", internal: \"127.0.0.1:0\", edge: \"127.0.0.1:0\"}}}\n"
	probe := server + fmt.Sprintf("    - {id: http-probe, plugin: aiops-test/http-probe, roles: [api], inject: [toy.fault], config: {file: %q}}\n", ran) +
		"    - {id: fault, plugin: aiops-test/fail-apply, roles: [api], config: {trigger: fault.go}}\n"
	if err := os.WriteFile(live, []byte(probe), 0o644); err != nil {
		t.Fatal(err)
	}
	p := start(t, build(t), nil, patch("restart-policy.patient"), live)
	p.waitState(func(s teststate.State) bool { return s.Ready && rowState(s, "http-probe") == "ACTIVE" })

	// The internal listener speaks TLS, with a certificate that the row makes (ADR-067 decision 10).
	client := &nethttp.Client{Timeout: 10 * time.Second, Transport: &nethttp.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	base := map[string]string{}
	for _, l := range []string{"public", "internal", "edge"} {
		p.waitLog(`msg="http listener open"`, "listener="+l+" ")
		m := regexp.MustCompile(`addr=(127\.0\.0\.1:\d+)`).FindStringSubmatch(p.logLines(`msg="http listener open"`, "listener="+l+" ")[0])
		if m == nil {
			t.Fatalf("no address of the %s listener; stderr:\n%s", l, p.stderr.String())
		}
		base[l] = "http://" + m[1]
		if l == "internal" {
			base[l] = "https://" + m[1]
		}
	}
	answers := func(when string, want int) {
		t.Helper()
		for l, code := range map[string]int{"public": want, "internal": want, "edge": nethttp.StatusNotFound} {
			req, _ := nethttp.NewRequest("GET", base[l]+"/probe", nil)
			req.Header.Set("Authorization", "Bearer anything")
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != code {
				t.Errorf("%s: GET /probe on %s = %d; want %d", when, l, res.StatusCode, code)
			}
		}
	}
	answers("the row is active", nethttp.StatusUnauthorized)

	fault := filepath.Join(p.home, "run", "fault.go")
	if err := os.WriteFile(fault, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.waitState(func(s teststate.State) bool { return rowState(s, "http-probe") == "PENDING" })
	answers("the row waits for its key", nethttp.StatusServiceUnavailable)

	if err := os.Remove(fault); err != nil {
		t.Fatal(err)
	}
	p.waitState(func(s teststate.State) bool { return rowState(s, "http-probe") == "ACTIVE" })
	answers("the row is active again", nethttp.StatusUnauthorized)

	if op := p.generation(live, 1, server); op.Status != "passed" {
		t.Fatalf("operation %+v", op)
	}
	answers("the row is removed", nethttp.StatusNotFound)

	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the handler ran: %v", err)
	}
	p.stop()
}
