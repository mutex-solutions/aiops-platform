// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
)

func made(t *testing.T, dir string) tls.Certificate {
	t.Helper()
	if err := run([]string{"make", dir}, nil); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

// A verifier that trusts the certificate alone finds the key by the name of the issuer and takes the token of a
// person, and none that another key signed.
func TestATokenIsOfThePersonWhoIsAskedFor(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	pair := made(t, dir)
	made(t, other)
	srv := httptest.NewUnstartedServer(handler(pair))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	defer srv.Close()
	cert, err := os.ReadFile(filepath.Join(dir, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("cert.pem holds no certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "people:9443" {
			t.Errorf("the verifier asks %s", address)
		}
		return new(net.Dialer).DialContext(ctx, network, srv.Listener.Addr().String())
	}}}
	ctx := oidc.ClientContext(t.Context(), client)
	p, err := oidc.NewProvider(ctx, "https://people:9443")
	if err != nil {
		t.Fatal(err)
	}
	of := func(dir string) string {
		var out bytes.Buffer
		if err := run([]string{"token", dir, "admin"}, &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	v := p.Verifier(&oidc.Config{ClientID: "aiops"})
	if got, err := v.Verify(ctx, of(dir)); err != nil || got.Subject != "admin" || got.Expiry.Sub(got.IssuedAt).Hours() != 12 {
		t.Errorf("the token is of %+v, %v", got, err)
	}
	if _, err := v.Verify(ctx, of(other)); err == nil {
		t.Error("a token of another key is taken")
	}
	for _, path := range []string{"/", "/key.pem", "/token"} {
		res, err := client.Get("https://people:9443" + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s is answered %s", path, res.Status)
		}
	}
}

func TestThePairStays(t *testing.T) {
	dir := t.TempDir()
	var before [][]byte
	for range 2 {
		made(t, dir)
		for i, name := range []string{"key.pem", "cert.pem"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s has the mode %v, %v", name, info.Mode(), err)
			}
			if before = append(before, b); len(before) > 2 && !bytes.Equal(b, before[i]) {
				t.Errorf("a second make writes another %s", name)
			}
		}
	}
	for _, args := range [][]string{nil, {"make"}, {"token", dir}, {"token", dir, ""}, {"serve", filepath.Join(dir, "none")}} {
		if err := run(args, nil); err == nil {
			t.Errorf("%q is taken", args)
		}
	}
}
