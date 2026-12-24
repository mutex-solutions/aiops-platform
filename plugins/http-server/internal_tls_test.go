// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
)

// The internal listener speaks TLS alone, with a certificate that the row makes at its start and
// writes with the port to run/admin.json of the home, for aiopsctl (ADR-067 decision 10).
func TestTheInternalListenerSpeaksTLS(t *testing.T) {
	s := newSite(t, "")
	row := s.active(httpserver.New())
	if err := s.user(nil, on(httpdef.Internal, "GET /x")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	at, file := s.admin(), filepath.Join(s.home, "run", "admin.json")
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%s is %v, %v; want mode 0600", file, fi, err)
	}
	if _, port, _ := net.SplitHostPort(s.addr(httpdef.Internal)); port != strconv.Itoa(at.Port) {
		t.Errorf("the port is %d; the listener is at %s", at.Port, s.addr(httpdef.Internal))
	}
	get := func(url string, config *tls.Config) (int, error) {
		c := &nethttp.Client{Timeout: 10 * time.Second, Transport: &nethttp.Transport{DisableKeepAlives: true, TLSClientConfig: config}}
		res, err := c.Get(url)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		return res.StatusCode, nil
	}
	secure := "https://127.0.0.1:" + strconv.Itoa(at.Port) + "/x"
	if code, err := get(secure, knows(at)); code != nethttp.StatusUnauthorized {
		t.Errorf("a route over TLS = %d, %v; want 401", code, err)
	}
	if _, err := get(secure, &tls.Config{RootCAs: x509.NewCertPool()}); err == nil {
		t.Error("a client that does not know the certificate takes it")
	}
	if code, err := get("http://"+s.addr(httpdef.Internal)+"/x", nil); err == nil && code != nethttp.StatusBadRequest {
		t.Errorf("a route over a plain connection = %d; want it refused before the table", code)
	}
	// The next activation has a certificate of its own, and between the two the file says nothing.
	s.dispose(row)
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s after the unload: %v", file, err)
	}
	s.active(httpserver.New())
	if again := s.admin(); again.Certificate == at.Certificate {
		t.Error("two starts share one certificate")
	}
}

// A site that brings a certificate for its internal listener has that one, and aiopsctl learns it in
// the same way. A pair that is none is refused by the name of its field.
func TestTheInternalListenerTakesTheCertificateOfTheSite(t *testing.T) {
	cert, key, _ := pair(t)
	s := newSite(t, "")
	config := listen(anyPort, anyPort, anyPort)
	config["internalTLS"] = map[string]any{"cert": cert, "key": key}
	if err := s.root.Plugin(httpserver.New(), config).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if at := s.admin(); at.Certificate != cert {
		t.Errorf("run/admin.json has the certificate\n%s\nwant\n%s", at.Certificate, cert)
	}
	s.status(httpdef.Internal, "/x", nethttp.StatusNotFound)
	config["internalTLS"] = map[string]any{"cert": cert}
	if _, err := httpserver.New().Decode(config); err == nil || !strings.Contains(err.Error(), "internalTLS.cert and internalTLS.key") {
		t.Errorf("a certificate with no key: %v", err)
	}
}

// A verifier sees which listener a request came in on, by its certificate: that of the internal one,
// and none on a listener that speaks no TLS (ADR-067 decision 9).
func TestAVerifierSeesTheCertificateOfTheListener(t *testing.T) {
	s := newSite(t, "")
	seen := s.verifies()
	s.active(httpserver.New())
	if err := s.user(nil, on(httpdef.Internal, "GET /x"), on(httpdef.Public, "GET /x")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(s.admin().Certificate))
	for l, want := range map[httpdef.Listener]string{httpdef.Internal: string(block.Bytes), httpdef.Public: ""} {
		r := httptest.NewRequest("GET", "/x", nil)
		r.Header.Set("Authorization", "Seen x")
		s.do(l, r).Body.Close()
		if got := <-seen; string(got) != want {
			t.Errorf("a request on %s carries a certificate of %d bytes, want %d", l, len(got), len(want))
		}
	}
}
