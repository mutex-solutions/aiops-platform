// SPDX-License-Identifier: Apache-2.0

package approvalsurfaceslack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	approvalsurfaceslack "github.com/mutex-solutions/aiops-platform/plugins/approval-surface-slack"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	chatfake "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// board is the surface that the cards go to.
type board struct {
	chatsurfaces.Surface
	mu     sync.Mutex
	cards  []*chatsurfaces.OutboundMessage
	places []chatsurfaces.Place
	states []chatsurfaces.State
	fails  error
}

func (*board) Serve(ctx context.Context, _ chatsurfaces.EnvelopeSink) error {
	<-ctx.Done()
	return ctx.Err()
}

func (b *board) Post(_ context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fails != nil {
		return nil, b.fails
	}
	at := m.At
	if at.Channel == "" {
		at = chatsurfaces.Place{Installation: "i", Channel: "of-" + m.Pillar}
	}
	b.cards, b.places = append(b.cards, m), append(b.places, at)
	return &chatsurfaces.MessageRef{At: at, ID: fmt.Sprint(len(b.cards) - 1)}, nil
}

func (b *board) UpdateMessage(_ context.Context, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var i int
	if _, err := fmt.Sscan(ref.ID, &i); err != nil {
		return err
	}
	b.cards[i] = m
	return nil
}

func (b *board) SetSession(_ context.Context, _ chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.states = append(b.states, t.State)
	return nil
}

// outbox hands events to the handlers of the row.
type outbox struct {
	events.Events
	handlers map[string]events.Handler
}

func (o *outbox) Subscribe(_ *kernel.Context, topic string, h events.Handler) error {
	o.handlers[topic] = h
	return nil
}

// painter has the executor of a catalogue of two actions, one of which needs a value. It plans and writes
// nothing.
var painter = kernel.Define(kernel.Plugin{ID: "aiops-test/painter", Inject: []kernel.Dep{kernel.Need(executors.Key)},
	Apply: func(c *kernel.Context, _ any) error { return executors.Key.Of(c).Register(c, "noop", catalogue{}) }})

type catalogue struct{ executors.Executor }

func (catalogue) Describe(context.Context) (*executors.Spec, error) {
	a := executors.ActionSpec{Name: "mark", Title: "Mark a workload", Tier: 1, Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: "put the mark back", Deadline: time.Minute, Window: time.Minute,
		Params: json.RawMessage(`{"type":"object","properties":{"mark":{"type":"string"}},"required":["mark"],"additionalProperties":false}`)}
	b := a
	b.Name, b.Title, b.Rollback, b.Params = "poke", "Poke a workload", changes.Noop, json.RawMessage(`{"type":"object","additionalProperties":false}`)
	return &executors.Spec{Actions: []executors.ActionSpec{a, b}}, nil
}

func (catalogue) Plan(_ context.Context, r *executors.PlanRequest) (*executors.Plan, error) {
	want := `{"mark":"blue"}`
	if r.Action == "poke" {
		want = `{}`
	}
	if string(r.Params) != want {
		return nil, executors.ErrParams
	}
	return &executors.Plan{Resolved: json.RawMessage(`{}`), PreState: json.RawMessage(`{}`)}, nil
}

type site struct {
	*testing.T
	root   *kernel.Root
	row    *kernel.Fiber
	board  *board
	out    *outbox
	floor  *approvalfake.Fake
	ledger *changesfake.Fake
	dir    *tenantsfake.Fake
	chat   *chatfake.Fake
	appr   approval.Approval
	led    changes.Changes
}

