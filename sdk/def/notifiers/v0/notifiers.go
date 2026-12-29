// SPDX-License-Identifier: Apache-2.0

// Package notifiers is the registry of the ways a message reaches people: a channel, a mailbox, a
// webhook, one person's phone (06-c3-chatops-oncall.md section 1.4; ADR-066 decision 12). A
// notifier is a contribution. The provider of Key is the dispatcher and the only caller of a
// notifier, so what it does to every message no notifier and no listener can go around: it scrubs
// the text, and holds a notice to the gate, the digest window and the pace of its target. A
// notification of the class Page is scrubbed and sent, and nothing that a plugin registers can
// withhold it.
package notifiers

import (
	"context"
	"errors"
	"fmt"
	"slices"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the notifiers registry, class P: provider-bound and with an open consumer side
// (00-decisions.md section 4.1).
var Key = kernel.NewKey[Registry]("notifiers", 0, kernel.ProviderBound())

// The refusals of the registry, beside those of tenants.Table: ErrName, ErrUnknown, ErrDisabled
// and ErrNotMounted, and tenants.ErrNoTenant for a call with no handle.
var (
	// ErrNotification refuses a notification that Check refuses.
	ErrNotification = errors.New("notifiers: the notification is not valid")
	// ErrOptions refuses a registration whose Options are not valid.
	ErrOptions = errors.New("notifiers: the options are not valid")
	// ErrNotReceived refuses a target that does not receive the class, or has no place for it (Bound).
	ErrNotReceived = errors.New("notifiers: the target does not receive this class")
	// ErrNotDirect refuses a page to a target that cannot deliver to one person.
	ErrNotDirect = errors.New("notifiers: the target does not deliver to one person")
	// ErrAway is in the error of Registry.Targets where a notifier may be missing from the answer.
	ErrAway = errors.New("notifiers: a row that contributes a notifier is not active")
	// ErrAddress is in the error of Notifier.Send where the notifier is well and one address does
	// not take the message, now or at all: that of the recipient of a page, or one of those that a
	// notice goes to, of which the others may have it. The message comes again as after any error.
	// The guard of the row takes it for no failure, or an address that nobody can reach would
	// withhold the messages to every other one.
	ErrAddress = errors.New("notifiers: an address does not take the message")
)

// Class selects the notifiers that may receive a notification.
type Class string

// The classes. Incident, Approval and Digest are notices; a Page is for one person.
const (
	Incident Class = "incident"
	Approval Class = "approval"
	Digest   Class = "digest" // a summary from the start, such as that of a storm
	Page     Class = "page"
)

// Classes returns every class.
func Classes() []Class { return []Class{Incident, Approval, Digest, Page} }

// Notification is one message for one target.
type Notification struct {
	Class Class
	// Kind is the event it reports, such as incident.opened; for a page, the escalation step.
	Kind string
	// Target is the name that the notifier registered under.
	Target string
	// Recipient is the one person that a page is for. No other class has one.
	Recipient *Recipient
	// Pillar, IncidentKey and Severity place the message. An approval may have no incident. The
	// key of a host may hold what a sender called it, so the dispatcher scrubs the key that it
	// shows a notifier and a listener.
	Pillar, IncidentKey, Severity string
	// DedupeKey has one value for each (incident, target, kind), and for a page for each (page,
	// step, repeat, rule). A message that is sent again with its key is delivered once.
	DedupeKey string
	// ReplyTo is the id of the first message of the incident on this target. With Update the
	// notifier edits that message; without, it puts the new one under it. The dispatcher sets
	// ReplyTo and nobody else does.
	ReplyTo string
	Update  bool
	// The content. First-party code builds it, and the dispatcher scrubs the title, the body and
	// the value of each field too.
	Title, Body string
	Fields      []Field
	Actions     []Action
	// Folded lists the kinds of the notices in a digest, in order. Only the dispatcher sets it.
	Folded []string
}

// Recipient is a platform user and the address of one of its contact methods: a mail address, the
// id of a chat user, a URL. It is personal data: it is not scrubbed, since it is where the message
// goes, so it is never logged and never sent to a model or to a listener.
type Recipient struct{ Subject, Address string }

// Field is one line of a message, such as the service or the region. Name is a fixed word of the
// code that builds the message.
type Field struct{ Name, Value string }

// ActionKind says what an action does.
type ActionKind string

// The kinds of actions.
const (
	Ack         ActionKind = "ack"         // acknowledge the page or the incident Ref
	Investigate ActionKind = "investigate" // start an investigation of the incident Ref
	Catalogue   ActionKind = "catalogue"   // request the action Name of the catalogue for Ref
)

// Action is a step that a person can start from the message: a typed reference, which a notifier
// renders as its surface does, and never a link that it builds. Its click comes back through a
// chat or an approval surface. It holds ids and no text, so nothing in it is scrubbed.
type Action struct {
	Kind ActionKind
	Name string // the id of the action in the catalogue; "" for the other kinds
	Ref  string // the id of what it acts on
}

// Capabilities is what a notifier can do. The dispatcher gives it nothing else, and the suite
// holds it to what it reports.
type Capabilities struct {
	Threads bool // it can place a message under ReplyTo
	Updates bool // it can edit a message that it sent
	Actions bool // it can render actions whose clicks come back
	Direct  bool // it can deliver to one Recipient, which a page needs
}

// Notifier is the contribution. Its methods may be called at once.
type Notifier interface {
	// Send delivers n and returns the id of the message, which a later ReplyTo names. ctx carries
	// the tenant handle, and n is scrubbed. A Send repeated with the same DedupeKey for the same
	// tenant delivers nothing more and returns the same id. An update returns the id of the
	// message that it edited. It returns ctx's error once ctx ends, kernel.ErrInactive once its
	// row is released, and any other error for a message that is not known to be delivered; no
	// error holds a credential or the address of a recipient.
	Send(ctx context.Context, n Notification) (id string, err error)
	// Capabilities returns the same value for the life of a registration.
	Capabilities() Capabilities
}

// Bound is what a Notifier is too where each tenant sets the place that its notices go to, such as the URL of a
// webhook. The dispatcher sends no notice to one that has none, and Targets does not name it.
type Bound interface {
	// Reaches reports whether a notice for the tenant of the handle in ctx has a place to go to. It is asked for
	// each notice, so a place that is set later counts with no restart. It is true where it cannot tell, and Send
	// says why. It is not asked for a page, which goes to its recipient.
	Reaches(ctx context.Context) bool
}

// Reaches reports whether n has a place for a notification of class, for the tenant of the handle in ctx.
func Reaches(ctx context.Context, n Notifier, class Class) bool {
	b, ok := n.(Bound)
	return !ok || class == Page || b.Reaches(ctx)
}

// Options are what a registration says beside the notifier: the target binding.
type Options struct {
	// Receives are the classes that the target takes. The router sends each notice to every
	// target that receives its class. With none the target gets nothing.
	Receives []Class
}

// Registration says where a notifier is filed: its tenant, "" for one of process scope, its row
// and its name.
type Registration = tenants.Registration

// Registry is what Key serves. Once the provider's activation is released every method returns
// kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds n under name as an effect of c's fiber, labelled Label(name), so that it
	// leaves when that fiber unloads. The tenant is that of the tree that c is in. It returns
	// tenants.ErrName for an empty or taken name, and ErrOptions.
	Register(c *kernel.Context, name string, o Options, n Notifier) error
	// Notify sends n to n.Target, for the tenant of the handle in ctx, and returns the id of its
	// delivery. n has no ReplyTo: the dispatcher knows the first message of an incident. The id is
	// "" with no error for a notice that is not sent now: one that the digest window folds into a
	// later message, that waits for its place in the pace of the target, or that a listener of
	// PreSend delays or drops. A notification that is sent again with its DedupeKey is delivered
	// once and gets the same id.
	Notify(ctx context.Context, n Notification) (id string, err error)
	// Targets returns, sorted, the names that receive class for the tenant of the handle in ctx:
	// what is registered, ACTIVE and enabled for it, and Reaches. For Page they also deliver to one person. An
	// error says that there may be more than these: ErrAway where a row that contributes here is
	// enabled and away, tenants.ErrNoTenant, kernel.ErrInactive, or that of a tree that cannot be
	// made. So no name and no error is a tenant that has no such notifier, and who has a notice to
	// send sends it to those that are there and looks again after an error.
	Targets(ctx context.Context, class Class) ([]string, error)
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "notifiers:" + name }

