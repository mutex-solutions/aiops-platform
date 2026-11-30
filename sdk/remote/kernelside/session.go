// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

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
// (decisions 16 and 52). A frame over remote.MessageBytes either way ends the session
// (decision 19).
func (c *Conn) open(ctx context.Context, major uint32, hello *peer.Peer) error {
	if major != 0 {
		return fmt.Errorf("kernelside: no session of major %d", major)
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, c.cancel)
	stream, err := remotev0.NewRemoteClient(c.cc).Session(c.ctx,
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if !stop() {
		return ctx.Err()
	}
	if err != nil {
		c.cancel()
		return statusErr(err, nil)
	}
	// The channel dials again on its own, so a session can open on another connection
	// than its Hello: that dial got no session (decisions 2 and 5). A known ceiling: a
	// connection is told by its two addresses, so a new one on the same pair passes.
	if at, ok := peer.FromContext(stream.Context()); ok && !sameConn(hello, at) {
		c.cancel()
		return fmt.Errorf("%w: the session opened on another connection than its Hello", ErrNoSession)
	}
	c.stream = stream
	go c.recv()
	by, _ := ctx.Deadline()
	err = c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: c.id(), Features: c.p.Features}}}, by)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		// The plugin ended the stream, which Send reads as io.EOF, or the reader has
		// already ended the session for the status that Recv read: either way that
		// status is why.
		select {
		case <-c.done:
			return c.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

// recv reads the frames of the plugin until the stream ends, and ends the session for
// the reason that refused reads from the end of the stream: a stream that the plugin ends
// with OK, or that no reason, no bound and no refusal of the transport ends, is a lost
// session (decisions 10, 18, 19 and 61).
func (c *Conn) recv() {
	defer close(c.recvDone)
	framed := false
	for {
		f, err := c.stream.Recv()
		if err != nil {
			var why error
			if err != io.EOF {
				why = refused(status.Convert(err), c.stream.Trailer(), framed)
			}
			if e := (*remote.Error)(nil); !errors.Is(why, ErrNoSession) && !(errors.As(why, &e) && e.Reason != "") {
				why = fmt.Errorf("%w: %w", ErrLost, err)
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
// unknown and changes nothing (decision 8).
func (c *Conn) handle(f *remotev0.PluginFrame) {
	offer := func(ch chan *remotev0.PluginFrame) {
		select {
		case ch <- f:
		default:
		}
	}
	switch m := f.Message.(type) {
	case *remotev0.PluginFrame_Identify:
		offer(c.identify)
	case *remotev0.PluginFrame_Activated:
		offer(c.activated)
	case *remotev0.PluginFrame_ConfigUpdated:
		offer(c.updated)
	case *remotev0.PluginFrame_Deactivated:
		offer(c.deactivated)
	case *remotev0.PluginFrame_Pong:
		offer(c.pong)
	case *remotev0.PluginFrame_Register:
		c.answer(f, nil, c.register(m.Register))
	case *remotev0.PluginFrame_Unregister:
		c.answer(f, nil, c.unregister(m.Unregister))
	case *remotev0.PluginFrame_Callback:
		c.callback(f, m.Callback)
	case *remotev0.PluginFrame_Result:
	default:
		c.answer(f, nil, remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: "a frame of a kind that the kernel does not know"})
	}
}

// answer sends the Result of the frame f.
func (c *Conn) answer(f *remotev0.PluginFrame, payload []byte, st remote.Status) {
	c.send(&remotev0.KernelFrame{Re: f.Id, Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: wire(st), Payload: payload}}}, time.Time{})
}

// mine says whether id is the activation of the session and that activation is ACTIVE on
// the wire (decision 9). The caller holds c.mu.
func (c *Conn) mine(id *remotev0.ActivationId) bool {
	return c.active && id != nil && bytes.Equal(id.Replica, c.p.Activation.Replica[:]) && id.Epoch == c.p.Activation.Epoch
}

func (c *Conn) register(r *remotev0.Register) remote.Status {
	c.mu.Lock()
	mine, used, full := c.mine(r.Activation), c.used(r.EffectId), c.nheld >= remote.Registrations
	c.mu.Unlock()
	switch {
	case !mine:
		return remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactiveEffect, Message: "a registration of an activation that is not ACTIVE on the wire"}
	case used:
		return remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: fmt.Sprintf("effect_id %d was used in this activation", r.EffectId)}
	case full:
		return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("an activation holds %d registrations", remote.Registrations)}
	}
	if c.p.Register != nil {
		if err := c.p.Register(c.ctx, r); err != nil {
			return remote.StatusOf(err)
		}
	}
	c.mu.Lock()
	c.held[r.EffectId] = true
	c.nheld++
	c.mu.Unlock()
	return remote.Status{Code: codes.OK}
}

// used says whether effect was registered in this activation. The caller holds c.mu.
func (c *Conn) used(effect uint64) bool {
	_, ok := c.held[effect]
	return ok
}

func (c *Conn) unregister(u *remotev0.Unregister) remote.Status {
	c.mu.Lock()
	ok := c.mine(u.Activation) && c.held[u.EffectId]
	c.mu.Unlock()
	if !ok {
		return remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive, Message: "an Unregister of an activation that is not ACTIVE on the wire, or of an effect that it does not hold"}
	}
	if c.p.Unregister != nil {
		if err := c.p.Unregister(c.ctx, u.EffectId); err != nil {
			return remote.StatusOf(err)
		}
	}
	c.mu.Lock()
	c.held[u.EffectId] = false
	c.nheld--
	c.mu.Unlock()
	return remote.Status{Code: codes.OK}
}

