// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// kernelConfig is the kernel.Config of a plugin process (the addition of 2026-11-30
// under ADR-041 decision 35, answer 12): the release's limits for the kernel process, a
// load, a drain and a dispose deadline of 10 s each (dist/limits.yaml) and the numbers
// that the file leaves to the launcher's defaults (boot.DefaultLimits), so that the
// plugin's Apply has in its own process the load deadline it has in the kernel process
// (ADR-041 decision 16). The log handler writes where the host logs. Each key that an adapter provides and that is bound on the provider side is
// bound to the adapter's fiber, and each key that the plugin injects and that is bound
// on the consumer side to the plugin, the one consumer in its process.
func (h *host) kernelConfig() kernel.Config {
	c := kernel.Config{
		LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: 256, EventWindow: 1024, ObserverQueue: 65536, OwnerInbox: 256, TerminalLimit: 256,
		LogHandler: h.log.Handler(), Providers: kernel.Bindings{}, Consumers: kernel.Bindings{},
	}
	for i, p := range h.providers {
		if provider, _, _ := kernel.KeyClasses(h.adapters[i].Key()); provider {
			c.Providers[h.adapters[i].Key()] = []kernel.Plugin{p}
		}
	}
	for _, d := range h.plugin.Inject {
		if _, consumer, ok := kernel.KeyClasses(d.Key()); ok && consumer {
			c.Consumers[d.Key()] = []kernel.Plugin{h.plugin}
		}
	}
	return c
}

// session is the session of one connection (ADR-041 decisions 4 to 9): the kernel's
// frames in, the plugin's frames out, and at most one activation.
type session struct {
	h *host
	s grpc.BidiStreamingServer[remotev0.KernelFrame, remotev0.PluginFrame]
	// work holds Open, Activate, UpdateConfig and Deactivate, in order. A kernel sends
	// one at a time; one that sends more than its room while Apply runs stalls the
	// reader of its own session.
	work chan *remotev0.KernelFrame

	// sending is the lock of the stream's sends and of next, a channel of one, so that a
	// call gives up its wait for it when its context ends. A Send holds it while it waits
	// for the window of the transport, which the kernel opens only as it reads, so the
	// reader never waits for it: the reader's own frames go out on goroutines of their own,
	// replies, and a Result reaches its call under mu alone. A reader that waited for a
	// send would stop reading, and the kernel's reader, whose sends wait for the plugin's
	// window in turn, too (reading 9 of the addition of 2026-12-01 under ADR-041 decision
	// 35).
	sending chan struct{}
	next    uint64                           // the id of the last frame the plugin sent
	replies sync.WaitGroup                   // the reader's own frames, Pong and Result, in flight
	pong    atomic.Bool                      // a Pong waits to be sent
	unknown atomic.Bool                      // a Result unknown waits to be sent
	mu      sync.Mutex                       // guards pending
	pending map[uint64]chan *remotev0.Result // the frames that wait for a Result, by id
	done    chan struct{}                    // closed when the reader has ended
	ctx     context.Context                  // ends when the reader has ended, and with it each wait of a step

	open      *remotev0.ActivationId // the activation of Open, nil before it
	act       *activation            // the activation of Activate, nil before it and after its dispose
	activated bool                   // set by the Activate that mounts act; its dispose leaves it set
}

// serve runs the session until the kernel ends it, says Bye or the connection is lost.
// The frames that change the activation run in order on a goroutine of their own, so
// that the reader goes on answering Ping while the plugin's Apply runs. When the session
// ends its activation ends with it, with or without a Deactivate (decision 9): the end
// of the reader ends the wait of a step of Activate or UpdateConfig, whose code of the
// plugin may never return, so the changes drain and the activation is disposed of, from a
// deferred call, whatever ends that goroutine (the owner answers of 2026-12-05, answer 1,
// under ADR-041 decision 35).
func (ss *session) serve() error {
	ctx, end := context.WithCancel(ss.s.Context())
	ss.ctx = ctx
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ss.dispose()
		for f := range ss.work {
			ss.change(f)
		}
	}()
	err := ss.read()
	end()
	close(ss.done)
	close(ss.work)
	<-done
	ss.replies.Wait()
	return err
}

