// SPDX-License-Identifier: Apache-2.0

package remotehost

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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// Serve is the entry that the main of a remote Go plugin calls (ADR-041 decision 35, the
// addition of 2026-11-30, answer 4, and that of 2026-12-01, Q28 (a)). plugin is the
// value that plugin.Define returns; version is the version of the plugin.yaml whose
// bytes are manifest, which Identify carries with the digest of those bytes; adapters
// are the generated adapter of each registry that the plugin contributes to and the client
// of each definition that it calls back. Serve listens in the form that AIOPS_REMOTE_LISTEN
// and AIOPS_REMOTE_CREDENTIALS give (decision 23) and serves the protocol until ctx ends.
// It logs to the kernel while the process holds an activation, and to the standard error
// stream otherwise (logBuffer). Once ctx has ended it returns nil; with a ctx that ends during its start it serves nothing. Manifest
// bytes that it cannot read, an adapter with no key or with the key of another, and a
// version, a plugin id or a definition of an adapter that is not valid UTF-8, a field of
// Identify, refuse the start, the last with an error that names the field, and so do a
// nil adapter and two adapters of one definition, at one minor or at two.
func Serve(ctx context.Context, plugin kernel.Plugin, version string, manifest []byte, adapters ...remote.Adapter) error {
	h := &host{plugin: plugin, version: version, manifest: manifest, adapters: adapters}
	h.log = slog.New(h.logs.to(slog.NewTextHandler(os.Stderr, nil)))
	lis, creds, err := h.listen(os.Getenv)
	if err != nil {
		return err
	}
	return h.run(ctx, lis, creds)
}

// host is the plugin side of the protocol for one plugin process: the plugin's value,
// the version and the bytes of the plugin.yaml it was built with, and the adapter of
// each definition it registers with.
type host struct {
	plugin   kernel.Plugin
	version  string
	manifest []byte
	adapters []remote.Adapter
	log      *slog.Logger
	logs     logBuffer // the lines of log that wait for the kernel, where log is made by it

	digest    string          // the manifest digest of decision 11
	volatile  bool            // the manifest marks a path volatile: the plugin has a hand-off
	providers []kernel.Plugin // the fiber of each adapter, by its index
	root      *kernel.Root    // the one kernel root of the process

	mu     sync.Mutex
	acts   map[remote.ID]*activation // the activations of the process, by id
	realms [][]kernel.Label          // the labels that ended activations gave back, a set each
}

// The two variables that the unit template sets and no artifact can set (ADR-041
// decision 23; ADR-063 decision 25).
const (
	envListen      = "AIOPS_REMOTE_LISTEN"
	envCredentials = "AIOPS_REMOTE_CREDENTIALS"
)

// getuid is the user of the process, which a test changes.
var getuid = os.Getuid

// listen opens the listener of one of the two forms of ADR-041 decision 23. With TLS,
// AIOPS_REMOTE_LISTEN is a TCP address and AIOPS_REMOTE_CREDENTIALS names the
// instance's directory, whose three files it reads now. Without TLS, for a check runner,
// AIOPS_REMOTE_LISTEN is the path of a Unix socket in a directory of mode 0700 that the
// user of the process owns, and AIOPS_REMOTE_CREDENTIALS is not set. Every other
// combination is refused with what is wrong. No option serves TCP in plaintext. The Unix
// socket form is served on the platforms that the build constraint unix names, and on any
// other it is refused, so that the TLS form alone is served there (ownDir; the owner
// answers of 2026-12-04 on group 1, under decision 35).
func (h *host) listen(getenv func(string) string) (net.Listener, credentials.TransportCredentials, error) {
	addr, dir := getenv(envListen), getenv(envCredentials)
	switch {
	case addr == "":
		return nil, nil, errors.New("no listen address: " + envListen + " is not set")
	case filepath.IsAbs(addr) && dir != "":
		return nil, nil, fmt.Errorf("a Unix socket with a credential directory: %s names the socket %s and %s is set", envListen, addr, envCredentials)
	case filepath.IsAbs(addr):
		if err := ownDir(filepath.Dir(addr)); err != nil {
			return nil, nil, err
		}
		lis, err := net.Listen("unix", addr)
		return lis, nil, err
	case dir == "":
		return nil, nil, fmt.Errorf("a TCP address with no credential directory: %s names %s and %s is not set", envListen, addr, envCredentials)
	}
	creds, err := h.tls(dir)
	if err != nil {
		return nil, nil, err
	}
	lis, err := net.Listen("tcp", addr)
	return lis, creds, err
}

