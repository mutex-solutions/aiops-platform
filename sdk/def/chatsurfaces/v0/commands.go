// SPDX-License-Identifier: Apache-2.0

package chatsurfaces

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Kind is what a person did in a chat service.
type Kind string

// The kinds.
const (
	Question Kind = "question" // asked Text, by a mention or in a direct message
	Typed    Kind = "typed"    // typed the command Verb with Text behind it
	Click    Kind = "click"    // started the action Verb on Ref from a message of the site
	Stop     Kind = "stop"     // ended the turns that go on at the place
)

// Kinds returns every kind.
func Kinds() []Kind { return []Kind{Question, Typed, Click, Stop} }

// Place is a conversation, by the ids of the chat service, which nobody but its surface reads: the
// installation, the channel, and the thread, "" for none.
type Place struct {
	Installation string `json:"installation"`
	Channel      string `json:"channel"`
	Thread       string `json:"thread,omitempty"`
	// Back is for the surface alone: a way to answer this one envelope, for a short time. Nobody keeps it.
	Back string `json:"back,omitempty"`
}

// Person is who did it. External is a person who is no member of the installation, as in a channel that
// is shared with another one: such a person has no link and starts nothing.
type Person struct {
	ID       string `json:"id"`
	External bool   `json:"external,omitempty"`
}