// around mounts the row beside fakes, with the ledger other in the place of the fake one where it is given.
func around(t *testing.T, chat bool, other ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), board: &board{}, out: &outbox{handlers: map[string]events.Handler{}}}
	var floor, ledger, dir, c kernel.Plugin
	s.floor, floor = approvalfake.New()
	s.ledger, ledger = changesfake.New()
	for _, p := range other {
		ledger = p
	}
	s.dir, dir = tenantsfake.New()
	_, actions := executorsfake.New()
	_, store := kvfake.New()
	kerneltest.Mount(s.root, dir, floor, ledger, actions, painter, store, kernel.Define(kernel.Plugin{ID: "aiops-test/outbox", Provides: []kernel.AnyKey{events.Key},
		Apply: func(c *kernel.Context, _ any) error { return events.Key.Provide(c, events.Events(s.out)) }}),
		kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(changes.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.appr, s.led = approval.Key.Of(c), changes.Key.Of(c)
				return nil
			}}))
	if chat {
		s.chat, c = chatfake.New()
		kerneltest.Mount(s.root, c, kernel.Define(kernel.Plugin{ID: "aiops-test/board", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return chatsurfaces.Key.Of(c).Register(c, "slack", chatsurfaces.Options{}, s.board)
			}}))
	}
	s.row = s.root.Plugin(approvalsurfaceslack.Plugin, nil)
	if chat {
		if err := s.row.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, who := range []string{"alice", "bob", "carol"} {
		s.dir.Bind("acme", identitiesfake.Issuer+"#"+who, tenants.Approver)
	}
	return s
}

// The obligations of the suite of chatsurfaces run on the three commands of the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is the mount that step 5 of plugin check looks up by its name.
func MountChatsurfaces(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := around(t, false)
	return conformance.Contribution(s.row), s.root
}

func (s *site) as() context.Context { return tenantsfake.As(s.Context(), "acme") }

func (s *site) hears(topic string, payload any) {
	s.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		s.Fatal(err)
	}
	if err := s.out.handlers[topic](s.as(), events.Event{ID: "e", Topic: topic, Payload: raw}); err != nil {
		s.Fatalf("%s: %v", topic, err)
	}
}

var thread = chatsurfaces.Place{Installation: "i", Channel: "c", Thread: "t"}

// clicks runs the command of a verb as who, and returns the word for that person and whether it is a
// refusal.
func (s *site) clicks(who string, a chatsurfaces.Action, text string) (reply *chatsurfaces.OutboundMessage, refused string) {
	s.Helper()
	x, ok := s.chat.Command(a.Verb)
	if !ok {
		s.Fatalf("there is no command %q", a.Verb)
	}
	var by identities.Caller = identitiesfake.Caller("acme", who, true)
	r, err := x.Run(s.as(), &chatsurfaces.Invocation{Key: who + a.Verb + a.Ref + text, Surface: "slack", Kind: chatsurfaces.Click, At: thread, Person: chatsurfaces.Person{ID: who}, By: by, Verb: a.Verb, Ref: a.Ref, Text: text})
	if no := (*chatsurfaces.Refusal)(nil); errors.As(err, &no) {
		return nil, no.Text
	}
	if err != nil {
		s.Fatalf("%s by %s: %v", a.Verb, who, err)
	}
	if len(r.Message.Only) != 1 || r.Message.Only[0] != who {
		s.Errorf("the answer to %s is for %v", who, r.Message.Only)
	}
	return r.Message, ""
}

func (s *site) card(i int) *chatsurfaces.OutboundMessage {
	s.Helper()
	s.board.mu.Lock()
	defer s.board.mu.Unlock()
	if len(s.board.cards) <= i {
		s.Fatalf("there are %d cards", len(s.board.cards))
	}
	return s.board.cards[i]
}

