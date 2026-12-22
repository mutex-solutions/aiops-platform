// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime/debug"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// open opens the session of major, the one major that remote.Majors holds, on the
// connection of the Hello, hello, sends Open and starts reading the frames of the plugin
// (ADR-041 decisions 2, 4, 5 and 6), all within ctx, the bound of the handshake
// (decisions 16 and 52), and returns the channel that gets the Identify that answers
// Open. A frame over remote.MessageBytes either way ends the session (decision 19).
func (c *Conn) open(ctx context.Context, major uint32, hello *peer.Peer) (<-chan *remotev0.PluginFrame, error) {
	if major != 0 {
		return nil, fmt.Errorf("kernelside: no session of major %d", major)
	}
	sctx, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel)
	stream, err := remotev0.NewRemoteClient(c.cc).Session(sctx,
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if !stop() {
		return nil, ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, statusErr(err, nil)
	}
	// The channel dials again on its own, so a session can open on another connection
	// than its Hello: that dial got no session (decisions 2 and 5). A known ceiling: a
	// connection is told by its two addresses, so a new one on the same pair passes.
	if at, ok := peer.FromContext(stream.Context()); ok && !sameConn(hello, at) {
		cancel()
		return nil, fmt.Errorf("%w: the session opened on another connection than its Hello", ErrNoSession)
	}
	// Close may end the session from another goroutine as it opens, so the stream is
	// published under the lock of claim, and a session that has ended gets none.
	c.mu.Lock()
	if c.ending {
		c.mu.Unlock()
		cancel()
		return nil, c.Err()
	}
	c.ctx, c.cancel, c.stream = sctx, cancel, stream
	c.mu.Unlock()
	go c.recv()
	by, _ := ctx.Deadline()
	identify, err := c.request(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: c.id(), Features: c.p.Features}}}, "Identify", by, errBound, false)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		// The plugin ended the stream, which Send reads as io.EOF, or the reader has
		// already ended the session for the status that Recv read: either way that
		// status is why.
		select {
		case <-c.done:
			return nil, c.Err()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return identify, err
}

// recv reads the frames of the plugin until the stream ends, and ends the session for
// the reason that refused reads from the end of the stream: a stream that the plugin ends
// with OK, or that no reason that the kernel side knows, no bound and no refusal of the
// transport ends, is a lost session, or a closed one once Deactivate has begun, since it
// ends with a Deactivate (decisions 10, 18, 19 and 61). A frame that the decoder of the
// transport cannot read, as one with a string that is not valid UTF-8, breaks the form of
// its message and ends the session with protocol, a refusal that fails the proxy; the
// decoder has ended the stream, so no Bye follows (decisions 8, 10 and 18).
func (c *Conn) recv() {
	defer close(c.recvDone)
	framed := false
	for {
		f, err := c.stream.Recv()
		if err != nil {
			var why error
			if s := status.Convert(err); undecodable(s) {
				why = c.refuseUndecodable("a frame")
			} else if err != io.EOF {
				why = refused(s, c.stream.Trailer(), framed)
			}
			if e := (*remote.Error)(nil); !errors.Is(why, ErrNoSession) && !(errors.As(why, &e) && e.Reason != "") {
				c.mu.Lock()
				end := ErrLost
				if c.closing {
					end = ErrClosed
				}
				c.mu.Unlock()
				why = fmt.Errorf("%w: %w", end, err)
			}
			c.end(why, nil, time.Time{})
			return
		}
		framed = true
		c.handle(f)
	}
}