// read reads the kernel's frames until the session ends.
func (ss *session) read() error {
	for {
		f, err := ss.s.Recv()
		if err != nil {
			return ss.h.ended(ss.s.Context(), err)
		}
		switch m := f.GetMessage().(type) {
		case *remotev0.KernelFrame_Ping:
			ss.reply(&ss.pong, &remotev0.PluginFrame{Re: f.GetId(), Message: &remotev0.PluginFrame_Pong{Pong: &remotev0.Pong{}}})
		case *remotev0.KernelFrame_Bye:
			s := statusOf(m.Bye.GetStatus())
			ss.h.log.Info("the kernel ended the session", "code", s.Code.String(), "reason", s.Reason, "message", s.Message)
			return nil
		case *remotev0.KernelFrame_Result:
			ss.deliver(f)
		case *remotev0.KernelFrame_Open, *remotev0.KernelFrame_Activate, *remotev0.KernelFrame_UpdateConfig, *remotev0.KernelFrame_Deactivate:
			ss.work <- f
		default:
			ss.reply(&ss.unknown, result(f.GetId(), remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "a frame of a kind that this plugin does not know"}))
		}
	}
}

// change applies one frame that changes the session or its activation.
func (ss *session) change(f *remotev0.KernelFrame) {
	switch m := f.GetMessage().(type) {
	case *remotev0.KernelFrame_Open:
		if _, ok := idOf(m.Open.GetActivation()); !ok || ss.open != nil {
			ss.send(result(f.GetId(), protocol("an Open that is not the first, or whose activation id is not 16 bytes and an epoch")))
			return
		}
		ss.open = m.Open.GetActivation()
		ss.send(&remotev0.PluginFrame{Re: f.GetId(), Message: &remotev0.PluginFrame_Identify{Identify: ss.h.identify()}})
	case *remotev0.KernelFrame_Activate:
		st := wireStatus(ss.activate(m.Activate))
		// A status of error ends the session, so the lines of the step go first.
		ss.h.logs.flush()
		ss.send(&remotev0.PluginFrame{Re: f.GetId(), Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{
			Activation: m.Activate.GetActivation(), Status: st}}})
	case *remotev0.KernelFrame_UpdateConfig:
		st := wireStatus(ss.update(m.UpdateConfig))
		ss.h.logs.flush() // as before an Activated
		ss.send(&remotev0.PluginFrame{Re: f.GetId(), Message: &remotev0.PluginFrame_ConfigUpdated{ConfigUpdated: &remotev0.ConfigUpdated{
			Activation: m.UpdateConfig.GetActivation(), Status: st}}})
	case *remotev0.KernelFrame_Deactivate:
		if ss.act == nil || !sameID(m.Deactivate.GetActivation(), ss.open) {
			ss.send(result(f.GetId(), protocol("a Deactivate of an activation that this session does not hold")))
			return
		}
		ss.dispose()
		ss.send(&remotev0.PluginFrame{Re: f.GetId(), Message: &remotev0.PluginFrame_Deactivated{
			Deactivated: &remotev0.Deactivated{Activation: m.Deactivate.GetActivation()}}})
	}
}

