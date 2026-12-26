// SPDX-License-Identifier: Apache-2.0

// Package chatsurfaces is the definition of the two registries of chat-ops (06-c3-chatops-oncall.md
// sections 1.2, 2 and 3). A surface is a contribution that knows one chat service: it receives, says
// which tenant an envelope is of, and posts. A command is a contribution that a person starts by its
// verb, typed or clicked. The provider of both keys is one dispatcher and the only caller of either, so
// what it does no contribution can go around: it mints the handle for the tenant that the surface
// resolved, makes an envelope durable before the surface acknowledges it, runs it once, finds out who
// the person is and what that person may do, and scrubs every text that leaves.
//
// This file has the contract of a surface, and commands.go that of a command and what goes in and out.
package chatsurfaces

import (
	"context"
	"errors"
	"fmt"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the registry of the surfaces, and CommandsKey that of the commands. Both are open
// (00-decisions.md section 4.1).
var (
	Key         = kernel.NewKey[Registry]("chatSurfaces", 0)
	CommandsKey = kernel.NewKey[Commands]("chatCommands", 0)
)

// The errors of the registries, beside those of tenants.Table and tenants.ErrNoTenant.
var (
	// ErrDropped is what a surface returns for an envelope that no tenant of the site has: its
	// installation is not known or has been removed, or its place is shared with strangers and bound
	// to nobody. EnvelopeSink.Send returns it too: the chat service is told that all is well and that
	// it need not try again.
	ErrDropped = errors.New("chatsurfaces: no tenant has the envelope")
	// ErrEnvelope refuses an envelope, and ErrMessage a message, that Check refuses.
	ErrEnvelope = errors.New("chatsurfaces: the envelope is not valid")
	ErrMessage  = errors.New("chatsurfaces: the message is not valid")
	// ErrRegistration refuses a registration that has nothing to call or no verb.
	ErrRegistration = errors.New("chatsurfaces: the registration is not valid")
	// ErrNotLinked reports a person whose link the surface does not have.
	ErrNotLinked = errors.New("chatsurfaces: the person has no link")
	// ErrLinked refuses a link that cannot replace the person's link or take another person's account.
	ErrLinked = errors.New("chatsurfaces: the new link conflicts with an existing link")
	// ErrNoPlace is in the error of a surface that binds no place to the pillar of a message with no place
	// of its own, for the tenant, or where the place of a call is of another tenant now: nobody gets it.
	ErrNoPlace = errors.New("chatsurfaces: the surface binds no place to the pillar")
	// ErrLinks refuses the links of a surface to a row that it does not name.
	ErrLinks = errors.New("chatsurfaces: the surface gives its links to another row or to none")
)

// Later is in the error of a surface whose chat service takes nothing before After, as where it counts the
// messages of a channel. The surface is well: its guard counts no failure, and the job comes again then.
type Later struct{ After time.Duration }

func (l *Later) Error() string { return "chatsurfaces: the chat service takes nothing now" }

// AckWithin is how long EnvelopeSink.Send may take at the most. A chat service waits three seconds for
// the acknowledgement, and the way back is part of them.
const AckWithin = 2500 * time.Millisecond

// EnvelopeSink takes what a surface receives.
type EnvelopeSink interface {
	// Send makes in durable and returns nil once it is: only then does the surface acknowledge it. An
	// envelope that comes again under its Key is taken once, and Send says nil each time. ErrDropped is
	// acknowledged too, with word that the service need not try again. After any other error nothing is
	// kept, and the surface has the service send it again. It ends within AckWithin.
	Send(ctx context.Context, in *InboundEnvelope) error
}

// As returns ctx with the handle of a tenant that an envelope may be of, and ErrDropped for one that the
// site does not have or that is not active. It is good for the one call that it was given to.
type As func(ctx context.Context, tenant string) (context.Context, error)

// Surface is the contribution. Its methods may be called at once. But for Serve and ResolveTenant each
// runs for the tenant of the handle in ctx, within the deadline of its caller. A text that it is given is
// scrubbed. No error holds a credential or a text of a message.
type Surface interface {
	// Serve receives until ctx ends, and gives out each envelope that is genuine: the surface has checked
	// the signature or holds the connection. One with routes of its own may keep out, wait for the end of
	// ctx and send from its handlers. An error fails the row of the surface, which is then restarted.
	Serve(ctx context.Context, out EnvelopeSink) error
	// ResolveTenant returns the tenant that in is of, from what the surface keeps of the installation, its
	// grants and the place, and never from what the envelope says of a tenant. ctx has no handle. What the
	// surface keeps for each tenant it reads under the context that as returns for a candidate.
	ResolveTenant(ctx context.Context, in *InboundEnvelope, as As) (tenant string, err error)
	// Post puts m where it says and returns where it stands. One with no place goes where the surface binds
	// its Pillar for the tenant, or gets ErrNoPlace, as one does to a place that is of another tenant.
	Post(ctx context.Context, m *OutboundMessage) (*MessageRef, error)
	// UpdateMessage puts m in the place of a message that Post returned ref for.
	UpdateMessage(ctx context.Context, ref *MessageRef, m *OutboundMessage) error
	// Session returns what the surface knows of the conversation at a place, for the person who speaks
	// there. One that nobody has kept has the defaults alone.
	Session(ctx context.Context, at Place, person string) (*Session, error)
	// SetSession keeps what is set in t and leaves the rest of it as it was. State is also what the service
	// shows: it comes again while a turn goes on, so that the service does not take the turn for dead.
	SetSession(ctx context.Context, at Place, person string, t Thread) error
	// Record keeps one line on an interaction. One with the Key of a line that is there takes its place.
	Record(ctx context.Context, i *Interaction) error
}

// Links is what a surface keeps of who its people are. One whose people can have an account of the site
// gives it in the Options of its registration.
type Links interface {
	// Link returns the link of a person, or ErrNotLinked.
	Link(ctx context.Context, installation, person string) (*Link, error)
	// SetLink replaces a person's link. In one installation only a verified link can take an account
	// from another person, and only if their link is unverified. An unverified link cannot replace a
	// verified one even for the same person. Both refusals return ErrLinked.
	SetLink(ctx context.Context, installation, person string, l Link) error
	// Mail returns the address that the chat service has for a person, "" for none.
	Mail(ctx context.Context, installation, person string) (string, error)
	// Holds reports whether group, which the chat service calls a workspace by, is of the installation.
	Holds(ctx context.Context, installation, group string) (bool, error)
}

// Link says which account a person of a chat service has. Verified is for one that the person proved by
// signing in to both, and never for one that rests on an address.
type Link struct {
	Issuer, Subject string
	Verified        bool
}

// Options are what the registration of a surface says beside it.
type Options struct {
	// Links are the links of the surface, nil for one whose people have no account here, and LinksTo is the
	// id of the one row that may read and write them. It comes from the config of the surface: whoever
	// writes a link says who a person is.
	Links   Links
	LinksTo string
}

// Check returns an error that matches ErrRegistration for links that no row may have, and for a row that
// may have none.
func (o Options) Check() error {
	if (o.Links == nil) != (o.LinksTo == "") {
		return fmt.Errorf("%w: the links of a surface and the row that has them come together", ErrRegistration)
	}
	return nil
}

// State is what a conversation shows of the work on it.
type State string

// The states.
const (
	Active     State = "active"     // nothing goes on
	Processing State = "processing" // a turn goes on
	Suspended  State = "suspended"  // it waits for the decision of a person
)

// Thread is what a surface keeps of a conversation. "" is what is not known, and in SetSession what stays.
type Thread struct {
	State   State
	Pillar  string // whose agent answers here
	Subject string // of an incident thread: the reference of the incident
	Run     string // the last run that answered here, which a question that follows continues
	Title   string // a short name of the conversation, scrubbed
}

// Session is a Thread with the pillars that count where the conversation has none yet: that of the
// channel, the last one that the person chose in a direct conversation, and that of the installation.
type Session struct {
	Thread
	Channel, Last, Installation string
}

// Choose returns the pillar of a question, the first of: the one that the person names, that of the
// conversation, of the channel, the last one of the person, and of the installation. "" is for none.
func (s *Session) Choose(named string) string {
	for _, p := range []string{named, s.Pillar, s.Channel, s.Last, s.Installation} {
		if p != "" {
			return p
		}
	}
	return ""
}

// Outcome is how the work on an envelope ended.
type Outcome string

// The outcomes.
const (
	Answered   Outcome = "answered"
	Incomplete Outcome = "incomplete" // a cap ended the run, or it gave no answer
	Done       Outcome = "done"       // of a command
	Refused    Outcome = "refused"    // the person is not known, or may not
	Stopped    Outcome = "stopped"
	Failed     Outcome = "failed"
)

// Interaction is the line that a surface keeps of an envelope. It has no text of a person.
type Interaction struct {
	Key     string // of the envelope
	Kind    Kind
	At      Place
	Person  string
	Subject string // the platform subject, "" for a person who is not known
	Verb    string
	Ref     string // of a click, such as the id of an approval
	// Question is the SHA-256 of what was asked, in hex, "" where nothing was.
	Question string
	Outcome  Outcome
	Received time.Time
}

// Sender is who sent the envelope that a call works on, as its surface checked it.
type Sender struct {
	Surface string // the name of the surface
	At      Place
	Person  Person
}

// Registration says where a contribution is filed: its row and its name.
type Registration = tenants.Registration

// Registry is what Key serves, for the tenant of the handle in ctx. Once the provider's activation is
// released every method returns kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds s under name as an effect of c's fiber, labelled Label(name), and starts Serve as work
	// of that fiber. A surface is of the process: from the tree of a tenant the error is kernel.ErrScope.
	// It returns ErrRegistration, also for Options that Check refuses, and tenants.ErrName for an empty or taken name.
	Register(c *kernel.Context, name string, o Options, s Surface) error
	// Post scrubs m and has the surface post it. A message that comes again with its Key is posted once
	// and has the same reference.
	Post(ctx context.Context, surface string, m *OutboundMessage) (*MessageRef, error)
	// UpdateMessage scrubs m and has the surface put it in the place of a message.
	UpdateMessage(ctx context.Context, surface string, ref *MessageRef, m *OutboundMessage) error
	// Session and SetSession are those of the surface. The title is scrubbed.
	Session(ctx context.Context, surface string, at Place, person string) (*Session, error)
	SetSession(ctx context.Context, surface string, at Place, person string, t Thread) error
	// Sender returns who sent the envelope that ctx works on. ok is false for a context that this provider
	// did not make, so nobody can say that a person sent what that person did not. A verifier of identities
	// for the people of a surface reads it here (ADR-066, the addition on P03).
	Sender(ctx context.Context) (s Sender, ok bool)
	// Links returns the links of a surface for the row of c, which its Options name. It returns ErrLinks
	// for another row and for a surface that has none.
	Links(c *kernel.Context, surface string) (Links, error)
	// Inventory returns every registration, sorted by name.
	Inventory() []Registration
}

// Label is the ledger label of the registration of a surface.
func Label(name string) string { return "chatSurfaces:" + name }
