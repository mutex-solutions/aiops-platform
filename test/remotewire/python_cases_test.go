// SPDX-License-Identifier: Apache-2.0

// The cases of the Go cross tests of serve() (ADR-041 decision 37; G4-D22), each one a
// subtest that the commit that makes it pass unmarks (ADR-063 decision 29).
package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	probe "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// The method names of the definitions' services, as their generated glue writes them.
const (
	echoPath  = "/aiops.def.echoers.v0.Echoer/Echo"
	stampPath = "/aiops.def.stampers.v0.Stamper/Stamp"
	probePath = "/aiops.test.probe.v0.Probe/Echo"
)

// serveHandshake answers the Identify of echoer_ok, registers its contribution and answers
// a call.
func serveHandshake(tb testing.TB) {
	i, socket := unix(tb, "echoer_ok")
	conn := over(tb, socket)
	var registrations []*remotev0.Register
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Handshake(ctx, peer(tb, i.dir, activation(1, 1), &registrations)); err != nil {
		tb.Fatalf("the handshake: %v", err)
	}
	if err := conn.Activate(ctx, "g", []byte(`{"name": "echoer-ok", "prefix": "p "}`)); err != nil {
		tb.Fatalf("the activation: %v", err)
	}
	if len(registrations) != 1 || registrations[0].GetDefinition() != echoers.Definition {
		tb.Fatalf("the registrations: %v, want one of %s", registrations, echoers.Definition)
	}
	var reply echoers.EchoReply
	if err := conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: "x"}, &reply); err != nil {
		tb.Fatalf("the call: %v", err)
	}
	if reply.GetResult() != "p x" {
		tb.Fatalf("the reply: %q, want %q", reply.GetResult(), "p x")
	}
	if err := conn.Deactivate(ctx); err != nil {
		tb.Fatalf("the deactivation: %v", err)
	}
	stop(tb, i)
	if log := i.logs.String(); !strings.Contains(log, "accepted a Hello") {
		tb.Fatalf("the log of the plugin does not name the Hello:\n%s", log)
	}
}

// TestPythonHandshake is the handshake and the frames of the connection.
func TestPythonHandshake(t *testing.T) {
	t.Run("identify and a call", func(t *testing.T) {
		python(t)
		serveHandshake(t)
	})
	t.Run("a second Hello on one Unix socket is a new connection", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			r.hello(kernelHello())
			// Every connection on a Unix socket has the same peer string, so serve() cannot
			// tell two of them apart (G4-D48, reading 10 of the addition of 2026-12-01 under
			// decision 35): a second Hello is a new connection, and the kernel side's reconnect
			// is a new Hello.
			if answer := r.hello(kernelHello()); len(answer.GetMajors()) != 1 {
				tb.Fatalf("the second Hello: %v, want the majors [0]", answer)
			}
			r.session()
			id := r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: ident(1, 1)}}
			})
			if f := r.recv(); f.GetIdentify() == nil || f.GetRe() != id {
				tb.Fatalf("the answer to Open: %v, want an Identify answering %d", f, id)
			}
		}(t)
	})
	t.Run("a second Hello on one TLS connection is refused", func(t *testing.T) {
		python(t)
		id := "aiops-test/echoer-ok"
		home := pair(t, id)
		address := "127.0.0.1:" + freePort(t)
		start(t, "echoer_ok", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(home, id))
		r := rawTLS(t, address, home, id)
		r.hello(kernelHello())
		if _, err := r.helloTry(kernelHello()); status.Code(err) != codes.InvalidArgument || r.reason() != "protocol" {
			t.Fatalf("the second Hello of one TLS connection: %v (%q), want INVALID_ARGUMENT protocol", err, r.reason())
		}
	})

	t.Run("a Hello of the wrong kind", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			_, err := r.helloTry(&handshake.Hello{Majors: []uint32{0}, Kind: handshake.Kind_PLUGIN})
			if status.Code(err) != codes.InvalidArgument || r.reason() != "protocol" {
				tb.Fatalf("a Hello of kind PLUGIN: %v (%q), want INVALID_ARGUMENT protocol", err, r.reason())
			}
		}(t)
	})
	t.Run("a Hello over a bound", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			marker := strings.Repeat("z", 4096)
			_, err := r.helloTry(&handshake.Hello{Majors: []uint32{0}, Kind: handshake.Kind_KERNEL, Diagnostics: map[string]string{"sdk": marker}})
			if status.Code(err) != codes.ResourceExhausted || r.reason() != "bound" {
				tb.Fatalf("a Hello over the bound: %v (%q), want RESOURCE_EXHAUSTED bound", err, r.reason())
			}
			stop(tb, i)
			if log := i.logs.String(); strings.Contains(log, marker[:64]) {
				tb.Fatalf("the log of the plugin holds the content of the Hello:\n%s", log)
			}
		}(t)
	})
	t.Run("a session before Hello", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			r.session()
			_, err := r.stream.Recv()
			if status.Code(err) != codes.InvalidArgument || r.streamReason() != "protocol" {
				tb.Fatalf("a session before Hello: %v (%q), want INVALID_ARGUMENT protocol", err, r.streamReason())
			}
		}(t)
	})
	t.Run("no common major", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			answer := r.hello(&handshake.Hello{Majors: []uint32{7}, Kind: handshake.Kind_KERNEL})
			if len(answer.GetMajors()) != 1 || answer.GetMajors()[0] != 0 || answer.GetKind() != handshake.Kind_PLUGIN {
				tb.Fatalf("the answer: %v, want the majors [0] and kind PLUGIN", answer)
			}
			stop(tb, i)
			if log := i.logs.String(); !strings.Contains(log, "no common major") {
				tb.Fatalf("the log does not name the two lists:\n%s", log)
			}
		}(t)
	})
}