// SendVerdict is what a listener of PreSend says to a notice.
type SendVerdict string

// The verdicts, the loosest first.
const (
	Allow SendVerdict = "allow"
	Delay SendVerdict = "delay"
	Drop  SendVerdict = "drop"
)

// PreSendRequest is all that a listener learns of a notice. It has no recipient and no content,
// so a listener can neither read nor change them.
type PreSendRequest struct{ Target, Severity, IncidentKey string }

// PreSend is the gate before a notice is sent (07-c4-plugin-sdk.md section 3.4). A listener can
// make a notice wait or drop it, for quiet hours or a rule of the tenant, and never send it
// sooner. It is not asked about a page.
var PreSend = gate.New[PreSendRequest]("notify/pre-send", Key, []SendVerdict{Allow, Delay, Drop}, "window", "policy")

// Check holds a notification to the rules of its fields, which a dispatcher applies before
// anything else. It returns an error that matches ErrNotification, or nil, and never what the
// notification says.
func (n Notification) Check() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrNotification, what) }
	switch {
	case !slices.Contains(Classes(), n.Class):
		return bad("it has no class of the list")
	case n.Kind == "" || n.Target == "" || n.DedupeKey == "":
		return bad("it needs a kind, a target and a dedupe key")
	case n.ReplyTo != "":
		return bad("the dispatcher alone sets replyTo")
	case n.Folded != nil:
		return bad("the dispatcher alone sets folded")
	case n.Class == Page && (n.Recipient == nil || n.Recipient.Subject == "" || n.Recipient.Address == ""):
		return bad("a page needs the subject and the address of its recipient")
	case n.Class != Page && n.Recipient != nil:
		return bad("only a page has a recipient")
	case n.Title == "":
		return bad("it needs a title")
	}
	for _, f := range n.Fields {
		if f.Name == "" {
			return bad("a field has no name")
		}
	}
	for _, a := range n.Actions {
		if !slices.Contains([]ActionKind{Ack, Investigate, Catalogue}, a.Kind) || a.Ref == "" || (a.Kind == Catalogue) != (a.Name != "") {
			return bad("an action has a kind of the list and a reference, and one of the catalogue has a name")
		}
	}
	return nil
}

