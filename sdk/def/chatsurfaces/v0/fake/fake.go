// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the chatsurfaces definition (07-c4-plugin-sdk.md section
// 8.1): it keeps the rules that a dispatcher owes, in memory, and keeps every contribution readable. An
// envelope that it took waits until Work runs it. A question gets the answer of Answers, and is on record
// as Questions. It scrubs what the fake of pii knows, and each call of a contribution has the guard of the
// fakes. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	limit    = time.Second // of one call
	fallback = "incident"  // the pillar of a question that nothing gives one

	notLinked = "Link your account first."
)

// Question is one that reached the agent of a pillar.
type Question struct{ Tenant, Pillar, Subject, Actor, Text string }

// Taken is an envelope that the fake took, with the tenant that its surface resolved.
type Taken struct {
	Tenant, Surface string
	Envelope        chatsurfaces.InboundEnvelope
}

// Fake records what its plugin does, over every activation. What it took outlives one.
type Fake struct {
	calllog.Log
	rows  calllog.Rows
	pii   *piifake.Fake
	needs bool

	mu       sync.Mutex
	cur      *activation
	surfaces map[string]entry // by name, those that have left included
	commands map[string]chatsurfaces.Command
	people   map[[2]string]person // by tenant and person
	answers  func(Question) string
	refuse   error
	taken    []*taken
	asked    []Question
	sent     map[string]*chatsurfaces.MessageRef // by tenant, surface and key
	flights  map[string]*sync.Mutex
}

type person struct {
	by  identities.Caller
	may []tenants.Permission
}

type taken struct {
	Taken
	received time.Time
	done     bool
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin, which needs no other definition. Each tenant is there and has
// every row but where Disable says otherwise, and the people are those of Know.
func New() (*Fake, kernel.Plugin) { return dispatcher() }

// NewOnSite is New for a root with providers of tenants and identities, which say what tenants there are,
// who a person is and what that person may do.
func NewOnSite() (*Fake, kernel.Plugin) {
	return dispatcher(kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(identities.Key))
}

func dispatcher(needs ...kernel.Dep) (*Fake, kernel.Plugin) {
	scrub, _ := piifake.New()
	f := &Fake{pii: scrub, needs: len(needs) > 0, surfaces: map[string]entry{}, commands: map[string]chatsurfaces.Command{}, people: map[[2]string]person{},
		answers: func(Question) string { return "done" }, sent: map[string]*chatsurfaces.MessageRef{}, flights: map[string]*sync.Mutex{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/chatsurfaces-fake", Provides: []kernel.AnyKey{chatsurfaces.Key, chatsurfaces.CommandsKey}, Inject: needs,
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			a := &activation{f: f, act: c, surfaces: tenants.NewTable[entry](c, chatsurfaces.Key, &f.rows, &f.rows), commands: tenants.NewTable[chatsurfaces.Command](c, chatsurfaces.CommandsKey, &f.rows, &f.rows)}
			if f.needs {
				a.tenants, a.authz, a.ids = tenants.Key.Of(c), tenants.AuthzKey.Of(c), identities.Key.Of(c)
			}
			f.set(func() { f.cur = a })
			return errors.Join(chatsurfaces.Key.Provide(c, chatsurfaces.Registry(registry{a})), chatsurfaces.CommandsKey.Provide(c, chatsurfaces.Commands(commands{a})))
		}})
}

func (f *Fake) set(do func()) { f.mu.Lock(); defer f.mu.Unlock(); do() }

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row that a test
// mounts with no loader.
func (f *Fake) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

// Know says who a person of any surface is in the tenant of by, and what that person may do there.
func (f *Fake) Know(id string, by identities.Caller, may ...tenants.Permission) {
	f.set(func() { f.people[[2]string{by.Tenant(), id}] = person{by, may} })
}

// Answers sets what the agents answer.
func (f *Fake) Answers(do func(Question) string) { f.set(func() { f.answers = do }) }