func field(m *chatsurfaces.OutboundMessage, name string) string {
	for _, f := range m.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

const target = "workload:eu-1/billing/Deployment/api"

// The way of an action from its button to its end, as the figure of 06-c3-chatops-oncall.md section 7 has
// it: alice asks for it and fills in its value, the card comes to the thread, and two others decide.
func TestAnAction(t *testing.T) {
	s := around(t, true)
	button := chatsurfaces.Action{Verb: "request", Ref: "mark" + "|" + target}
	form, _ := s.clicks("alice", button, "")
	if form == nil || len(form.Actions) != 1 || len(form.Actions[0].Form) != 1 || form.Actions[0].Form[0].Name != "mark" || form.Actions[0].Ref != button.Ref || len(s.ledger.Changes("acme")) != 0 {
		t.Fatalf("an action with a parameter: %+v", form)
	}
	for text, want := range map[string]string{`{"mark":""}`: "values do not fit", `{"mark":"x","other":"y"}`: "values do not fit", "why?": "from its button"} {
		if _, no := s.clicks("alice", button, text); !strings.Contains(no, want) {
			t.Errorf("the value %s: %q", text, no)
		}
	}
	for range 2 { // the job of the click may run again
		if m, no := s.clicks("alice", button, `{"mark":"blue"}`); m == nil {
			t.Fatalf("the request is refused: %s", no)
		}
	}
	all := s.ledger.Changes("acme")
	if len(all) != 1 || all[0].Requester != identitiesfake.Issuer+"#alice" || string(all[0].Plan.Params) != `{"mark":"blue"}` {
		t.Fatalf("the changes are %+v", all)
	}

	// The ledger asks for the approval at tier 3.
	p := all[0].Plan
	tk, err := s.appr.Request(s.as(), approval.Request{Digest: p.Digest(), ActionClass: p.Action, Targets: append(p.Blast[:0:0], p.Target), Tier: 3, Requester: all[0].Requester, Warning: "a controller undoes it"})
	if err != nil {
		t.Fatal(err)
	}
	s.hears(approval.TopicRequested, tk.Event())
	s.hears(approval.TopicRequested, tk.Event())
	c := s.card(0)
	if len(s.board.cards) != 1 || s.board.places[0] != thread || !strings.Contains(c.Title, "Approval needed") || !strings.Contains(c.Text, target) || field(c, "parameters") != `{"mark":"blue"}` || field(c, "approvals") != "0 of 2" || field(c, "warning") != "a controller undoes it" || len(c.Only) != 0 {
		t.Fatalf("the card is %+v at %+v", c, s.board.places)
	}
	approve, deny := c.Actions[0], c.Actions[1]
	id, nonce, _ := strings.Cut(approve.Ref, ".")
	if id != tk.ID || len(nonce) < 20 || !approve.Confirm || approve.Permission != tenants.ApprovalsDecide || approve.Except != tk.Requester || deny.Except != tk.Requester {
		t.Errorf("the buttons are %+v", c.Actions)
	}
	if s.board.states[len(s.board.states)-1] != chatsurfaces.Suspended {
		t.Errorf("while the approval is open the thread is %v", s.board.states)
	}

	// Who asks has no vote, a click that is not of this card has none, and one person has one.
	forged := approve
	forged.Ref = tk.ID + ".forged"
	if _, no := s.clicks("bob", forged, ""); !strings.Contains(no, "not known") {
		t.Errorf("a click with another nonce: %q", no)
	}
	if _, no := s.clicks("bob", chatsurfaces.Action{Verb: "approve", Ref: tk.ID}, ""); !strings.Contains(no, "not known") {
		t.Errorf("a vote with no nonce: %q", no)
	}
	if _, no := s.clicks("alice", approve, ""); !strings.Contains(no, "no vote") {
		t.Errorf("the vote of who asks: %q", no)
	}
	if m, _ := s.clicks("bob", approve, ""); m == nil || !strings.Contains(m.Text, "1 more") {
		t.Errorf("the first vote: %+v", m)
	}
	if _, no := s.clicks("bob", approve, ""); !strings.Contains(no, "voted already") {
		t.Errorf("the second vote of bob: %q", no)
	}
	now := s.floor.Tickets("acme")[0]
	if now.State != approval.Open || len(now.Decisions) != 1 || now.Decisions[0].Source != "approval-surface-slack" {
		t.Fatalf("after one vote the ticket is %+v", now)
	}
	s.hears(approval.TopicDecided, now.Event())
	if c = s.card(0); field(c, "approvals") != "1 of 2" || len(c.Actions) != 2 || c.Actions[0].Ref != approve.Ref {
		t.Errorf("after one vote the card is %+v", c)
	}
	if m, no := s.clicks("carol", approve, ""); m == nil || !strings.Contains(m.Text, "goes on") {
		t.Errorf("the last vote: %+v %s", m, no)
	}
	s.hears(approval.TopicDecided, s.floor.Tickets("acme")[0].Event())
	if c = s.card(0); !strings.HasPrefix(c.Title, "Approved") || len(c.Actions) != 0 || s.board.states[len(s.board.states)-1] != chatsurfaces.Processing {
		t.Errorf("an approved card is %+v, and the thread %v", c, s.board.states)
	}

	// The write and its end are edits of the card.
	ch := all[0]
	if err := s.ledger.Approve("acme", ch.ID); err != nil {
		t.Fatal(err)
	}
	token, err := s.led.Dispatch(s.as(), ch.ID, p)
	if err == nil {
		err = s.led.Report(s.as(), token, changes.Outcome{Result: changes.ResultLost})
	}
	if err != nil {
		t.Fatal(err)
	}
	ended, _ := s.led.Get(s.as(), ch.ID)
	s.hears(changes.TopicVerdict, ended.Event())
	if c = s.card(0); !strings.Contains(field(c, "change"), "uncertain") || !strings.Contains(field(c, "change"), "executor lost") || strings.Contains(field(c, "change"), "applied") || s.board.states[len(s.board.states)-1] != chatsurfaces.Active {
		t.Errorf("a change whose executor was lost is shown as %q, and the thread %v", field(c, "change"), s.board.states)
	}
	if len(s.board.cards) != 1 {
		t.Errorf("there are %d cards", len(s.board.cards))
	}
}

// asks is what the ledger does for its last change: it asks for the approval.
func (s *site) asks(who string) approval.Ticket {
	s.Helper()
	all, err := s.led.List(s.as(), changes.Filter{Limit: 1})
	if err != nil || len(all) != 1 {
		s.Fatalf("the last change is %+v, %v", all, err)
	}
	p := all[0].Plan
	tk, err := s.appr.Request(s.as(), approval.Request{Digest: p.Digest(), ActionClass: p.Action, Targets: append(p.Blast[:0:0], p.Target), Tier: 1, Requester: identitiesfake.Issuer + "#" + who})
	if err != nil {
		s.Fatal(err)
	}
	return tk
}

// pokes has who click on the action poke at a place, and proposes has who ask for the plan of the last change
// by the API.
func (s *site) pokes(who, key string, at chatsurfaces.Place) {
	s.Helper()
	x, _ := s.chat.Command("request")
	_, err := x.Run(s.as(), &chatsurfaces.Invocation{Key: key, Surface: "slack", Kind: chatsurfaces.Click, At: at, Person: chatsurfaces.Person{ID: who}, By: identitiesfake.Caller("acme", who, true), Verb: "request", Ref: "poke|" + target})
	if no := (*chatsurfaces.Refusal)(nil); err != nil && !errors.As(err, &no) {
		s.Fatal(err)
	}
}

func (s *site) proposes(who string) {
	s.Helper()
	all, err := s.led.List(s.as(), changes.Filter{Limit: 1})
	if err == nil {
		_, err = s.led.Propose(s.as(), identitiesfake.Caller("acme", who, true), all[0].Plan)
	}
	if err != nil {
		s.Fatal(err)
	}
}

// The place where a person asked for a plan is that of the card of that request alone: not of the ticket of
// somebody else who asks for the same plan first, nor of one that comes later, whoever asks for it.
func TestThePlaceOfACard(t *testing.T) {
	s := around(t, true)
	ends := func(tk approval.Ticket, card int, change string) {
		t.Helper()
		if _, no := s.clicks("bob", s.card(card).Actions[1], ""); no != "" {
			t.Fatalf("the deny is refused: %s", no)
		}
		if err := s.ledger.Deny("acme", change); err != nil {
			t.Fatal(err)
		}
		s.hears(approval.TopicDecided, tk.Event())
	}
	s.pokes("alice", "alice asks", thread)
	first := s.asks("alice")
	s.pokes("carol", "carol asks too", chatsurfaces.Place{Installation: "i", Channel: "elsewhere", Thread: "t"})
	s.hears(approval.TopicRequested, first.Event())
	ends(first, 0, "change-1")
	carols := s.asks("carol") // the ledger asks again for the one that waits
	s.hears(approval.TopicRequested, carols.Event())
	ends(carols, 1, "change-2")
	for i, who := range []string{"alice", "dave"} { // by the API, weeks later
		s.proposes(who)
		later := s.asks(who)
		s.hears(approval.TopicRequested, later.Event())
		ends(later, i+2, fmt.Sprint("change-", i+3))
	}
	var got []string
	for _, at := range s.board.places {
		got = append(got, at.Channel)
	}
	if want := []string{thread.Channel, "elsewhere", "of-incident", "of-incident"}; !slices.Equal(got, want) {
		t.Errorf("the cards stand in %v, want %v", got, want)
	}
}

// answers is a ledger that answers each proposal with a change in one state, as change-hub does where the gate
// denies the plan or somebody else has asked for it.
type answers struct {
	changes.Changes
	state changes.State
	all   []changes.Change // the newest first
	stop  context.CancelFunc
}

func (l *answers) Propose(_ context.Context, by identities.Caller, p changes.Plan) (changes.Change, error) {
	c := changes.Change{ID: fmt.Sprint("change-", len(l.all)+1), Plan: p, State: l.state, Requester: by.Subject()}
	l.all = append([]changes.Change{c}, l.all...)
	if l.stop != nil {
		l.stop()
		l.stop = nil
	}
	return c, nil
}

func (l *answers) List(_ context.Context, f changes.Filter) (out []changes.Change, _ error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	all := l.all
	if f.After != "" {
		at := slices.IndexFunc(all, func(c changes.Change) bool { return c.ID == f.After })
		if at < 0 {
			return nil, fmt.Errorf("%w: %q", changes.ErrUnknown, f.After)
		}
		all = all[at+1:]
	}
	for _, c := range all {
		if len(out) < limit && (len(f.States) == 0 || slices.Contains(f.States, c.State)) && (f.RollbackOf == "" || c.Plan.RollbackOf == f.RollbackOf) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (l *answers) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/answers", Provides: []kernel.AnyKey{changes.Key},
		Apply: func(x *kernel.Context, _ any) error { return changes.Key.Provide(x, changes.Changes(l)) }})
}

