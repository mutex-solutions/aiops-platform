// SPDX-License-Identifier: Apache-2.0

// Package notifiers maps the wire form of notifiers@0.1 to the definition by hand. What a notifier
// receives and can do crosses once, in the spec of its Register (ADR-066, the addition on P05).
package notifiers

import (
	"cmp"
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

func each[A, B any](in []A, to func(A) B) (out []B) {
	for i := range in {
		out = append(out, to(in[i]))
	}
	return out
}

func (r registry) Register(c *kernel.Context, name string, o def.Options, n def.Notifier) error {
	if err := o.Check(); err != nil || n == nil {
		return cmp.Or(err, def.ErrOptions)
	}
	can := n.Capabilities()
	spec, _ := proto.Marshal(&RegisterSpec{Receives: each(o.Receives, func(class def.Class) string { return string(class) }),
		Capabilities: &Capabilities{Threads: can.Threads, Updates: can.Updates, Actions: can.Actions, Direct: can.Direct}}) // nothing here can fail to encode
	return r.s.Register(c, remote.Registration{Definition: Definition, Label: def.Label(name), Name: name, Spec: spec}, n)
}

func (registry) Notify(context.Context, def.Notification) (string, error) {
	return "", remote.ErrNotOffered
}

func (registry) Targets(context.Context, def.Class) []string { return nil }
func (r registry) Inventory() []def.Registration {
	return each(r.s.Names(Definition), func(name string) def.Registration { return def.Registration{Name: name} })
}

func (s server) Send(ctx context.Context, in *SendRequest) (*SendReply, error) {
	t, err := s.target(ctx, Definition)
	if err != nil {
		return nil, err
	}
	w := in.GetNotification()
	n := def.Notification{Class: def.Class(w.GetNotificationClass()), Kind: w.GetKind(), Target: w.GetTarget(), Pillar: w.GetPillar(), IncidentKey: w.GetIncidentKey(),
		Severity: w.GetSeverity(), DedupeKey: w.GetDedupeKey(), ReplyTo: w.GetReplyTo(), Update: w.GetUpdate(), Title: w.GetTitle(), Body: w.GetBody(),
		Fields: each(w.GetFields(), func(f *Field) def.Field { return def.Field{Name: f.GetName(), Value: f.GetValue()} }),
		Actions: each(w.GetActions(), func(a *Action) def.Action {
			return def.Action{Kind: def.ActionKind(a.GetKind()), Name: a.GetName(), Ref: a.GetRef()}
		})}
	if r := w.GetRecipient(); r != nil {
		n.Recipient = &def.Recipient{Subject: r.GetSubject(), Address: r.GetAddress()}
	}
	id, err := t.(def.Notifier).Send(ctx, n)
	if err = cmp.Or(err, remote.ValidUTF8(&SendReply{Id: id})); err != nil {
		return nil, remote.ContributionStatus(ctx, err).Err()
	}
	return &SendReply{Id: id}, nil
}

// NewNotifier returns the kernel half of the registration effect and the options that its spec
// says. It refuses a spec without the capabilities, which none that Register writes lacks.
func NewNotifier(call remote.Invoker, effect uint64, spec []byte) (def.Options, def.Notifier, error) {
	s := new(RegisterSpec)
	if err := proto.Unmarshal(spec, s); err != nil || s.Capabilities == nil {
		return def.Options{}, nil, fmt.Errorf("%w: the spec of the registration names no capabilities: %v", def.ErrOptions, err)
	}
	o := def.Options{Receives: each(s.Receives, func(class string) def.Class { return def.Class(class) })}
	return o, notifier{call, effect, def.Capabilities{Threads: s.Capabilities.Threads, Updates: s.Capabilities.Updates, Actions: s.Capabilities.Actions, Direct: s.Capabilities.Direct}}, o.Check()
}

type notifier struct {
	call   remote.Invoker
	effect uint64
	can    def.Capabilities
}

func (x notifier) Capabilities() def.Capabilities { return x.can }

func (x notifier) Send(ctx context.Context, n def.Notification) (string, error) {
	w := &Notification{NotificationClass: string(n.Class), Kind: n.Kind, Target: n.Target, Pillar: n.Pillar, IncidentKey: n.IncidentKey, Severity: n.Severity,
		DedupeKey: n.DedupeKey, ReplyTo: n.ReplyTo, Update: n.Update, Title: n.Title, Body: n.Body,
		Fields:  each(n.Fields, func(f def.Field) *Field { return &Field{Name: f.Name, Value: f.Value} }),
		Actions: each(n.Actions, func(a def.Action) *Action { return &Action{Kind: string(a.Kind), Name: a.Name, Ref: a.Ref} })}
	if r := n.Recipient; r != nil {
		w.Recipient = &Recipient{Subject: r.Subject, Address: r.Address}
	}
	in, reply := &SendRequest{Notification: w}, new(SendReply)
	_, err := proto.Marshal(in) // it refuses what is not valid UTF-8, which the transport takes for a fault of its own
	if err == nil {
		err = x.call.Invoke(ctx, x.effect, Notifier_Send_FullMethodName, in, reply)
	}
	return reply.GetId(), err
}
