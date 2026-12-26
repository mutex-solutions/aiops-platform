// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sdk/remotehost builds on every platform on which grpc-go, which it links, builds: the
// check that the directory of the socket is owned by the user of the process is built on
// the platforms that the build constraint unix names, and on any other Serve refuses the
// Unix socket form at start (the owner answers of 2026-12-04 on group 1, answer 7, under
// ADR-041 decision 35; decision 23). grpc-go v1.82.1, the version that the register pins,
// does not build for plan9, so neither does sdk/remotehost, a limit of grpc-go at that
// version (the second owner answers of 2026-12-04, answer 4). The module is built for windows and for darwin, with
// its one package named, so that a build whose constraints exclude every file of the
// package fails, which a pattern alone, matching no package then, does not.
func TestBuildsOnEveryPlatform(t *testing.T) {
	for _, target := range []string{"windows/amd64", "darwin/arm64"} {
		goos, goarch, _ := strings.Cut(target, "/")
		cmd := exec.Command("go", "build", ".", "./...")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("the build of the module for %s: %v\n%s", target, err, out)
		}
	}
}

// The listen forms of ADR-041 decision 23: sdk/remotehost listens in exactly two forms,
// read from AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS, and every other
// combination refuses to start and names what is wrong (ADR-041 decision 37, the case on the
// combinations that must not start).
func TestListenRefusals(t *testing.T) {
	ids := newIdentities(t)
	for _, tc := range []struct {
		name string
		env  func(t testing.TB) func(string) string
		want []string
	}{
		{"no listen address", func(testing.TB) func(string) string { return env("", "") },
			[]string{"no listen address", "AIOPS_REMOTE_LISTEN"}},
		{"a TCP address with no credential directory", func(testing.TB) func(string) string { return env("127.0.0.1:0", "") },
			[]string{"a TCP address with no credential directory", "127.0.0.1:0", "AIOPS_REMOTE_CREDENTIALS"}},
		{"a Unix socket with a credential directory", func(t testing.TB) func(string) string {
			return env(filepath.Join(socketDir(t), "s.sock"), ids.directory(t, ""))
		}, []string{"a Unix socket with a credential directory", "AIOPS_REMOTE_CREDENTIALS"}},
		{"a socket directory of another mode", func(t testing.TB) func(string) string {
			dir := socketDir(t)
			if err := os.Chmod(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			return env(filepath.Join(dir, "s.sock"), "")
		}, []string{"the socket directory", "of mode 0750", "not 0700"}},
		{"a socket directory of another owner", func(t testing.TB) func(string) string {
			uid := getuid
			getuid = func() int { return uid() + 1 }
			t.Cleanup(func() { getuid = uid })
			return env(filepath.Join(socketDir(t), "s.sock"), "")
		}, []string{"the socket directory", "is not owned by the user of the process"}},
		{"a credential directory that lacks a file", func(t testing.TB) func(string) string {
			return env("127.0.0.1:0", ids.directory(t, "kernel.pem"))
		}, []string{"the credential directory", "lacks kernel.pem"}},
		{"a socket path under a file", func(t testing.TB) func(string) string {
			file := filepath.Join(socketDir(t), "f")
			if err := os.WriteFile(file, nil, 0o700); err != nil {
				t.Fatal(err)
			}
			return env(filepath.Join(file, "s.sock"), "")
		}, []string{"the socket directory", "is not a directory"}},
		{"a kernel.pem that holds no certificate", func(t testing.TB) func(string) string {
			dir := ids.directory(t, "")
			if err := os.WriteFile(filepath.Join(dir, "kernel.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not a certificate")}), 0o600); err != nil {
				t.Fatal(err)
			}
			return env("127.0.0.1:0", dir)
		}, []string{"the credential directory", "kernel.pem holds no certificate"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &host{log: (&logs{}).logger()}
			lis, _, err := h.listen(tc.env(t))
			if lis != nil {
				lis.Close()
			}
			for _, w := range tc.want {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Errorf("listen: %v, want an error that says %q", err, w)
				}
			}
		})
	}
}