// handle acts on one frame of the plugin. A frame that answers the kernel goes to the
// method that waits for it; a frame of a kind that the kernel does not know is answered
// unknown and changes nothing (decision 8). An answer that no request waits for, and an
// effect id that does not increase, are broken rules (readings 3 and 4 of the addition of
// 2026-12-01 under decision 35). Identify is the answer to Open, by its re as any answer,
// so one whose re is not the id of Open, or a second one, is such an answer (reading 3
// of the second owner answers of 2026-12-01 on group 1).
func (c *Conn) handle(f *remotev0.PluginFrame) {
	switch m := f.Message.(type) {
	case *remotev0.PluginFrame_Identify:
		c.answered(f, "Identify")
	case *remotev0.PluginFrame_Activated:
		c.answered(f, "Activated")
	case *remotev0.PluginFrame_ConfigUpdated:
		c.answered(f, "ConfigUpdated")
	case *remotev0.PluginFrame_Deactivated:
		c.mu.Lock()
		c.logs = false
		c.mu.Unlock()
		c.answered(f, "Deactivated")
	case *remotev0.PluginFrame_Pong:
		select {
		case c.pong <- f:
		default:
		}
	case *remotev0.PluginFrame_Register:
		if st, ok := c.register(m.Register); ok {
			c.answer(f, nil, st)
		}
	case *remotev0.PluginFrame_Unregister:
		if st, ok := c.unregister(m.Unregister); ok {
			c.answer(f, nil, st)
		}
	case *remotev0.PluginFrame_Callback:
		c.callback(f, m.Callback)
	case *remotev0.PluginFrame_Logs:
		c.log(m.Logs)
	case *remotev0.PluginFrame_Result:
	default:
		c.answer(f, nil, remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "a frame of a kind that the kernel does not know"})
	}
}

// answer sends the Result of the frame f, measured where f is a Callback (request).
func (c *Conn) answer(f *remotev0.PluginFrame, payload []byte, st remote.Status) {
	c.request(&remotev0.KernelFrame{Re: f.Id, Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: wire(st), Payload: payload}}}, "", time.Time{}, nil, f.GetCallback() != nil)
}

// mine says whether id is the activation of the session and that activation is ACTIVE on
// the wire (decision 9). The caller holds c.mu.
func (c *Conn) mine(id *remotev0.ActivationId) bool { return c.active && c.is(id) }

// is says whether id is the activation of the session.
func (c *Conn) is(id *remotev0.ActivationId) bool {
	return id != nil && bytes.Equal(id.Replica, c.p.Activation.Replica[:]) && id.Epoch == c.p.Activation.Epoch
}

// log hands the data of l to the caller's hook, where l is of the activation and came from
// its Activate to its Deactivated, so that the lines of the plugin's Apply and of its
// disposers reach the row. Any other is dropped: a Logs is never answered and breaks no
// rule (decision 9, its note of 2026-12-23).
func (c *Conn) log(l *remotev0.Logs) {
	c.mu.Lock()
	ok := c.logs && c.is(l.Activation) && c.p.Logs != nil
	c.mu.Unlock()
	if ok {
		c.hook("Logs", func() { c.p.Logs(c.ctx, l.Data) })
	}
}

// register is the status of the Result of r, or false where r broke a rule, or the
// caller's hook panicked, and ended the session. effect_id increases within an
// activation, so the kernel side keeps the highest id of the activation, which any
// Register of it raises, and the ids that it holds (the bullet on effect ids of the
// addition of 2026-12-01 under decision 35).
func (c *Conn) register(r *remotev0.Register) (remote.Status, bool) {
	c.mu.Lock()
	mine := c.mine(r.Activation)
	low, top := mine && c.topped && r.EffectId <= c.top, c.top
	if mine && !low {
		c.top, c.topped = r.EffectId, true
	}
	full := len(c.held) >= remote.Registrations
	c.mu.Unlock()
	switch {
	case !mine:
		return remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactiveEffect, Message: "a registration of an activation that is not ACTIVE on the wire"}, true
	case low:
		c.broken(fmt.Sprintf("effect_id %d is not above %d, the highest of this activation", r.EffectId, top))
		return remote.Status{}, false
	case full:
		return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("an activation holds %d registrations", remote.Registrations)}, true
	}
	if c.p.Register != nil {
		var err error
		var st remote.Status
		if !c.hook("Register", func() { err = c.p.Register(c.ctx, r); st = remote.StatusOf(err) }) {
			return remote.Status{}, false
		}
		if err != nil {
			return st, true
		}
	}
	c.mu.Lock()
	c.held[r.EffectId] = struct{}{}
	c.mu.Unlock()
	return remote.Status{Code: codes.OK}, true
}