// The worker stops after the ledger has written the change but before the click has its id.
func TestARequestCutAfterTheProposal(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*changes.Change)
		want   int
	}{
		"waiting":        {func(*changes.Change) {}, 1},
		"planned":        {func(c *changes.Change) { c.State = changes.Planned }, 1},
		"another person": {func(c *changes.Change) { c.Requester = identitiesfake.Issuer + "#carol" }, 2},
		"another plan":   {func(c *changes.Change) { c.Plan.Resolved = json.RawMessage(`{"uid":"other"}`) }, 2},
		"decided":        {func(c *changes.Change) { c.State = changes.Denied }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			ledger := &answers{state: changes.PendingApproval}
			s := around(t, true, ledger.plugin())
			ctx, stop := context.WithCancel(s.as())
			defer stop()
			ledger.stop = stop
			x, _ := s.chat.Command("request")
			inv := &chatsurfaces.Invocation{Key: "one", Surface: "slack", Kind: chatsurfaces.Click, At: thread, Person: chatsurfaces.Person{ID: "alice"}, By: identitiesfake.Caller("acme", "alice", true), Verb: "request", Ref: "poke|" + target}
			_, _ = x.Run(ctx, inv)
			if len(ledger.all) != 1 || ctx.Err() == nil {
				t.Fatal("the proposal was not interrupted")
			}
			tc.change(&ledger.all[0])
			s.pokes("alice", inv.Key, thread)
			if len(ledger.all) != tc.want {
				t.Fatalf("after the retry there are %d changes, want %d", len(ledger.all), tc.want)
			}
			s.hears(approval.TopicRequested, s.asks("alice").Event())
			if s.board.places[0] != thread {
				t.Errorf("the card is at %+v", s.board.places[0])
			}
			ledger.all[0].State = changes.Denied
			r, err := x.Run(s.as(), inv)
			if err != nil || len(ledger.all) != tc.want || !strings.Contains(r.Message.Text, ledger.all[0].ID) {
				t.Errorf("the click did not keep the change: %+v, %v", r, err)
			}
		})
	}
}

