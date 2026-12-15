package remotehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// echo calls the callback Echo of the definition of the tests through the registry that
// u holds, with ctx, and sends its error on the channel it returns.
func (u *user) echo(ctx context.Context, payload []byte) <-chan error {
	u.mu.Lock()
	reg := u.reg
	u.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		out, err := reg.Echo(ctx, payload)
		if err == nil && string(out) != "pong" {
			err = fmt.Errorf("the answer %q, want pong", out)
		}
		done <- err
	}()
	return done
}

// The callback client of sdk/remotehost (ADR-041 decisions 8, 13 and 16; ADR-063
// decision 51 with the owner answers of 2026-11-30 on group 1, answer 13): a callback of
// the plugin is the session message Callback of its activation, with the definition,
// the method, the payload and, as timeout_ms, what is left of the deadline of the
// plugin's call, and the payload of the Result that answers it is the answer; a
// refusing Result is the error it reads as. A callback whose context has no deadline,
// and one over the bound of 4 MiB, are refused with no frame sent, and the session stays
// (decision 19: the SDKs apply the size bounds to what they send). A callback whose
// context is cancelled by the time it holds the lock of the stream's sends is refused
// with CANCELLED, context.Canceled in Go, and not sent (decision 10, its note of
// 2026-12-02). After Deactivate a callback is refused inactive.
func TestCallbacks(t *testing.T) {
	activated := func(t testing.TB) (*user, *scripted) {
		u := &user{}
		k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
		k.activateUser(`{"register":[],"listen":[]}`, ok)
		return u, k
	}
	callback := func(k *scripted) *remotev0.PluginFrame {
		k.t.Helper()
		f := k.recv()
		if f.GetCallback() == nil {
			k.t.Fatalf("the frame of a callback: %v", f)
		}
		return f
	}
	t.Run("a callback", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done := u.echo(ctx, []byte("ping"))
		f := callback(k)
		cb := f.GetCallback()
		if !proto.Equal(cb.GetActivation(), actID) || cb.GetDefinition() != "test@0.1" || cb.GetMethod() != "Echo" ||
			string(cb.GetPayload()) != "ping" || cb.Handle != nil || cb.GetTimeoutMs() > 3000 || cb.GetTimeoutMs() < 2000 {
			t.Errorf("the Callback: %v, want Echo of test@0.1 with what is left of 3 s", cb)
		}
		k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Run("a refused callback", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done := u.echo(ctx, []byte("ping"))
		f := callback(k)
		k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{
			Status: &remotev0.Status{Code: uint32(codes.PermissionDenied), Reason: remote.ReasonGateCheck9, Message: "test outside uses"}}}})
		var e *remote.Error
		if err := <-done; !errors.As(err, &e) || e.Code != codes.PermissionDenied || e.Reason != remote.ReasonGateCheck9 {
			t.Errorf("a refused callback returns %v, want gate-check-9", err)
		}
		k.ping()
	})
	t.Run("a callback with no deadline", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		if err := <-u.echo(context.Background(), []byte("ping")); err == nil || !errors.Is(err, errNoDeadline) {
			t.Errorf("a callback with no deadline: %v, want a refusal", err)
		}
		k.ping()
	})
	t.Run("a callback over 4 MiB", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var e *remote.Error
		if err := <-u.echo(ctx, make([]byte, remote.MessageBytes)); !errors.As(err, &e) || e.Code != codes.ResourceExhausted || e.Reason != remote.ReasonBound {
			t.Errorf("a callback over 4 MiB returns %v, want bound", err)
		}
		k.ping()
	})
	t.Run("a cancelled callback", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cancel()
		// The lock of the stream's sends is free and the context has ended, and a select
		// picks either at random, so about half of the callbacks hold the lock with their
		// context cancelled.
		for range 64 {
			if err := <-u.echo(ctx, []byte("ping")); !errors.Is(err, context.Canceled) {
				t.Errorf("a cancelled callback returns %v, want context.Canceled", err)
			}
		}
		k.ping()
	})
	t.Run("a callback after Deactivate", func(t *testing.T) {
		t.Parallel()
		u, k := activated(t)
		k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: actID}}})
		if f := k.recv(); f.GetDeactivated() == nil {
			t.Fatalf("the answer to Deactivate: %v", f)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := <-u.echo(ctx, []byte("ping")); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("a callback after Deactivate returns %v, want inactive", err)
		}
		k.ping()
	})
}