// unregister is the status of the Result of u, or false where the caller's hook panicked
// and ended the session.
func (c *Conn) unregister(u *remotev0.Unregister) (remote.Status, bool) {
	c.mu.Lock()
	_, held := c.held[u.EffectId]
	ok := c.mine(u.Activation) && held
	c.mu.Unlock()
	if !ok {
		return remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive, Message: "an Unregister of an activation that is not ACTIVE on the wire, or of an effect that it does not hold"}, true
	}
	if c.p.Unregister != nil {
		var err error
		var st remote.Status
		if !c.hook("Unregister", func() { err = c.p.Unregister(c.ctx, u.EffectId); st = remote.StatusOf(err) }) {
			return remote.Status{}, false
		}
		if err != nil {
			return st, true
		}
	}
	c.mu.Lock()
	delete(c.held, u.EffectId)
	c.mu.Unlock()
	return remote.Status{Code: codes.OK}, true
}

// hook runs run, which calls the caller's hook name on a goroutine of the kernel side and
// reads its error with remote.StatusOf, and says whether it returned. A panic of the
// hook, or of the Error, As, Is or Unwrap of the error that it returned, is recovered
// there, logged with its value and its stack, and ends the session with INTERNAL and no
// Bye, a refusal that fails the proxy, as a panic of the verdict does (the second owner
// answers of 2026-12-01 on group 1, under ADR-041 decision 35). The kernel process goes on.
// A hook that calls runtime.Goexit, which takes the form of a panic, ends the session so
// too, and then the goroutine that ran it (the owner answers of 2026-12-04 on group 1).
func (c *Conn) hook(name string, run func()) (returned bool) {
	defer func() {
		if returned {
			return
		}
		how := "called runtime.Goexit"
		if v := recover(); v != nil {
			how = fmt.Sprintf("panicked: %v", v)
		}
		c.p.Log.Error("kernelside: a hook of the caller "+how, "plugin", c.p.Plugin, "hook", name, "stack", string(debug.Stack()))
		c.end(&remote.Error{Status: remote.Status{Code: codes.Internal, Message: "Peer." + name + " " + how}}, nil, time.Time{})
	}()
	run()
	return true
}

// answered hands f, an answer of the kind that kind names, to the request whose id is
// the re of f. An answer that no such request waits for is a broken rule, and no answer
// is held for a later request (reading 3 of the addition of 2026-12-01 under decision
// 35). Once the session ends an answer goes to no request: the step that waits returns
// why the session ended.
func (c *Conn) answered(f *remotev0.PluginFrame, kind string) {
	c.mu.Lock()
	w, ok := c.asked[f.Re]
	ok = ok && w.kind == kind
	if ok {
		delete(c.asked, f.Re)
	}
	ending := c.ending
	c.mu.Unlock()
	switch {
	case !ok:
		c.broken(fmt.Sprintf("an answer %s whose re %d is the id of no request that waits for it", kind, f.Re))
	case !ending:
		w.ch <- f
	}
}

// broken ends the session for a broken rule of the protocol that a frame of the plugin
// showed: Bye with protocol, and the proxy fails (decision 18). The reader goes on
// reading, so the wait for the plugin to end its side runs on a goroutine of its own:
// Timings.Pong at most, and a step that waits cuts it at its own deadline (wait).
func (c *Conn) broken(msg string) {
	st := remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: msg}
	if re, ok := c.claim(st.Err()); ok {
		go c.finish(re, &st, time.Now().Add(c.t.Pong))
	}
}