// activate mounts the fibers of the activation, with the config of m for the plugin's,
// and returns the status that Activated carries: OK once the plugin's Apply has
// returned, or the error that refused the config or that Apply returned. The key of each
// adapter lives in a realm of the activation's own, where the adapter's fiber provides
// it for this activation and the plugin's fiber resolves it, so that two activations of
// one process, as a reconnect that overlaps the session it replaces, never share one.
// The kernel package keeps the address of a key in each realm for the life of the
// process, so the labels of those realms are taken from the ones that ended activations
// gave back, or made when none is free: the labels of the process are as many as the
// activations that ran at once. A session has one activation (ADR-041 decision 5), so an
// Activate after the Deactivate of the first is a second Activate. An Activate whose id an
// activation of another session holds, from its Activate to the end of its dispose, is
// refused protocol, and that activation stays (the owner answers of 2026-12-04 on group 1,
// under decision 35). On of a gate of an adapter with hooks crosses as a Register of the
// activation (listen).
func (ss *session) activate(m *remotev0.Activate) remote.Status {
	id, ok := idOf(m.GetActivation())
	if ss.open == nil || ss.activated || !ok || !sameID(m.GetActivation(), ss.open) {
		return protocol("an Activate before Open, after an Activate, or of another activation than Open's")
	}
	raw, err := config(m.GetConfig())
	if err != nil {
		return protocol("an Activate whose config is not one JSON value in UTF-8: %v", err)
	}
	h := ss.h
	a := &activation{id: id, s: ss, active: true, targets: map[uint64]registered{}}
	h.mu.Lock()
	if h.acts[id] != nil {
		h.mu.Unlock()
		return protocol("an Activate of the activation %v, which another session holds", id)
	}
	h.acts[id] = a
	if n := len(h.realms); n > 0 {
		a.realms, h.realms = h.realms[n-1], h.realms[:n-1]
	} else {
		for _, ad := range h.adapters {
			a.realms = append(a.realms, kernel.NewLabel(ad.Definition()))
		}
	}
	h.mu.Unlock()
	ss.act, ss.activated = a, true
	h.logs.hold(a)
	realm := h.root.Context()
	for i, ad := range h.adapters {
		if ad.Key() != nil {
			realm = realm.Isolate(ad.Key(), a.realms[i])
		}
	}
	realm = realm.Intercept(gate.ElsewhereKey, gate.Elsewhere(a.listen))
	ctx, cancel := context.WithTimeout(ss.ctx, 2*h.kernelConfig().LoadDeadline)
	defer cancel()
	for i, ad := range h.adapters {
		p := h.providers[i]
		what := "the adapter of " + ad.Definition()
		p.Apply = func(c *kernel.Context, _ any) error {
			return h.guard("the Provide of "+what, func() error { return read(ad.Provide(c, a)) })
		}
		f := realm.Plugin(p, nil)
		a.fibers = append(a.fibers, f)
		if err := active(ctx, f, what); err != nil {
			return h.status(ctx, what, err)
		}
	}
	a.plugin = realm.Plugin(h.guarded(), raw)
	a.fibers = append(a.fibers, a.plugin)
	return h.status(ctx, "the plugin", active(ctx, a.plugin, "the plugin"))
}

// update commits the config of m, the committed config whole, on the fiber of the
// activation through the plugin's own hand-off, and returns the status that
// ConfigUpdated carries (ADR-041 decisions 31, 59 and 63; ADR-063 decision 49; ADR-034,
// S2b part, point 16). Apply is not called again, and a config that Decode refuses
// retains nothing and is the error. An update for a plugin with no hand-off, whose
// manifest marks no path volatile, and one for an activation that the session does not
// hold ACTIVE on the wire, are refused protocol. The commit runs the plugin's Decode and
// its hand-off, which watch no context, so it runs on a goroutine of its own, and the
// step waits for it no longer than its context, twice the load deadline, or the end of
// the session: the status is then the row of that context, and a commit that has not
// returned stays behind (decisions 9 and 16). The commit runs under guard, so a hand-off
// that calls runtime.Goexit is read as its panic, and a panic of the hand-off, which the
// kernel of the process recovers and Fiber.Commit returns as a *kernel.PanicError, is
// logged with its value and answered as guard answers a panic, INTERNAL with no reason
// (the second owner answers of 2026-12-04, answers 1 and 2, under decision 35).
func (ss *session) update(m *remotev0.UpdateConfig) remote.Status {
	a := ss.act
	if a == nil || a.plugin == nil || !sameID(m.GetActivation(), ss.open) {
		return protocol("an UpdateConfig of an activation that this session does not hold")
	}
	if !ss.h.volatile {
		return protocol("an UpdateConfig for a plugin with no hand-off: its manifest marks no path volatile")
	}
	raw, err := config(m.GetConfig())
	if err != nil {
		return protocol("an UpdateConfig whose config is not one JSON value in UTF-8: %v", err)
	}
	ctx, cancel := context.WithTimeout(ss.ctx, 2*ss.h.kernelConfig().LoadDeadline)
	defer cancel()
	committed := make(chan error, 1)
	go func() {
		committed <- ss.h.guard("the plugin's hand-off", func() error {
			err := a.plugin.Commit(ctx, raw)
			if p, ok := err.(*kernel.PanicError); ok {
				ss.h.log.Error("the code of the plugin panicked", "in", "the plugin's hand-off", "panic", fmt.Sprint(p.Value))
				return panicked("the plugin's hand-off")
			}
			return read(err)
		})
	}()
	select {
	case err = <-committed:
	case <-ctx.Done():
		err = ctx.Err()
	}
	return ss.h.status(ctx, "the plugin", err)
}

