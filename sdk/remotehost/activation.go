// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// activation is one activation of the plugin (ADR-041 decision 9): the fiber of the
// plugin and the fiber of each adapter on the kernel root of the process, and the
// registrations it holds, each the target of the calls that name its effect. It is the
// remote.Session that the adapters of the activation register and call back through.
type activation struct {
	id      remote.ID
	s       *session
	fibers  []*kernel.Fiber // the adapters', then the plugin's last
	plugin  *kernel.Fiber   // the plugin's, once it is mounted
	realms  []kernel.Label  // the label of the realm of the key of each adapter, by its index
	mu      sync.Mutex
	active  bool                  // ACTIVE on the wire: from Activate to Deactivate or the end of the session
	next    uint64                // the last effect id
	targets map[uint64]registered // by effect id
}

// registered is a registration of the activation, and the target of its calls, from
// the send of its Register: the kernel may call a registration that it has accepted
// before the plugin reads the Result. held is set by a Result ok.
type registered struct {
	remote.Registration
	target any
	held   bool
}

var _ remote.Session = (*activation)(nil)

// errNoDeadline refuses a callback whose context has no deadline: its timeout is what
// is left of the deadline of the plugin's call (ADR-041 decision 16).
var errNoDeadline = errors.New("a callback needs a deadline: its timeout is what is left of the deadline of the plugin's call")

// Register sends the Register of r for the activation, as an effect of c's fiber, and
// holds target as that registration until the effect is disposed, which sends
// Unregister while the activation is ACTIVE on the wire (ADR-041 decisions 8 and 9). It
// takes the effect id and sends the Register under the lock of the stream's sends, so
// the ids of the activation increase on the wire whichever goroutines register at once
// (decision 8, its note of 2026-12-01). The target is served from the send, since the
// kernel calls a registration once it has accepted it, which may be before its Result
// is read, and is dropped when the Result refuses or none comes. A definition, a name, a
// hook or a stage that is not valid UTF-8 is refused with an error that names its field,
// before an effect id is taken, and nothing is sent (decision 10, its second note of
// 2026-12-02). The disposal waits for the lock and the Send of its Unregister no longer
// than its context, the dispose deadline.
func (a *activation) Register(c *kernel.Context, r remote.Registration, target any) error {
	reg := &remotev0.Register{Activation: wireID(a.id), Definition: r.Definition}
	var kind proto.Message
	if r.Hook != "" {
		l := &remotev0.Register_Listener{Hook: r.Hook, Stage: r.Stage}
		reg.Kind, kind = &remotev0.Register_Listener_{Listener: l}, l
	} else {
		n := &remotev0.Register_Contribution{Name: r.Name, Spec: r.Spec}
		reg.Kind, kind = &remotev0.Register_Contribution_{Contribution: n}, n
	}
	if err := errors.Join(remote.ValidUTF8(reg), remote.ValidUTF8(kind)); err != nil {
		return err
	}
	label := r.Label
	if label == "" {
		label = "remote " + r.Definition + " " + r.Name + r.Hook + "/" + r.Stage
	}
	return c.Effect(label, func() (kernel.Disposer, error) {
		var effect uint64
		frame := func() (*remotev0.PluginFrame, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if !a.active {
				return nil, inactive(remote.ReasonInactiveEffect)
			}
			a.next++
			effect = a.next
			a.targets[effect] = registered{Registration: r, target: target}
			reg.EffectId = effect
			return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: reg}}, nil
		}
		// A Register that is sent waits for its Result or the end of the session, whatever
		// the fiber does meanwhile, so that one the kernel accepts is always unregistered:
		// on an unloading fiber the kernel runs the disposer at once.
		res, err := a.s.call(context.Background(), frame, remote.ReasonInactiveEffect)
		if err == nil {
			err = statusOf(res.GetStatus()).Err()
		}
		a.mu.Lock()
		if err != nil {
			delete(a.targets, effect)
		} else {
			a.targets[effect] = registered{Registration: r, target: target, held: true}
		}
		a.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			a.mu.Lock()
			delete(a.targets, effect)
			live := a.active
			a.mu.Unlock()
			if live {
				a.s.sendBy(ctx, &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Unregister{Unregister: &remotev0.Unregister{Activation: wireID(a.id), EffectId: effect}}})
			}
			return nil
		}, nil
	})
}