// callback hands cb to the caller on a goroutine of its own, under what is left of the
// deadline of the plugin's call, and answers with the caller's payload or error
// (decision 13), or with bound and no payload where that answer would make the Result
// pass 4 MiB, and the session stays (decision 19 and its note of 2026-12-02; request),
// or not at all where the hook panicked and ended the session. timeout_ms 0 is a
// deadline that has passed, and the caller is not asked (decision 16). A callback is in
// flight until its Result is sent, or not sent as the session ends, so one whose answer
// waits for the lock of the stream's sends, or for the window of a plugin that reads no
// Result, still counts against the 64 of decision 19.
func (c *Conn) callback(f *remotev0.PluginFrame, cb *remotev0.Callback) {
	c.mu.Lock()
	mine, full, late := c.mine(cb.Activation), c.inflight >= remote.CallbacksInFlight, cb.TimeoutMs == 0
	if mine && !full && !late {
		c.inflight++
	}
	c.mu.Unlock()
	switch {
	case !mine:
		c.answer(f, nil, remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive, Message: "a callback of an activation that is not ACTIVE on the wire"})
		return
	case full:
		c.answer(f, nil, remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("%d callbacks are in flight", remote.CallbacksInFlight)})
		return
	case late:
		c.answer(f, nil, remote.Status{Code: codes.DeadlineExceeded, Message: "a callback whose deadline has passed"})
		return
	}
	// A timeout_ms too large for a duration is the longest one.
	timeout := time.Duration(math.MaxInt64)
	if cb.TimeoutMs < uint64(math.MaxInt64/int64(time.Millisecond)) {
		timeout = time.Duration(cb.TimeoutMs) * time.Millisecond
	}
	go func() {
		ctx, cancel := context.WithTimeout(c.ctx, timeout)
		defer cancel()
		payload, st := []byte(nil), remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "no callback is served"}
		if c.p.Callback != nil {
			if !c.hook("Callback", func() {
				var err error
				payload, err = c.p.Callback(ctx, cb)
				st = remote.StatusOf(err)
			}) {
				return
			}
		}
		c.answer(f, payload, st)
		c.mu.Lock()
		c.inflight--
		c.mu.Unlock()
	}()
}

// ping sends a Ping Timings.Ping after the last Pong and ends the session as lost when
// its Pong does not come within Timings.Pong (decision 16). On a connection of Dial it
// starts watch, which reads the pin.
func (c *Conn) ping() {
	if c.pin != nil {
		go c.watch()
	}
	next, pong := time.After(c.t.Ping), (<-chan time.Time)(nil) // pong is set while a Ping waits
	for {
		select {
		case <-c.done:
			return
		case <-next:
			select {
			case <-c.pong:
			default:
			}
			if c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}}}, time.Time{}) != nil {
				return
			}
			next, pong = nil, time.After(c.t.Pong)
		case <-c.pong:
			if pong != nil {
				next, pong = time.After(c.t.Ping), nil
			}
		case <-pong:
			msg := fmt.Sprintf("no Pong within %v", c.t.Pong)
			c.end(fmt.Errorf("%w: %s", ErrLost, msg), &remote.Status{Code: codes.Unavailable, Message: msg}, time.Time{})
			return
		}
	}
}

// watch reads the pin of a connection of Dial again every Timings.Ping, on a goroutine of
// its own, so that neither a wait for a Pong nor a Ping that waits for the lock of the
// stream's sends, behind the Results of callbacks, delays it. A pin that is absent, or
// that is not the certificate that the session was opened with, ends the session with Bye
// with UNAUTHENTICATED and revoked, a refusal that fails the proxy, within one liveness
// interval (decisions 18 and 26): the session is marked revoked at once, so Err reads it
// and the calls fail with UNAVAILABLE, and the Bye, which waits for that lock too, is cut
// at Timings.Pong, after which the connection closes.
func (c *Conn) watch() {
	pin := time.NewTicker(c.t.Ping)
	defer pin.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-pin.C:
			if st, ok := c.revoked(); ok {
				c.end(st.Err(), &st, time.Now().Add(c.t.Pong))
				return
			}
		}
	}
}

func (c *Conn) id() *remotev0.ActivationId {
	return &remotev0.ActivationId{Replica: c.p.Activation.Replica[:], Epoch: c.p.Activation.Epoch}
}