// InboundEnvelope is one thing that a person did, in one form for every surface and way of receiving.
type InboundEnvelope struct {
	// Key has one value for each thing that happened, however often the service sends it.
	Key    string `json:"key"`
	Kind   Kind   `json:"kind"`
	At     Place  `json:"at"`
	Person Person `json:"person"`
	// Pillar is the one that a question names, "" where it names none.
	Pillar string `json:"pillar,omitempty"`
	Verb   string `json:"verb,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Text   string `json:"text,omitempty"`
	// Message is the message that was clicked.
	Message *MessageRef `json:"message,omitempty"`
}

// The bounds of an envelope and of a message, in bytes.
const (
	MaxText = 32 << 10
	maxID   = 512
)

var verb = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// id reports whether s is one word of a chat service, or "" where that may be.
func id(s string, may bool) bool {
	return (s != "" || may) && len(s) <= maxID && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func text(s string) bool {
	return len(s) <= MaxText && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// Check returns an error that matches ErrEnvelope for an envelope that no dispatcher takes, and never
// what the envelope says.
func (in *InboundEnvelope) Check() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrEnvelope, what) }
	switch {
	case in == nil || !slices.Contains(Kinds(), in.Kind):
		return bad("it is of no kind of v0")
	case !id(in.Key, false) || !id(in.At.Installation, false) || !id(in.At.Channel, false) || !id(in.At.Thread, true) || !id(in.At.Back, true) || !id(in.Person.ID, false):
		return bad("it needs a key, an installation, a channel and a person, each one word of the service")
	case !id(in.Pillar, true) || !id(in.Ref, true) || !text(in.Text):
		return bad("its pillar, its reference or its text is too long or no text")
	case in.Kind == Question && strings.TrimSpace(in.Text) == "":
		return bad("a question asks something")
	case (in.Kind == Typed || in.Kind == Click) != (in.Verb != "") || in.Verb != "" && !verb.MatchString(in.Verb):
		return bad("a command and a click have a verb of small letters, digits and hyphens, and nothing else has one")
	}
	return nil
}

// Look says how a surface shows a message.
type Look string

// The looks.
const (
	Notice  Look = "notice"  // a message of its own
	Finding Look = "finding" // what came up on the way to an answer
	Answer  Look = "answer"  // the answer of an agent, which may come in pieces where the service can
)

// OutboundMessage is one message of the site: first-party code builds it, and the dispatcher scrubs it.
type OutboundMessage struct {
	// Key has one value for each message. One that is posted again with its key is posted once.
	Key string `json:"key"`
	// At is where it goes. With no channel it goes where the surface binds Pillar for the tenant, or to the
	// one person of Only directly.
	At     Place  `json:"at"`
	Look   Look   `json:"look"`
	Pillar string `json:"pillar,omitempty"` // whose agent speaks, which the surface shows
	// To is the person whom it answers, "" for nobody. Only are the persons who alone may see it, none for
	// everybody.
	To   string   `json:"to,omitempty"`
	Only []string `json:"only,omitempty"`

	Title   string   `json:"title,omitempty"`
	Text    string   `json:"text"`
	Fields  []Field  `json:"fields,omitempty"`
	Actions []Action `json:"actions,omitempty"`
}

// Field is one line of a message. Name is a fixed word of the code that builds it.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Action is a step that a person can start from the message. A click comes back as an envelope with the
// Verb and the Ref. Label is a fixed word of the code that builds the message, and Ref holds ids and no
// text, so neither is scrubbed. Confirm asks the person once more.
type Action struct {
	Verb    string `json:"verb,omitempty"`
	Ref     string `json:"ref,omitempty"`
	Label   string `json:"label"`
	Confirm bool   `json:"confirm,omitempty"`
	// Form is what the surface asks for before the click comes back, whose Text is then a JSON object of
	// these names with what the person typed.
	Form []Input `json:"form,omitempty"`
	// URL is an https address that the step opens in place of a click, with no Verb and no Ref.
	URL string `json:"url,omitempty"`
	// Permission has the surface show the step to those alone whose verified account holds it, but for the
	// account Except. It is a convenience and no control: who clicks is asked again.
	Permission tenants.Permission `json:"permission,omitempty"`
	Except     string             `json:"except,omitempty"`
}

// Input is one line of a form.
type Input struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Optional bool   `json:"optional,omitempty"`
}

// MessageRef is where a message stands: its conversation and its id there.
type MessageRef struct {
	At Place  `json:"at"`
	ID string `json:"id"`
}

// Check returns an error that matches ErrMessage for a message that no dispatcher posts, and never what
// the message says.
func (m *OutboundMessage) Check() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrMessage, what) }
	switch {
	case m == nil || !id(m.Key, false):
		return bad("it needs a key")
	case !slices.Contains([]Look{Notice, Finding, Answer}, m.Look):
		return bad("it has no look of v0")
	case (m.At.Installation == "") != (m.At.Channel == "") || m.At.Channel == "" && (m.At.Thread != "" || m.Pillar == ""):
		return bad("it goes to a channel of an installation, or to the place of a pillar")
	case m.Title == "" && m.Text == "":
		return bad("it says nothing")
	}
	for _, a := range m.Actions {
		if a.URL != "" {
			if u, err := url.Parse(a.URL); err != nil || u.Scheme != "https" || u.Host == "" || a.Verb+a.Ref != "" || a.Label == "" || len(a.URL) > 4*maxID {
				return bad("an action that opens an address has an https one and a label, and no verb")
			}
			continue
		}
		if !verb.MatchString(a.Verb) || !id(a.Ref, false) || a.Label == "" {
			return bad("an action has a verb, a reference and a label")
		}
		for _, f := range a.Form {
			if !id(f.Name, false) || f.Label == "" {
				return bad("a line of a form has a name and a label")
			}
		}
	}
	return nil
}

// Clone returns a copy of m that shares nothing with it.
func (m *OutboundMessage) Clone() *OutboundMessage {
	out := *m
	out.Only, out.Fields, out.Actions = slices.Clone(m.Only), slices.Clone(m.Fields), slices.Clone(m.Actions)
	for i := range out.Actions {
		out.Actions[i].Form = slices.Clone(out.Actions[i].Form)
	}
	return &out
}

// Texts are the texts of m that a dispatcher scrubs before the message leaves.
func (m *OutboundMessage) Texts() []*string {
	out := []*string{&m.Title, &m.Text}
	for i := range m.Fields {
		out = append(out, &m.Fields[i].Value)
	}
	return out
}

// Command is what a verb needs and does. A click on an action has the same verb and the same command as
// the typed one, so both go one way.
type Command struct {
	Verb    string
	Args    string // what may follow the verb, for a help text
	Summary string
	// Permission is what the person has to hold in the tenant, "" for nothing beside an account. The
	// dispatcher asks before Run.
	Permission tenants.Permission
	// Verified is for a command by which a person decides: the link of the person has to be verified too.
	// One that asks for approvals.decide has it.
	Verified bool
	// Unlinked lets a person start it whom nobody knows, and By is then nobody: to get an account.
	Unlinked bool
	// Run does it, for the tenant of the handle in ctx, and may run again under one Key where the process
	// ended in between. A nil Reply says nothing. A *Refusal is an answer: the person sees its text, and
	// the command does not run again. After any other error it does, for some minutes.
	Run func(ctx context.Context, inv *Invocation) (*Reply, error)
}

// Check returns an error that matches ErrRegistration for a command that cannot be registered.
func (c Command) Check() error {
	if !verb.MatchString(c.Verb) || c.Run == nil || c.Summary == "" {
		return fmt.Errorf("%w: a command has a verb of small letters, digits and hyphens, a summary and something to run", ErrRegistration)
	}
	if c.Permission == tenants.ApprovalsDecide && !c.Verified {
		return fmt.Errorf("%w: %q decides, which is for a verified person alone", ErrRegistration, c.Verb)
	}
	if c.Unlinked && (c.Verified || c.Permission != "") {
		return fmt.Errorf("%w: %q is for a person whom nobody knows, and asks who that is", ErrRegistration, c.Verb)
	}
	return nil
}

// Invocation is a command as one person started it.
type Invocation struct {
	Key     string // of the envelope
	Surface string
	Kind    Kind // Typed or Click
	At      Place
	Person  Person
	// By is who the provider of identities says that the person is.
	By       identities.Caller
	Verb     string
	Ref      string      // of a click
	Text     string      // behind a typed verb, or what a form was filled with
	Message  *MessageRef // that was clicked
	Received time.Time
}

// Reply is what a command gives back.
type Reply struct {
	// Message is posted where the command was started unless it has a place of its own. Its Key may be "".
	Message *OutboundMessage
	// Ask is a question that the agent of Pillar is to answer there, for the same person.
	Ask *Asked
}

// Asked is a question of a Reply. With no Pillar it goes to the agent of the conversation.
type Asked struct{ Pillar, Text string }

// Refusal is the error of a command that will not do it. Text is for the person who started it.
type Refusal struct{ Text string }

func (r *Refusal) Error() string { return "chatsurfaces: the command is refused" }

// Commands is what CommandsKey serves. Once the provider's activation is released every method returns
// kernel.ErrInactive or nothing.
type Commands interface {
	// Register adds x under its verb as an effect of c's fiber, labelled CommandLabel(verb). It returns
	// ErrRegistration, and tenants.ErrName for a verb that is taken.
	Register(c *kernel.Context, x Command) error
	// List returns the commands that are there and enabled for the tenant of the handle in ctx, sorted by
	// verb and without their Run, for a help text.
	List(ctx context.Context) []Command
	// Inventory returns every registration, sorted by verb, then tenant.
	Inventory() []Registration
}

// CommandLabel is the ledger label of the registration of a command.
func CommandLabel(verb string) string { return "chatCommands:" + verb }