// tls reads the instance's directory and returns the TLS of decision 21: TLS 1.3, the
// instance's certificate, and a dialler accepted only when the certificate it presents
// equals the kernel's, kernel.pem, with no chain built.
func (h *host) tls(dir string) (credentials.TransportCredentials, error) {
	files := map[string][]byte{}
	var errs []error
	for _, name := range []string{"key.pem", "cert.pem", "kernel.pem"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("the credential directory %s lacks %s", dir, name)
		}
		files[name], errs = b, append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	own, err := tls.X509KeyPair(files["cert.pem"], files["key.pem"])
	if err != nil {
		return nil, fmt.Errorf("the credential directory %s: %w", dir, err)
	}
	b, _ := pem.Decode(files["kernel.pem"])
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("the credential directory %s: kernel.pem holds no certificate", dir)
	}
	if _, err := x509.ParseCertificate(b.Bytes); err != nil {
		return nil, fmt.Errorf("the credential directory %s: kernel.pem holds no certificate: %w", dir, err)
	}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{own}, ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if !bytes.Equal(raw[0], b.Bytes) {
				return fmt.Errorf("the certificate %s is not the kernel's", fingerprint(raw[0]))
			}
			return nil
		},
	}
	return logged{credentials.NewTLS(cfg), h.log}, nil
}

// fingerprint is how a log names a certificate: the SHA-256 of its DER encoding, the pin
// of decision 21.
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// logged is the TLS of the host, which logs each dialler it refuses with what it saw
// and, once per connection, the kernel it accepted (decision 21).
type logged struct {
	credentials.TransportCredentials
	log *slog.Logger
}

func (l logged) ServerHandshake(c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := l.TransportCredentials.ServerHandshake(c)
	if err != nil {
		l.log.Warn("refused a dialler before Hello", "peer", c.RemoteAddr().String(), "error", err)
		return conn, info, err
	}
	cert := info.(credentials.TLSInfo).State.PeerCertificates[0]
	l.log.Info("the kernel", "name", cert.Subject.CommonName, "fingerprint", fingerprint(cert.Raw))
	return conn, info, nil
}

func (l logged) Clone() credentials.TransportCredentials {
	return logged{l.TransportCredentials.Clone(), l.log}
}

// start reads the adapters and the manifest bytes and builds the one kernel root of the
// process (the addition of 2026-11-30 under ADR-041 decision 35, answers 4 and 12). A nil
// adapter, named by its index, two adapters of one definition, its name and its major, at
// one minor or at two, whose service run would register twice (ADR-041 decision 6;
// ADR-063 decision 14), and an adapter with no key, unless it has hooks, or with the key of
// another refuse the start, each before an adapter is read for Identify. Then a field of Identify of type string
// that is not valid UTF-8, which the encoder of the transport would refuse, refuses it
// with an error that names the field (the owner answers of 2026-12-03 on group 1, under
// decision 35), and after those checks manifest bytes that the reader cannot read.
func (h *host) start() error {
	keys, defs := map[kernel.AnyKey]bool{}, map[string]string{} // defs: name@major to name@major.minor
	for i, a := range h.adapters {
		if a == nil {
			return fmt.Errorf("the adapter %d is nil", i)
		}
		d := a.Definition()
		major := d
		if dot := strings.LastIndexByte(d, '.'); dot > strings.LastIndexByte(d, '@') {
			major = d[:dot]
		}
		if seen, ok := defs[major]; ok {
			return fmt.Errorf("two adapters of the definition %s: %s and %s", major, seen, d)
		}
		if _, hooks := a.(remote.HookAdapter); a.Key() != nil || !hooks {
			if _, _, ok := kernel.KeyClasses(a.Key()); !ok || keys[a.Key()] {
				return fmt.Errorf("the adapter of %s provides no key, or the key of another adapter", d)
			}
		}
		keys[a.Key()], defs[major] = true, d
	}
	id := h.identify()
	if err := remote.ValidUTF8(id); err != nil {
		return err
	}
	if slices.ContainsFunc(id.Definitions, func(d string) bool { return !utf8.ValidString(d) }) {
		return errors.New("the field aiops.remote.v0.Identify.definitions is not valid UTF-8")
	}
	sum := sha256.Sum256(h.manifest)
	h.digest = "sha256:" + hex.EncodeToString(sum[:])
	v, err := volatile(h.manifest)
	if err != nil {
		return fmt.Errorf("the manifest: %w", err)
	}
	h.volatile = v
	h.acts = map[remote.ID]*activation{}
	for _, a := range h.adapters {
		p := kernel.Plugin{ID: "remotehost/" + a.Definition(), Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey)}}
		if a.Key() != nil {
			p.Provides = []kernel.AnyKey{a.Key()}
		}
		h.providers = append(h.providers, kernel.Define(p))
	}
	if h.root, err = kernel.New(h.kernelConfig()); err != nil {
		return fmt.Errorf("the kernel of the plugin process: %w", err)
	}
	return nil
}