// TestPythonFrames is the frames of the session that the kernel side refuses to send.
func TestPythonFrames(t *testing.T) {
	t.Run("an unknown frame and a Ping", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			openSession(r)
			id := r.send(func(f *remotev0.KernelFrame) {})
			result := r.recv().GetResult()
			if result.GetStatus().GetCode() != uint32(codes.Unimplemented) || result.GetStatus().GetReason() != "unknown" || r.lastRe != id {
				tb.Fatalf("the answer to an unknown frame: %v, want UNIMPLEMENTED unknown answering %d", result, id)
			}
			ping(r)
		}(t)
	})
	t.Run("a second Open is refused and the session stays", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			openSession(r)
			id := r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: ident(1, 1)}}
			})
			if result := r.recv().GetResult(); result.GetStatus().GetCode() != uint32(codes.InvalidArgument) || result.GetStatus().GetReason() != "protocol" || r.lastRe != id {
				tb.Fatalf("a second Open: %v, want INVALID_ARGUMENT protocol answering %d", result, id)
			}
			ping(r)
		}(t)
	})
	t.Run("a Deactivate and an UpdateConfig of an activation not held", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "stamper_volatile")
			r := rawClient(tb, socket)
			openSession(r)
			other := ident(9, 9)
			r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: other}}
			})
			if result := r.recv().GetResult(); result.GetStatus().GetReason() != "protocol" {
				tb.Fatalf("a Deactivate of another activation: %v, want protocol", result)
			}
			r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: other, Config: []byte(`{}`)}}
			})
			if updated := r.recv().GetConfigUpdated(); updated.GetStatus().GetReason() != "protocol" {
				tb.Fatalf("an UpdateConfig of another activation: %v, want protocol", updated)
			}
			ping(r)
		}(t)
	})
	t.Run("the reader reads on while the kernel does not read", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			openSession(r)
			// The kernel sends its flood and reads nothing: the reader must go on reading, so
			// the answers come to a kernel that reads again (decision 19, its second note of
			// 2026-12-02, and the reading of G4-D16).
			for i := 0; i < 20; i++ {
				r.send(func(f *remotev0.KernelFrame) { f.Message = &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}} })
				r.send(func(f *remotev0.KernelFrame) {})
			}
			time.Sleep(300 * time.Millisecond)
			pongs, unknown := 0, 0
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && pongs+unknown < 2 {
				f, err := r.stream.Recv()
				if err != nil {
					break
				}
				switch {
				case f.GetPong() != nil:
					pongs++
				case f.GetResult() != nil:
					unknown++
				}
			}
			if pongs == 0 || unknown == 0 {
				tb.Fatalf("under the flood: %d Pongs and %d unknown Results, want at least one of each", pongs, unknown)
			}
			last := r.send(func(f *remotev0.KernelFrame) { f.Message = &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}} })
			for {
				f, err := r.stream.Recv()
				if err != nil {
					tb.Fatalf("the session ended after the flood: %v", err)
				}
				if f.GetPong() != nil && f.GetRe() == last {
					break
				}
			}
		}(t)
	})
}