// A callback that waits for the lock of the stream's sends when its activation stops being
// ACTIVE is refused inactive and sends no Callback frame (ADR-041 decisions 9 and 10).
func TestCallbackWhileWaitingForSends(t *testing.T) {
	expectfail.Run(t, "a callback that waited for the lock of the stream's sends sends its frame after active was cleared", func(t testing.TB) {
		u := &user{}
		k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
		k.activateUser(`{"register":[],"listen":[]}`, ok)
		id, _ := idOf(actID)
		k.s.h.mu.Lock()
		a := k.s.h.acts[id]
		k.s.h.mu.Unlock()
		if a == nil {
			t.Fatal("the activation is not held")
		}
		a.s.sending <- struct{}{}
		released := false
		release := func() {
			if !released {
				released = true
				<-a.s.sending
			}
		}
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done := u.echo(ctx, []byte("ping"))
		eventually(t, "the callback that waits for the lock of the stream's sends", func() bool {
			return goroutines("remotehost.(*session).call(") > 0
		})
		// dispose clears active under a.mu before it ends the fibers.
		a.mu.Lock()
		a.active = false
		a.mu.Unlock()
		release()
		select {
		case err := <-done:
			if !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("the callback returns %v, want inactive", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the callback that waited for the lock of the stream's sends was not refused inactive; its Callback frame reached the scripted kernel")
		}
		k.ping()
	})
}

// The reader of a session goes on reading while a call of the plugin waits in a Send for
// the window of the transport, which the kernel opens only as it reads: it answers a
// Ping and hands a Result to the callback that waits for it, and a callback whose context
// ends while it waits for its turn to send returns then. A reader that waited for the
// send would stop reading, so the kernel's reader would wait in its own sends once they
// filled the plugin's window, and the session would be lost at the cut of a frame write
// (ADR-041 decision 16 and reading 9 of the addition of 2026-12-01 under decision 35),
// where decision 19 refuses the 65th callback with bound and keeps the session.
func TestReaderReadsWhileASendWaits(t *testing.T) {
	u := &user{}
	s := start(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}},
		env(filepath.Join(socketDir(t), "s.sock"), ""))
	// Windows of 64 KiB, which the kernel's transport does not grow, hold the plugin's
	// sends once the kernel reads nothing.
	cc := s.dial(t, nil, grpc.WithInitialWindowSize(1<<16), grpc.WithInitialConnWindowSize(1<<16))
	if _, err := hello(t, cc, kernelHello(0)); err != nil {
		t.Fatal(err)
	}
	k := s.session(t, cc)
	k.activateUser(`{"register":[],"listen":[]}`, ok)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	answered := u.echo(ctx, []byte("ping"))
	f := k.recv()
	if f.GetCallback() == nil {
		t.Fatalf("the frame of a callback: %v", f)
	}
	// Two callbacks of 1 MiB that the kernel does not read: the first fills the windows
	// and the second waits in its Send.
	for range 2 {
		u.echo(ctx, make([]byte, 1<<20))
	}
	eventually(t, "a callback that waits in a Send for the window", sending)
	late, lateCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer lateCancel()
	waits := u.echo(late, []byte("ping"))
	k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}}})
	k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
	select {
	case err := <-answered:
		if err != nil {
			t.Errorf("a callback answered while another waits in a Send: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("the Result of a callback, after a Ping, was not handed to it while another callback waits in a Send")
	}
	select {
	case err := <-waits:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a callback whose deadline passed while it waited for its turn to send: %v, want its deadline", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("a callback whose deadline passed while it waited for its turn to send has not returned")
	}
}

// The reader of a session keeps at most one answer of its own of each kind pending
// (ADR-041 decision 19, its second note of 2026-12-02): while a Pong waits to be sent, a
// Ping adds nothing and gets no Pong of its own, and while the Result of a frame of an
// unknown kind waits, another such frame adds nothing either. A kernel that sends Ping
// and frames of unknown kinds and reads nothing holds at most two answers of the plugin
// process, and the session stays.
func TestReaderKeepsOneAnswerOfEachKind(t *testing.T) {
	u := &user{}
	s := start(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}},
		env(filepath.Join(socketDir(t), "s.sock"), ""))
	cc := s.dial(t, nil, grpc.WithInitialWindowSize(1<<16), grpc.WithInitialConnWindowSize(1<<16))
	if _, err := hello(t, cc, kernelHello(0)); err != nil {
		t.Fatal(err)
	}
	k := s.session(t, cc)
	k.activateUser(`{"register":[],"listen":[]}`, ok)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	answered := u.echo(ctx, []byte("ping"))
	f := k.recv()
	if f.GetCallback() == nil {
		t.Fatalf("the frame of a callback: %v", f)
	}
	// Two callbacks of 1 MiB that the kernel does not read: the first fills the
	// windows and the second waits in its Send, so each answer of the reader waits.
	for range 2 {
		u.echo(ctx, make([]byte, 1<<20))
	}
	eventually(t, "a callback that waits in a Send for the window", sending)
	var ping, other uint64
	for i := range 100 {
		p := k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}}})
		unknown := &remotev0.KernelFrame{}
		unknown.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 30, protowire.BytesType), []byte("a later kind")))
		o := k.send(unknown)
		if i == 0 {
			ping, other = p, o
		}
	}
	// The reader hands the Result of the first callback to it once it has read every
	// frame before.
	k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
	select {
	case err := <-answered:
		if err != nil {
			t.Fatalf("a callback answered while another waits in a Send: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the Result of a callback was not handed to it while another callback waits in a Send")
	}
	// The goroutines of the answers of the reader. The compiler may inline reply into
	// read, which names its function literal read.(*session).reply.func1.
	answers := func() int { return goroutines("(*session).reply.func") }
	if n := answers(); n > 2 {
		t.Errorf("%d answers of the reader wait to be sent, want a Pong and a Result unknown at most", n)
	}
	for range 2 {
		if n := len(k.recv().GetCallback().GetPayload()); n != 1<<20 {
			t.Fatalf("the frame of a callback of 1 MiB: %d bytes of payload", n)
		}
	}
	for range 2 {
		if f := k.recv(); !(f.GetPong() != nil && f.GetRe() == ping) &&
			!(statusIs(f.GetResult().GetStatus(), codes.Unimplemented, remote.ReasonUnknown) && f.GetRe() == other) {
			t.Errorf("an answer of the reader: %v, want the Pong of the first Ping and the Result unknown of the first frame of an unknown kind", f)
		}
	}
	eventually(t, "the send of the answers of the reader", func() bool { return answers() == 0 })
	k.ping()
}

