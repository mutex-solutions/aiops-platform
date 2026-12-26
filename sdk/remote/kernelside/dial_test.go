// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"log/slog"
	mathbig "math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// pair is a key pair and its certificate, in the form of ADR-041 decision 20. The module
// sdk/remote cannot import the function of the operations plugin that makes a pair, so
// its tests make their own (the owner answers of 2026-12-05 on group 2, answer G2-Q8).
type pair struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

// newPair makes a pair whose certificate names cn and uri and has the extended usage
// eku, self-signed, or signed by the key of parent when it is given.
func newPair(t testing.TB, cn, uri string, eku x509.ExtKeyUsage, parent *pair) pair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(mathbig.Int).Lsh(mathbig.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn}, URIs: []*url.URL{u},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{eku},
		BasicConstraintsValid: true,
	}
	issuer, signer := tmpl, key
	if parent != nil {
		issuer, signer = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return pair{key, cert}
}

func (p pair) tls() tls.Certificate {
	return tls.Certificate{Certificate: [][]byte{p.cert.Raw}, PrivateKey: p.key, Leaf: p.cert}
}

// fingerprint is how a log and a reason name a certificate: the SHA-256 of its DER
// encoding, the pin of decision 21.
func (p pair) fingerprint() string {
	sum := sha256.Sum256(p.cert.Raw)
	return hex.EncodeToString(sum[:])
}

func (p pair) certPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.cert.Raw})
}

func (p pair) keyPEM(t testing.TB) []byte {
	der, err := x509.MarshalECPrivateKey(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

// identities are the pairs of a throwaway home: the kernel's and that of the instance of
// acme/echo.
type identities struct{ kernel, instance pair }

func newIdentities(t testing.TB) identities {
	return identities{
		kernel:   newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil),
		instance: newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, nil),
	}
}

// home lays out a throwaway home as decision 23 does, with the kernel's pair under
// remote/kernel/ and pin, unless it is nil, as the pin of acme/echo, and returns the
// Files of a dial of acme/echo from it.
func home(t testing.TB, kernel pair, pin *pair) Files {
	t.Helper()
	dir := t.TempDir()
	f := Files{Plugin: "acme/echo", Key: filepath.Join(dir, "remote/kernel/key.pem"), Cert: filepath.Join(dir, "remote/kernel/cert.pem"),
		Pin: filepath.Join(dir, "remote/pins/acme/echo/cert.pem")}
	rewrite(t, f, kernel, pin)
	return f
}

// rewrite writes the kernel's pair and the pin, unless it is nil, at the paths of f.
func rewrite(t testing.TB, f Files, kernel pair, pin *pair) {
	t.Helper()
	files := map[string][]byte{f.Key: kernel.keyPEM(t), f.Cert: kernel.certPEM()}
	if pin != nil {
		files[f.Pin] = pin.certPEM()
	}
	for path, b := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// instanceTLS is the TLS of an instance that presents own and accepts a dialler only when
// the certificate that it presents is trusted, with no chain built, as sdk/remotehost does
// (decision 21).
func instanceTLS(own, trusted pair) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{own.tls()}, ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if !bytes.Equal(raw[0], trusted.cert.Raw) {
				return errors.New("not the kernel's certificate")
			}
			return nil
		}}
}

// counting is a listener that counts the connections that it accepts, and wraps each
// with own unless it is nil.
type counting struct {
	net.Listener
	n   atomic.Int32
	own func(net.Conn) net.Conn
}

func (l *counting) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.n.Add(1)
		if l.own != nil {
			c = l.own(c)
		}
	}
	return c, err
}

// serveTCP serves p over TLS with cfg, or in plaintext when cfg is nil, on a TCP address
// of the loopback, and returns that address and its listener.
func serveTCP(t testing.TB, p *plugin, cfg *tls.Config) (string, *counting) {
	t.Helper()
	return serveAt(t, "127.0.0.1:0", p, cfg)
}

// serveAt is serveTCP on the address at.
func serveAt(t testing.TB, at string, p *plugin, cfg *tls.Config) (string, *counting) {
	t.Helper()
	lis, err := net.Listen("tcp", at)
	if err != nil {
		t.Fatal(err)
	}
	l := &counting{Listener: lis, own: p.own}
	var opts []grpc.ServerOption
	if cfg != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(cfg)))
	}
	srv := grpc.NewServer(opts...)
	handshake.RegisterHandshakeServer(srv, p)
	remotev0.RegisterRemoteServer(srv, p)
	go srv.Serve(l)
	t.Cleanup(srv.Stop)
	return lis.Addr().String(), l
}

// counted is a plugin of the tests that counts the Hello calls it answers.
func counted() (*plugin, *atomic.Int32) {
	n := new(atomic.Int32)
	return &plugin{hello: func(context.Context, *handshake.Hello) (*handshake.Hello, error) { n.Add(1); return answer(), nil }}, n
}