// TestPythonActivation is the activation, its registrations and the routing of the calls.
func TestPythonActivation(t *testing.T) {
	t.Run("two contributions of one definition", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "misbehave", "AIOPS_MISBEHAVE=ok", "AIOPS_MISBEHAVE_CLASSES=2")
			conn := over(tb, socket)
			var names []string
			p := peer(tb, i.dir, activation(2, 1), nil)
			p.Register = func(ctx context.Context, r *remotev0.Register) error {
				names = append(names, r.GetContribution().GetName())
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, p); err != nil {
				tb.Fatalf("the handshake: %v", err)
			}
			if err := conn.Activate(ctx, "g", []byte(`{"name": "echo"}`)); err != nil {
				tb.Fatalf("the activation: %v", err)
			}
			if len(names) != 2 || names[0] == names[1] {
				tb.Fatalf("the registrations: %v, want two distinct names", names)
			}
			var one, two echoers.EchoReply
			if err := conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: "x"}, &one); err != nil {
				tb.Fatalf("the call of the first: %v", err)
			}
			if err := conn.Invoke(ctx, 2, echoPath, &echoers.EchoRequest{Msg: "x"}, &two); err != nil {
				tb.Fatalf("the call of the second: %v", err)
			}
			if one.GetResult() != names[0]+" x" || two.GetResult() != names[1]+" x" {
				tb.Fatalf("the two replies: %q and %q, want one per registration, %v", one.GetResult(), two.GetResult(), names)
			}
			err := conn.Invoke(ctx, 99, echoPath, &echoers.EchoRequest{Msg: "x"}, &one)
			if st := statusOf(err); st.Code != codes.FailedPrecondition || st.Reason != "inactive" {
				tb.Fatalf("a call for an unregistered effect: %v, want FAILED_PRECONDITION inactive", err)
			}
		}(t)
	})
	t.Run("two listeners at two stages, and a callback", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "probe_user")
			conn := over(tb, socket)
			var stages []string
			var registered []*remotev0.Register
			callbacks := 0
			p := peer(tb, i.dir, activation(3, 1), &registered)
			p.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) {
				var in probe.EchoRequest
				if err := proto.Unmarshal(cb.GetPayload(), &in); err != nil {
					return nil, err
				}
				callbacks++
				return proto.Marshal(&probe.EchoReply{Result: in.GetMsg()})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, p); err != nil {
				tb.Fatalf("the handshake: %v", err)
			}
			if err := conn.Activate(ctx, "g", []byte(`{"name": "probe-user"}`)); err != nil {
				tb.Fatalf("the activation: %v", err)
			}
			for _, r := range registered {
				if l := r.GetListener(); l != nil {
					stages = append(stages, l.GetStage())
				}
			}
			if len(stages) != 2 || stages[0] == stages[1] {
				tb.Fatalf("the listeners' stages: %v, want two", stages)
			}
			// The listener of each stage calls Echo through the callback envelope, raises
			// unless the answer is its word, and answers its call with that word, so a call
			// that returns the stage's word is the callback and the listener both having
			// arrived (ADR-041 decision 14; ADR-063 decision 51).
			for i, effect := range []uint64{2, 3} {
				var reply probe.EchoReply
				if err := conn.Invoke(ctx, effect, probePath, &probe.EchoRequest{Msg: "seen"}, &reply); err != nil {
					tb.Fatalf("the listener call of effect %d: %v", effect, err)
				}
				if reply.GetResult() != stages[i] {
					tb.Fatalf("the listener call of effect %d answered %q, want the word of its stage %q", effect, reply.GetResult(), stages[i])
				}
			}
			if callbacks != 2 {
				tb.Fatalf("%d callbacks arrived, want one from each stage", callbacks)
			}
		}(t)
	})
	t.Run("a Register the kernel refuses", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "misbehave", "AIOPS_MISBEHAVE=ok", "AIOPS_MISBEHAVE_CLASSES=257")
			r := rawClient(tb, socket)
			openSession(r)
			id := r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: ident(1, 1), Generation: "g", Config: []byte(`{"name": "echo"}`)}}
			})
			for i := 0; i < 256; i++ {
				register := r.recv()
				if register.GetRegister() == nil {
					tb.Fatalf("the registration %d is no Register", i+1)
				}
				answered := register.GetId()
				r.send(func(f *remotev0.KernelFrame) {
					f.Re = answered
					f.Message = &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}
				})
			}
			last := r.recv()
			if last.GetRegister() == nil {
				tb.Fatal("the 257th registration is no Register")
			}
			refusedID := last.GetId()
			r.send(func(f *remotev0.KernelFrame) {
				f.Re = refusedID
				f.Message = &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{
					Code: uint32(codes.ResourceExhausted), Reason: "bound", Message: "a registration over the bound of 256"}}}
			})
			activated := r.recv().GetActivated()
			if activated.GetStatus().GetCode() != uint32(codes.Unknown) || activated.GetStatus().GetMessage() != "a registration over the bound of 256" || r.lastRe != id {
				tb.Fatalf("the Activated: %v, want UNKNOWN with the refusal's text answering %d", activated, id)
			}
			ping(r)
		}(t)
	})
	t.Run("an Activate whose id another session holds", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			// Two connections on one Unix socket cannot be told apart (the peer string is
			// "unix:"), so the case runs in the TLS form, where each connection has its own
			// peer (G4-D48; reading 10 of the addition of 2026-12-01 under decision 35).
			id := "aiops-test/stamper-volatile"
			home := pair(tb, id)
			address := "127.0.0.1:" + freePort(tb)
			start(tb, "stamper_volatile", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(home, id))
			first, second := dial(tb, address, home, id), dial(tb, address, home, id)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			peered := peer(tb, filepath.Join(root(tb), "python", "tests", "plugins", "stamper_volatile"), activation(5, 1), nil)
			if err := first.Handshake(ctx, peered); err != nil {
				tb.Fatalf("the first handshake: %v", err)
			}
			if err := second.Handshake(ctx, peered); err != nil {
				tb.Fatalf("the second handshake: %v", err)
			}
			config := []byte(`{"name": "s", "note": "a", "suffix": "t"}`)
			if err := first.Activate(ctx, "g", config); err != nil {
				tb.Fatalf("the first activation: %v", err)
			}
			err := second.Activate(ctx, "g", config)
			if st := statusOf(err); st.Code != codes.InvalidArgument || st.Reason != "protocol" {
				tb.Fatalf("the second activation of one id: %v, want INVALID_ARGUMENT protocol", err)
			}
			if got := stamp(tb, first, ctx, "x"); got != "a t 1 x" {
				tb.Fatalf("the first session after the refusal answered %q", got)
			}
		}(t)
	})
}