// listen is the gate.Elsewhere of the activation: it registers fn as a listener on hook at stage
// through the adapter that owns the hook, whose server asks it (ADR-041 decision 14).
func (a *activation) listen(c *kernel.Context, hook, stage string, fn any) error {
	for _, ad := range a.s.h.adapters {
		if h, ok := ad.(remote.HookAdapter); ok && slices.Contains(h.Hooks(), hook) {
			return a.Register(c, remote.Registration{Definition: ad.Definition(), Label: hook + "/" + stage, Hook: hook, Stage: stage}, fn)
		}
	}
	return errors.New("no adapter that the main gives to Serve owns the hook " + hook + ", or it is not marked remote")
}

// Callback sends a Callback of the activation, whose timeout_ms is what is left of the
// deadline of ctx when it is sent, rounded up, and returns the payload of the Result
// that answers it (ADR-041 decisions 8, 13 and 16): what is left is read under the lock
// of the stream's sends, after any wait for it, and a callback with nothing left, or
// whose context has ended, cancelled included, is not sent and returns the error of its
// context (decision 10, its note of 2026-12-02). A callback over the bound of 4 MiB is
// refused with bound and not sent (decision 19). One whose definition or method is not
// valid UTF-8 is refused with an error that names its field and not sent (decision 10,
// its second note of 2026-12-02). The frame holds copies of payload and handle, since a
// callback that gives up with its context returns while its Send may still read it.
func (a *activation) Callback(ctx context.Context, definition, method string, payload, handle []byte) ([]byte, error) {
	if err := remote.ValidUTF8(&remotev0.Callback{Definition: definition, Method: method}); err != nil {
		return nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, errNoDeadline
	}
	a.mu.Lock()
	live := a.active
	a.mu.Unlock()
	if !live {
		return nil, inactive(remote.ReasonInactive)
	}
	res, err := a.s.call(ctx, func() (*remotev0.PluginFrame, error) {
		a.mu.Lock()
		live := a.active
		a.mu.Unlock()
		if !live {
			return nil, inactive(remote.ReasonInactive)
		}
		left := time.Until(deadline)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if left <= 0 {
			return nil, context.DeadlineExceeded
		}
		return &remotev0.PluginFrame{Message: &remotev0.PluginFrame_Callback{Callback: &remotev0.Callback{Activation: wireID(a.id), Definition: definition,
			Method: method, Payload: bytes.Clone(payload), TimeoutMs: uint64((left + time.Millisecond - 1) / time.Millisecond), Handle: bytes.Clone(handle)}}}, nil
	}, remote.ReasonInactive)
	if err != nil {
		return nil, err
	}
	if err := statusOf(res.GetStatus()).Err(); err != nil {
		return nil, err
	}
	return res.GetPayload(), nil
}

// Names lists, sorted, the names of the contributions of definition that the activation
// holds, which the registry of a contrib definition answers Inventory with in a plugin
// process (ADR-041 decision 35, addition of 2026-11-30, answer 11).
func (a *activation) Names(definition string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var names []string
	for _, r := range a.targets {
		if r.held && r.Definition == definition && r.Hook == "" {
			names = append(names, r.Name)
		}
	}
	slices.Sort(names)
	return names
}

// inactive is the error of a registration or a callback of an activation that is not
// ACTIVE on the wire, with the reason of decision 9.
func inactive(reason string) error {
	return remote.Status{Code: codes.FailedPrecondition, Reason: reason, Message: "the activation is not ACTIVE on the wire"}.Err()
}