// Refuse has the fake take no envelope and say why, or take them again with nil.
func (f *Fake) Refuse(err error) { f.set(func() { f.refuse = err }) }

// Taken returns every envelope that was taken, in order.
func (f *Fake) Taken() (out []Taken) {
	f.set(func() {
		for _, t := range f.taken {
			out = append(out, t.Taken)
		}
	})
	return out
}

// Questions returns every question that reached an agent, in order.
func (f *Fake) Questions() (out []Question) {
	f.set(func() { out = slices.Clone(f.asked) })
	return out
}

func (f *Fake) current() (a *activation) { f.set(func() { a = f.cur }); return a }

// Registry returns what the plugin provides now, for a test that calls it as its consumers do.
func (f *Fake) Registry() chatsurfaces.Registry { return registry{f.current()} }

// Inventory lists what is registered: the names of the surfaces, then the verbs of the commands.
func (f *Fake) Inventory() (out []string) {
	a := f.current()
	if a == nil {
		return nil
	}
	for _, r := range slices.Concat(a.surfaces.Inventory(), a.commands.Inventory()) {
		out = append(out, r.Name)
	}
	return out
}

// Surface returns the surface last registered under name with its links, and Command the command of a verb, so that a
// test can call them after their fiber is released.
func (f *Fake) Surface(name string) (s chatsurfaces.Surface, links chatsurfaces.Links, ok bool) {
	f.set(func() { e, found := f.surfaces[name]; s, links, ok = e.s, e.Links, found })
	return s, links, ok
}

// Command: see Surface.
func (f *Fake) Command(verb string) (x chatsurfaces.Command, ok bool) {
	f.set(func() { x, ok = f.commands[verb] })
	return x, ok
}