// TestPythonUpdates is the hand-off of the committed config (ADR-034 S2b cases 2 and 9).
func TestPythonUpdates(t *testing.T) {
	t.Run("the whole config, and one activation", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "stamper_volatile")
			conn := over(tb, socket)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, peer(tb, i.dir, activation(6, 1), nil)); err != nil {
				tb.Fatalf("the handshake: %v", err)
			}
			if err := conn.Activate(ctx, "g", []byte(`{"name": "s", "note": "a", "suffix": "s"}`)); err != nil {
				tb.Fatalf("the activation: %v", err)
			}
			if before := stamp(tb, conn, ctx, "x"); before != "a s 1 x" {
				tb.Fatalf("the reply before the update: %q, want %q", before, "a s 1 x")
			}
			if err := conn.UpdateConfig(ctx, []byte(`{"name": "s", "note": "b", "suffix": "s"}`)); err != nil {
				tb.Fatalf("the update: %v", err)
			}
			if after := stamp(tb, conn, ctx, "x"); after != "b s 1 x" {
				tb.Fatalf("the reply after the update: %q, want %q, one activation", after, "b s 1 x")
			}
		}(t)
	})
	t.Run("a call in flight keeps its config", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			i, socket := unix(tb, "stamper_volatile")
			conn := over(tb, socket)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, peer(tb, i.dir, activation(7, 1), nil)); err != nil {
				tb.Fatalf("the handshake: %v", err)
			}
			if err := conn.Activate(ctx, "g", []byte(`{"name": "s", "note": "a", "suffix": "s"}`)); err != nil {
				tb.Fatalf("the activation: %v", err)
			}
			var slow stampers.StampReply
			done := make(chan error, 1)
			go func() { done <- conn.Invoke(ctx, 1, stampPath, &stampers.StampRequest{Body: "slow"}, &slow) }()
			time.Sleep(300 * time.Millisecond)
			if err := conn.UpdateConfig(ctx, []byte(`{"name": "s", "note": "b", "suffix": "s"}`)); err != nil {
				tb.Fatalf("the update: %v", err)
			}
			if err := <-done; err != nil {
				tb.Fatalf("the call in flight: %v", err)
			}
			if slow.GetResult() != "a s 1 slow" {
				tb.Fatalf("the call in flight answered %q, want the config it began with", slow.GetResult())
			}
			if next := stamp(tb, conn, ctx, "x"); next != "b s 1 x" {
				tb.Fatalf("the next call answered %q, want the committed config", next)
			}
		}(t)
	})
	t.Run("no hand-off is refused protocol", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "echoer_ok")
			r := rawClient(tb, socket)
			activateSession(r, "echoer-ok", `{"name": "echoer-ok"}`)
			r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: ident(1, 1), Config: []byte(`{}`)}}
			})
			updated := r.recv().GetConfigUpdated()
			if updated.GetStatus().GetCode() != uint32(codes.InvalidArgument) || updated.GetStatus().GetReason() != "protocol" {
				tb.Fatalf("an update with no hand-off: %v, want INVALID_ARGUMENT protocol", updated)
			}
		}(t)
	})
	t.Run("an error of config_updated ends the session", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			_, socket := unix(tb, "misbehave", "AIOPS_MISBEHAVE=volatile_fail")
			r := rawClient(tb, socket)
			activateSession(r, "echo", `{"name": "echo", "note": "a"}`)
			r.send(func(f *remotev0.KernelFrame) {
				f.Message = &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: ident(1, 1), Config: []byte(`{"name": "echo", "note": "b"}`)}}
			})
			updated := r.recv().GetConfigUpdated()
			if updated.GetStatus().GetCode() != uint32(codes.Unknown) || !strings.Contains(updated.GetStatus().GetMessage(), "no hand-off") {
				tb.Fatalf("an error of config_updated: %v, want UNKNOWN with its text", updated)
			}
		}(t)
	})
}

