// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// asPlugin is the variable of the environment under which the test binary runs as the
// plugin process (ADR-054 decision 57, its note of 2026-12-05).
const asPlugin = "AIOPS_REMOTEWIRE_PLUGIN"

func TestMain(m *testing.M) {
	if os.Getenv(asPlugin) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// actID is the activation id that the scripted kernel opens its session with.
var actID = &remotev0.ActivationId{Replica: bytes.Repeat([]byte{7}, 16), Epoch: 1}

// scripted is a scripted kernel: the kernel's side of one session with the plugin process,
// frame by frame.
type scripted struct {
	t  testing.TB
	cc *grpc.ClientConn
	st grpc.BidiStreamingClient[remotev0.KernelFrame, remotev0.PluginFrame]
	id uint64
}

// logged is the standard error of the plugin process, which the test logs when it fails.
type logged struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logged) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *logged) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// start runs the test binary again as the plugin process, on the Unix socket form of ADR-041
// decision 23, a socket in a directory of mode 0700 whose path is under the bound of 108
// bytes, and returns a scripted kernel whose session with it is open: the Hello of major 0
// answered, and the Open answered by the Identify of the plugin.
func start(t *testing.T) *scripted {
	t.Helper()
	dir, err := os.MkdirTemp("", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	if len(sock) >= 108 {
		t.Fatalf("the socket path %s passes the bound of 108 bytes", sock)
	}
	log := &logged{}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "AIOPS_REMOTE_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, asPlugin+"=1", "AIOPS_REMOTE_LISTEN="+sock)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the plugin process ended with %v", err)
			}
		case <-time.After(30 * time.Second):
			cmd.Process.Kill()
			<-done
			t.Error("the plugin process did not stop on SIGTERM")
		}
		if t.Failed() {
			t.Logf("the log of the plugin process:\n%s", log)
		}
	})
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		// net.Listen creates the file of the socket before it listens, so the plugin
		// process listens once a connection to it succeeds.
		if conn, err := net.Dial("unix", sock); err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the plugin process does not listen")
		}
	}
	cc, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	if _, err := handshake.NewHandshakeClient(cc).Hello(ctx, &handshake.Hello{Kind: handshake.Kind_KERNEL, Majors: []uint32{0}}); err != nil {
		t.Fatalf("Hello: %v", err)
	}
	st, err := remotev0.NewRemoteClient(cc).Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := &scripted{t: t, cc: cc, st: st}
	id := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: actID}}})
	f := k.recv()
	if i := f.GetIdentify(); i == nil || f.GetRe() != id || i.GetPlugin() != "aiops-test/probe" || i.GetVersion() != version ||
		strings.Join(i.GetDefinitions(), ",") != wire.Definition {
		t.Fatalf("the answer to Open: %v, want the Identify of aiops-test/probe %s with %s", f, version, wire.Definition)
	}
	return k
}

// send sends f with the next frame id and returns that id.
func (k *scripted) send(f *remotev0.KernelFrame) uint64 {
	k.t.Helper()
	k.id++
	f.Id = k.id
	if err := k.st.Send(f); err != nil {
		k.t.Fatalf("send %v: %v", f, err)
	}
	return f.Id
}

// recv returns the next frame of the plugin.
func (k *scripted) recv() *remotev0.PluginFrame {
	k.t.Helper()
	f, err := k.st.Recv()
	if err != nil {
		k.t.Fatalf("recv: %v", err)
	}
	return f
}

// activate sends the Activate of actID with config and returns its frame id.
func (k *scripted) activate(config any) uint64 {
	k.t.Helper()
	b, err := json.Marshal(config)
	if err != nil {
		k.t.Fatal(err)
	}
	return k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: actID, Generation: "g1", Config: b}}})
}

// activated reads the Activated that answers the Activate of frame id and returns its
// status.
func (k *scripted) activated(id uint64) *remotev0.Status {
	k.t.Helper()
	f := k.recv()
	if f.GetActivated() == nil || f.GetRe() != id {
		k.t.Fatalf("the answer to Activate: %v", f)
	}
	return f.GetActivated().GetStatus()
}

