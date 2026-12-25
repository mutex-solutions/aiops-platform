// SPDX-License-Identifier: Apache-2.0

// Package managertest stands in for the process that runs a profile, as aiopsctl on the host sees one:
// run/status.json, and run/admin.json with the port and the certificate of a listener that speaks TLS
// and asks for the token of the site operator (ADR-067 decisions 9 and 10). A test scripts what the
// plugin manager answers. It is test code: no shipped distribution links it.
package managertest

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Status writes run/status.json of home, which it makes.
func Status(tb testing.TB, home, phase, profile string) {
	tb.Helper()
	b, err := json.Marshal(reload.ProcessStatus{Phase: phase, Profile: profile})
	run := filepath.Join(home, reload.RunDir)
	if err := errors.Join(err, os.MkdirAll(run, 0o700), os.WriteFile(filepath.Join(run, reload.StatusFile), b, 0o600)); err != nil {
		tb.Fatal(err)
	}
}

// Asked is one request that the process let in: its method and its path under pluginmanager.Root, and
// its body.
type Asked struct {
	Route string
	Body  wire.Request
}

// Process is the process. Its requests are answered by the handlers that Serve got, one after the
// other, and the last of them answers every one that follows.
type Process struct {
	tb   testing.TB
	home string
	srv  *httptest.Server

	mu    sync.Mutex
	left  []http.HandlerFunc
	asked []Asked
}

// Serve starts a process that runs dev on home, and ends it with the test.
func Serve(tb testing.TB, home string, answers ...http.HandlerFunc) *Process {
	tb.Helper()
	Status(tb, home, "running", "dev")
	p := &Process{tb: tb, home: home, left: answers}
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(p.serve))
	p.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the handshakes that a test has fail
	p.srv.StartTLS()
	tb.Cleanup(p.srv.Close)
	p.Announce(p.srv.Certificate().Raw)
	return p
}

// Announce writes run/admin.json with the port of the process and the certificate der.
func (p *Process) Announce(der []byte) {
	p.tb.Helper()
	b, err := json.Marshal(httpdef.Admin{Port: p.srv.Listener.Addr().(*net.TCPAddr).Port, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))})
	if err := errors.Join(err, os.WriteFile(filepath.Join(p.home, reload.RunDir, httpdef.AdminFile), b, 0o600)); err != nil {
		p.tb.Fatal(err)
	}
}

func (p *Process) serve(w http.ResponseWriter, r *http.Request) {
	pub, err := os.ReadFile(filepath.Join(p.home, wire.OperatorDir, wire.SitePubFile))
	if err == nil {
		_, err = wire.VerifySiteToken(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), pub, wire.SiteAudience(p.srv.Certificate().Raw), time.Now())
	}
	if err != nil {
		http.Error(w, "the request is not identified", http.StatusUnauthorized)
		return
	}
	at := Asked{Route: r.Method + " " + strings.TrimPrefix(r.URL.Path, pluginmanager.Root)}
	if r.Method == http.MethodPost {
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&at.Body); err != nil {
			p.tb.Errorf("the body of %s: %v", at.Route, err)
		}
		b, _ := json.Marshal(at.Body)
		r.Body = io.NopCloser(strings.NewReader(string(b)))
	}
	p.mu.Lock()
	p.asked = append(p.asked, at)
	var h http.HandlerFunc
	if len(p.left) > 0 {
		if h = p.left[0]; len(p.left) > 1 {
			p.left = p.left[1:]
		}
	}
	p.mu.Unlock()
	if h == nil {
		p.tb.Errorf("the process was asked for %s, which the test does not answer", at.Route)
		h = Cut()
	}
	h(w, r)
}

// Asked are the requests until now, in their order.
func (p *Process) Asked() []Asked {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Asked(nil), p.asked...)
}

// Routes are the routes of Asked.
func (p *Process) Routes() (out []string) {
	for _, a := range p.Asked() {
		out = append(out, a.Route)
	}
	return out
}

func write(w http.ResponseWriter, lines []pluginmanager.Answer) {
	w.Header().Set("Content-Type", "application/json")
	for _, a := range lines {
		_, _ = w.Write(a.Line())
	}
	_ = http.NewResponseController(w).Flush()
}

// Says answers with the lines and ends.
func Says(lines ...pluginmanager.Answer) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { write(w, lines) }
}

// Cut answers with the lines and then loses the connection, as a process does whose generation
// restarts the listener.
func Cut(lines ...pluginmanager.Answer) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if len(lines) > 0 {
			write(w, lines)
		}
		panic(http.ErrAbortHandler)
	}
}

// Holds answers with the lines, calls then, and holds the connection until the client leaves.
func Holds(then func(), lines ...pluginmanager.Answer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(lines) > 0 {
			write(w, lines)
		}
		then()
		<-r.Context().Done()
	}
}

// Refuses answers as http-server does for a request that no handler gets.
func Refuses(code int, text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, text, code) }
}