// A change that was asked for in a thread has its card there, however late its ticket comes: the ledger asks
// again for the second of two changes on one ticket, and for one that was planned while nobody could be asked.
// A later ticket for the same person and plan has nothing of a change that ended without a card.
func TestAPlaceWaitsForItsChange(t *testing.T) {
	for name, c := range map[string]struct {
		ledger *answers
		does   func(s *site)
		who    string // whose ticket comes then
		want   string
	}{
		"a second click": {nil, func(s *site) {
			s.pokes("alice", "one", thread)
			s.hears(approval.TopicRequested, s.asks("alice").Event())
			s.pokes("alice", "two", thread)
			if n := len(s.ledger.Changes("acme")); n != 2 {
				s.Fatalf("two clicks made %d changes", n)
			}
			if _, no := s.clicks("bob", s.card(0).Actions[0], ""); no != "" {
				s.Fatalf("the vote is refused: %s", no)
			}
			if err := s.ledger.Approve("acme", "change-1"); err != nil {
				s.Fatal(err)
			}
		}, "alice", thread.Channel},
		"a click behind another person": {nil, func(s *site) {
			s.pokes("alice", "one", thread)
			s.hears(approval.TopicRequested, s.asks("alice").Event())
			s.pokes("carol", "two", thread)
			if _, no := s.clicks("bob", s.card(0).Actions[1], ""); no != "" {
				s.Fatalf("the deny is refused: %s", no)
			}
			if err := s.ledger.Deny("acme", "change-1"); err != nil {
				s.Fatal(err)
			}
		}, "carol", thread.Channel},
		"planned and asked for later": {&answers{state: changes.Planned}, func(s *site) { s.pokes("alice", "one", thread) }, "alice", thread.Channel},
		"denied at once": {&answers{state: changes.Denied}, func(s *site) {
			s.pokes("alice", "one", thread)
		}, "alice", "of-incident"},
		"ended before its card": {nil, func(s *site) {
			s.pokes("alice", "one", thread)
			tk := s.asks("alice")
			if err := errors.Join(s.floor.Lapse("acme", tk.ID), s.floor.Sweep("acme"), s.ledger.Lapse("acme", "change-1")); err != nil {
				s.Fatal(err)
			}
			s.hears(approval.TopicDecided, s.floor.Tickets("acme")[0].Event())
		}, "alice", "of-incident"},
	} {
		t.Run(name, func(t *testing.T) {
			var other []kernel.Plugin
			if c.ledger != nil {
				other = append(other, c.ledger.plugin())
			}
			s := around(t, true, other...)
			c.does(s)
			if c.want != thread.Channel { // by the API, weeks later
				if c.ledger != nil {
					c.ledger.state = changes.PendingApproval
				}
				s.proposes(c.who)
			}
			s.hears(approval.TopicRequested, s.asks(c.who).Event())
			if at := s.board.places[len(s.board.places)-1]; at.Channel != c.want {
				t.Errorf("the card of the ticket stands in %+v, want %s", at, c.want)
			}
		})
	}
}