// The TLS form of ADR-041 decisions 21 and 23: TCP with TLS 1.3, both certificates
// presented, no chain built and an exact comparison with the kernel's certificate of the
// instance's directory, read at start. The kernel's certificate is accepted, and the
// host logs the kernel's name and the fingerprint of its certificate once per
// connection. Another certificate, one signed by the kernel's key, one signed by the
// instance's key, none, and plaintext are each refused before Hello is answered, and the
// host logs the fingerprint it saw (ADR-041 decision 37, the cases on the certificates and on
// the two log lines; the note of 2026-11-28 at decision 21).
func TestListenTLS(t *testing.T) {
	ids := newIdentities(t)
	other := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil)
	byKernel := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, &ids.kernel)
	byInstance := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, &ids.instance)
	t.Run("the kernel's certificate", func(t *testing.T) {
		s := start(t, &host{}, env("127.0.0.1:0", ids.directory(t, "")))
		cc := s.dial(t, kernelTLS(&ids.kernel))
		for range 2 {
			if _, err := hello(t, cc, kernelHello(0)); status.Code(err) == codes.Unavailable {
				t.Fatalf("the kernel's certificate is refused: %v", err)
			}
		}
		if n := count(s.log.String(), "aiops-kernel", ids.kernel.fingerprint()); n != 1 {
			t.Errorf("%d lines name the kernel and its fingerprint, want one for the connection:\n%s", n, s.log)
		}
	})
	for _, tc := range []struct {
		name string
		cert *pair
		tls  bool
		want string // what the log of the refusal holds
	}{
		{"another certificate", &other, true, other.fingerprint()},
		{"a certificate signed by the kernel's key", &byKernel, true, byKernel.fingerprint()},
		{"a certificate signed by the instance's key", &byInstance, true, byInstance.fingerprint()},
		{"no certificate", nil, true, "refused a dialler"},
		{"plaintext", nil, false, "refused a dialler"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(t, &host{}, env("127.0.0.1:0", ids.directory(t, "")))
			creds := kernelTLS(tc.cert)
			if !tc.tls {
				creds = nil
			}
			if _, err := hello(t, s.dial(t, creds), kernelHello(0)); status.Code(err) != codes.Unavailable {
				t.Errorf("the dialler is not refused before Hello: %v", err)
			}
			log := waitLog(s, "refused a dialler", tc.want)
			if count(log, "refused a dialler", tc.want) == 0 {
				t.Errorf("the log of the refusal does not hold %q:\n%s", tc.want, log)
			}
			if strings.Contains(log, ids.kernel.fingerprint()) || strings.Contains(log, "accepted a Hello") {
				t.Errorf("the log names the kernel or a Hello:\n%s", log)
			}
		})
	}
}

// The Unix form of ADR-041 decision 23, for a check runner (decision 27): a socket in a
// directory of mode 0700 that the user of the process owns, with no credential directory
// and no TLS. A dialler of the socket reaches the host.
func TestListenUnix(t *testing.T) {
	path := filepath.Join(socketDir(t), "s.sock")
	s := start(t, &host{}, env(path, ""))
	if s.addr.Network() != "unix" || s.addr.String() != path {
		t.Errorf("the host listens on %s %s, want unix %s", s.addr.Network(), s.addr, path)
	}
	if _, err := hello(t, s.dial(t, nil), kernelHello(0)); status.Code(err) == codes.Unavailable {
		t.Errorf("a dialler of the socket is refused: %v", err)
	}
}

// waitLog returns the log of s once a line holds every one of words, or after 5 s. The
// host writes the line of a refused dialler when its side of the TLS handshake has
// failed, which the dialler may see first.
func waitLog(s *started, words ...string) string {
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if log := s.log.String(); count(log, words...) > 0 || time.Now().After(end) {
			return log
		}
	}
}

// counting is a listener that counts the connections that it is asked to accept.
type counting struct {
	net.Listener
	accepts atomic.Int32
}

func (l *counting) Accept() (net.Conn, error) {
	l.accepts.Add(1)
	return l.Listener.Accept()
}

// Serve serves the protocol until its context ends and then returns nil (ADR-041 decision
// 35, the addition of 2026-12-01, Q28 (a)). So with a context that ends during its start,
// as when a termination signal ends the context of the main while the kernel root is
// built, it serves nothing: it accepts no connection, closes its listener and returns nil.
func TestRunWithAnEndedContext(t *testing.T) {
	path := filepath.Join(socketDir(t), "s.sock")
	h := &host{plugin: (&probe{}).plugin(), version: "1.2.3", manifest: manifest, log: (&logs{}).logger()}
	lis, creds, err := h.listen(env(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	l := &counting{Listener: lis}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.run(ctx, l, creds); err != nil || l.accepts.Load() != 0 {
		t.Errorf("run with a context that has ended: %v after %d accepts, want nil and none", err, l.accepts.Load())
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		t.Error("the listener of run with a context that has ended is open")
	}
}