// TestPythonCount is the count of decision 31 at N=4.
func TestPythonCount(t *testing.T) {
	python(t)
	func(tb testing.TB) {
		i, socket := unix(tb, "misbehave", "AIOPS_MISBEHAVE=slow", "AIOPS_PYTHON_CALLS=4")
		conn := over(tb, socket)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := conn.Handshake(ctx, peer(tb, i.dir, activation(10, 1), nil)); err != nil {
			tb.Fatalf("the handshake: %v", err)
		}
		if err := conn.Activate(ctx, "g", []byte(`{"name": "echo"}`)); err != nil {
			tb.Fatalf("the activation: %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var reply echoers.EchoReply
				_ = conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: "x"}, &reply)
			}()
		}
		time.Sleep(300 * time.Millisecond)
		var reply echoers.EchoReply
		err := conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: "x"}, &reply)
		if st := statusOf(err); st.Code != codes.ResourceExhausted || st.Reason != "" {
			tb.Fatalf("call N+1: %v, want RESOURCE_EXHAUSTED with no reason", err)
		}
		wg.Wait()
		time.Sleep(time.Second) // a Ping and its Pong are the liveness check of decision 16
		if err := conn.Deactivate(ctx); err != nil {
			tb.Fatalf("the deactivation after the refusal: %v", err)
		}
	}(t)
}

