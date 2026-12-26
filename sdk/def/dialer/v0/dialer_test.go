// SPDX-License-Identifier: Apache-2.0

package dialer_test

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// recorder dials for real and keeps the addresses.
type recorder struct {
	mu    sync.Mutex
	hosts []string
}

func (r *recorder) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	r.mu.Lock()
	r.hosts = append(r.hosts, address)
	r.mu.Unlock()
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func (r *recorder) dialled() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.hosts)
}

func client(t *testing.T, r *recorder, timeout time.Duration) *http.Client {
	c := dialer.Client(r, timeout)
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

// net/http asks no proxy for a loopback address, so the target is a name, which reaches the
// dialer as it stands when no proxy is asked. net/http reads the variables once in a process,
// so the field is checked too.
func TestClientAsksNoProxy(t *testing.T) {
	proxy := serve(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("the proxy of the environment was asked") })
	for _, v := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		t.Setenv(v, proxy.URL)
	}
	r := &recorder{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://hooks.invalid/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, r, 0)
	if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Error("the transport may ask a proxy")
	}
	if res, err := c.Do(req); err == nil {
		res.Body.Close()
		t.Error("a name that does not exist answered")
	}
	if got := r.dialled(); !slices.Equal(got, []string{"hooks.invalid:80"}) {
		t.Errorf("dialled %q, want the target alone", got)
	}
}

func TestClientFollowsARedirectOfOneScheme(t *testing.T) {
	r := &recorder{}
	end := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "here") })
	start := serve(t, func(w http.ResponseWriter, q *http.Request) { http.Redirect(w, q, end.URL, http.StatusFound) })
	res, err := client(t, r, time.Minute).Get(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); string(b) != "here" {
		t.Errorf("body = %q", b)
	}
	want := []string{start.Listener.Addr().String(), end.Listener.Addr().String()}
	if got := r.dialled(); !slices.Equal(got, want) {
		t.Errorf("dialled %q, want %q", got, want)
	}
}

func TestClientFollowsNoRedirectToAnotherScheme(t *testing.T) {
	r := &recorder{}
	start := serve(t, func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, "https://"+q.Host+"/", http.StatusFound)
	})
	res, err := client(t, r, time.Minute).Get(start.URL)
	if !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("err = %v, want ErrRefused", err)
	}
	if res != nil {
		res.Body.Close()
	}
	if got := r.dialled(); len(got) != 1 {
		t.Errorf("dialled %q, want the first server alone", got)
	}
}

func TestClientEndsARedirectLoop(t *testing.T) {
	var n int
	var mu sync.Mutex
	loop := serve(t, func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		http.Redirect(w, q, "/", http.StatusFound)
	})
	res, err := client(t, &recorder{}, time.Minute).Get(loop.URL)
	if err == nil {
		t.Error("a redirect loop ended with no error")
	}
	if res != nil {
		res.Body.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if n != 10 {
		t.Errorf("%d requests, want 10", n)
	}
}

func TestClientTimeoutBoundsTheCall(t *testing.T) {
	done := make(chan struct{})
	slow := serve(t, func(http.ResponseWriter, *http.Request) { <-done })
	defer close(done)
	res, err := client(t, &recorder{}, 50*time.Millisecond).Get(slow.URL)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a timeout", err)
	}
	if res != nil {
		res.Body.Close()
	}
}

func TestTrustNamesTheAuthorities(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	for trusted, set := range map[bool]func(*http.Client){false: func(*http.Client) {}, true: func(c *http.Client) { dialer.Trust(c, roots) }} {
		r := &recorder{}
		c := client(t, r, 5*time.Second)
		set(c)
		res, err := c.Get(s.URL)
		if err == nil {
			res.Body.Close()
		}
		if (err == nil) != trusted || len(r.dialled()) != 1 {
			t.Errorf("the call with the authority named %v = %v over %q", trusted, err, r.dialled())
		}
	}
}
