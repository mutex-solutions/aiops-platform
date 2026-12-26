// SPDX-License-Identifier: Apache-2.0

package remotehost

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
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
)

// logs is the log of a host under test, safe for the goroutines of its server.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// logger returns a logger that writes to l.
func (l *logs) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// pair is a key pair and its certificate, in the form of ADR-041 decision 20.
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
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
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

func (p pair) tls() tls.Certificate {
	return tls.Certificate{Certificate: [][]byte{p.cert.Raw}, PrivateKey: p.key, Leaf: p.cert}
}

// fingerprint is how a log names a certificate: the SHA-256 of its DER encoding.
func (p pair) fingerprint() string {
	sum := sha256.Sum256(p.cert.Raw)
	return hex.EncodeToString(sum[:])
}

// identities are the pairs of a throwaway home: the kernel's and the instance's.
type identities struct{ kernel, instance pair }

func newIdentities(t testing.TB) identities {
	return identities{
		kernel:   newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil),
		instance: newPair(t, "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, nil),
	}
}

// directory writes the instance's directory of ADR-041 decision 23: its key, its
// certificate and the kernel's certificate, each left out when skip names it.
func (ids identities) directory(t testing.TB, skip string) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range map[string][]byte{"key.pem": ids.instance.keyPEM(t), "cert.pem": ids.instance.certPEM(), "kernel.pem": ids.kernel.certPEM()} {
		if name == skip {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// socketDir is a directory of mode 0700 for a Unix socket, short enough for its path.
func socketDir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// env is the environment of a plugin process: the two variables of ADR-041 decision 23.
func env(listen, credentials string) func(string) string {
	return func(name string) string {
		return map[string]string{"AIOPS_REMOTE_LISTEN": listen, "AIOPS_REMOTE_CREDENTIALS": credentials}[name]
	}
}

// started is a host that serves on a listener of the form that its environment gives,
// until stop ends the context of its run, which then sends its error on done.
type started struct {
	h    *host
	log  *logs
	addr net.Addr
	stop context.CancelFunc
	done chan error
}

// start opens the listener of h with getenv and runs h on it until the test ends. A host
// given no manifest runs with the manifest of the tests. A host logs to the log of the test
// alone, so that a scripted kernel gets no Logs, unless its logs name a handler.
func start(t testing.TB, h *host, getenv func(string) string) *started {
	t.Helper()
	s := &started{h: h, log: &logs{}, done: make(chan error, 1)}
	h.log = s.log.logger()
	if h.logs.out != nil {
		h.log = slog.New(h.logs.to(h.log.Handler())) // as Serve has it
	}
	if h.manifest == nil {
		h.manifest = manifest
	}
	lis, creds, err := h.listen(getenv)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s.addr = lis.Addr()
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	go func() { s.done <- h.run(ctx, lis, creds) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(30 * time.Second):
			t.Error("the host did not stop")
		}
	})
	return s
}

// dial connects to the host as the kernel does, with creds, or in plaintext when creds
// is nil, and with opts.
func (s *started) dial(t testing.TB, creds credentials.TransportCredentials, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	if creds == nil {
		creds = insecure.NewCredentials()
	}
	network, addr := s.addr.Network(), s.addr.String()
	cc, err := grpc.NewClient("passthrough:///host", append([]grpc.DialOption{grpc.WithTransportCredentials(creds),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20), grpc.MaxCallSendMsgSize(64<<20))}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return cc
}

// kernelTLS is the TLS of the kernel side with cert as its certificate, or none.
func kernelTLS(cert *pair) credentials.TransportCredentials {
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{cert.tls()}
	}
	return credentials.NewTLS(cfg)
}

// kernelHello is the Hello of a kernel that speaks majors.
func kernelHello(majors ...uint32) *handshake.Hello {
	return &handshake.Hello{Kind: handshake.Kind_KERNEL, Majors: majors,
		Diagnostics: map[string]string{"sdk": "github.com/mutex-solutions/aiops-platform/sdk/remote", "sdkVersion": "v0.0.0", "release": "v0.3.0"}}
}

// hello sends in on cc and returns the answer.
func hello(t testing.TB, cc *grpc.ClientConn, in *handshake.Hello, opts ...grpc.CallOption) (*handshake.Hello, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return handshake.NewHandshakeClient(cc).Hello(ctx, in, opts...)
}

// count is the number of lines of log that hold every one of words.
func count(log string, words ...string) int {
	n := 0
	for _, l := range strings.Split(log, "\n") {
		all := l != ""
		for _, w := range words {
			all = all && strings.Contains(l, w)
		}
		if all {
			n++
		}
	}
	return n
}