// TestPythonExceptions is the table of G4-D17, read on the kernel side.
func TestPythonExceptions(t *testing.T) {
	for _, tc := range []struct {
		mode, message string
		code          codes.Code
		reason        string
		panic         bool // a panic crosses as INTERNAL, read as UNKNOWN and a text by the kernel side
	}{
		{"raise", "the plugin failed", codes.Unknown, "", false},
		{"cancel", "the call was cancelled", codes.Unknown, "", false},
		{"deadline", "the deadline of the call passed", codes.Unknown, "", false},
		{"base", "", codes.Internal, "", true},
		{"badstr", "", codes.Internal, "", true},
		{"surrogate", "not valid UTF-8", codes.Unknown, "", false},
		{"badresult", "", codes.Internal, "", true},
		{"huge", "", codes.ResourceExhausted, "bound", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			python(t)
			func(tb testing.TB) {
				i, socket := unix(tb, "misbehave", "AIOPS_MISBEHAVE="+tc.mode)
				conn := over(tb, socket)
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				p := peer(tb, i.dir, activation(11, 1), nil)
				p.Logs = func(_ context.Context, data []byte) { _, _ = i.logs.Write(data) } // the lines that crossed
				if err := conn.Handshake(ctx, p); err != nil {
					tb.Fatalf("the handshake: %v", err)
				}
				if err := conn.Activate(ctx, "g", []byte(`{"name": "echo"}`)); err != nil {
					tb.Fatalf("the activation: %v", err)
				}
				var reply echoers.EchoReply
				err := conn.Invoke(ctx, 1, echoPath, &echoers.EchoRequest{Msg: "x"}, &reply)
				st := statusOf(err)
				if tc.panic {
					// the kernel side reads INTERNAL as a plain error, so the status is UNKNOWN
					// here and the text and the log are what a case holds (ADR-041 decision 10)
					if (st.Code != codes.Unknown && st.Code != codes.Internal) || st.Reason != "" || st.Message == "" {
						tb.Fatalf("a panic: %v (%v), want INTERNAL or UNKNOWN with no reason and a text", err, st)
					}
					// The RPC can finish before os/exec copies the child's output.
					// Reap it first so the assertion sees the complete log.
					conn.Close()
					stop(tb, i)
					if log := i.logs.String(); !strings.Contains(log, "outside its contract") && !strings.Contains(log, "panicked") {
						tb.Fatalf("the log of the plugin does not hold the traceback of the panic:\n%s", log)
					}
					return
				}
				if st.Code != tc.code || st.Reason != tc.reason {
					tb.Fatalf("the status: %v (%v), want %v %q", err, st, tc.code, tc.reason)
				}
				if tc.message != "" && !strings.Contains(st.Message, tc.message) {
					tb.Fatalf("the text: %q, want it to hold %q", st.Message, tc.message)
				}
			}(t)
		})
	}
}