// Activate sends Activate with the row's config, from which the activation is ACTIVE on
// the wire, and waits for Activated within the deadline of ctx, the load deadline it is
// given (decision 16); Activate answers Identify (decision 8). An Activated with an
// error, or none, ends the session with Bye and is returned, and the session holds it
// (Err): an error is the plugin's status as remote.Status.Err reads it, a plain error with
// the text for UNKNOWN and INTERNAL; none within the deadline of ctx is
// DEADLINE_EXCEEDED, and a ctx that the caller cancels first is CANCELLED, which matches
// context.Canceled, in the error and in the Bye alike (decision 10). A broken rule of the
// plugin while it waits is returned, as a refusal (decision 18), and so is the end of a
// session whose transport refused the frame, bound for one over 4 MiB (decision 19). An
// Activated that came before an end of the session is read, and Err holds that end. A
// generation that is not valid UTF-8, which the encoder of the transport would refuse, is
// refused with an error that names the field, and a ctx with no deadline, which carries
// no load deadline, with ErrNoDeadline: either way no Activate is sent, the activation is
// not ACTIVE on the wire, and the session stays (the owner answers of 2026-12-03 on group
// 1, under decision 35; decision 16).
func (c *Conn) Activate(ctx context.Context, generation string, config []byte) error {
	if !utf8.ValidString(generation) {
		return errors.New("kernelside: the field aiops.remote.v0.Activate.generation is not valid UTF-8")
	}
	if _, ok := ctx.Deadline(); !ok {
		return ErrNoDeadline
	}
	c.mu.Lock()
	c.active, c.logs = !c.ending, !c.ending
	re := c.re
	c.re = 0
	c.mu.Unlock()
	by, _ := ctx.Deadline()
	missed := remote.Status{Code: codes.DeadlineExceeded, Message: "no Activated within the load deadline"}
	var st remote.Status
	answer, err := c.request(&remotev0.KernelFrame{Re: re, Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: c.id(), Generation: generation, Config: config}}}, "Activated", by, missed.Err(), false)
	if err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return c.failed(ctx, err, by)
		}
		st = missed
	} else {
		var f *remotev0.PluginFrame
		select {
		case f = <-answer:
		case <-c.claimed:
			// The reader hands an Activated on before it ends the session for an end of the
			// stream that follows it, so one that came is read whichever this step sees first.
			select {
			case f = <-answer:
			default:
				c.wait(by)
				return c.Err()
			}
		case <-ctx.Done():
		}
		if f == nil {
			st = unanswered(ctx, missed)
		} else if st = unwire(f.GetActivated().GetStatus()); st.Code == codes.OK {
			return nil
		}
	}
	c.stop(st.Err(), &st, by)
	return c.broke(st.Err())
}

// UpdateConfig sends the committed config whole and waits Timings.UpdateConfig for
// ConfigUpdated (decisions 16 and 59). An error, whatever its code and reason, or no
// answer, ends the session with Bye, which the plugin is given Timings.UpdateConfig more
// to read, as a lost session, so that the proxy dials again: the error of the step and of
// the session matches ErrLost and holds the status as text alone, which for no answer is
// DEADLINE_EXCEEDED, or CANCELLED where the caller cancels ctx first, as is the status of
// the Bye (decision 10). A broken rule of the plugin while it waits is returned, as a
// refusal and not a lost session (decision 18), after the same wait at most, and so is the
// end of a session whose transport refused the frame, bound for one over 4 MiB (decision
// 19).
func (c *Conn) UpdateConfig(ctx context.Context, config []byte) error {
	ctx, cancel := context.WithTimeout(ctx, c.t.UpdateConfig)
	defer cancel()
	by, _ := ctx.Deadline()
	missed := remote.Status{Code: codes.DeadlineExceeded, Message: fmt.Sprintf("no ConfigUpdated within %v", c.t.UpdateConfig)}
	var st remote.Status
	answer, err := c.request(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: c.id(), Config: config}}}, "ConfigUpdated", by, fmt.Errorf("%w: %v", ErrLost, missed.Err()), false)
	if err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return c.failed(ctx, err, by)
		}
		st = missed
	} else {
		select {
		case f := <-answer:
			if st = unwire(f.GetConfigUpdated().GetStatus()); st.Code == codes.OK {
				return nil
			}
		case <-c.claimed:
			c.wait(time.Now().Add(c.t.UpdateConfig))
			return c.Err()
		case <-ctx.Done():
			st = unanswered(ctx, missed)
		}
	}
	// The status is text alone, so that no code or reason of the plugin reads as a refusal.
	err = fmt.Errorf("%w: %v", ErrLost, st.Err())
	c.stop(err, &st, time.Now().Add(c.t.UpdateConfig))
	return c.broke(err)
}