// The callback client of the plugin half (ADR-041 decisions 8, 13 and 16; ADR-063 decision
// 51): Echo of probe crosses as the session message Callback of the activation, with the
// definition probe@0.1, the method Echo, the encoded request as its payload, no handle,
// and what is left of the plugin's deadline of 2 s as its timeout; the payload of the
// Result that answers it is the encoded reply, whose result is the answer. A Result that
// refuses is the error of the callback, which the plugin's Apply returns, so the Activated
// carries it as the plugin's own error, UNKNOWN with its whole text (decision 10).
func TestCallback(t *testing.T) {
	expectfail.Test(t, "the plugin half of probe and the test plugin are stand-ins", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status *remotev0.Status
			want   func(*remotev0.Status) bool
		}{
			{"answered", &remotev0.Status{}, func(s *remotev0.Status) bool { return s.GetCode() == 0 }},
			{"refused", &remotev0.Status{Code: uint32(codes.PermissionDenied), Reason: remote.ReasonGateCheck9, Message: "probe outside uses"},
				func(s *remotev0.Status) bool {
					return codes.Code(s.GetCode()) == codes.Unknown && strings.Contains(s.GetMessage(), remote.ReasonGateCheck9) && strings.Contains(s.GetMessage(), "probe outside uses")
				}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				k := start(t)
				id := k.activate(map[string]any{"echo": "ping", "want": "pong"})
				f := k.recv()
				cb, in := f.GetCallback(), new(wire.EchoRequest)
				if cb == nil || !proto.Equal(cb.GetActivation(), actID) || cb.GetDefinition() != wire.Definition || cb.GetMethod() != "Echo" ||
					proto.Unmarshal(cb.GetPayload(), in) != nil || in.GetMsg() != "ping" || cb.Handle != nil || cb.GetTimeoutMs() > 2000 || cb.GetTimeoutMs() < 1000 {
					t.Fatalf("the frame of the callback: %v, want Echo of %s with ping and what is left of 2 s", f, wire.Definition)
				}
				reply, err := proto.Marshal(&wire.EchoReply{Result: "pong"})
				if err != nil {
					t.Fatal(err)
				}
				k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: tc.status, Payload: reply}}})
				if s := k.activated(id); !tc.want(s) {
					t.Errorf("the Activated after a Result %v: %v", tc.status, s)
				}
			})
		}
	})
}

// The listen method of the plugin half (ADR-041 decisions 8, 9 and 14; ADR-063 decision
// 51): a listener on a hook of probe crosses as a Register of kind listener of the
// activation, with the definition probe@0.1, its hook and its stage, and an effect id
// greater than that of the Register before it: probe/seen at its two stages, and
// probe/signed. A call of Echo of the service Probe for a registration, which the metadata
// aiops-activation and aiops-effect name, reaches that listener, whose answer is the result
// of the reply.
func TestListeners(t *testing.T) {
	expectfail.Test(t, "the plugin half of probe and the test plugin are stand-ins", func(t *testing.T) {
		uses := []string{"probe/seen@early", "probe/seen@late", "probe/signed@default"}
		k := start(t)
		id := k.activate(map[string]any{"listen": uses})
		effects := map[string]uint64{}
		var last uint64
		for _, use := range uses {
			f := k.recv()
			r := f.GetRegister()
			hook, stage, _ := strings.Cut(use, "@")
			if r == nil || !proto.Equal(r.GetActivation(), actID) || r.GetDefinition() != wire.Definition || r.GetListener().GetHook() != hook ||
				r.GetListener().GetStage() != stage || r.GetEffectId() <= last {
				t.Fatalf("the frame of the listener %s: %v", use, f)
			}
			last, effects[use] = r.GetEffectId(), r.GetEffectId()
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		}
		if s := k.activated(id); s.GetCode() != 0 {
			t.Fatalf("the Activated of the listeners: %v", s)
		}
		act := remote.ID{Epoch: actID.GetEpoch()}
		copy(act.Replica[:], actID.GetReplica())
		for _, use := range uses {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, act.String(), remote.MetadataEffect, fmt.Sprint(effects[use]))
			reply, err := wire.NewProbeClient(k.cc).Echo(ctx, &wire.EchoRequest{Msg: "x"})
			cancel()
			if err != nil || reply.GetResult() != use+":x" {
				t.Errorf("the call for the listener %s: %v, %v; want %s:x", use, reply, err, use)
			}
		}
	})
}