// TestPythonTLS is the TLS form of decision 23, and the identity of decision 21.
func TestPythonTLS(t *testing.T) {
	t.Run("mutual TLS and the log line", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			id := "aiops-test/stamper-volatile"
			home := pair(tb, id)
			address := "127.0.0.1:" + freePort(tb)
			i := start(tb, "stamper_volatile", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(home, id))
			conn := dial(tb, address, home, id)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, peer(tb, i.dir, activation(12, 1), nil)); err != nil {
				tb.Fatalf("the handshake over TLS: %v", err)
			}
			if err := conn.Activate(ctx, "g", []byte(`{"name": "s", "note": "a", "suffix": "t"}`)); err != nil {
				tb.Fatalf("the activation: %v", err)
			}
			if got := stamp(tb, conn, ctx, "x"); got != "a t 1 x" {
				tb.Fatalf("the call over TLS answered %q", got)
			}
			conn.Close()
			stop(tb, i)
			if log := i.logs.String(); !strings.Contains(log, "the kernel: name") || !strings.Contains(log, "fingerprint") {
				tb.Fatalf("the log of the plugin does not name the kernel it verified:\n%s", log)
			}
		}(t)
	})
	t.Run("another pair is refused", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			id := "aiops-test/stamper-volatile"
			home, other := pair(tb, id), pair(tb, id)
			address := "127.0.0.1:" + freePort(tb)
			i := start(tb, "stamper_volatile", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(home, id))
			client := files(other, id)
			client.Pin = files(home, id).Pin
			wantClientRefusal(tb, i, client)
		}(t)
	})
	for _, signer := range []string{"kernel", "instance"} {
		t.Run("a different certificate signed by the "+signer+" is refused", func(t *testing.T) {
			python(t)
			id := "aiops-test/stamper-volatile"
			home := pair(t, id)
			dir := credentials(home, id)
			signerDir := dir
			if signer == "kernel" {
				signerDir = filepath.Dir(files(home, id).Cert)
			}
			client := signedTestClient(t, home, id, signerDir)
			i := start(t, "stamper_volatile", net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), freePort(t)), "AIOPS_REMOTE_CREDENTIALS="+dir)
			wantClientRefusal(t, i, client)
		})
	}
	t.Run("an older kernel pair is refused after the renewal", func(t *testing.T) {
		python(t)
		func(tb testing.TB) {
			id := "aiops-test/stamper-volatile"
			old, renewed := pair(tb, id), pair(tb, id)
			address := "127.0.0.1:" + freePort(tb)
			first := start(tb, "stamper_volatile", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(old, id))
			conn := dial(tb, address, old, id)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := conn.Handshake(ctx, peer(tb, first.dir, activation(13, 1), nil)); err != nil {
				tb.Fatalf("the handshake before the renewal: %v", err)
			}
			conn.Close()
			// Renew only the kernel. The instance and its pin stay the same.
			stop(tb, first)
			cert, err := os.ReadFile(files(renewed, id).Cert)
			if err != nil {
				tb.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(credentials(old, id), "kernel.pem"), cert, 0o600); err != nil {
				tb.Fatal(err)
			}
			second := start(tb, "stamper_volatile", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(old, id))
			wantClientRefusal(tb, second, files(old, id))
			client := files(renewed, id)
			client.Pin = files(old, id).Pin
			conn, err = kernelside.Dial(ctx, address, client, proxytest.Short)
			if err != nil {
				tb.Fatalf("the new kernel pair: %v", err)
			}
			defer conn.Close()
			if err := conn.Handshake(ctx, peer(tb, second.dir, activation(14, 1), nil)); err != nil {
				tb.Fatalf("the handshake after the renewal: %v", err)
			}
		}(t)
	})
}

// The client must recognize the instance. A bad server pin or an unavailable
// process is not evidence of a refusal on the plugin side (ADR-041 decision 54).
func wantClientRefusal(t testing.TB, i *instance, client kernelside.Files) {
	t.Helper()
	before := len(i.logs.String())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := kernelside.Dial(ctx, i.address(), client, proxytest.Short)
	if err == nil {
		conn.Close()
		t.Fatal("the plugin accepted a different kernel pair")
	}
	if strings.Contains(err.Error(), "is not the pinned instance") {
		t.Fatalf("the client refused the instance before the plugin could check the kernel: %v", err)
	}
	for {
		log := i.logs.String()[before:]
		if strings.Contains(log, "accepted a Hello") {
			t.Fatal("the plugin accepted a Hello from a different kernel pair")
		}
		if strings.Contains(log, "CERTIFICATE_VERIFY_FAILED") {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no certificate refusal in the plugin log: %s (dial: %v)", log, err)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// stamp makes a Stamp call and returns its reply.
func stamp(t testing.TB, conn *kernelside.Conn, ctx context.Context, body string) string {
	t.Helper()
	var reply stampers.StampReply
	if err := conn.Invoke(ctx, 1, stampPath, &stampers.StampRequest{Body: body}, &reply); err != nil {
		t.Fatalf("the Stamp %q: %v", body, err)
	}
	return reply.GetResult()
}
