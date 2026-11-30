// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// open opens the session of major, the one major that remote.Majors holds, sends Open
// and starts reading the frames of the plugin (ADR-041 decisions 4 and 6). A frame over
// remote.MessageBytes either way ends the session (decision 19).
func (c *Conn) open(major uint32) error {
	if major != 0 {
		return fmt.Errorf("kernelside: no session of major %d", major)
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	stream, err := remotev0.NewRemoteClient(c.cc).Session(c.ctx,
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if err != nil {
		c.cancel()
		return statusErr(err, nil)
	}
	c.stream = stream
	go c.recv()
	return c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Open{Open: &remotev0.Open{Activation: c.id(), Features: c.p.Features}}})
}

// recv reads the frames of the plugin until the stream ends. A stream that the plugin
// ends with RESOURCE_EXHAUSTED, or that carried a frame over the bound, ends the session
// as a failure with bound; any other end is a lost session (decisions 18 and 19).
func (c *Conn) recv() {
	defer close(c.recvDone)
	for {
		f, err := c.stream.Recv()
		if err != nil {
			why := fmt.Errorf("%w: %w", ErrLost, err)
			if s := status.Convert(err); s.Code() == codes.ResourceExhausted {
				why = remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: s.Message()}.Err()
			}
			c.end(why, nil, time.Time{})
			return
		}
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
	c.send(&remotev0.KernelFrame{Re: f.Id, Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: wire(st), Payload: payload}}})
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
func (c *Conn) callback(f *remotev0.PluginFrame, cb *remotev0.Callback) {
	c.mu.Lock()
	mine, full := c.mine(cb.Activation), c.inflight >= remote.CallbacksInFlight
	if mine && !full {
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
	}
	go func() {
		ctx, cancel := c.ctx, context.CancelFunc(func() {})
		if cb.TimeoutMs > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(cb.TimeoutMs)*time.Millisecond)
		}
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
		if c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Ping{Ping: &remotev0.Ping{}}}) != nil {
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
// given (decision 16). An Activated with an error, or none, ends the session with Bye and
// is returned.
func (c *Conn) Activate(ctx context.Context, generation string, config []byte) error {
	c.mu.Lock()
	c.active = !c.ending
	c.mu.Unlock()
	if err := c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: c.id(), Generation: generation, Config: config}}}); err != nil {
		return c.failed(err)
	}
	var st remote.Status
	select {
	case f := <-c.activated:
		if st = unwire(f.GetActivated().GetStatus()); st.Code == codes.OK {
			return nil
		}
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		st = remote.Status{Code: codes.DeadlineExceeded, Message: "no Activated within the load deadline"}
	}
	by, _ := ctx.Deadline()
	c.end(st.Err(), &st, by)
	return st.Err()
}

// UpdateConfig sends the committed config whole and waits Timings.UpdateConfig for
// ConfigUpdated (decisions 16 and 59). An error, or no answer, ends the session with Bye,
// which the plugin is given Timings.UpdateConfig more to read, as a lost session, so that
// the proxy dials again.
func (c *Conn) UpdateConfig(ctx context.Context, config []byte) error {
	ctx, cancel := context.WithTimeout(ctx, c.t.UpdateConfig)
	defer cancel()
	if err := c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_UpdateConfig{UpdateConfig: &remotev0.UpdateConfig{Activation: c.id(), Config: config}}}); err != nil {
		return c.failed(err)
	}
	var st remote.Status
	select {
	case f := <-c.updated:
		if st = unwire(f.GetConfigUpdated().GetStatus()); st.Code == codes.OK {
			return nil
		}
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		st = remote.Status{Code: codes.DeadlineExceeded, Message: fmt.Sprintf("no ConfigUpdated within %v", c.t.UpdateConfig)}
	}
	err := fmt.Errorf("%w: %w", ErrLost, st.Err())
	c.end(err, &st, time.Now().Add(c.t.UpdateConfig))
	return err
}

// Deactivate ends the activation: it sends Deactivate, waits for Deactivated no longer
// than the smaller of Timings.Deactivate and half of what is left of the deadline of ctx,
// the dispose deadline, sends Bye and closes the connection whether or not the answer
// came (decisions 16 and 17). No answer is an error that matches
// context.DeadlineExceeded.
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
	if c.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Deactivate{Deactivate: &remotev0.Deactivate{Activation: c.id()}}}) == nil {
		t := time.NewTimer(wait)
		select {
		case <-c.deactivated:
		case <-c.done:
		case <-t.C:
			err = fmt.Errorf("kernelside: no Deactivated within %v: %w", wait, context.DeadlineExceeded)
		}
		t.Stop()
	}
	c.end(ErrClosed, &remote.Status{Code: codes.OK, Message: "deactivated"}, by)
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