// Take has the fake take an envelope of a surface for the tenant of ctx, as if the surface had sent it.
func (f *Fake) Take(ctx context.Context, surface string, in chatsurfaces.InboundEnvelope) error {
	if err := in.Check(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	f.keep(h.Tenant(), surface, in)
	return nil
}

func (f *Fake) keep(tenant, surface string, in chatsurfaces.InboundEnvelope) {
	f.set(func() {
		if !slices.ContainsFunc(f.taken, func(t *taken) bool { return t.Tenant == tenant && t.Surface == surface && t.Envelope.Key == in.Key }) {
			f.taken = append(f.taken, &taken{Taken: Taken{tenant, surface, in}, received: time.Now()})
		}
	})
}

// Work runs each envelope that waits once, a stop before the others. One that fails waits on, and Work
// returns why.
func (f *Fake) Work(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var due []*taken
	f.set(func() {
		for _, t := range f.taken {
			if !t.done {
				due = append(due, t)
			}
		}
	})
	slices.SortStableFunc(due, func(x, y *taken) int { return cmp.Compare(late(x), late(y)) })
	var errs []error
	for _, t := range due {
		if t.done { // a stop ended it
			continue
		}
		err := a.work(tenantsfake.As(ctx, t.Tenant), t)
		f.set(func() { t.done = err == nil })
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func late(t *taken) int {
	if t.Envelope.Kind == chatsurfaces.Stop {
		return 0
	}
	return 1
}

// Drive has each surface post and each command run once for the tenant of ctx, for the generated
// two-tenant test. An answer that holds what another tenant sent fails, as does a contribution that is not
// called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	at := chatsurfaces.Place{Installation: "driven", Channel: "driven"}
	drive := func(name string, enter func() (func(), bool), call func(context.Context) (string, error)) {
		within, cancel := calllog.Entry(ctx)
		defer cancel()
		leave, ok := enter()
		if !ok {
			errs = append(errs, fmt.Errorf("%q was not called: %w", name, kernel.ErrInactive))
			return
		}
		defer leave()
		answer, err := call(within)
		errs = append(errs, calllog.Check(ctx, name, fmt.Sprint(answer, err)))
	}
	for _, e := range a.surfaces.All(ctx) {
		drive(e.Name, e.Enter, func(ctx context.Context) (string, error) {
			ref, err := e.Value.s.Post(ctx, &chatsurfaces.OutboundMessage{Key: "driven", At: at, Look: chatsurfaces.Notice, Text: calllog.Text(ctx)})
			return fmt.Sprintf("%+v", ref), err
		})
		drive(e.Name, e.Enter, func(ctx context.Context) (string, error) {
			err := e.Value.s.SetSession(ctx, at, "driven", chatsurfaces.Thread{Title: calllog.Text(ctx)})
			s, serr := e.Value.s.Session(ctx, at, "driven")
			return fmt.Sprintf("%+v", s), errors.Join(err, serr)
		})
	}
	for _, e := range a.commands.All(ctx) {
		drive(e.Name, e.Enter, func(ctx context.Context) (string, error) {
			r, err := e.Value.Run(ctx, &chatsurfaces.Invocation{Key: "driven", Surface: "driven", Kind: chatsurfaces.Typed, At: at, Person: chatsurfaces.Person{ID: "driven"}, Verb: e.Name, Text: calllog.Text(ctx)})
			if r == nil {
				return "", err
			}
			return fmt.Sprintf("%+v %+v", r.Message, r.Ask), err
		})
	}
	return errors.Join(errs...)
}

// entry is a surface with what its registration said.
type entry struct {
	s chatsurfaces.Surface
	chatsurfaces.Options
}

// activation is one activation of the plugin.
type activation struct {
	f        *Fake
	act      *kernel.Context
	surfaces *tenants.Table[entry]
	commands *tenants.Table[chatsurfaces.Command]
	guard    callguard.Guard
	// Of NewOnSite, nil in New.
	tenants tenants.Tenants
	authz   tenants.Authz
	ids     identities.Registry
}

// senderKey is the key of the sender in the context of the work on an envelope, with the activation whose
// word it is.
type senderKey struct{}

type sender struct {
	a *activation
	chatsurfaces.Sender
}

// registry and commands are what the plugin provides: the methods of the two interfaces and no other.
type (
	registry struct{ a *activation }
	commands struct{ a *activation }
)

func (r registry) Register(c *kernel.Context, name string, o chatsurfaces.Options, s chatsurfaces.Surface) error {
	if _, tree := tenants.Scope.From(c); tree {
		return fmt.Errorf("chatsurfaces fake: %q is in the tree of a tenant: %w", name, kernel.ErrScope)
	}
	if s == nil {
		return fmt.Errorf("%w: %q has no surface", chatsurfaces.ErrRegistration, name)
	}
	if err := o.Check(); err != nil {
		return err
	}
	if err := c.Effect(chatsurfaces.Label(name), func() (kernel.Disposer, error) { return r.a.surfaces.Add(c, name, entry{s, o}) }); err != nil {
		return err
	}
	r.a.f.set(func() { r.a.f.surfaces[name] = entry{s, o} })
	c.Go("serve "+name, func(ctx context.Context) error {
		if err := s.Serve(ctx, sink{r.a, c, name, s}); err != nil || ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("chatsurfaces fake: %q receives no more", name)
	})
	return nil
}

func (r registry) Inventory() []chatsurfaces.Registration { return r.a.surfaces.Inventory() }

func (x commands) Register(c *kernel.Context, cmd chatsurfaces.Command) error {
	if err := cmd.Check(); err != nil {
		return err
	}
	if err := c.Effect(chatsurfaces.CommandLabel(cmd.Verb), func() (kernel.Disposer, error) { return x.a.commands.Add(c, cmd.Verb, cmd) }); err != nil {
		return err
	}
	x.a.f.set(func() { x.a.f.commands[cmd.Verb] = cmd })
	return nil
}

func (x commands) List(ctx context.Context) (out []chatsurfaces.Command) {
	for _, e := range x.a.commands.All(ctx) {
		e.Value.Run = nil
		out = append(out, e.Value)
	}
	return out
}

func (x commands) Inventory() []chatsurfaces.Registration { return x.a.commands.Inventory() }

// sink takes the envelopes of one registration.
type sink struct {
	a    *activation
	c    *kernel.Context
	name string
	s    chatsurfaces.Surface
}

func (k sink) Send(ctx context.Context, in *chatsurfaces.InboundEnvelope) error {
	f := k.a.f
	f.AddTenant(ctx, "Send")
	leave, ok := k.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := in.Check(); err != nil {
		return err
	}
	var refuse error
	if f.set(func() { refuse = f.refuse }); refuse != nil {
		return refuse
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var tenant string
	var dropped error
	over := false // of the call that As is good for
	var mu sync.Mutex
	err := k.a.guard.Do(ctx, "", k.name, limit, k.c.Std(), k.c.Enter, func(ctx context.Context) (err error) {
		defer func() { mu.Lock(); over = true; mu.Unlock() }()
		tenant, err = k.s.ResolveTenant(ctx, in, func(ctx context.Context, tenant string) (context.Context, error) {
			mu.Lock()
			defer mu.Unlock()
			if over {
				return nil, chatsurfaces.ErrDropped
			}
			return k.a.as(ctx, tenant)
		})
		if errors.Is(err, chatsurfaces.ErrDropped) {
			dropped, err = err, nil
		}
		return err
	})
	if err = cmp.Or(err, dropped); err != nil {
		return err
	}
	if ctx, err = k.a.as(ctx, tenant); err != nil {
		return err
	}
	if _, err := k.a.surfaces.Lookup(ctx, k.name); err != nil {
		if errors.Is(err, tenants.ErrDisabled) {
			return fmt.Errorf("%w: %w", chatsurfaces.ErrDropped, err)
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.keep(tenant, k.name, *in)
	return nil
}

func (a *activation) as(ctx context.Context, tenant string) (context.Context, error) {
	if tenant == "" || tenant == tenants.Platform {
		return nil, chatsurfaces.ErrDropped
	}
	ctx = tenantsfake.As(ctx, tenant)
	if a.tenants == nil {
		return ctx, nil
	}
	rec, err := a.tenants.Record(ctx)
	if errors.Is(err, tenants.ErrNotFound) || err == nil && rec.Status != tenants.StatusActive {
		return nil, chatsurfaces.ErrDropped
	}
	return ctx, err
}

// find takes the lease of a call and returns the surface that name has for the tenant of ctx.
func (a *activation) find(ctx context.Context, method, name string, data ...string) (e tenants.Entry[entry], tenant string, leave func(), err error) {
	var holds [][]byte
	for _, d := range data {
		holds = append(holds, []byte(d))
	}
	a.f.Add(ctx, method, holds...)
	leave, ok := a.act.Enter()
	if !ok {
		return e, "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if err = ctx.Err(); err == nil {
		e, err = a.surfaces.Lookup(ctx, name)
	}
	if err != nil {
		leave()
		return e, "", nil, err
	}
	return e, h.Tenant(), leave, nil
}

// call has the surface of e do one thing. What it puts off, a person with no
// link and a pillar with no place are no failure of it.
func (a *activation) call(ctx context.Context, tenant string, e tenants.Entry[entry], do func(context.Context) error) error {
	var said error
	err := a.guard.Do(ctx, tenant, cmp.Or(e.Row, e.Name), limit, e.Std, e.Enter, func(ctx context.Context) error {
		err := do(ctx)
		if later := (*chatsurfaces.Later)(nil); errors.As(err, &later) || errors.Is(err, chatsurfaces.ErrNotLinked) || errors.Is(err, chatsurfaces.ErrLinked) || errors.Is(err, chatsurfaces.ErrNoPlace) {
			said, err = err, nil
		}
		return err
	})
	return cmp.Or(err, said)
}

func (a *activation) scrub(tenant string, texts ...*string) {
	for _, t := range texts {
		*t = a.f.pii.Scrub(tenant, *t)
	}
}

func (r registry) Post(ctx context.Context, surface string, m *chatsurfaces.OutboundMessage) (ref *chatsurfaces.MessageRef, err error) {
	if err := m.Check(); err != nil {
		return nil, err
	}
	a, f := r.a, r.a.f
	e, tenant, leave, err := a.find(ctx, "Post", surface, m.Title, m.Text)
	if err != nil {
		return nil, err
	}
	defer leave()
	at := tenant + "/" + surface + "/" + m.Key
	var turn *sync.Mutex
	f.set(func() {
		if f.flights[at] == nil {
			f.flights[at] = &sync.Mutex{}
		}
		turn = f.flights[at]
	})
	turn.Lock()
	defer turn.Unlock()
	if f.set(func() { ref = f.sent[at] }); ref != nil {
		return ref, nil
	}
	out := m.Clone()
	a.scrub(tenant, out.Texts()...)
	if err := a.call(ctx, tenant, e, func(ctx context.Context) (err error) { ref, err = e.Value.s.Post(ctx, out); return err }); err != nil {
		return nil, err
	}
	f.set(func() { f.sent[at] = ref })
	return ref, nil
}

func (r registry) UpdateMessage(ctx context.Context, surface string, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	if err := m.Check(); err != nil {
		return err
	}
	if ref == nil {
		return fmt.Errorf("%w: it has no reference", chatsurfaces.ErrMessage)
	}
	e, tenant, leave, err := r.a.find(ctx, "UpdateMessage", surface, m.Title, m.Text)
	if err != nil {
		return err
	}
	defer leave()
	out, at := m.Clone(), *ref
	r.a.scrub(tenant, out.Texts()...)
	return r.a.call(ctx, tenant, e, func(ctx context.Context) error { return e.Value.s.UpdateMessage(ctx, &at, out) })
}

func (r registry) Session(ctx context.Context, surface string, at chatsurfaces.Place, person string) (s *chatsurfaces.Session, err error) {
	e, tenant, leave, err := r.a.find(ctx, "Session", surface)
	if err != nil {
		return nil, err
	}
	defer leave()
	err = r.a.call(ctx, tenant, e, func(ctx context.Context) (err error) { s, err = e.Value.s.Session(ctx, at, person); return err })
	return s, err
}

func (r registry) SetSession(ctx context.Context, surface string, at chatsurfaces.Place, person string, t chatsurfaces.Thread) error {
	e, tenant, leave, err := r.a.find(ctx, "SetSession", surface, t.Title)
	if err != nil {
		return err
	}
	defer leave()
	r.a.scrub(tenant, &t.Title)
	return r.a.call(ctx, tenant, e, func(ctx context.Context) error { return e.Value.s.SetSession(ctx, at, person, t) })
}

func (r registry) Sender(ctx context.Context) (chatsurfaces.Sender, bool) {
	s, ok := ctx.Value(senderKey{}).(sender)
	return s.Sender, ok && s.a == r.a
}

func (r registry) Links(c *kernel.Context, surface string) (chatsurfaces.Links, error) {
	leave, ok := r.a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	e, err := r.a.surfaces.LookupProcess(surface)
	if err != nil {
		return nil, err
	}
	row, _ := composition.RowOf(c)
	if e.Value.Links == nil || tenants.RowID(row) != e.Value.LinksTo {
		return nil, fmt.Errorf("%w: %q", chatsurfaces.ErrLinks, surface)
	}
	return links{r.a, surface, e.Value.Links}, nil
}

// links is the links of a surface under the guard.
type links struct {
	a    *activation
	name string
	l    chatsurfaces.Links
}

func (l links) do(ctx context.Context, method string, call func(context.Context) error, data ...string) error {
	e, tenant, leave, err := l.a.find(ctx, method, l.name, data...)
	if err != nil {
		return err
	}
	defer leave()
	return l.a.call(ctx, tenant, e, call)
}

func (l links) Link(ctx context.Context, installation, person string) (out *chatsurfaces.Link, err error) {
	err = l.do(ctx, "Link", func(ctx context.Context) (err error) { out, err = l.l.Link(ctx, installation, person); return err })
	return out, err
}

func (l links) SetLink(ctx context.Context, installation, person string, v chatsurfaces.Link) error {
	return l.do(ctx, "SetLink", func(ctx context.Context) error { return l.l.SetLink(ctx, installation, person, v) }, v.Subject)
}

func (l links) Mail(ctx context.Context, installation, person string) (out string, err error) {
	err = l.do(ctx, "Mail", func(ctx context.Context) (err error) { out, err = l.l.Mail(ctx, installation, person); return err })
	return out, err
}

func (l links) Holds(ctx context.Context, installation, group string) (is bool, err error) {
	err = l.do(ctx, "Holds", func(ctx context.Context) (err error) { is, err = l.l.Holds(ctx, installation, group); return err })
	return is, err
}

// who says who a person is and whether that person may, or why not.
func (a *activation) who(ctx context.Context, in *chatsurfaces.InboundEnvelope, p tenants.Permission, verified bool) (by identities.Caller, no string, err error) {
	h, _ := tenants.FromContext(ctx)
	if in.Person.External {
		return by, "This is not permitted for external members.", nil
	}
	var may []tenants.Permission
	if a.ids == nil {
		a.f.set(func() { known := a.f.people[[2]string{h.Tenant(), in.Person.ID}]; by, may = known.by, known.may })
	} else if r, no := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil); no != nil {
		return by, "", no
	} else if by, err = a.ids.Verify(ctx, r); err != nil && !errors.Is(err, identities.ErrRejected) {
		return by, "", err
	}
	switch {
	case by.Subject() == "" || by.Tenant() != h.Tenant():
		return identities.Caller{}, notLinked, nil
	case verified && !by.Verified():
		return by, "Sign in to link your account first.", nil
	case p == "" || a.ids == nil && slices.Contains(may, p):
		return by, "", nil
	case a.ids == nil:
		return by, "You may not do this.", nil
	}
	if err := a.authz.Check(ctx, by.Subject(), p); errors.Is(err, tenants.ErrDenied) {
		return by, "You may not do this.", nil
	} else if err != nil {
		return by, "", err
	}
	return by, "", nil
}

// work runs one envelope.
func (a *activation) work(ctx context.Context, t *taken) error {
	in, r := &t.Envelope, registry{a}
	ctx = context.WithValue(ctx, senderKey{}, sender{a, chatsurfaces.Sender{Surface: t.Surface, At: in.At, Person: in.Person}})
	line := chatsurfaces.Interaction{Key: in.Key, Kind: in.Kind, At: in.At, Person: in.Person.ID, Verb: in.Verb, Ref: in.Ref, Received: t.received}
	line.At.Back = ""
	say := func(suffix, text string, only bool) error {
		m := &chatsurfaces.OutboundMessage{Key: in.Key + suffix, At: in.At, Look: chatsurfaces.Notice, To: in.Person.ID, Text: text}
		if only {
			m.Only = []string{in.Person.ID}
		}
		_, err := r.Post(ctx, t.Surface, m)
		return err
	}
	end := func(o chatsurfaces.Outcome, err error) error {
		line.Outcome = o
		return errors.Join(err, a.record(ctx, t.Surface, &line))
	}
	need, verified, unlinked := tenants.ChatAsk, false, false
	var cmd tenants.Entry[chatsurfaces.Command]
	if in.Kind == chatsurfaces.Typed || in.Kind == chatsurfaces.Click {
		var err error
		if cmd, err = a.commands.Lookup(ctx, in.Verb); err != nil {
			return end(chatsurfaces.Refused, say("/no", "This is not enabled in this profile.", true))
		}
		need, verified, unlinked = cmd.Value.Permission, cmd.Value.Verified, cmd.Value.Unlinked
	}
	by, no, err := a.who(ctx, in, need, verified)
	if line.Subject = by.Subject(); err != nil {
		return err
	}
	if no != "" && !(unlinked && no == notLinked) {
		return end(chatsurfaces.Refused, say("/no", no, true))
	}
	switch in.Kind {
	case chatsurfaces.Stop:
		a.f.set(func() {
			for _, o := range a.f.taken {
				if o.Tenant == t.Tenant && o.Surface == t.Surface && o.Envelope.Kind == chatsurfaces.Question && o.Envelope.At == in.At && !o.received.After(t.received) {
					o.done = true
				}
			}
		})
		return end(chatsurfaces.Done, r.SetSession(ctx, t.Surface, in.At, in.Person.ID, chatsurfaces.Thread{State: chatsurfaces.Active}))
	case chatsurfaces.Question:
		sum := sha256.Sum256([]byte(in.Text))
		line.Question = hex.EncodeToString(sum[:])
		return end(chatsurfaces.Answered, a.ask(ctx, t, by, in.Key, in.Pillar, in.Text))
	}
	inv := &chatsurfaces.Invocation{Key: in.Key, Surface: t.Surface, Kind: in.Kind, At: in.At, Person: in.Person, By: by, Verb: in.Verb, Ref: in.Ref, Text: in.Text, Message: in.Message, Received: t.received}
	var reply *chatsurfaces.Reply
	var refused *chatsurfaces.Refusal
	if err := a.guard.Do(ctx, t.Tenant, cmp.Or(cmd.Row, cmd.Name), limit, cmd.Std, cmd.Enter, func(ctx context.Context) (err error) {
		if reply, err = cmd.Value.Run(ctx, inv); errors.As(err, &refused) {
			return nil
		}
		return err
	}); err != nil {
		return err
	}
	if refused != nil {
		return end(chatsurfaces.Refused, say("/no", refused.Text, true))
	}
	if reply != nil && reply.Message != nil {
		m := reply.Message.Clone()
		m.Key = cmp.Or(m.Key, in.Key+"/reply")
		if m.At == (chatsurfaces.Place{}) {
			m.At = in.At
		}
		if _, err := r.Post(ctx, t.Surface, m); err != nil {
			return err
		}
	}
	if reply != nil && reply.Ask != nil {
		if _, no, err := a.who(ctx, in, tenants.ChatAsk, false); err != nil {
			return err
		} else if no != "" {
			return end(chatsurfaces.Refused, say("/no", no, true))
		}
		if err := a.ask(ctx, t, by, in.Key+"/ask", reply.Ask.Pillar, reply.Ask.Text); err != nil {
			return err
		}
	}
	return end(chatsurfaces.Done, nil)
}

// ask has the agent of a pillar answer.
func (a *activation) ask(ctx context.Context, t *taken, by identities.Caller, key, pillar, text string) error {
	r, at, person := registry{a}, t.Envelope.At, t.Envelope.Person.ID
	s, err := r.Session(ctx, t.Surface, at, person)
	if err != nil {
		return err
	}
	pillar = cmp.Or(s.Choose(pillar), fallback)
	if err := r.SetSession(ctx, t.Surface, at, person, chatsurfaces.Thread{State: chatsurfaces.Processing, Pillar: pillar, Title: text}); err != nil {
		return err
	}
	q := Question{t.Tenant, pillar, s.Subject, by.Subject(), text}
	var answers func(Question) string
	a.f.set(func() { answers = a.f.answers })
	answer := answers(q)
	a.f.set(func() { a.f.asked = append(a.f.asked, q) })
	if _, err := r.Post(ctx, t.Surface, &chatsurfaces.OutboundMessage{Key: key + "/answer", At: at, Look: chatsurfaces.Answer, Pillar: pillar, To: person, Text: answer}); err != nil {
		return err
	}
	return r.SetSession(ctx, t.Surface, at, person, chatsurfaces.Thread{State: chatsurfaces.Active, Run: "run-" + key})
}

func (a *activation) record(ctx context.Context, surface string, i *chatsurfaces.Interaction) error {
	e, tenant, leave, err := a.find(ctx, "Record", surface)
	if err != nil {
		return err
	}
	defer leave()
	return a.call(ctx, tenant, e, func(ctx context.Context) error { return e.Value.s.Record(ctx, i) })
}