// callback hands cb to the caller on a goroutine of its own, under what is left of the
// deadline of the plugin's call, and answers with the caller's payload (decision 13).
// timeout_ms 0 is a deadline that has passed, and the caller is not asked (decision 16).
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
			var err error
			payload, err = c.p.Callback(ctx, cb)
			st = remote.StatusOf(err)
		}
		c.mu.Lock()
		c.inflight--
		c.mu.Unlock()
		c.answer(f, payload, st)
	}()
}

// ping sends a Ping every Timings.Ping and ends the session as lost when its Pong does
// not come within Timings.Pong (decision 16).
func (c *Conn) ping() {
	for {
		select {
		case <-c.done:
			return
		case <-time.After(c.t.Ping):
		}
		select {
		case <-c.pong:
		default:
		}
		if c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}}}, time.Time{}) != nil {
			return
		}
		select {
		case <-c.done:
			return
		case <-c.pong:
		case <-time.After(c.t.Pong):
			msg := fmt.Sprintf("no Pong within %v", c.t.Pong)
			c.end(fmt.Errorf("%w: %s", ErrLost, msg), &remote.Status{Code: codes.Unavailable, Message: msg}, time.Time{})
			return
		}
	}
}

func (c *Conn) id() *remotev0.ActivationId {
	return &remotev0.ActivationId{Replica: c.p.Activation.Replica[:], Epoch: c.p.Activation.Epoch}
}

// Activate sends Activate with the row's config, from which the activation is ACTIVE on
// the wire, and waits for Activated within the deadline of ctx, the load deadline it is
// given (decision 16); Activate answers Identify (decision 8). An Activated with an
// error, or none, ends the session with Bye and is returned.
func (c *Conn) Activate(ctx context.Context, generation string, config []byte) error {
	c.mu.Lock()
	c.active = !c.ending
	re := c.re
	c.re = 0
	c.mu.Unlock()
	by, _ := ctx.Deadline()
	missed := remote.Status{Code: codes.DeadlineExceeded, Message: "no Activated within the load deadline"}
	var st remote.Status
	if err := c.send(&remotev0.KernelFrame{Re: re, Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: c.id(), Generation: generation, Config: config}}}, by); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return c.failed(err)
		}
		st = missed
	} else {
		select {
		case f := <-c.activated:
			if st = unwire(f.GetActivated().GetStatus()); st.Code == codes.OK {
				return nil
			}
		case <-c.done:
			return c.Err()
		case <-ctx.Done():
			st = missed
		}
	}
	c.stop(st.Err(), &st, by)
	return st.Err()
}

// UpdateConfig sends the committed config whole and waits Timings.UpdateConfig for
// ConfigUpdated (decisions 16 and 59). An error, or no answer, ends the session with Bye,
// which the plugin is given Timings.UpdateConfig more to read, as a lost session, so that
// the proxy dials again.
func (c *Conn) UpdateConfig(ctx context.Context, config []byte) error {
	ctx, cancel := context.WithTimeout(ctx, c.t.UpdateConfig)
	defer cancel()
	by, _ := ctx.Deadline()
	missed := remote.Status{Code: codes.DeadlineExceeded, Message: fmt.Sprintf("no ConfigUpdated within %v", c.t.UpdateConfig)}
	var st remote.Status
	if err := c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: c.id(), Config: config}}}, by); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return c.failed(err)
		}
		st = missed
	} else {
		select {
		case f := <-c.updated:
			if st = unwire(f.GetConfigUpdated().GetStatus()); st.Code == codes.OK {
				return nil
			}
		case <-c.done:
			return c.Err()
		case <-ctx.Done():
			st = missed
		}
	}
	err := fmt.Errorf("%w: %w", ErrLost, st.Err())
	c.stop(err, &st, time.Now().Add(c.t.UpdateConfig))
	return err
}

// Deactivate ends the activation: it sends Deactivate, waits for Deactivated no longer
// than the smaller of Timings.Deactivate and half of what is left of the deadline of ctx,
// the dispose deadline, sends Bye and closes the connection whether or not the answer
// came (decisions 16 and 17). No answer, or a Deactivate not sent by that bound, is an
// error that matches context.DeadlineExceeded.
func (c *Conn) Deactivate(ctx context.Context) error {
	wait := c.t.Deactivate
	if d, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(d)/2)
	}
	by := time.Now().Add(wait)
	c.mu.Lock()
	c.active = false
	c.mu.Unlock()
	var err error
	if sent := c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: c.id()}}}, by); errors.Is(sent, context.DeadlineExceeded) {
		err = fmt.Errorf("kernelside: Deactivate not sent within %v: %w", wait, sent)
	} else if sent == nil {
		t := time.NewTimer(wait)
		select {
		case <-c.deactivated:
		case <-c.done:
		case <-t.C:
			err = fmt.Errorf("kernelside: no Deactivated within %v: %w", wait, context.DeadlineExceeded)
		}
		t.Stop()
	}
	c.stop(ErrClosed, &remote.Status{Code: codes.OK, Message: "deactivated"}, by)
	return err
}

// failed is the error of a frame that could not be sent: why the session ended, once it
// has.
func (c *Conn) failed(err error) error {
	if e := c.Err(); e != nil {
		return e
	}
	return err
}

// unwire is the message Status as a remote.Status; a missing one is OK.
func unwire(s *remotev0.Status) remote.Status {
	return remote.Status{Code: codes.Code(s.GetCode()), Reason: s.GetReason(), Message: s.GetMessage()}
}
