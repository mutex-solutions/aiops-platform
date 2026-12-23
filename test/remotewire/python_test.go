// SPDX-License-Identifier: Apache-2.0

// Package remotewire holds the Go cross tests of the Python SDK (ADR-041 decision 37;
// ADR-063 decision 30; G4-D22): `serve()` in a subprocess of the pinned interpreter,
// driven by the kernel side of the protocol, in the Unix form of `kernelside.Over` and in
// the TLS form of `kernelside.Dial` on pairs of a throwaway home. The cases skip under
// `-short` and without `AIOPS_PYTHON`; `make python` runs them race-built and fails on a
// skip.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	grpccreds "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// python returns the pinned interpreter of the tests, and skips a case that cannot run.
func python(t testing.TB) string {
	t.Helper()
	if testing.Short() {
		t.Skip("the Python cross tests run outside -short")
	}
	path := os.Getenv("AIOPS_PYTHON")
	if path == "" {
		t.Skip("AIOPS_PYTHON is not set: the cross tests need the pinned interpreter")
	}
	return path
}

// root is the root of the repository, from the file of this test.
func root(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("the file of the test is not known")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// logs is the output of one plugin process: the standard error stream and the standard
// output, which the SDK logs to.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// instance is one plugin process of the tests.
type instance struct {
	dir  string
	env  []string
	logs *logs
	cmd  *proc.Child
}

// freePort returns a port of the loopback that is free now.
func freePort(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// start starts the plugin of dir as `python -m <package>` with the environment of the
// cases and waits for its listener.
func start(t testing.TB, plugin, address string, extra ...string) *instance {
	t.Helper()
	py := python(t)
	dir := filepath.Join(root(t), "python", "tests", "plugins", plugin)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root(t), "python", "tests"), "PYTHONDONTWRITEBYTECODE=1",
		"AIOPS_REMOTE_LISTEN="+address)
	env = append(env, extra...)
	i := &instance{dir: dir, env: env, logs: &logs{}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := proc.Command(ctx, py, "-B", "-m", plugin)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = i.logs, i.logs
	child, err := proc.Start(cmd)
	if err != nil {
		t.Fatalf("the plugin %s: %v", plugin, err)
	}
	i.cmd = child
	t.Cleanup(func() {
		stop(t, i)
		if t.Failed() {
			t.Logf("the log of %s:\n%s", plugin, i.logs.String())
		}
	})
	i.wait(t)
	return i
}

// stop asks the plugin to stop, and kills it when it does not.
func stop(t testing.TB, i *instance) {
	t.Helper()
	select {
	case <-i.cmd.Done():
		return
	default:
	}
	_ = i.cmd.Cmd.Process.Signal(os.Interrupt)
	select {
	case <-i.cmd.Done():
	case <-time.After(5 * time.Second):
		_ = i.cmd.Cmd.Process.Kill()
		<-i.cmd.Done()
	}
}

// wait waits for the listener of the instance, and fails with its log when it does not come.
func (i *instance) wait(t testing.TB) {
	t.Helper()
	address := i.address()
	network := "tcp"
	if strings.HasPrefix(address, "/") {
		network = "unix"
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout(network, address, 100*time.Millisecond); err == nil {
			conn.Close()
			return
		}
		select {
		case <-i.cmd.Done():
			t.Fatalf("the plugin ended before it listened: %v\n%s", i.cmd.Err(), i.logs.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the plugin did not listen at %s:\n%s", address, i.logs.String())
}

// address is the address that the plugin listens at.
func (i *instance) address() string {
	for _, e := range i.env {
		if v, ok := strings.CutPrefix(e, "AIOPS_REMOTE_LISTEN="); ok {
			return v
		}
	}
	return ""
}

// unix starts a plugin that listens on a Unix socket of a directory of mode 0700, and
// returns its instance and the socket.
func unix(t testing.TB, plugin string, extra ...string) (*instance, string) {
	t.Helper()
	run := t.TempDir()
	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(run, "s.sock")
	return start(t, plugin, socket, extra...), socket
}

// over is the kernel side of the protocol on a Unix socket (the addition of 2026-11-30
// under ADR-041 decision 35; the seam of ADR-044 decision 32).
func over(t testing.TB, socket string) *kernelside.Conn {
	t.Helper()
	cc, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return kernelside.Over(cc, proxytest.Short)
}

// raw is a raw kernel client of one Unix connection: the frames of the cases that the
// kernel side of the protocol refuses to send. lastRe is the id that the last answer
// answers.
type raw struct {
	t       testing.TB
	cc      *grpc.ClientConn
	stream  grpc.BidiStreamingClient[remotev0.KernelFrame, remotev0.PluginFrame]
	next    uint64
	lastRe  uint64
	trailer metadata.MD
}

func rawClient(t testing.TB, socket string) *raw {
	t.Helper()
	cc, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return &raw{t: t, cc: cc}
}

// rawTLS is a raw kernel client of one TLS connection: the kernel's pair, the pin of the
// instance compared on the certificate it presents, as kernelside.Dial does (ADR-041
// decision 21).
func rawTLS(t testing.TB, address, home, id string) *raw {
	t.Helper()
	own, err := tls.LoadX509KeyPair(files(home, id).Cert, files(home, id).Key)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := os.ReadFile(files(home, id).Pin)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pinned)
	if block == nil {
		t.Fatal("the pin holds no certificate")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, Certificates: []tls.Certificate{own},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || !bytes.Equal(raw[0], block.Bytes) {
				return fmt.Errorf("the instance is not the pinned one")
			}
			return nil
		}}
	cc, err := grpc.NewClient(address, grpc.WithTransportCredentials(grpccreds.NewTLS(cfg)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return &raw{t: t, cc: cc}
}

// hello sends the kernel's Hello and returns the answer, or fails the case.
func (r *raw) hello(h *handshake.Hello) *handshake.Hello {
	r.t.Helper()
	answer, err := r.helloTry(h)
	if err != nil {
		r.t.Fatalf("the Hello: %v", err)
	}
	return answer
}

// helloTry sends the kernel's Hello and returns the answer and the refusal, whose reason
// is in the trailer.
func (r *raw) helloTry(h *handshake.Hello) (*handshake.Hello, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.trailer = nil
	return handshake.NewHandshakeClient(r.cc).Hello(ctx, h, grpc.Trailer(&r.trailer))
}

// reason is the reason of the last refusal of the Hello, from the trailer aiops-reason.
func (r *raw) reason() string { return reasonOf(r.trailer) }

// streamReason is the reason of the end of the session, from its trailer.
func (r *raw) streamReason() string {
	if r.stream == nil {
		return ""
	}
	return reasonOf(r.stream.Trailer())
}

// reasonOf reads the trailer aiops-reason.
func reasonOf(md metadata.MD) string {
	for _, v := range md.Get("aiops-reason") {
		return v
	}
	return ""
}

// session opens the session of the connection.
func (r *raw) session() grpc.BidiStreamingClient[remotev0.KernelFrame, remotev0.PluginFrame] {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	r.t.Cleanup(cancel)
	stream, err := remotev0.NewRemoteClient(r.cc).Session(ctx)
	if err != nil {
		r.t.Fatalf("the session: %v", err)
	}
	r.stream = stream
	return stream
}

// send sends one frame with the next id.
func (r *raw) send(kind func(*remotev0.KernelFrame)) uint64 {
	r.t.Helper()
	r.next++
	f := &remotev0.KernelFrame{Id: r.next}
	kind(f)
	if err := r.stream.Send(f); err != nil {
		r.t.Fatalf("the frame %d: %v", r.next, err)
	}
	return r.next
}

// recv reads one frame that is no Logs, which answers nothing and may come at any time.
func (r *raw) recv() *remotev0.PluginFrame {
	r.t.Helper()
	f, err := r.stream.Recv()
	for err == nil && f.GetLogs() != nil {
		f, err = r.stream.Recv()
	}
	if err != nil {
		r.t.Fatalf("the frame of the plugin: %v", err)
	}
	r.lastRe = f.GetRe()
	return f
}

// kernelHello is the kernel's Hello of major 0.
func kernelHello() *handshake.Hello {
	return &handshake.Hello{Majors: []uint32{0}, Kind: handshake.Kind_KERNEL}
}

// ident is a fresh activation id of the tests.
func ident(value byte, epoch uint64) *remotev0.ActivationId {
	var id remote.ID
	for i := range id.Replica {
		id.Replica[i] = value
	}
	id.Epoch = epoch
	return &remotev0.ActivationId{Replica: id.Replica[:], Epoch: epoch}
}

// openSession sends the Hello, opens the session and sends Open, and checks the Identify.
func openSession(r *raw) *remotev0.Identify {
	r.t.Helper()
	answer := r.hello(kernelHello())
	if len(answer.GetMajors()) != 1 || answer.GetMajors()[0] != 0 {
		r.t.Fatalf("the Hello answer: %v, want the majors [0]", answer)
	}
	r.session()
	id := r.send(func(f *remotev0.KernelFrame) {
		f.Message = &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: ident(1, 1)}}
	})
	f := r.recv()
	if f.GetIdentify() == nil || f.GetRe() != id {
		r.t.Fatalf("the answer to Open: %v, want an Identify answering %d", f, id)
	}
	return f.GetIdentify()
}

// activateSession opens the session and activates the plugin with config, answering each
// registration with OK, and returns the Activated.
func activateSession(r *raw, generation, config string) *remotev0.Activated {
	r.t.Helper()
	openSession(r)
	id := r.send(func(f *remotev0.KernelFrame) {
		f.Message = &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: ident(1, 1), Generation: generation, Config: []byte(config)}}
	})
	for {
		f := r.recv()
		if register := f.GetRegister(); register != nil {
			answered := f.GetId()
			r.send(func(f *remotev0.KernelFrame) {
				f.Re = answered
				f.Message = &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}
			})
			continue
		}
		activated := f.GetActivated()
		if activated == nil || f.GetRe() != id {
			r.t.Fatalf("the frame %v does not answer the Activate %d", f, id)
		}
		return activated
	}
}