// sending says whether a frame of a session waits in a Send of its stream for the window
// of the transport. The compiler may inline write, which names its function literal
// after the function it is inlined into and write.
func sending() bool {
	return goroutines("(*session).write.func", "transport.(*writeQuota).get(") > 0
}

// goroutines counts the goroutines whose stack holds each of calls.
func goroutines(calls ...string) int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if !slices.ContainsFunc(calls, func(c string) bool { return !strings.Contains(g, c) }) {
			n++
		}
	}
	return n
}

// A callback that waits for its turn to send, while another waits in a Send for the
// window of the transport, carries as timeout_ms what is left of the deadline of its
// context when it is sent, rounded up (ADR-041 decision 16, reading 6 of the addition of
// 2026-12-01 under decision 35): the kernel runs the callback for timeout_ms, so it must
// not outlast the plugin's own call. The callback is sent only once the kernel reads the
// frames before it, so what is left when the kernel begins to read bounds its timeout_ms,
// whatever the time the frames take; the callback waits 50 ms before that.
func TestCallbackTimeoutWhenSent(t *testing.T) {
	u := &user{}
	s := start(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}},
		env(filepath.Join(socketDir(t), "s.sock"), ""))
	cc := s.dial(t, nil, grpc.WithInitialWindowSize(1<<16), grpc.WithInitialConnWindowSize(1<<16))
	if _, err := hello(t, cc, kernelHello(0)); err != nil {
		t.Fatal(err)
	}
	k := s.session(t, cc)
	k.activateUser(`{"register":[],"listen":[]}`, ok)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Two callbacks of 1 MiB that the kernel does not read: the first waits for its
	// Result and the second waits in its Send.
	for range 2 {
		u.echo(ctx, make([]byte, 1<<20))
	}
	eventually(t, "a callback that waits in a Send for the window", sending)
	deadline, _ := ctx.Deadline()
	u.echo(ctx, []byte("ping"))
	eventually(t, "a callback that waits for its turn to send", func() bool { return goroutines("remotehost.(*session).call(") >= 3 })
	time.Sleep(50 * time.Millisecond)
	read := time.Now()
	for range 2 {
		if f := k.recv(); len(f.GetCallback().GetPayload()) != 1<<20 {
			t.Fatalf("the frame of a callback of 1 MiB: %d bytes of payload", len(f.GetCallback().GetPayload()))
		}
	}
	f := k.recv()
	if left := deadline.Sub(read); f.GetCallback() == nil || time.Duration(f.GetCallback().GetTimeoutMs())*time.Millisecond >= left+time.Millisecond {
		t.Errorf("the callback that waited for its turn to send: %v, want timeout_ms within %v, what was left when the kernel began to read", f, left)
	}
}

