// SPDX-License-Identifier: Apache-2.0

package gatewayrenderer_test

import (
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer/internal/render"
)

// TestTheRowReadsThePinnedProxyBack: the proxy starts on the files that the row wrote, the
// client of the row reads its internal listener over TLS, and a new key is published within the
// ten seconds of 04 section 4.1. The target gateway-suite of the Makefile names the binary and
// fails on a skip.
func TestTheRowReadsThePinnedProxyBack(t *testing.T) {
	bin := os.Getenv("AIOPS_GATEWAY_BIN")
	if bin == "" {
		t.Skip("AIOPS_GATEWAY_BIN is unset; make gateway-suite sets it to the pinned proxy")
	}
	s := newSite(t)
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	put := func(name string, text []byte) string {
		name = filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(name, text, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	pair := s.authority.Issue(t, "127.0.0.1", time.Hour)
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	internal := free()
	s.config["admin"] = int64(0)
	s.config["listen"] = map[string]any{"public": free(), "internal": internal}
	s.config["tls"] = map[string]any{"edgeAuthority": put("edge-ca.pem", s.authority.PEM()),
		"cert": put("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})),
		"key":  put("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))}
	s.again(internal)
	s.issuer.set("k1")
	s.render()
	s.settle()
	one := s.version("k1")
	if s.published(one) {
		t.Fatal("published before the proxy is there")
	}

	log := filepath.Join(t.TempDir(), "log")
	out, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	cmd, done := exec.Command(bin, append(render.Args(s.dir), "--concurrency", "2", "--disable-hot-restart", "--log-level", "warning")...), make(chan struct{})
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { defer close(done); _ = cmd.Wait(); out.Close() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			b, _ := os.ReadFile(log)
			t.Logf("the log of the proxy:\n%s", b)
		}
	})
	served := func(version string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !s.published(version); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the proxy does not serve %s within ten seconds", version)
			}
		}
	}
	served(one)
	s.issuer.set("k1", "k2")
	s.render()
	s.settle()
	two := s.version("k2")
	served(two)
	if s.minute(); s.gauge(unserved) != 0 || !s.published(one) {
		t.Errorf("a served render is unserved for %v s", s.gauge(unserved))
	}
}
