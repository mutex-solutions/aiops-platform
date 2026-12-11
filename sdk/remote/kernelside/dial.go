// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Files are the plugin id of the row that dials and the paths of the three files of
// ADR-041 decision 23 that the TLS dial reads (the owner answers of 2026-12-05 on group
// 2, answer G2-Q4, under decision 35).
type Files struct {
	Plugin string // the plugin id, which the URI name of the instance's certificate names
	Key    string // the kernel's key, remote/kernel/key.pem
	Cert   string // the kernel's certificate, remote/kernel/cert.pem
	Pin    string // the pin of the plugin, remote/pins/<plugin id>/cert.pem
}

// Dial is the TLS dial of ADR-041 decision 28, the one dial function of the kernel side
// (decision 60). It connects to endpoint, a TCP host and port, over TLS 1.3 with the
// kernel's pair, and returns the same *Conn as Over once decision 21 has passed both ways:
// the instance presented the pin of files.Plugin, whose one URI name is
// aiops://plugin/<id>, it asked for the kernel's certificate in its handshake, and it
// accepted it, which TLS 1.3 shows the kernel only by the first bytes that the instance
// sends after the handshake. Handshake then runs on the Conn, within the same handshake
// bound of t, which runs from this call (decision 16). It reads the pin and the kernel's
// pair at each call and keeps neither across calls, so files replaced between two dials
// are used at the second, and the session of the Conn reads the pin again every liveness
// interval, Timings.Ping (decision 26). It logs to slog.Default the plugin id and the
// fingerprint of the instance's certificate, once for each connection, one that the
// channel dials again with the same TLS among them, and nothing of a key (decisions 21
// and 23).
//
// Its errors, with no byte sent where the dial fails before it connects:
//   - an endpoint of any other form than a host and a port, a Unix socket, a target of
//     gRPC with a scheme, a URL and a host that is neither an IP address nor a name among
//     them, and files without the plugin id or a path, fail with the rule named (decision
//     28; ADR-044 decision 37, with Q19 (a));
//   - a missing pin is UNAUTHENTICATED with the reason revoked (decision 26), and a file
//     of the kernel's pair that cannot be read, or a pin that holds no certificate, fails
//     with its path;
//   - an identity that decision 21 refuses is UNAUTHENTICATED with no reason and the text
//     of row 4 of ADR-061 decision 52 that names its case: "the peer at the endpoint of
//     <id> is not the pinned instance: expected <fingerprint>, saw <fingerprint>", which
//     the kernel side logs with the rule and the fingerprint that it saw, "... refused the
//     kernel's certificate <fingerprint>" or "... did not complete the TLS handshake", as a
//     listener in plaintext, one of TLS 1.2 alone and one that asks for no certificate
//     do not; each such refusal is a line of the log that names the plugin id and the
//     endpoint. A certificate of the peer that the x509 parser of Go refuses, as one with a
//     negative serial number, is one that did not complete the TLS handshake: crypto/tls
//     parses the chain before it calls the comparison, and gives no hook before that, so
//     no fingerprint is compared or logged, and the kernel side logs the plugin id, the
//     endpoint and the error of that handshake, which holds the text of the parser;
//   - an endpoint that cannot be reached is UNAVAILABLE, and a dial that passes the
//     handshake bound an error that matches context.DeadlineExceeded, an instance that did
//     not answer, which is no refusal (row 3 of that decision; decision 18); an end of ctx
//     before the bound is an error that matches the error of ctx.
func Dial(ctx context.Context, endpoint string, files Files, t Timings) (*Conn, error) {
	start, t := time.Now(), t.Resolve()
	if err := hostPort(endpoint); err != nil {
		return nil, err
	}
	if files.Plugin == "" || files.Key == "" || files.Cert == "" || files.Pin == "" {
		return nil, errors.New("kernelside: a TLS dial needs the plugin id and the paths of the three files")
	}
	pin, err := readPin(files)
	if err != nil {
		return nil, err
	}
	own, err := tls.LoadX509KeyPair(files.Cert, files.Key)
	if err != nil {
		return nil, fmt.Errorf("kernelside: the kernel's pair: %w", err)
	}
	d := &dialing{files: files, endpoint: endpoint, pin: pin, kernel: own.Certificate[0], outcome: make(chan error, 1)}
	// No chain is built: verify compares the certificate that the instance presents with
	// the pin (decision 20). The kernel's pair goes to an instance that asks for it, and
	// the ask is counted.
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyPeerCertificate: d.verify,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { d.asked.Add(1); return &own, nil }}
	cc, err := grpc.NewClient("passthrough:///instance", grpc.WithTransportCredentials(pinned{credentials.NewTLS(cfg), d}), grpc.WithContextDialer(d.dial))
	if err != nil {
		return nil, fmt.Errorf("kernelside: %w", err)
	}
	bctx, cancel := context.WithDeadline(ctx, bound(ctx, start, t.Handshake))
	defer cancel()
	cc.Connect()
	select {
	case err = <-d.outcome:
	case <-bctx.Done():
		err = errBound
		if ctx.Err() != nil {
			err = fmt.Errorf("kernelside: the dial: %w", ctx.Err())
		}
	}
	if err != nil {
		cc.Close()
		return nil, err
	}
	c := Over(cc, t)
	c.start, c.files, c.pin = start, files, pin.Raw
	return c, nil
}