// logged has the default logger, which Dial writes to, write to a log that the test reads
// until the test ends, and then restores it and the output of the package log, which
// slog.SetDefault changes.
func logged(t testing.TB) *logs {
	l, w, flags, old := &logs{}, log.Writer(), log.Flags(), slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(old); log.SetOutput(w); log.SetFlags(flags) })
	return l
}

// identityRefused says whether err is the refusal of an identity of row 4 of ADR-061
// decision 52, whose reason is text: UNAUTHENTICATED with no reason of the closed list.
func identityRefused(err error, text string) bool {
	var e *remote.Error
	return errors.As(err, &e) && e.Code == codes.Unauthenticated && e.Reason == "" && e.Message == text
}

// The TLS dial of ADR-041 decision 28, Dial, with the Files of the owner answers of
// 2026-12-05 on group 2 (answer G2-Q4, under decision 35), against scripted instances on
// the loopback whose TLS the test sets. Dial accepts only a host and a port, and an
// endpoint of any other form, a Unix socket, a unix: target and a URL among them, and a
// dial without the plugin id or a path of the three files of decision 23, fail with the
// rule named and no byte sent (ADR-041 decision 37; ADR-044 decision 37 and Q19 (a)).
// A file of the kernel's pair that is missing fails before any dial, and a missing pin is
// revoked with no byte sent (decision 26). The pinned instance is accepted, Dial returns
// only once decision 21 has passed both ways, and the kernel side logs the plugin id and
// the fingerprint of the instance once for each connection, one that the channel dials
// again among them, with no key material. Each identity case of row 4 of ADR-061
// decision 52 is refused before Hello, with the reason that names it, the fingerprints
// that the kernel expected and saw and the kernel's own, and the fingerprint that the
// kernel saw in its log: another certificate, one signed by the kernel's key or by the
// instance's (decisions 21 and 37), one whose URI name is another plugin, a peer that
// refuses the kernel's certificate, a listener in plaintext, one of TLS 1.2 alone, and a
// certificate that the x509 parser of Go refuses, whose text the log holds. An endpoint where nothing listens is UNAVAILABLE, and a listener that
// never answers ends at the handshake bound, the smaller of Timings.Handshake and four
// fifths of what is left of the deadline of ctx (decision 16): neither is a refusal, but
// an instance that did not answer (row 3). The pin and the kernel's pair are read at each
// dial, so files replaced between two dials are used at the second (decisions 26 and 37).
func TestDial(t *testing.T) {
	ids := newIdentities(t)
	ctx := func(t testing.TB) context.Context { return timeout(t, 10*time.Second) }
	notPinned := func(expected, saw pair) string {
		return fmt.Sprintf("the peer at the endpoint of acme/echo is not the pinned instance: expected %s, saw %s", expected.fingerprint(), saw.fingerprint())
	}
	// refusedAt runs a dial of acme/echo, whose pin is pin, against an instance at addr
	// whose Hello calls hellos counts, and wants the refusal text before Hello, a line of
	// the log of the kernel side that warns of the refusal with the plugin id and the
	// endpoint, and, unless it is empty, seen in that log (decision 21).
	refusedAt := func(t testing.TB, addr string, hellos *atomic.Int32, pin pair, text, seen string) {
		l := logged(t)
		c, err := Dial(ctx(t), addr, home(t, ids.kernel, &pin), Timings{})
		if c != nil {
			c.Close()
		}
		if !identityRefused(err, text) || hellos.Load() != 0 {
			t.Errorf("Dial: %#v after %d Hello calls, want UNAUTHENTICATED with %q and none", err, hellos.Load(), text)
		}
		if !slices.ContainsFunc(strings.Split(l.String(), "\n"), func(s string) bool {
			return strings.Contains(s, "level=WARN") && strings.Contains(s, "plugin=acme/echo") && strings.Contains(s, "endpoint="+addr)
		}) {
			t.Errorf("the log of the kernel side holds no line that warns of the refusal with the plugin id and the endpoint %s:\n%s", addr, l)
		}
		if seen != "" && !strings.Contains(l.String(), seen) {
			t.Errorf("the log of the kernel side does not name the certificate that it saw, %s:\n%s", seen, l)
		}
	}
	// refused is refusedAt against an instance that serves with cfg.
	refused := func(t testing.TB, pin pair, cfg *tls.Config, text, seen string) {
		p, hellos := counted()
		addr, _ := serveTCP(t, p, cfg)
		refusedAt(t, addr, hellos, pin, text, seen)
	}
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		{"an endpoint that is not a host and a port", func(t testing.TB) {
			dir, err := os.MkdirTemp("", "kd")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			sock := filepath.Join(dir, "s.sock")
			ul, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			unix := &counting{Listener: ul}
			t.Cleanup(func() { ul.Close() })
			go func() {
				for c, err := unix.Accept(); err == nil; c, err = unix.Accept() {
					c.Close()
				}
			}()
			p, hellos := counted()
			addr, tcp := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
			_, port, _ := net.SplitHostPort(addr)
			files := home(t, ids.kernel, &ids.instance)
			for _, e := range []string{sock, "unix:" + sock, "unix://" + sock, "http://" + addr, "https://" + addr + "/", "dns:///" + addr, addr + "/x", "127.0.0.1", "127.0.0.1:", ":" + port, ""} {
				if _, err := Dial(ctx(t), e, files, Timings{}); err == nil || !strings.Contains(err.Error(), "is not a host and a port") {
					t.Errorf("Dial of %q: %v, want an error that names the rule", e, err)
				}
			}
			if n, m, h := unix.n.Load(), tcp.n.Load(), hellos.Load(); n+m+h != 0 {
				t.Errorf("the dials made %d connections to the socket, %d to the address and %d Hello calls, want none", n, m, h)
			}
		}},
		// A host that is neither an IP address nor a host name is no host: gRPC would read
		// the endpoint as a URL, cutting it at ? or # and decoding %XX, and dial another
		// address than the one checked.
		{"a host that a URL would read otherwise", func(t testing.TB) {
			p, hellos := counted()
			addr, tcp := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
			_, port, _ := net.SplitHostPort(addr)
			files := home(t, ids.kernel, &ids.instance)
			for _, e := range []string{"a?b:7443", "a#b:7443", "127.0.0.1?:" + port, "127.0.0.1#:" + port, "127%2e0%2e0%2e1:" + port, "a b:7443"} {
				if _, err := Dial(ctx(t), e, files, Timings{}); err == nil || !strings.Contains(err.Error(), "is not a host and a port") {
					t.Errorf("Dial of %q: %v, want an error that names the rule", e, err)
				}
			}
			if m, h := tcp.n.Load(), hellos.Load(); m+h != 0 {
				t.Errorf("the dials made %d connections and %d Hello calls, want none", m, h)
			}
		}},
		// An IPv6 address with a zone is a host, and the address dialled is the one checked.
		{"an IPv6 address with a zone", func(t testing.TB) {
			ifs, err := net.Interfaces()
			i := slices.IndexFunc(ifs, func(i net.Interface) bool { return i.Flags&net.FlagLoopback != 0 })
			if err != nil || i < 0 {
				t.Skip("no loopback interface:", err)
			}
			if lis, err := net.Listen("tcp", "[::1]:0"); err != nil {
				t.Skip("no IPv6 loopback:", err)
			} else {
				lis.Close()
			}
			addr, tcp := serveAt(t, "[::1]:0", &plugin{}, instanceTLS(ids.instance, ids.kernel))
			_, port, _ := net.SplitHostPort(addr)
			c, err := Dial(ctx(t), "[::1%"+ifs[i].Name+"]:"+port, home(t, ids.kernel, &ids.instance), Timings{})
			if err != nil || tcp.n.Load() != 1 {
				t.Fatalf("Dial of [::1%%%s]:%s: %v after %d connections, want the pinned instance on one", ifs[i].Name, port, err, tcp.n.Load())
			}
			c.Close()
		}},
		{"a dial with no plugin id or no path of a file", func(t testing.TB) {
			addr, tcp := serveTCP(t, &plugin{}, instanceTLS(ids.instance, ids.kernel))
			full := home(t, ids.kernel, &ids.instance)
			for _, f := range []func(*Files){func(f *Files) { f.Plugin = "" }, func(f *Files) { f.Key = "" }, func(f *Files) { f.Cert = "" }, func(f *Files) { f.Pin = "" }} {
				files := full
				f(&files)
				if _, err := Dial(ctx(t), addr, files, Timings{}); err == nil || !strings.Contains(err.Error(), "needs the plugin id and the paths of the three files") {
					t.Errorf("Dial with %+v: %v, want an error that names the rule", files, err)
				}
			}
			if n := tcp.n.Load(); n != 0 {
				t.Errorf("the dials made %d connections, want none", n)
			}
		}},
		{"a file of the kernel's pair that is missing", func(t testing.TB) {
			addr, tcp := serveTCP(t, &plugin{}, instanceTLS(ids.instance, ids.kernel))
			for _, gone := range []func(Files) string{func(f Files) string { return f.Key }, func(f Files) string { return f.Cert }} {
				files := home(t, ids.kernel, &ids.instance)
				path := gone(files)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if _, err := Dial(ctx(t), addr, files, Timings{}); err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("Dial with no %s: %v, want an error that names it", path, err)
				}
			}
			if n := tcp.n.Load(); n != 0 {
				t.Errorf("the dials made %d connections, want none", n)
			}
		}},
		{"no pin", func(t testing.TB) {
			addr, tcp := serveTCP(t, &plugin{}, instanceTLS(ids.instance, ids.kernel))
			if _, err := Dial(ctx(t), addr, home(t, ids.kernel, nil), Timings{}); !isStatus(err, codes.Unauthenticated, remote.ReasonRevoked) || tcp.n.Load() != 0 {
				t.Errorf("Dial with no pin: %#v after %d connections, want revoked and none", err, tcp.n.Load())
			}
		}},
		{"the pinned instance", func(t testing.TB) {
			p, hellos := counted()
			addr, tcp := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
			l := logged(t)
			c, err := Dial(ctx(t), addr, home(t, ids.kernel, &ids.instance), Timings{})
			if err != nil {
				t.Fatalf("Dial of the pinned instance: %v", err)
			}
			t.Cleanup(func() { c.Close() })
			if n := strings.Count(l.String(), ids.instance.fingerprint()); n != 1 || !strings.Contains(l.String(), "acme/echo") || hellos.Load() != 0 {
				t.Errorf("%d lines name the fingerprint of the instance, and %d Hello calls before the handshake, want one line that names acme/echo and none:\n%s", n, hellos.Load(), l)
			}
			if s := l.String(); strings.Contains(s, "PRIVATE") || strings.Contains(s, string(ids.kernel.keyPEM(t)[40:80])) {
				t.Errorf("the log holds key material:\n%s", s)
			}
			if err := c.Handshake(ctx(t), row(nil)); err != nil || hellos.Load() != 1 || tcp.n.Load() != 1 {
				t.Errorf("the handshake on the connection of Dial: %v, after %d Hello calls on %d connections, want one on one", err, hellos.Load(), tcp.n.Load())
			}
			if strings.Count(l.String(), ids.instance.fingerprint()) != 1 {
				t.Errorf("the identity is logged again after the handshake:\n%s", l)
			}
		}},
		// The channel of a connection of Dial dials again on its own, with the TLS of Dial, so
		// the identity is logged for each connection that passes decision 21 both ways, the
		// one that carries the Hello and the session too, and not for the first alone.
		{"the pinned instance on a connection dialled again", func(t testing.TB) {
			p, hellos := counted()
			accepted := make(chan net.Conn, 4)
			p.own = func(c net.Conn) net.Conn { accepted <- c; return c }
			addr, tcp := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
			l := logged(t)
			c, err := Dial(ctx(t), addr, home(t, ids.kernel, &ids.instance), Timings{})
			if err != nil {
				t.Fatalf("Dial of the pinned instance: %v", err)
			}
			t.Cleanup(func() { c.Close() })
			// Dial returns at the first read of the connection, where the channel may still be
			// CONNECTING: the channel is READY on that connection before the instance closes
			// it, and leaves READY once it is closed, so the Hello goes out on the second.
			for st := c.cc.GetState(); st != connectivity.Ready; st = c.cc.GetState() {
				if !c.cc.WaitForStateChange(ctx(t), st) {
					t.Fatalf("the channel of Dial is %s, want READY on the connection that Dial returned on", st)
				}
			}
			next(t, accepted).Close() // the instance closes the connection that Dial returned on
			if !c.cc.WaitForStateChange(ctx(t), connectivity.Ready) {
				t.Fatal("the channel of Dial is READY after the instance closed its connection")
			}
			if err := c.Handshake(ctx(t), row(nil)); err != nil || hellos.Load() != 1 || tcp.n.Load() != 2 {
				t.Fatalf("the handshake after the first connection closed: %v, after %d Hello calls on %d connections, want one on the second", err, hellos.Load(), tcp.n.Load())
			}
			if n := strings.Count(l.String(), ids.instance.fingerprint()); n != 2 {
				t.Errorf("%d lines name the fingerprint of the instance after two connections, want one for each:\n%s", n, l)
			}
		}},
		{"another certificate", func(t testing.TB) {
			other := newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, nil)
			refused(t, ids.instance, instanceTLS(other, ids.kernel), notPinned(ids.instance, other), other.fingerprint())
		}},
		{"a certificate signed by the kernel's key", func(t testing.TB) {
			byKernel := newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, &ids.kernel)
			refused(t, ids.instance, instanceTLS(byKernel, ids.kernel), notPinned(ids.instance, byKernel), byKernel.fingerprint())
		}},
		{"a certificate signed by the instance's key", func(t testing.TB) {
			byInstance := newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, &ids.instance)
			refused(t, ids.instance, instanceTLS(byInstance, ids.kernel), notPinned(ids.instance, byInstance), byInstance.fingerprint())
		}},
		{"a URI name of another plugin", func(t testing.TB) {
			// The certificate equals the pin, and names another plugin than the row's.
			another := newPair(t, "acme/other", "aiops://plugin/acme/other", x509.ExtKeyUsageServerAuth, nil)
			refused(t, another, instanceTLS(another, ids.kernel), notPinned(another, another), another.fingerprint())
		}},
		{"a peer that refuses the kernel's certificate", func(t testing.TB) {
			stale := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil)
			refused(t, ids.instance, instanceTLS(ids.instance, stale),
				"the peer at the endpoint of acme/echo refused the kernel's certificate "+ids.kernel.fingerprint(), "")
		}},
		{"a listener in plaintext", func(t testing.TB) {
			refused(t, ids.instance, nil, "the peer at the endpoint of acme/echo did not complete the TLS handshake", "")
		}},
		// A certificate of the peer that the x509 parser of Go refuses, as one whose URI name
		// does not parse, fails the TLS handshake before the comparison of decision 21: it is
		// one that did not complete the TLS handshake, and the kernel side logs the text of
		// the parser, the one record of why (decision 54).
		{"a certificate that the x509 parser refuses", func(t testing.TB) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			tmpl := &x509.Certificate{SerialNumber: mathbig.NewInt(1), URIs: []*url.URL{{Scheme: "aiops", Host: "bad host"}},
				NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
			der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := x509.ParseCertificate(der); err == nil {
				t.Fatal("the parser reads the certificate of the case")
			}
			cfg := instanceTLS(ids.instance, ids.kernel)
			cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
			refused(t, ids.instance, cfg, "the peer at the endpoint of acme/echo did not complete the TLS handshake", "x509: cannot parse URI")
		}},
		{"a peer of TLS 1.2 alone", func(t testing.TB) {
			cfg := instanceTLS(ids.instance, ids.kernel)
			cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS12, tls.VersionTLS12
			refused(t, ids.instance, cfg, "the peer at the endpoint of acme/echo did not complete the TLS handshake", "")
		}},
		// An instance that asks for no certificate never sees the kernel's, so decision 21
		// does not pass both ways, whatever it sends then.
		{"a peer that asks for no certificate", func(t testing.TB) {
			cfg := instanceTLS(ids.instance, ids.kernel)
			cfg.ClientAuth, cfg.VerifyPeerCertificate = tls.NoClientCert, nil
			refused(t, ids.instance, cfg, "the peer at the endpoint of acme/echo did not complete the TLS handshake", "")
		}},
		// An instance that completes the TLS handshake and closes the connection with no
		// alert before its first bytes has not shown that it accepted the kernel's
		// certificate, so it did not complete the TLS handshake.
		{"a peer that closes before its first bytes", func(t testing.TB) {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { lis.Close() })
			cfg := instanceTLS(ids.instance, ids.kernel)
			cfg.NextProtos = []string{"h2"} // the protocol that gRPC asks for
			go func() {
				for raw, err := lis.Accept(); err == nil; raw, err = lis.Accept() {
					tls.Server(raw, cfg).Handshake()
					raw.Close()
				}
			}()
			refusedAt(t, lis.Addr().String(), new(atomic.Int32), ids.instance, "the peer at the endpoint of acme/echo did not complete the TLS handshake", "")
		}},
		{"an endpoint where nothing listens", func(t testing.TB) {
			// A socket bound to the port that does not listen holds it, so that no other
			// process takes it before the dial.
			fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { syscall.Close(fd) })
			if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
				t.Fatal(err)
			}
			sa, err := syscall.Getsockname(fd)
			if err != nil {
				t.Fatal(err)
			}
			addr := fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port)
			if _, err := Dial(ctx(t), addr, home(t, ids.kernel, &ids.instance), Timings{}); !isStatus(err, codes.Unavailable, "") {
				t.Errorf("Dial where nothing listens: %#v, want UNAVAILABLE, an instance that did not answer", err)
			}
		}},
		{"a listener that never answers", func(t testing.TB) {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			held := &counting{Listener: lis}
			t.Cleanup(func() { lis.Close() })
			go func() {
				var conns []net.Conn
				for c, err := held.Accept(); err == nil; c, err = held.Accept() {
					conns = append(conns, c)
				}
				for _, c := range conns {
					c.Close()
				}
			}()
			files := home(t, ids.kernel, &ids.instance)
			// A dial that keeps another bound, the 2 s of a release among them, passes
			// the most of its row, or ends with the end of ctx, which is no handshake bound.
			// One that cuts it short, as a part of Timings.Handshake would, ends before the
			// bound of decision 16 reckoned from before the call, which the dial, whose own
			// start is later, cannot end before: the smaller of Timings.Handshake and four
			// fifths of what is left of the deadline of ctx (decision 16).
			for _, b := range []struct {
				what      string
				tm        Timings
				ctx, most time.Duration
			}{
				{"Timings.Handshake", Timings{Handshake: 300 * time.Millisecond}, 10 * time.Second, time.Second},
				{"four fifths of the deadline of ctx", Timings{Handshake: 30 * time.Second}, 2 * time.Second, 2 * time.Second},
			} {
				ctx := timeout(t, b.ctx)
				dl, _ := ctx.Deadline()
				start := time.Now()
				least := start.Add(min(b.tm.Handshake, dl.Sub(start)*4/5))
				_, err := Dial(ctx, lis.Addr().String(), files, b.tm)
				if end := time.Now(); !errors.Is(err, errBound) || end.Sub(start) >= b.most || end.Before(least) {
					t.Errorf("a dial bounded by %s: %v after %v, want the handshake bound, %v after the call at the least", b.what, err, end.Sub(start), least.Sub(start))
				}
			}
			if n := held.n.Load(); n != 2 {
				t.Errorf("%d connections, want 2", n)
			}
		}},
		{"the files of a later dial", func(t testing.TB) {
			next := newIdentities(t)
			first, _ := serveTCP(t, &plugin{}, instanceTLS(ids.instance, ids.kernel))
			second, _ := serveTCP(t, &plugin{}, instanceTLS(next.instance, next.kernel))
			files := home(t, ids.kernel, &ids.instance)
			c, err := Dial(ctx(t), first, files, Timings{})
			if err != nil {
				t.Fatalf("the first dial: %v", err)
			}
			c.Close()
			rewrite(t, files, next.kernel, &next.instance)
			if c, err = Dial(ctx(t), second, files, Timings{}); err != nil {
				t.Fatalf("a dial after the pin and the kernel's pair are replaced: %v", err)
			}
			c.Close()
			if _, err := Dial(ctx(t), first, files, Timings{}); !identityRefused(err, notPinned(next.instance, ids.instance)) {
				t.Errorf("a dial of the instance of the old pin: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

// remotehostTLS starts a plugin process of sdk/remotehost that serves p in the TLS form
// of decision 23, on a TCP address of the loopback, with the instance's directory dir, and
// returns that address. Serve reports no address, so the test takes a free port, and
// another when a process took that one before Serve listened on it.
func remotehostTLS(t testing.TB, p *crossPlugin, dir string) string {
	t.Helper()
	t.Setenv("AIOPS_REMOTE_CREDENTIALS", dir)
	cert, err := os.ReadFile(filepath.Join(dir, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(cert)
	for range 5 {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := lis.Addr().String()
		lis.Close()
		t.Setenv("AIOPS_REMOTE_LISTEN", addr)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- remotehost.Serve(ctx, p.plugin(), "1.2.3", crossManifest, remoteechoers.Adapter, remotestampers.Adapter)
		}()
		if err = listening(addr, b.Bytes, done); err == nil {
			t.Cleanup(func() { cancel(); <-done })
			return addr
		}
		cancel()
		if !strings.Contains(err.Error(), "address already in use") {
			t.Fatalf("the plugin process: %v", err)
		}
	}
	t.Fatal("the plugin process found no free port")
	return ""
}

// listening waits until a TLS dial at addr meets cert, the DER certificate with which
// Serve listens, and returns nil then, or the error of Serve once done holds it, or an
// error after 10 s. No other process holds that certificate, so a listener of another
// process that took the port before Serve did is not read as Serve, whose bind then
// fails.
func listening(addr string, cert []byte, done <-chan error) error {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		select {
		case err := <-done:
			return fmt.Errorf("Serve returned: %v", err)
		default:
		}
		met := false
		cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			met = len(raw) > 0 && bytes.Equal(raw[0], cert)
			return nil
		}}
		if conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", addr, cfg); err == nil {
			conn.Close()
		}
		if met {
			return nil
		}
	}
	return errors.New("it does not listen")
}

// directory writes the instance's directory of decision 23: the instance's key and
// certificate, and kernel as the kernel's certificate.
func directory(t testing.TB, instance, kernel pair) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range map[string][]byte{"key.pem": instance.keyPEM(t), "cert.pem": instance.certPEM(), "kernel.pem": kernel.certPEM()} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The TLS dial against a plugin process of sdk/remotehost in its TLS form (ADR-041
// decisions 21, 23 and 37): the pinned instance completes the handshake and serves a call
// through the adapter of echoers, and an instance whose directory holds another kernel's
// certificate refuses the kernel, which Dial reports as row 4 of ADR-061 decision 52 with
// the fingerprint of the kernel's certificate.
func TestDialRemotehost(t *testing.T) {
	ids := newIdentities(t)
	t.Run("the pinned instance", func(t *testing.T) {
		addr := remotehostTLS(t, &crossPlugin{}, directory(t, ids.instance, ids.kernel))
		c, err := Dial(timeout(t, 10*time.Second), addr, home(t, ids.kernel, &ids.instance), Timings{})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		t.Cleanup(func() { c.Close() })
		regs := make(chan registration, 8)
		ctx := timeout(t, 10*time.Second)
		if err := c.Handshake(ctx, accepting(regs)); err != nil {
			t.Fatalf("the handshake: %v", err)
		}
		if err := c.Activate(ctx, "g1", []byte(`{"echoers":["a"],"stampers":[]}`)); err != nil {
			t.Fatalf("the activation: %v", err)
		}
		if out, err := remoteechoers.NewEchoer(c, next(t, regs).effect).Echo(ctx, "x"); err != nil || out != "a: x" {
			t.Errorf("Echo through the adapter: %q, %v", out, err)
		}
	})
	t.Run("an instance that refuses the kernel's certificate", func(t *testing.T) {
		stale := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil)
		addr := remotehostTLS(t, &crossPlugin{}, directory(t, ids.instance, stale))
		_, err := Dial(timeout(t, 10*time.Second), addr, home(t, ids.kernel, &ids.instance), Timings{})
		if want := "the peer at the endpoint of acme/echo refused the kernel's certificate " + ids.kernel.fingerprint(); !identityRefused(err, want) {
			t.Errorf("Dial: %#v, want UNAUTHENTICATED with %q", err, want)
		}
	})
}

// A connection of Dial reads the pin again on a cadence of its own, every Timings.Ping,
// whatever its liveness check waits for: one that is absent, or is not the certificate
// that the session was opened with, ends the session with Bye with UNAUTHENTICATED and
// revoked within one Timings.Ping, whatever the generation did, also while the Pong of a
// slow instance that keeps to the protocol is late, and the session's error is revoked,
// not ErrLost, a refusal that fails the proxy (ADR-041 decisions 16, 18, 26 and 37, the
// case on the pin deleted and the pin replaced while a session is open). Until the pin
// changes the session stays. A connection of Over has no pin, and its liveness check is
// that of decision 16 alone, which the case "the liveness check" of TestSession holds.
func TestRevokedAtTheLivenessCheck(t *testing.T) {
	ids := newIdentities(t)
	other := newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, nil)
	remove := func(t testing.TB, f Files) {
		if err := os.Remove(f.Pin); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		late   time.Duration // how long the instance takes over each Pong
		tm     Timings
		pings  int // the Ping after which the pin changes
		change func(t testing.TB, f Files)
	}{
		{"the pin deleted", 0, Timings{Ping: 500 * time.Millisecond}, 2, remove},
		{"the pin deleted after the first Ping", 0, Timings{Ping: 500 * time.Millisecond}, 1, remove},
		{"the pin replaced", 0, Timings{Ping: 500 * time.Millisecond}, 2, func(t testing.TB, f Files) { rewrite(t, f, ids.kernel, &other) }},
		{"the pin deleted while a Pong is late", 900 * time.Millisecond, Timings{Ping: 400 * time.Millisecond, Pong: time.Second}, 2, remove},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames, pinged := make(chan *remotev0.KernelFrame, 64), make(chan struct{}, 1)
			p := &plugin{session: script(identify(), func(s session, _ *remotev0.Open) error {
				// The instance goes on reading while it takes its time over a Pong, which
				// it sends while its session runs.
				var mu sync.Mutex
				over := false
				defer func() { mu.Lock(); over = true; mu.Unlock(); close(frames) }()
				if _, err := activate(s, ok0); err != nil {
					return err
				}
				for {
					f, err := s.Recv()
					if err != nil {
						return nil
					}
					if f.GetPing() != nil {
						select {
						case pinged <- struct{}{}:
						default:
						}
						time.AfterFunc(tc.late, func() {
							mu.Lock()
							defer mu.Unlock()
							if !over {
								s.Send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
							}
						})
						continue
					}
					frames <- f
				}
			})}
			addr, _ := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
			files := home(t, ids.kernel, &ids.instance)
			ctx := timeout(t, 10*time.Second)
			c, err := Dial(ctx, addr, files, tc.tm)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			if err := c.Handshake(ctx, row(nil)); err != nil {
				t.Fatal(err)
			}
			if err := c.Activate(ctx, "g1", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			// The pin changes as the first Ping arrives, or the second, just after a read of
			// the pin, and the instance then takes its time over the Pong. Each Ping and a
			// read come together, Timings.Ping apart from the handshake on, so a pin read only
			// every second interval, from the first tick or from the second, was read just
			// before one of those Pings and is read next about two intervals on, which the
			// bound below tells apart from one.
			for range tc.pings {
				next(t, pinged)
			}
			if ended(c, 0) {
				t.Fatalf("the session ended at a liveness check with its pin in place: %v", c.Err())
			}
			start := time.Now()
			tc.change(t, files)
			if !ended(c, 2*time.Second) || !isStatus(c.Err(), codes.Unauthenticated, remote.ReasonRevoked) || errors.Is(c.Err(), ErrLost) {
				t.Fatalf("after %s the session %v, want it ended with revoked", tc.name, c.Err())
			}
			if took, most := time.Since(start), tc.tm.Ping+150*time.Millisecond; took > most {
				t.Errorf("the session ended %v after %s, want within one Timings.Ping of %v and a slack, by %v", took, tc.name, tc.tm.Ping, most)
			}
			var bye *remotev0.Bye
			for _, f := range all(frames) {
				if b := f.GetBye(); b != nil {
					bye = b
				}
			}
			if bye.GetStatus().GetCode() != uint32(codes.Unauthenticated) || bye.GetStatus().GetReason() != remote.ReasonRevoked {
				t.Errorf("the Bye that the plugin read: %v, want UNAUTHENTICATED with revoked", bye)
			}
		})
	}
}