func cardOf(t *testing.T, p changes.Plan) *chatsurfaces.OutboundMessage {
	t.Helper()
	on, err := entity.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p.Target = on
	ledger := &answers{all: []changes.Change{{ID: "change-2", Plan: p, State: changes.PendingApproval, Requester: identitiesfake.Issuer + "#alice"}}}
	s := around(t, true, ledger.plugin())
	tk, err := s.appr.Request(s.as(), approval.Request{Digest: p.Digest(), ActionClass: p.Action, Targets: []entity.Ref{on}, Tier: p.Tier, Requester: identitiesfake.Issuer + "#alice"})
	if err != nil {
		t.Fatal(err)
	}
	s.hears(approval.TopicRequested, tk.Event())
	return s.card(0)
}

// The plan of a rollback has the action and the parameters of the change that it undoes, and writes neither: its
// card says that it undoes a change, and what it writes back.
func TestTheCardOfARollback(t *testing.T) {
	c := cardOf(t, changes.Plan{Executor: "noop", Action: "scale", Params: json.RawMessage(`{"replicas":5}`), Resolved: json.RawMessage(`{}`), PreState: json.RawMessage(`{"replicas":9}`), Tier: 1, Rollback: "scale back", RollbackOf: "change-1"})
	if c.Title != "Approval needed: the rollback of scale" || c.Text != "the rollback of scale on "+target || field(c, "undoes") != "change-1" || field(c, "writes back") != `{"replicas":9}` || field(c, "parameters") != "" || field(c, "undo") != "" {
		t.Errorf("the card is %+v", c)
	}
}