// revoked reads the pin of a connection of Dial again, every liveness interval, and returns
// the status of the Bye that ends its session where the pin is absent, or is not the
// certificate that the session was opened with (decision 26). A connection of Over has no
// pin.
func (c *Conn) revoked() (remote.Status, bool) {
	if c.pin == nil {
		return remote.Status{}, false
	}
	pin, err := readPin(c.files)
	if err == nil && bytes.Equal(pin.Raw, c.pin) {
		return remote.Status{}, false
	}
	msg := "the pin of " + c.files.Plugin + " is not the certificate that the session was opened with"
	if remote.StatusOf(err).Reason == remote.ReasonRevoked {
		msg = "the pin of " + c.files.Plugin + " is absent"
	}
	return remote.Status{Code: codes.Unauthenticated, Reason: remote.ReasonRevoked, Message: msg}, true
}

// hostPort holds endpoint to the one form of the TLS dial, a host and a port (decision
// 28): the host is an IP address, with its zone where it has one, or a name of letters,
// digits, '-', '_' and '.'. Its dialler dials TCP alone, at endpoint as checked here.
func hostPort(endpoint string) error {
	host, port, err := net.SplitHostPort(endpoint)
	n, perr := strconv.ParseUint(port, 10, 16)
	_, notIP := netip.ParseAddr(host)
	name := host != "" && strings.Trim(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
	if err != nil || perr != nil || n == 0 || notIP != nil && !name {
		return fmt.Errorf("kernelside: the endpoint %q is not a host and a port, the one form of the TLS dial (ADR-041 decision 28)", endpoint)
	}
	return nil
}

// readPin reads the pin of files.Plugin, the certificate that the kernel accepts for its
// instance (decision 23). An absent pin is revoked (decision 26).
func readPin(files Files) (*x509.Certificate, error) {
	b, err := os.ReadFile(files.Pin)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, remote.Status{Code: codes.Unauthenticated, Reason: remote.ReasonRevoked, Message: "no pin of " + files.Plugin + " at " + files.Pin}.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("kernelside: the pin of %s: %w", files.Plugin, err)
	}
	if block, _ := pem.Decode(b); block != nil && block.Type == "CERTIFICATE" {
		if c, err := x509.ParseCertificate(block.Bytes); err == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("kernelside: the pin of %s at %s holds no certificate", files.Plugin, files.Pin)
}

// fingerprint is how a log and a reason name a certificate: the SHA-256 of its DER
// encoding, the pin of decision 21.
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// dialing is one call of Dial: what it read, and where the outcome of its connection
// goes, the first outcome alone.
type dialing struct {
	files    Files
	endpoint string
	pin      *x509.Certificate
	kernel   []byte       // the kernel's certificate
	asked    atomic.Int32 // the handshakes in which the instance asked for it
	outcome  chan error
}

func (d *dialing) report(err error) {
	select {
	case d.outcome <- err:
	default:
	}
}

// refused is the refusal of an identity of row 4 of ADR-061 decision 52 whose text ends
// with what.
func (d *dialing) refused(what string) error {
	return remote.Status{Code: codes.Unauthenticated, Message: "the peer at the endpoint of " + d.files.Plugin + " " + what}.Err()
}

// refuse reports the refusal of row 4 whose text ends with what, and logs it with the rule
// that the peer broke.
func (d *dialing) refuse(rule, what string) {
	slog.Default().Warn("kernelside: refused the peer at the endpoint of a plugin", "plugin", d.files.Plugin, "endpoint", d.endpoint, "rule", rule)
	d.report(d.refused(what))
}

// dial makes the TCP connection of the dial, to the endpoint that hostPort checked, which
// gRPC, whose target is a fixed name, never reads as a URL: an endpoint that cannot be
// reached is UNAVAILABLE.
func (d *dialing) dial(ctx context.Context, _ string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", d.endpoint)
	if err != nil && ctx.Err() == nil {
		d.report(remote.Status{Code: codes.Unavailable, Message: err.Error()}.Err())
	}
	return conn, err
}

// notPinned is a certificate that verify refused, by its fingerprint.
type notPinned string

func (n notPinned) Error() string {
	return "kernelside: the certificate " + string(n) + " is not the pinned instance"
}

// verify is the comparison of decision 21: the certificate that the instance presents is
// the pin, and its one URI name is aiops://plugin/<id> of the row that dials. The host
// name of the endpoint plays no part. A refusal is logged with the fingerprint seen.
func (d *dialing) verify(raw [][]byte, _ [][]*x509.Certificate) error {
	var rule, seen string
	switch want := "aiops://plugin/" + d.files.Plugin; {
	case len(raw) == 0 || !bytes.Equal(raw[0], d.pin.Raw):
		rule = "the certificate is not the pin"
	case len(d.pin.URIs) != 1 || d.pin.URIs[0].String() != want:
		rule = "its one URI name is not " + want
	default:
		return nil
	}
	if len(raw) > 0 {
		seen = fingerprint(raw[0])
	}
	slog.Default().Warn("kernelside: refused the peer at the endpoint of a plugin", "plugin", d.files.Plugin, "endpoint", d.endpoint,
		"rule", rule, "expected", fingerprint(d.pin.Raw), "seen", seen)
	return notPinned(seen)
}

// pinned is the TLS of Dial, whose handshake and first read report the outcome of the
// connection. A handshake in which the instance asked for no certificate showed it no
// kernel, so decision 21 has not passed both ways, whatever the instance sends then.
type pinned struct {
	credentials.TransportCredentials
	d *dialing
}

func (p pinned) ClientHandshake(ctx context.Context, authority string, raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	asked := p.d.asked.Load()
	conn, info, err := p.TransportCredentials.ClientHandshake(ctx, authority, raw)
	var seen notPinned
	switch {
	case err == nil && p.d.asked.Load() == asked:
		conn.Close()
		err = errors.New("kernelside: the instance asked for no certificate")
		p.d.refuse("it asked for no certificate of the kernel", "did not complete the TLS handshake")
	case err == nil:
		return &first{Conn: conn, d: p.d, read: make(chan struct{})}, info, nil
	case errors.As(err, &seen):
		p.d.report(p.d.refused("is not the pinned instance: expected " + fingerprint(p.d.pin.Raw) + ", saw " + string(seen)))
	case ctx.Err() == nil:
		slog.Default().Warn("kernelside: the TLS handshake with the peer at the endpoint of a plugin failed", "plugin", p.d.files.Plugin, "endpoint", p.d.endpoint, "error", err.Error())
		p.d.report(p.d.refused("did not complete the TLS handshake"))
	}
	return nil, nil, err
}

func (p pinned) Clone() credentials.TransportCredentials {
	return pinned{p.TransportCredentials.Clone(), p.d}
}

// first is a connection of Dial whose first read reports its outcome and logs the
// identity where decision 21 has passed both ways. In TLS 1.3 the handshake of the
// client ends before the instance has read the kernel's certificate, so the instance's
// first bytes, its HTTP/2 preface, show that it accepted it, and an alert in their
// place, which crypto/tls returns as a *net.OpError whose Op is "remote error", that it
// refused it.
type first struct {
	net.Conn
	d    *dialing
	once sync.Once
	read chan struct{} // closed once the first read has reported
}

func (f *first) Read(b []byte) (int, error) {
	n, err := f.Conn.Read(b)
	f.once.Do(func() {
		defer close(f.read)
		var op *net.OpError
		switch {
		case n > 0 || err == nil:
			slog.Default().Info("kernelside: the identity of a plugin", "plugin", f.d.files.Plugin, "fingerprint", fingerprint(f.d.pin.Raw))
			f.d.report(nil)
		case errors.As(err, &op) && op.Op == "remote error":
			f.d.refuse("it refused the kernel's certificate: "+err.Error(), "refused the kernel's certificate "+fingerprint(f.d.kernel))
		default:
			f.d.refuse("it sent no bytes after the TLS handshake: "+err.Error(), "did not complete the TLS handshake")
		}
	})
	return n, err
}

// Write returns a failed write only once the first read has reported. An instance that
// refuses the kernel's certificate sends its alert and closes, so the preface of the
// transport may fail to be written, and the transport, which closes the connection then,
// would leave its reader no alert to read. The reader of the transport reads from before
// its first write, and a write fails where the connection has ended, which ends that read
// too; the end of the dial closes the connection in any case.
func (f *first) Write(b []byte) (int, error) {
	n, err := f.Conn.Write(b)
	if err != nil {
		<-f.read
	}
	return n, err
}