// A pin that is deleted after the read of Dial, while the handshake runs, ends the
// session within one Timings.Ping of the deletion: the pin is read again as the handshake
// ends, after the gate's verdict, so the handshake is refused with UNAUTHENTICATED and
// revoked, as at a liveness check. The session stream has opened on that dial by then,
// and the Bye with revoked ends it before any Activate, so no config of the row reaches
// the instance (ADR-041 decision 26; ADR-063 decision 23). The end of the handshake comes
// within that interval while the handshake bound is under it, 2 s under the 10 s of a
// release; the case keeps that order.
func TestRevokedWhileTheHandshakeRuns(t *testing.T) {
	ids := newIdentities(t)
	frames := make(chan *remotev0.KernelFrame, 64)
	p := &plugin{
		hello: func(ctx context.Context, _ *handshake.Hello) (*handshake.Hello, error) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
			}
			return answer(), nil
		},
		session: script(identify(), func(s session, _ *remotev0.Open) error { return drain(s, frames) })}
	addr, _ := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
	files := home(t, ids.kernel, &ids.instance)
	ctx := timeout(t, 10*time.Second)
	tm := Timings{Ping: 2 * time.Second}
	c, err := Dial(ctx, addr, files, tm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	start := time.Now()
	if err := os.Remove(files.Pin); err != nil {
		t.Fatal(err)
	}
	if err = c.Handshake(ctx, row(nil)); err == nil {
		err = c.Activate(ctx, "g1", []byte(`{}`))
	}
	if err == nil && ended(c, 5*time.Second) {
		err = c.Err()
	}
	if took := time.Since(start); !isStatus(err, codes.Unauthenticated, remote.ReasonRevoked) || took > tm.Ping {
		t.Errorf("the pin deleted as the handshake starts: %v after %v, want revoked within one Timings.Ping of %v", err, took, tm.Ping)
	}
	var byes []*remotev0.Bye
	for _, f := range all(frames) {
		if a := f.GetActivate(); a != nil {
			t.Errorf("the instance read an Activate after its pin was deleted, with the config %q", a.GetConfig())
		}
		if b := f.GetBye(); b != nil {
			byes = append(byes, b)
		}
	}
	if len(byes) != 1 || byes[0].GetStatus().GetCode() != uint32(codes.Unauthenticated) || byes[0].GetStatus().GetReason() != remote.ReasonRevoked {
		t.Errorf("the Bye frames that the instance read: %v, want one with UNAUTHENTICATED and revoked", byes)
	}
}