// The action of the catalogue goes to the revision that the executor chose, not the one it found running.
func TestTheCardOfARollbackToAReplicaSet(t *testing.T) {
	c := cardOf(t, changes.Plan{Executor: "kubernetes", Action: "rollback-replicaset", Params: json.RawMessage(`{}`), Tier: 2, Rollback: "roll forward",
		Resolved: json.RawMessage(`{"uid":"u","to":{"replicaSet":"api-old","revision":7,"template":"digest"}}`), PreState: json.RawMessage(`{"from":{"replicaSet":"api-now","revision":8}}`)})
	if c.Title != "Approval needed: rollback-replicaset" || field(c, "ReplicaSet") != "api-old" || field(c, "revision") != "7" || field(c, "undo") != "roll forward" || field(c, "writes back") != "" {
		t.Errorf("the card is %+v", c)
	}
}

// The card of a ticket finds its change past the first page of changes that wait.
func TestTheCardOfARollbackAfterManyNewerChanges(t *testing.T) {
	on, err := entity.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	rollback := changes.Plan{Executor: "kubernetes", Action: "rollback-replicaset", Target: on, Params: json.RawMessage(`{}`), Tier: 2, Rollback: "roll forward",
		Resolved: json.RawMessage(`{"uid":"u","to":{"replicaSet":"api-old","revision":7,"template":"digest"}}`), PreState: json.RawMessage(`{"from":{"replicaSet":"api-now","revision":8}}`)}
	var all []changes.Change
	for i := range 100 {
		other := changes.Plan{Executor: "kubernetes", Action: "scale", Target: on, Params: json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, i+1)), Resolved: json.RawMessage(`{"uid":"u"}`), Tier: 1, Rollback: "scale back"}
		all = append(all, changes.Change{ID: fmt.Sprintf("change-%03d", 200-i), Plan: other, State: changes.PendingApproval, Requester: identitiesfake.Issuer + "#bob"})
	}
	requester := identitiesfake.Issuer + "#alice"
	all = append(all, changes.Change{ID: "change-001", Plan: rollback, State: changes.PendingApproval, Requester: requester})
	ledger := &answers{all: all}
	s := around(t, true, ledger.plugin())
	tk, err := s.appr.Request(s.as(), approval.Request{Digest: rollback.Digest(), ActionClass: rollback.Action, Targets: []entity.Ref{on}, Tier: rollback.Tier, Requester: requester})
	if err != nil {
		t.Fatal(err)
	}
	s.hears(approval.TopicRequested, tk.Event())
	c := s.card(0)
	if field(c, "ReplicaSet") != "api-old" || field(c, "revision") != "7" || field(c, "change") == "" || len(c.Actions) != 2 {
		t.Errorf("the card of a rollback behind 100 newer changes is %+v", c)
	}
}

