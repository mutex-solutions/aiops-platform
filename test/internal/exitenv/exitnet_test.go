// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The exit builds exitnet from testdata, which go test ./... does not enter.
// Exercise that binary on the test's own files and loopback sockets. A dial
// that never connected is not evidence of a refusal (ADR-063 decision 27).
func TestExitnet(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := NewExit(t, repo, "").Exitnet()
	run := func(t testing.TB, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		b, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("exitnet %v: %v\n%s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	t.Run("open", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "fixture")
		Write(t, file, "fixture")
		out := run(t, "open", file, file+"-missing")
		if got := dialed(out); got[file] != "opened" || !strings.Contains(got[file+"-missing"], "no such file") {
			t.Errorf("open: %s", out)
		}
	})
	t.Run("resolve", func(t *testing.T) {
		out := run(t, "resolve", "localhost", "bad..name")
		got := dialed(out)
		if !slices.Contains(strings.Fields(got["localhost"]), "127.0.0.1") || got["bad..name"] != "none" {
			t.Errorf("resolve: %s", out)
		}
	})
	t.Run("addresses of one interface", func(t *testing.T) {
		expectfail.Run(t, "exitnet: the bridge of the fixture cannot yet report its addresses", func(t testing.TB) {
			// Use only loopback here. A missing interface must not look
			// like a bridge that was positively observed to be unnumbered.
			got := strings.Fields(run(t, "addresses", "lo"))
			if len(got) < 2 || got[0] != "lo" || !slices.Contains(got[1:], "127.0.0.1") {
				t.Error("the loopback address was not reported")
			}
			if err := exec.CommandContext(t.Context(), bin, "addresses", "missing-test-interface").Run(); err == nil {
				t.Error("an unknown interface must fail")
			}
		})
	})
	// The TLS fixture certificate and listener belong to this test. One
	// server accepts the throwaway client's certificate; the other requires
	// a certificate signed by the test's own issuer.
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	pool := x509.NewCertPool()
	pool.AddCert(fixture.Certificate())
	for _, tc := range []struct {
		name, mode, want string
		tls              bool
		auth             tls.ClientAuthType
	}{
		{"plain reply", "plain", "answered", false, tls.NoClientCert},
		{"plaintext refused", "plain", "refused", true, tls.RequireAndVerifyClientCert},
		{"untrusted client refused", "key", "refused", true, tls.RequireAndVerifyClientCert},
		{"client certificate sent", "key", "answered", true, tls.RequireAnyClientCert},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			served := make(chan error, 1)
			go func() {
				c, err := l.Accept()
				if err != nil {
					served <- err
					return
				}
				defer c.Close()
				if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
					served <- err
					return
				}
				if tc.tls {
					s := tls.Server(c, &tls.Config{Certificates: fixture.TLS.Certificates, MinVersion: tls.VersionTLS13,
						ClientAuth: tc.auth, ClientCAs: pool, NextProtos: []string{"h2"}})
					if err := s.Handshake(); err != nil {
						if tc.want == "refused" && (tc.mode == "plain" || len(s.ConnectionState().PeerCertificates) != 0 || strings.Contains(err.Error(), "unknown authority")) {
							err = nil
						}
						served <- err
						return
					}
					c = s
				}
				var preface [len(http2Preface)]byte
				if _, err := io.ReadFull(c, preface[:]); err != nil || string(preface[:]) != http2Preface {
					served <- fmt.Errorf("client preface %q: %v", preface, err)
					return
				}
				_, err = c.Write([]byte{0, 0, 0, 4, 0, 0, 0, 0, 0}) // empty SETTINGS
				served <- err
			}()
			got := run(t, "hello", l.Addr().String(), tc.mode)
			if got != "connected\n"+tc.want {
				t.Fatalf("hello: got %q, want a connection followed by %s", got, tc.want)
			}
			if err := <-served; err != nil {
				t.Fatal(err)
			}
		})
	}
}

const http2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