// slowly is the plugin's end of a connection that reads at about 2.5 MiB/s, 32 KiB at a
// time, as a plugin that reads its Results slowly and each within Timings.Pong.
type slowly struct{ net.Conn }

func (c slowly) Read(b []byte) (int, error) {
	time.Sleep(12500 * time.Microsecond)
	return c.Conn.Read(b[:min(len(b), 32<<10)])
}

// The pin is read on a cadence that no wait for the lock of the stream's sends delays. A
// Ping that waits behind the Results of callbacks, which a plugin that reads slowly takes
// within Timings.Pong each, does not hold the read of the pin, so a session whose pin is
// deleted reads revoked within one Timings.Ping, and its connection closes once its Bye
// is cut at Timings.Pong (ADR-041 decision 26).
func TestRevokedWhileThePingWaits(t *testing.T) {
	ids := newIdentities(t)
	sent := make(chan struct{})
	p := &plugin{own: func(c net.Conn) net.Conn { return slowly{c} }, session: script(identify(), func(s session, o *remotev0.Open) error {
		if _, err := activate(s, ok0); err != nil {
			return err
		}
		for n := range uint64(8) {
			if err := s.Send(callback(o.Activation, n)); err != nil {
				return err
			}
		}
		close(sent)
		for { // the plugin reads on, and answers each Ping
			f, err := s.Recv()
			if err != nil {
				return nil
			}
			if f.GetPing() != nil {
				s.Send(&remotev0.PluginFrame{Re: f.Id, Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
			}
		}
	})}
	addr, _ := serveTCP(t, p, instanceTLS(ids.instance, ids.kernel))
	files := home(t, ids.kernel, &ids.instance)
	ctx := timeout(t, 30*time.Second)
	tm := Timings{Ping: 500 * time.Millisecond, Pong: 3 * time.Second}
	c, err := Dial(ctx, addr, files, tm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	r := row(nil)
	r.Callback = func(context.Context, *remotev0.Callback) ([]byte, error) { return make([]byte, 3<<20), nil }
	if err := c.Handshake(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := c.Activate(ctx, "g1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	next(t, sent)
	time.Sleep(700 * time.Millisecond) // the Ping waits behind the Results
	start := time.Now()
	if err := os.Remove(files.Pin); err != nil {
		t.Fatal(err)
	}
	for !isStatus(c.Err(), codes.Unauthenticated, remote.ReasonRevoked) && time.Since(start) < 15*time.Second {
		time.Sleep(5 * time.Millisecond)
	}
	if took, most := time.Since(start), tm.Ping+300*time.Millisecond; !isStatus(c.Err(), codes.Unauthenticated, remote.ReasonRevoked) || took > most {
		t.Fatalf("the session read %v %v after its pin was deleted, want revoked within one Timings.Ping of %v and a slack, by %v", c.Err(), took, tm.Ping, most)
	}
	if !ended(c, tm.Pong+time.Second) {
		t.Errorf("the connection was open %v after the session read revoked, want closed once its Bye is cut at Timings.Pong of %v", tm.Pong+time.Second, tm.Pong)
	}
}