// ping sends a Ping and reads its Pong.
func ping(r *raw) {
	r.t.Helper()
	id := r.send(func(f *remotev0.KernelFrame) { f.Message = &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}} })
	f := r.recv()
	if f.GetPong() == nil || f.GetRe() != id {
		r.t.Fatalf("the answer to the Ping: %v, want a Pong answering %d", f, id)
	}
}

// pluginID reads the id and the version of the plugin.yaml of dir.
func pluginID(t testing.TB, dir string) (string, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		for _, name := range []string{"id", "version"} {
			if v, ok := strings.CutPrefix(line, name+": "); ok {
				fields[name] = strings.Trim(strings.TrimSpace(v), `"`)
			}
		}
	}
	return fields["id"], fields["version"]
}

// digest is the manifest digest of decision 11 of the plugin.yaml of dir.
func digest(t testing.TB, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// activation is a fresh activation id of the tests.
func activation(value byte, epoch uint64) remote.ID {
	var id remote.ID
	for i := range id.Replica {
		id.Replica[i] = value
	}
	id.Epoch = epoch
	return id
}

// peer is the kernel side's Peer for a plugin of dir, which accepts the Identify that the
// plugin sends and records its registrations when registered is not nil.
func peer(t testing.TB, dir string, id remote.ID, registered *[]*remotev0.Register) kernelside.Peer {
	t.Helper()
	plugin, version := pluginID(t, dir)
	p := kernelside.Peer{
		Activation: id,
		Plugin:     plugin,
		Version:    version,
		ValidID:    func(string) error { return nil },
		Verdict: func(ctx context.Context, identity kernelside.Identity) error {
			if want := digest(t, dir); identity.Digest != want {
				return fmt.Errorf("the Identify carries %s, and the manifest is %s", identity.Digest, want)
			}
			return nil
		},
	}
	if registered != nil {
		p.Register = func(ctx context.Context, r *remotev0.Register) error {
			*registered = append(*registered, r)
			return nil
		}
	}
	return p
}

// pair makes the pairs of a throwaway home for id, and returns the home directory.
func pair(t testing.TB, id string) string {
	t.Helper()
	home := t.TempDir()
	if err := operations.Pair(context.Background(), home, id); err != nil {
		t.Fatal(err)
	}
	return home
}

// files are the three files of the TLS dial for id in home.
func files(home, id string) kernelside.Files {
	return kernelside.Files{
		Plugin: id,
		Key:    filepath.Join(home, "remote", "kernel", "key.pem"),
		Cert:   filepath.Join(home, "remote", "kernel", "cert.pem"),
		Pin:    filepath.Join(home, "remote", "pins", filepath.FromSlash(id), "cert.pem"),
	}
}

// credentials is the instance's directory of id in home, which serve() reads.
func credentials(home, id string) string {
	return filepath.Join(home, "remote", "instances", filepath.FromSlash(id))
}

// signedTestClient makes an otherwise independent client in a throwaway home.
// Its certificate has the signature of one of the test pairs but is not the
// certificate pinned by the test instance (ADR-041 decisions 21 and 37).
func signedTestClient(t testing.TB, home, id, signerDir string) kernelside.Files {
	t.Helper()
	issuer, err := tls.LoadX509KeyPair(filepath.Join(signerDir, "cert.pem"), filepath.Join(signerDir, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	client := files(pair(t, id), id)
	client.Pin = files(home, id).Pin
	leaf, err := tls.LoadX509KeyPair(client.Cert, client.Key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf.Leaf, issuer.Leaf, leaf.Leaf.PublicKey, issuer.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(client.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return client
}

// dial is the TLS dial of decision 28 of the kernel side.
func dial(t testing.TB, address, home, id string) *kernelside.Conn {
	t.Helper()
	conn, err := kernelside.Dial(context.Background(), address, files(home, id), proxytest.Short)
	if err != nil {
		t.Fatalf("the dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// statusOf is the status that err crosses as, read as the kernel side reads one
// (ADR-041 decision 10).
func statusOf(err error) remote.Status { return remote.StatusOf(err) }