// run serves the protocol on lis until ctx ends. Each session ends, and with it its
// activation, before the kernel root of the process closes. A call that the host does not
// serve is answered by unknown.
func (h *host) run(ctx context.Context, lis net.Listener, creds credentials.TransportCredentials) error {
	if err := h.start(); err != nil {
		lis.Close()
		return err
	}
	defer h.logs.every(flushEvery)()
	defer func() {
		closing, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := h.root.Close(closing); err != nil {
			h.log.Error("the kernel of the plugin process", "error", err)
		}
	}()
	if ctx.Err() != nil { // ctx ended during the start: nothing is served
		lis.Close()
		return nil
	}
	opts := []grpc.ServerOption{grpc.StatsHandler(connStats{log: h.log}), grpc.WaitForHandlers(true), grpc.UnaryInterceptor(h.answer), grpc.StreamInterceptor(h.stream),
		grpc.ForceServerCodecV2(helloCodec{encoding.GetCodecV2("proto")}),
		grpc.UnknownServiceHandler(unknown), grpc.MaxRecvMsgSize(remote.MessageBytes), grpc.MaxSendMsgSize(remote.MessageBytes)}
	if creds != nil {
		opts = append(opts, grpc.Creds(creds))
	}
	s := grpc.NewServer(opts...)
	s.RegisterService(h.helloService(), h)
	remotev0.RegisterRemoteServer(s, h)
	for _, a := range h.adapters {
		a.Serve(s, h.target)
	}
	stop := context.AfterFunc(ctx, s.Stop)
	defer stop()
	// A Stop that comes before Serve begins, when ctx ends between the check above and
	// here, has Serve return ErrServerStopped, which only that Stop causes.
	if err := s.Serve(lis); !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// unknown answers a call of a method that the service of a definition does not have, or of
// a service that is not registered, with UNIMPLEMENTED and the reason unknown in the
// trailer aiops-reason, the row of ADR-041 decision 10 for a call that the receiver does
// not know: the activation and the session stay (decision 8; ADR-063 decision 28).
func unknown(_ any, s grpc.ServerStream) error {
	m, _ := grpc.MethodFromServerStream(s)
	return refusal(s.Context(), remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "a call that this plugin does not serve: " + m})
}

// answer is the interceptor of each unary call that the host serves, the calls of a
// definition's service among them, which turns what a contribution returns into a
// status of ADR-041 decision 10: an error that is a status already, as a refusal of the
// host is, crosses as it is; any other crosses as remote.StatusOf has it, its reason in
// the trailer aiops-reason, so a contribution's own error is UNKNOWN with its text; a
// reply over 4 MiB is not sent, and the call ends with bound (decision 19 and its note of
// 2026-12-01); and a panic is INTERNAL, its value and its stack in the log of the process,
// and so is a runtime.Goexit, which guard reads as a panic (the second owner answers of
// 2026-12-04, answer 1, under decision 35). The server waits for its handlers when it
// stops, and a contribution may never return and watch no context, so the handler runs on
// a goroutine of its own, and the call waits for it no longer than its context, which ends
// at the stop of the server too: the status is then the row of that context, and a
// handler that has not returned stays behind, as a commit of update does (the doc of
// Serve).
func (h *host) answer(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	answered := make(chan any, 1)
	err := h.contribution(ctx, info.FullMethod, func() error {
		resp, err := handler(ctx, req)
		answered <- resp
		return err
	})
	var resp any
	select {
	case resp = <-answered:
	default: // it panicked, or has not returned
	}
	if m, ok := resp.(proto.Message); ok && err == nil && proto.Size(m) > remote.MessageBytes {
		return nil, refusal(ctx, bound("a reply of %d bytes, over the bound of %d", proto.Size(m), remote.MessageBytes))
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// contribution runs f, the code of a contribution that the call method asks for, under guard and no longer
// than ctx, and returns its error as the status that answer says.
func (h *host) contribution(ctx context.Context, method string, f func() error) error {
	done := make(chan error, 1)
	go func() {
		err := h.guard("the contribution of "+method, f)
		if _, ok := err.(panicked); ok {
			err = status.Error(codes.Internal, "the contribution panicked")
		}
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		return refusal(ctx, remote.ContributionStatus(ctx, ctx.Err()))
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	return refusal(ctx, remote.StatusOf(err))
}

// stream is answer for a call of a definition's service that is a stream, whose messages have the bounds
// of the transport (ADR-041 decision 35, the addition of 2026-12-24 on a remote harness). The session is
// none of those.
func (h *host) stream(srv any, s grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if info.FullMethod == remotev0.Remote_Session_FullMethodName {
		return handler(srv, s)
	}
	return h.contribution(s.Context(), info.FullMethod, func() error { return handler(srv, s) })
}