// config reads b, the config of an Activate or an UpdateConfig, one JSON value in UTF-8
// (ADR-041 decision 8), as the parsed tree that a Decode reads in the kernel process
// (sdk/plugin, its package documentation): a number is an int64 when it is an integer and
// a float64 otherwise, so that an integer keeps every digit and the integer fields of a
// plugin made with plugin.Define decode, as in the kernel process. Bytes after the value
// are refused, and so are bytes that are not valid UTF-8, which encoding/json would read
// inside a string as U+FFFD, a config that the kernel did not send.
func config(b []byte) (any, error) {
	if !utf8.Valid(b) {
		return nil, errors.New("bytes that are not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("bytes after the JSON value")
	}
	return exact(v), nil
}

// exact turns each json.Number in v, a tree decoded with json.Decoder.UseNumber, into an
// int64 when it is one and a float64 otherwise, as sdk/plugin does for a configSchema.
func exact(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k, e := range x {
			x[k] = exact(e)
		}
	case []any:
		for i, e := range x {
			x[i] = exact(e)
		}
	}
	return v
}

// guarded is the plugin whose Apply and Decode run under guard, the same entry, so that a
// panic of either is answered INTERNAL (the owner answers of 2026-12-04 on group 1, under
// ADR-041 decision 35), and the error of each is read there (read). Its hand-off, which
// the kernel of the process calls, is read where update commits.
func (h *host) guarded() kernel.Plugin {
	p := h.plugin
	if apply := p.Apply; apply != nil {
		p.Apply = func(c *kernel.Context, cfg any) error {
			return h.guard("the plugin's Apply", func() error { return read(apply(c, cfg)) })
		}
	}
	if decode := p.Decode; decode != nil {
		p.Decode = func(raw any) (v any, err error) {
			err = h.guard("the plugin's Decode", func() (err error) { v, err = decode(raw); return read(err) })
			return v, err
		}
	}
	return p
}

// guard runs f, the code of the plugin what, on a goroutine of its own, waits for it and
// recovers its panic: the value and the stack go to the log, and the error is a panicked,
// which status answers with INTERNAL and no reason, the row of ADR-041 decision 10 for a
// panic. Code that calls runtime.Goexit, which is no panic and ends the goroutine that
// runs it, is read as a panic of that code, its stack in the log (the second owner answers
// of 2026-12-04, answer 1, under decision 35): it ends the goroutine of guard alone, so
// the goroutine that waits, the kernel's worker, one of the session or that of a call,
// goes on.
func (h *host) guard(what string, f func() error) error {
	done := make(chan error, 1)
	go func() {
		goexit := true
		defer func() {
			if v := recover(); v != nil {
				h.log.Error("the code of the plugin panicked", "in", what, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
				done <- panicked(what)
			} else if goexit {
				h.log.Error("the code of the plugin called runtime.Goexit", "in", what, "stack", string(debug.Stack()))
				done <- panicked(what)
			}
		}()
		err := f()
		goexit = false
		done <- err
	}()
	return <-done
}

// panicked is the error of the code of the plugin, what, that panicked.
type panicked string

func (p panicked) Error() string { return string(p) + " panicked" }

// read is err, the error of a step's code of the plugin, the plugin's Apply or Decode, an
// adapter's Provide or the commit of the plugin's hand-off, as guard reads it on the
// goroutine of that code: its text, and what status reads of it, whether it holds a
// panicked and whether it is context.Canceled or context.DeadlineExceeded, in an error
// that calls no method of err. So no code of the plugin runs outside guard: neither the
// goroutine of the session's changes, which reads the status of the step, nor the kernel
// of the process, which reads the text of the error of an Apply and of a Provide, calls a
// method of err, and one that panics or calls runtime.Goexit is read by guard as a panic
// of the code that returned err (the owner answers of 2026-12-05, answer 1, under ADR-041
// decision 35).
func read(err error) error {
	if err == nil {
		return nil
	}
	r := &readErr{text: err.Error()}
	var p panicked
	if errors.As(err, &p) {
		r.holds = append(r.holds, p)
	}
	for _, c := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, c) {
			r.holds = append(r.holds, c)
		}
	}
	return r
}

// readErr is an error that read read: its text, and the errors that it holds.
type readErr struct {
	text  string
	holds []error
}

func (r *readErr) Error() string   { return r.text }
func (r *readErr) Unwrap() []error { return r.holds }