// Deactivate ends the activation: it sends Deactivate, waits for Deactivated no longer
// than the smaller of Timings.Deactivate and half of what is left of the deadline of ctx,
// the dispose deadline, a bound that runs from its call and that its wait for the lock of
// the stream's sends and the send of Deactivate use part of, sends Bye and closes the
// connection whether or not the answer came (decisions 16 and 17), within Timings.Pong of
// that bound where no answer came by it (stop). No answer, or a
// Deactivate not sent by that bound, is an error that matches context.DeadlineExceeded. A
// refusal, a bound or a broken rule that ended the session, before it or while it waits,
// is returned in its place (decision 18): a send of Deactivate that finds the stream
// ended waits within that bound, as for the answer, for the reader to read why it ended.
// A stream that ends with no refusal once Deactivate has begun ends the session as
// closed, not lost, since the session ends with a Deactivate.
// Deactivate is sent only while the activation is ACTIVE on the wire, from an Activate
// that was sent (decision 9): on a session on which no Activate was sent it sends none,
// waits for no Deactivated, and ends the session at once with its Bye (the owner answers
// of 2026-12-03 on group 1, under decision 35).
func (c *Conn) Deactivate(ctx context.Context) error {
	wait := c.t.Deactivate
	if d, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(d)/2)
	}
	by := time.Now().Add(wait)
	c.mu.Lock()
	active := c.active
	c.active, c.closing = false, true
	c.mu.Unlock()
	var err error
	// With no activation ACTIVE on the wire no Deactivate is sent: no Deactivated can come.
	if active {
		answer, sent := c.request(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: c.id()}}}, "Deactivated", by, ErrClosed, false)
		t := time.NewTimer(time.Until(by))
		defer t.Stop()
		switch {
		case errors.Is(sent, context.DeadlineExceeded):
			err = fmt.Errorf("kernelside: Deactivate not sent within %v: %w", wait, sent)
		case errors.Is(sent, ErrClosed): // the session has ended already
		default:
			// The answer, or the end of the session, within the bound. A send that failed
			// found the stream ended, so the step waits for the reader to end the session
			// for the status of that end, as failed does.
			select {
			case <-answer:
			case <-c.claimed:
			case <-t.C:
				err = fmt.Errorf("kernelside: no Deactivated within %v: %w", wait, context.DeadlineExceeded)
			}
		}
	}
	c.stop(ErrClosed, &remote.Status{Code: codes.OK, Message: "deactivated"}, by)
	return c.broke(err)
}

// failed is the error of a frame that could not be sent, err, by a step whose context is
// ctx and whose deadline is by: why the session ended. A send that the transport refused
// ends the stream, and the reader ends the session for the status of that end, which the
// step waits for until ctx ends, so that a frame over 4 MiB returns bound. ErrClosed is a
// session that has ended already, or none.
func (c *Conn) failed(ctx context.Context, err error, by time.Time) error {
	if !errors.Is(err, ErrClosed) {
		select {
		case <-c.claimed:
			c.wait(by)
		case <-ctx.Done():
		}
	}
	if e := c.Err(); e != nil {
		return e
	}
	return err
}

// unanswered is the status of a step whose context, ctx, ended before its answer came:
// CANCELLED, which matches context.Canceled, where the caller cancelled it (decision 10,
// its row of a cancelled context), and missed where its deadline passed (reading 1 of the
// addition of 2026-12-01 under decision 35).
func unanswered(ctx context.Context, missed remote.Status) remote.Status {
	if errors.Is(ctx.Err(), context.Canceled) {
		return remote.StatusOf(ctx.Err())
	}
	return missed
}

// unwire is the message Status as a remote.Status; a missing one is OK.
func unwire(s *remotev0.Status) remote.Status {
	return remote.Status{Code: codes.Code(s.GetCode()), Reason: s.GetReason(), Message: s.GetMessage()}
}