// Steps returns the actions of the notices of a digest, each once: what a person can start from a notice is not
// lost where that is folded.
func Steps(notices ...Notification) (out []Action) {
	for _, n := range notices {
		for _, a := range n.Actions {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// Clone returns a copy of n that shares nothing with it.
func (n Notification) Clone() Notification {
	if n.Recipient != nil {
		r := *n.Recipient
		n.Recipient = &r
	}
	n.Fields, n.Actions = slices.Clone(n.Fields), slices.Clone(n.Actions)
	n.Folded = slices.Clone(n.Folded)
	return n
}

// Check returns an error that matches ErrOptions for a class that is not of the list or is there
// twice.
func (o Options) Check() error {
	for i, c := range o.Receives {
		if !slices.Contains(Classes(), c) || slices.Contains(o.Receives[:i], c) {
			return fmt.Errorf("%w: receives[%d] is %q, which is no class or is there twice", ErrOptions, i, c)
		}
	}
	return nil
}

// Receives reads the field receives of a row config: a list of incidents, approvals, digests and
// pages, the plural of each class.
func Receives(words []string) (Options, error) {
	var o Options
	for i, w := range words {
		at := slices.IndexFunc(Classes(), func(c Class) bool { return string(c)+"s" == w })
		if at < 0 {
			return Options{}, fmt.Errorf("%w: receives[%d] is %q, not incidents, approvals, digests or pages", ErrOptions, i, w)
		}
		o.Receives = append(o.Receives, Classes()[at])
	}
	return o, o.Check()
}