// status is the status that err, the error of the activation of the fiber of what or of
// its commit within ctx, crosses as in Activated or ConfigUpdated, read on the goroutine
// of the session's changes: the plugin's own error, UNKNOWN with the whole text of err,
// whatever err wraps, as remote.ContributionStatus has it, so that no error crosses as OK
// and no status that err wraps, as a refusal of a callback, crosses as a refusal of the
// proxy or of the host (ADR-041 decisions 9 and 10; ADR-063 decision 30, its note of
// 2026-12-01). The error of ctx, which has ended, keeps the row of its context. A panic of
// the Error, As, Is or Unwrap of err, as of a typed nil pointer whose Error reads a field,
// is recovered there and logged with its value and its stack, and the status is the row of
// decision 10 for a panic, INTERNAL with no reason, which Activated or ConfigUpdated
// carries as it carries any error. The process goes on, as the kernel side goes on after
// such a panic of the error of a hook of its caller. An error that holds a panicked, a
// panic of the code of the plugin that guard recovered, is INTERNAL with no reason too.
// The error of a step's code of the plugin reaches status as guard read it (read), so its
// methods have run, and panicked or called runtime.Goexit, inside guard.
func (h *host) status(ctx context.Context, what string, err error) (st remote.Status) {
	defer func() {
		if v := recover(); v != nil {
			h.log.Error("an error panicked as its status was read", "of", what, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			st = remote.Status{Code: codes.Internal, Message: "the error of " + what + " panicked"}
		}
	}()
	var p panicked
	switch {
	case err == nil:
		return remote.Status{Code: codes.OK}
	case errors.As(err, &p):
		return remote.Status{Code: codes.Internal, Message: p.Error()}
	}
	return remote.ContributionStatus(ctx, err)
}

// active waits for the activation of f, the fiber of what, and returns its error, the
// error of State, or one that names its state when it is not ACTIVE.
func active(ctx context.Context, f *kernel.Fiber, what string) error {
	if err := f.Await(ctx); err != nil {
		return err
	}
	st, err := f.State(ctx)
	if err == nil && st != kernel.Active {
		err = fmt.Errorf("the fiber of %s is %v after its activation", what, st)
	}
	return err
}

// dispose ends the activation: it is no longer ACTIVE on the wire, so the disposal of
// its registrations sends no Unregister, and its fibers end, the plugin's first, and
// it waits for their disposers no longer than twice the dispose deadline. The disposal
// of each fiber is asked for whatever time the waits have left, since the kernel admits
// the request at once, so the fiber of each adapter ends once the plugin's has, also
// when the teardown of the plugin's outlives that bound. The labels of its realms go back
// to the host once each of its fibers is DISPOSED within that bound, and stay out of use
// when one is not, so that no later activation shares a realm with a fiber that lives.
func (ss *session) dispose() {
	a := ss.act
	if a == nil {
		return
	}
	a.mu.Lock()
	a.active = false
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*ss.h.kernelConfig().DisposeDeadline)
	defer cancel()
	ended := true
	for _, f := range slices.Backward(a.fibers) {
		if f.Dispose(context.WithoutCancel(ctx)) == nil {
			_ = f.Await(ctx)
		}
		st, err := f.State(ctx)
		ended = ended && (st == kernel.Disposed || errors.Is(err, kernel.ErrExpired))
	}
	ss.h.logs.release(a) // the last lines of its fibers, before Deactivated
	ss.h.mu.Lock()
	delete(ss.h.acts, a.id)
	if ended {
		ss.h.realms = append(ss.h.realms, a.realms)
	}
	ss.h.mu.Unlock()
	ss.act = nil
}

// identify is the plugin's first message (ADR-041 decisions 6 and 11): its id, the
// version the main passes, the digest of the manifest bytes, and the definition of
// each adapter, name@major.minor. It names no feature: none is defined at S2b.
func (h *host) identify() *remotev0.Identify {
	defs := make([]string, 0, len(h.adapters))
	for _, a := range h.adapters {
		defs = append(defs, a.Definition())
	}
	slices.Sort(defs)
	return &remotev0.Identify{Plugin: h.plugin.ID, Version: h.version, ManifestDigest: h.digest, Definitions: defs}
}

// send sends f, a frame of the plugin, with the next frame id. A send on a session that
// ended is dropped: the reader sees the end.
func (ss *session) send(f *remotev0.PluginFrame) { ss.sendBy(context.Background(), f) }

// sendBy is send for a frame whose wait for the lock of the stream's sends, and for its
// Send, ends with ctx, as the Unregister of a disposer at its dispose deadline: a frame
// handed to the transport stays queued there. It reports whether the transport has f.
func (ss *session) sendBy(ctx context.Context, f *remotev0.PluginFrame) bool {
	if !ss.lock(ctx) {
		return false
	}
	ss.next++
	f.Id = ss.next
	fit(f)
	err := ss.write(ctx, f)
	return err == nil || err == ctx.Err()
}