// call sends the frame that build returns, a Register or a Callback, and waits for the
// Result that answers it, for ctx, or for the end of the session, which is the error of
// reason. build runs under the lock of the stream's sends, and its error is returned
// with nothing sent; a call whose ctx ends while it waits for that lock, or while its
// Send waits for the window of the transport, returns then with the error of ctx, and
// a Result for its frame, which stays queued in the transport, is dropped. A frame over
// the bound of 4 MiB with the id it is sent with is refused with bound and not sent
// (decision 19).
func (ss *session) call(ctx context.Context, build func() (*remotev0.PluginFrame, error), reason string) (*remotev0.Result, error) {
	answer := make(chan *remotev0.Result, 1)
	if !ss.lock(ctx) {
		return nil, ctx.Err()
	}
	f, err := build()
	if err == nil {
		f.Id = ss.next + 1
		if proto.Size(f) > remote.MessageBytes {
			err = bound("a frame of %d bytes over the bound of %d", proto.Size(f), remote.MessageBytes).Err()
		}
	}
	if err != nil {
		<-ss.sending
		return nil, err
	}
	ss.next = f.Id
	ss.mu.Lock()
	ss.pending[f.Id] = answer
	ss.mu.Unlock()
	defer func() {
		ss.mu.Lock()
		delete(ss.pending, f.Id)
		ss.mu.Unlock()
	}()
	if err := ss.write(ctx, f); err != nil {
		if err == ctx.Err() {
			return nil, err
		}
		return nil, inactive(reason)
	}
	select {
	case r := <-answer:
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-ss.done:
		return nil, inactive(reason)
	}
}

// deliver hands a Result of the kernel to the call that waits for it. A Result that no
// call waits for, as the one that answers an Unregister, is dropped.
func (ss *session) deliver(f *remotev0.KernelFrame) {
	ss.mu.Lock()
	answer := ss.pending[f.GetRe()]
	ss.mu.Unlock()
	if answer == nil {
		return
	}
	select {
	case answer <- f.GetResult():
	default: // a second Result for one frame
	}
}

// target is what the service of an adapter calls to find the registration of its
// definition that a call names: the activation id and the effect id of the call's
// metadata (ADR-041 decision 9). A call before Hello, or whose metadata does not name one
// activation and one effect, each with one value, is refused protocol; one of an
// activation that is not ACTIVE on the wire, or for a registration of the definition whose
// Register it has not sent or whose Result refused, inactive.
func (h *host) target(ctx context.Context, definition string) (any, error) {
	c := connOf(ctx)
	c.mu.Lock()
	helloed := c.hello && c.major
	c.mu.Unlock()
	md, _ := metadata.FromIncomingContext(ctx)
	id, ok := parseID(md.Get(remote.MetadataActivation))
	effects := md.Get(remote.MetadataEffect)
	effect, err := strconv.ParseUint(first(effects), 10, 64)
	if !helloed || !ok || err != nil || len(effects) != 1 {
		return nil, refusal(ctx, protocol("a call before Hello, or whose metadata names no activation and effect"))
	}
	h.mu.Lock()
	a := h.acts[id]
	h.mu.Unlock()
	if a != nil {
		a.mu.Lock()
		r, held := a.targets[effect]
		held = held && a.active && r.Definition == definition
		a.mu.Unlock()
		if held {
			return r.target, nil
		}
	}
	return nil, refusal(ctx, remote.Status{Code: codes.FailedPrecondition, Reason: remote.ReasonInactive,
		Message: "no registration " + strconv.FormatUint(effect, 10) + " of the activation " + id.String() + " ACTIVE on the wire"})
}

// parseID reads the one value of the metadata aiops-activation: the replica in
// hexadecimal, a "/" and the epoch in decimal (ADR-041 decision 12).
func parseID(values []string) (remote.ID, bool) {
	var id remote.ID
	replica, epoch, ok := strings.Cut(first(values), "/")
	b, err := hex.DecodeString(replica)
	n, nerr := strconv.ParseUint(epoch, 10, 64)
	if len(values) != 1 || !ok || err != nil || nerr != nil || len(b) != len(id.Replica) {
		return id, false
	}
	copy(id.Replica[:], b)
	id.Epoch = n
	return id, true
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// wireID writes an activation id of decision 12 as the message ActivationId.
func wireID(id remote.ID) *remotev0.ActivationId {
	return &remotev0.ActivationId{Replica: id.Replica[:], Epoch: id.Epoch}
}