// A frame of the plugin whose context ends while its own Send waits for the window of
// the transport, which a kernel that reads nothing never opens, gives up then, and the
// frame stays queued in the transport: a callback returns the error of its context, as
// one that ends before its send does (ADR-041 decision 10, its note of 2026-12-02), and a
// later Result for it is dropped; and the disposer of a registration returns by its
// dispose deadline, 10 s in a plugin process, so the fiber that disposes it ends. The
// session stays, and once the kernel reads, the frames arrive.
func TestSendsEndWithTheirContexts(t *testing.T) {
	// setup starts the host of u on a session whose stream lasts for, activates u with
	// config, answering each Register ok, waits for the child of u, when config names one,
	// to be ACTIVE, and has a callback of 1 MiB that the kernel does not read take the
	// write quota of the stream, with its Send returned, so that the next Send waits for
	// the window.
	setup := func(t testing.TB, u *user, config string, regs int, lasts time.Duration) (*scripted, <-chan error) {
		s := start(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}},
			env(filepath.Join(socketDir(t), "s.sock"), ""))
		cc := s.dial(t, nil, grpc.WithInitialWindowSize(1<<16), grpc.WithInitialConnWindowSize(1<<16))
		if _, err := hello(t, cc, kernelHello(0)); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), lasts)
		t.Cleanup(cancel)
		st, err := remotev0.NewRemoteClient(cc).Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		k := &scripted{t: t, s: s, cc: cc, st: st, end: cancel}
		for got := len(k.activateUser(config, ok)); got < regs; got++ { // a child may register after Activated
			f := k.recv()
			k.send(&remotev0.KernelFrame{Re: f.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
		}
		if regs > 0 {
			eventually(t, "the child's mount", func() bool { u.mu.Lock(); defer u.mu.Unlock(); return u.child != nil })
			if err := u.child.Await(ctx); err != nil {
				t.Fatal(err)
			}
			if st, err := u.child.State(ctx); st != kernel.Active || err != nil {
				t.Fatalf("the child fiber is %v (%v), want ACTIVE", st, err)
			}
		}
		quota := u.echo(ctx, make([]byte, 1<<20))
		id, _ := idOf(actID)
		eventually(t, "the Send of a callback of 1 MiB", func() bool {
			s.h.mu.Lock()
			a := s.h.acts[id]
			s.h.mu.Unlock()
			if a == nil {
				return false
			}
			a.s.mu.Lock()
			defer a.s.mu.Unlock()
			return len(a.s.pending) == 1 && len(a.s.sending) == 0
		})
		return k, quota
	}
	// answer reads the callback of 1 MiB and the frame after it, which want checks, and
	// answers both, the callback with pong.
	answer := func(k *scripted, quota <-chan error, want func(*remotev0.PluginFrame) bool) {
		big := k.recv()
		if len(big.GetCallback().GetPayload()) != 1<<20 {
			k.t.Fatalf("the frame of a callback of 1 MiB: %d bytes of payload", len(big.GetCallback().GetPayload()))
		}
		next := k.recv()
		if !want(next) {
			k.t.Errorf("the frame queued in the transport: %v", next)
		}
		k.send(&remotev0.KernelFrame{Re: next.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
		k.send(&remotev0.KernelFrame{Re: big.GetId(), Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}, Payload: []byte("pong")}}})
		if err := <-quota; err != nil {
			k.t.Errorf("the callback of 1 MiB: %v", err)
		}
		k.ping()
	}
	t.Run("a callback", func(t *testing.T) {
		u := &user{}
		k, quota := setup(t, u, `{"register":[],"listen":[]}`, 0, 10*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		select {
		case err := <-u.echo(ctx, []byte("ping")):
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 1500*time.Millisecond {
				t.Errorf("a callback whose deadline passed in its Send: %v after %v, want its deadline within 1.5s", err, took)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("a callback whose deadline of 300ms passed in its Send has not returned after 3s")
		}
		answer(k, quota, func(f *remotev0.PluginFrame) bool { return string(f.GetCallback().GetPayload()) == "ping" })
	})
	t.Run("an Unregister", func(t *testing.T) {
		u := &user{}
		k, quota := setup(t, u, `{"register":[],"listen":[],"child":"c"}`, 1, time.Minute)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := u.child.Dispose(ctx); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		for st, err := u.child.State(ctx); st == kernel.Active || st == kernel.Unloading; st, err = u.child.State(ctx) {
			if err != nil || time.Since(start) > 12*time.Second {
				t.Fatalf("the child fiber is %v (%v) %v after its disposal, past the dispose deadline of 10s", st, err, time.Since(start))
			}
			time.Sleep(10 * time.Millisecond)
		}
		answer(k, quota, func(f *remotev0.PluginFrame) bool {
			return proto.Equal(f.GetUnregister(), &remotev0.Unregister{Activation: actID, EffectId: 1})
		})
	})
}

// heldSend is a stream whose Send closes entered once it has its frame and reads the
// frame only once release is closed: the Send of the transport may read a frame until it
// returns, and grpc-go's SendMsg says that it is not safe to modify the message after
// the call.
type heldSend struct {
	grpc.BidiStreamingServer[remotev0.KernelFrame, remotev0.PluginFrame]
	entered, release chan struct{}
	sent             chan []byte
}

func (s *heldSend) Send(f *remotev0.PluginFrame) error {
	close(s.entered)
	<-s.release
	b, err := proto.Marshal(f)
	s.sent <- b
	return err
}

// A callback whose context ends while its Send waits returns while that Send may still
// read its frame, so the frame holds the payload and the handle as the callback had
// them: what the caller writes into them once the callback has returned does not reach
// the kernel. The test cancels the context of the callback once its Send has the frame.
func TestCallbackFrameOwnsItsBytes(t *testing.T) {
	st := &heldSend{entered: make(chan struct{}), release: make(chan struct{}), sent: make(chan []byte, 1)}
	a := &activation{s: &session{s: st, sending: make(chan struct{}, 1), pending: map[uint64]chan *remotev0.Result{}, done: make(chan struct{})}, active: true}
	payload, handle := []byte("payload"), []byte("handle")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	returned := make(chan error, 1)
	go func() {
		_, err := a.Callback(ctx, "echoers", "Echo", payload, handle)
		returned <- err
	}()
	select {
	case <-st.entered:
	case err := <-returned:
		t.Fatalf("a callback returned %v before its Send", err)
	}
	cancel()
	select {
	case err := <-returned:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a callback whose context was cancelled in its Send: %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a callback whose context was cancelled in its Send has not returned after 10s")
	}
	copy(payload, "PAYLOAD")
	copy(handle, "HANDLE")
	close(st.release)
	var f remotev0.PluginFrame
	select {
	case b := <-st.sent:
		if err := proto.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the Send of the callback has not read its frame after 10s")
	}
	if c := f.GetCallback(); string(c.GetPayload()) != "payload" || string(c.GetHandle()) != "handle" {
		t.Errorf("the frame sent: payload %q and handle %q, want %q and %q as the callback had them", c.GetPayload(), c.GetHandle(), "payload", "handle")
	}
}

// fill is the length n for which the frame that frame(n) returns, with no id, is at the
// bound as encoded.
func fill(t testing.TB, frame func(n int) *remotev0.PluginFrame) int {
	t.Helper()
	n := remote.MessageBytes
	for range 4 {
		n += remote.MessageBytes - proto.Size(frame(n))
	}
	if proto.Size(frame(n)) != remote.MessageBytes {
		t.Fatalf("no frame of %d bytes", remote.MessageBytes)
	}
	return n
}

// A Register and a Callback whose frame is at the bound of 4 MiB before its id is set
// are over it with the id that they are sent with: each is refused with bound and not
// sent, and the session stays (ADR-041 decision 19, its note of 2026-12-01: sdk/remotehost
// sends no Register and no Callback over the bound).
func TestFramesAtTheBound(t *testing.T) {
	bound := func(err error) bool {
		var e *remote.Error
		return errors.As(err, &e) && e.Code == codes.ResourceExhausted && e.Reason == remote.ReasonBound
	}
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		{"a callback", func(t testing.TB) {
			n := fill(t, func(n int) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: actID, Definition: "test@0.1", Method: "Echo",
					Payload: make([]byte, n), TimeoutMs: 3000}}}
			})
			u := &user{}
			k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			k.activateUser(`{"register":[],"listen":[]}`, ok)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := <-u.echo(ctx, make([]byte, n)); !bound(err) {
				t.Errorf("a callback whose frame is 4 MiB before its id returns %v, want bound", err)
			}
			k.ping()
		}},
		{"a registration", func(t testing.TB) {
			n := fill(t, func(n int) *remotev0.PluginFrame {
				return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: actID, EffectId: 1, Definition: "test@0.1",
					Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "big", Spec: make([]byte, n)}}}}}
			})
			registered := make(chan error, 1)
			p := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(testKey)},
				Apply: func(c *kernel.Context, _ any) error {
					registered <- testKey.Of(c).s.Register(c, remote.Registration{Definition: "test@0.1", Name: "big", Spec: make([]byte, n)}, func(s string) string { return s })
					return nil
				}})
			k := openSession(t, &host{plugin: p, version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			if regs := k.activateUser(`{}`, ok); len(regs) != 0 {
				t.Errorf("a registration whose frame is 4 MiB before its id sent %d frames", len(regs))
			}
			if err := <-registered; !bound(err) {
				t.Errorf("a registration whose frame is 4 MiB before its id returns %v, want bound", err)
			}
			k.ping()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}