// fit gives f, an Activated or a ConfigUpdated that would pass 4 MiB with the id it is sent
// with, which only the text of its status can make it do, the status RESOURCE_EXHAUSTED
// with the reason bound and its text cut, so that the frame is inside the bound, as the
// kernel side answers a callback whose Result would pass it (the owner answers of
// 2026-12-04 on group 1, under ADR-041 decision 35; decision 19). A Register or a Callback
// over the bound is refused before its send (call).
func fit(f *remotev0.PluginFrame) {
	var st **remotev0.Status
	switch m := f.GetMessage().(type) {
	case *remotev0.PluginFrame_Activated:
		st = &m.Activated.Status
	case *remotev0.PluginFrame_ConfigUpdated:
		st = &m.ConfigUpdated.Status
	default:
		return
	}
	if n := proto.Size(f); n > remote.MessageBytes {
		text := (*st).GetMessage()
		*st = wireStatus(bound("a frame of %d bytes, over the bound of %d: %s", n, remote.MessageBytes, text[:min(len(text), 1024)]))
	}
}

// lock takes the lock of the stream's sends, or gives up when ctx ends.
func (ss *session) lock(ctx context.Context) bool {
	select {
	case ss.sending <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// write sends f, with the lock of the stream's sends held, on a goroutine of its own that
// gives the lock back once the Send returns, and waits for that Send no longer than ctx,
// whose error it then returns. A Send waits for the window of the transport, which a
// kernel that reads nothing never opens, so a frame whose wait ends with ctx stays
// queued in the transport, and the frames after it wait for it, as the lock has them do.
// The Send may read f after write has returned, so f holds no bytes of the caller's.
func (ss *session) write(ctx context.Context, f *remotev0.PluginFrame) error {
	sent := make(chan error, 1)
	go func() {
		sent <- ss.s.Send(f)
		<-ss.sending
	}()
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reply sends f, a frame with which the reader answers the kernel, on a goroutine of its
// own, so that the reader goes on reading while a send waits; serve waits for it. waiting
// is set from then until the send returns, and while it is set an answer of its kind adds
// nothing: the reader keeps at most one Pong and one Result unknown pending (decision 19,
// its second note of 2026-12-02).
func (ss *session) reply(waiting *atomic.Bool, f *remotev0.PluginFrame) {
	if !waiting.CompareAndSwap(false, true) {
		return
	}
	ss.replies.Go(func() {
		ss.send(f)
		waiting.Store(false)
	})
}

// result is the Result of status s that answers the kernel's frame re.
func result(re uint64, s remote.Status) *remotev0.PluginFrame {
	return &remotev0.PluginFrame{Re: re, Message: &remotev0.PluginFrame_Result{Result: &remotev0.Result{Status: wireStatus(s)}}}
}

// idOf reads an activation id of decision 12: 16 bytes of replica and an epoch.
func idOf(a *remotev0.ActivationId) (remote.ID, bool) {
	var id remote.ID
	if len(a.GetReplica()) != len(id.Replica) {
		return id, false
	}
	copy(id.Replica[:], a.GetReplica())
	id.Epoch = a.GetEpoch()
	return id, true
}

// sameID reports whether a and b are one activation id.
func sameID(a, b *remotev0.ActivationId) bool {
	x, ok := idOf(a)
	y, oky := idOf(b)
	return ok && oky && x == y
}

// wireStatus and statusOf turn a status of decision 10 into the message Status and back.
// The string fields of the message hold valid UTF-8 alone, or the frame that carries it
// fails its encoding and ends the session, so wireStatus writes each byte of the reason or
// the text that is not valid UTF-8 as U+FFFD, as grpc-go writes the message of the status
// of a call, and the text of an error crosses as the message of its status.
func wireStatus(s remote.Status) *remotev0.Status {
	return &remotev0.Status{Code: uint32(s.Code), Reason: valid(s.Reason), Message: valid(s.Message)}
}

// valid is s with each byte that is not valid UTF-8 written as U+FFFD: a range over a
// string yields U+FFFD for each such byte, and strings.Map returns s when it changes none.
func valid(s string) string { return strings.Map(func(r rune) rune { return r }, s) }

func statusOf(s *remotev0.Status) remote.Status {
	return remote.Status{Code: codes.Code(s.GetCode()), Reason: s.GetReason(), Message: s.GetMessage()}
}