// What an action cannot be asked for with.
func TestARefusedRequest(t *testing.T) {
	s := around(t, true)
	for ref, want := range map[string]string{
		"":                          "from its button",
		"poke":                      "from its button",
		"poke" + "|x":               "from its button",
		"scale|" + target:           "not enabled in this profile",
		"poke" + "|host:ext/pump-7": `does not take this target: "poke" takes [workload] and not "host:ext/pump-7".`,
	} {
		if m, no := s.clicks("alice", chatsurfaces.Action{Verb: "request", Ref: ref}, ""); m != nil || !strings.Contains(no, want) {
			t.Errorf("a request of %q: %+v %q", ref, m, no)
		}
	}
	if m, no := s.clicks("alice", chatsurfaces.Action{Verb: "request", Ref: "noop/" + "poke" + "|" + target}, ""); m == nil {
		t.Errorf("an action of a named executor, with no parameter: %s", no)
	}
	if n := len(s.ledger.Changes("acme")); n != 1 {
		t.Errorf("there are %d changes, want one", n)
	}
}

// A ticket that nobody asked for in Slack, and one on something else than a change, has its card in the
// channel of the pillar. With no channel the approval is for the API, and nothing is held up.
func TestATicketOfTheAPI(t *testing.T) {
	s := around(t, true)
	ask := func(n byte) approval.Ticket {
		t.Helper()
		tk, err := s.appr.Request(s.as(), approval.Request{Digest: [32]byte{n}, ActionClass: "plugin.purge", Targets: approvalfake.AskedGates().Targets, Tier: 1, Requester: identitiesfake.Issuer + "#alice"})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	s.board.fails = chatsurfaces.ErrNoPlace
	first := ask(1)
	s.hears(approval.TopicRequested, first.Event())
	if len(s.board.cards) != 0 {
		t.Fatal("there is a card in no channel")
	}
	s.board.fails = nil
	second := ask(2)
	s.hears(approval.TopicRequested, second.Event())
	if c := s.card(0); s.board.places[0].Channel != "of-incident" || field(c, "change") != "" || len(c.Actions) != 2 {
		t.Errorf("the card is %+v at %+v", c, s.board.places)
	}
	if m, _ := s.clicks("bob", s.card(0).Actions[1], ""); m == nil || !strings.Contains(m.Text, "denied") {
		t.Errorf("a deny is answered with %+v", m)
	}
	s.hears(approval.TopicDecided, s.floor.Tickets("acme")[1].Event())
	if c := s.card(0); !strings.HasPrefix(c.Title, "Denied") || field(c, "denied by") == "" || len(c.Actions) != 0 {
		t.Errorf("a denied card is %+v", c)
	}
	if _, no := s.clicks("carol", chatsurfaces.Action{Verb: "approve", Ref: strings.Replace(second.ID+".x", "x", "y", 1)}, ""); no == "" {
		t.Error("a click on a card that is over counts")
	}
	// The time of a ticket ends without a vote.
	third := ask(3)
	s.hears(approval.TopicRequested, third.Event())
	if err := errors.Join(s.floor.Lapse("acme", third.ID), s.floor.Sweep("acme")); err != nil {
		t.Fatal(err)
	}
	s.hears(approval.TopicDecided, s.floor.Tickets("acme")[2].Event())
	if c := s.card(1); !strings.Contains(c.Title, "Not approved in time") {
		t.Errorf("a ticket that lapsed is %+v", c)
	}
	s.hears(approval.TopicDecided, first.Event()) // the one with no card
	for _, topic := range []string{approval.TopicRequested, changes.TopicApplied} {
		s.hears(topic, "what is no event")
	}
}
