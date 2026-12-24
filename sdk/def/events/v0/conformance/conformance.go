// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the events definition: what every provider of
// events.Key and the fake must do (07-c4-plugin-sdk.md:1516; ADR-064 decisions 8, 12, 29
// and 30). The obligations half drives the outbox and its relay with test plugins that
// have a table of their own; the guard half holds the provider to its release and its
// method set. The package imports the standard library, sdk/kernel and driver-free
// definitions only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// badTopics are topics that the outbox cannot keep.
var badTopics = map[string]string{"a control character": "a\x00b", "no UTF-8": "a\xffb", "513 bytes": strings.Repeat("t", 513)}

// Mount mounts a provider of events.Key on a root and a store of its own.
type Mount func(t *testing.T) Env

// Env is one provider under test and what the cases need around it. Every function is
// called from the goroutine of the case.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber // ACTIVE
	// Remount mounts the provider's row again on the same store, after a case disposed of
	// it, and returns its fiber, ACTIVE.
	Remount func(t *testing.T) *kernel.Fiber
	// Caller mounts p as the row of a plugin that is no provider of events, known to
	// moduleTable, and returns its fiber, ACTIVE, and the scope that moduleTable answers.
	// Root serves sql to it, and its schema is StateSQL with the operations of State. A
	// second call with the same p mounts the same plugin again.
	Caller func(t *testing.T, p kernel.Plugin) (f *kernel.Fiber, scope string)
	// Platform is a platformSql view on the store.
	Platform sql.Platform
	// Settle gives the relay a chance to deliver: it runs a pass of a fake, and waits a
	// moment for a relay that runs on its own. The suite calls it until it sees what it
	// waits for, so a failed delivery is no error of Settle.
	Settle func(ctx context.Context) error
	// Purge calls the reconciler that the provider declared for the kind events, with
	// durable.OpPurge.
	Purge func(ctx context.Context, scope string) error
	// Residue counts the subscriptions and acknowledgements that the store holds for a
	// scope in the tenant of ctx.
	Residue func(ctx context.Context, scope string) (int, error)
	// Drained is the function that the provider registered with the drained service.
	Drained func(ctx context.Context) (bool, error)
	// Disposed returns what that function answered in the disposer of its registration, the
	// last time that the provider was disposed.
	Disposed func() (bool, error)
	// Sweep drops at once every event that the provider would drop after its retention.
	Sweep func(ctx context.Context) error
	// CallerRows counts the events that the role of the provider's caller path sees under
	// the handle of ctx, which may hold none.
	CallerRows func(ctx context.Context) (int, error)
	// ReadOutside reads the table of StateSQL with the role of the provider's relay, and
	// returns the refusal: that role reaches no table outside the outbox.
	ReadOutside func(ctx context.Context) error
	// WriteAs writes an event under the handle of ctx by calling the write function of
	// the outbox itself: with the role of the mounted provider, or with that of a plugin
	// that is no provider of events.
	WriteAs func(ctx context.Context, provider bool, topic string) error
}

// StateSQL is the schema of a test plugin: the state that its events report.
const StateSQL = `CREATE TABLE conformance_state (tenant_id text NOT NULL, name text NOT NULL, PRIMARY KEY (tenant_id, name));`

// StateRow is one row of the state of a test plugin.
type StateRow struct {
	Name string `sql:"name"`
}

var (
	putState   = sql.Insert[StateRow, StateRow]("put_state", "conformance_state")
	countState = sql.Count[StateRow]("count_state", "conformance_state", []sql.Filter{{Column: "name", Op: sql.FilterEqual}})
	// State is the catalog of a test plugin.
	State = sql.Catalog{Operations: []sql.OperationDecl{putState, countState}}
)

const (
	tenantA, tenantB = "tenant-a", "tenant-b"
	work             = "work"
	// patience bounds a wait for a delivery. A relay may back off after a failed one.
	patience = time.Minute
)

// delivery is one call of a handler.
type delivery struct {
	event  events.Event
	tenant string
}

func (d delivery) String() string {
	return fmt.Sprintf("%s:%s#%d", d.tenant, d.event.Payload, d.event.Seq)
}

// caller is one test plugin: it emits, and subscribes to its topics when it has any.
type caller struct {
	env    Env
	plugin kernel.Plugin
	fiber  *kernel.Fiber
	scope  string

	mu      sync.Mutex
	c       *kernel.Context
	view    events.Events
	db      sql.DB
	verdict func(events.Event) error // nil accepts every event
	calls   []delivery               // every call of the handler
	taken   []delivery               // those that it accepted
}

// join mounts a test plugin that subscribes to topics.
func join(t *testing.T, env Env, name string, topics ...string) *caller {
	t.Helper()
	p := &caller{env: env}
	p.plugin = kernel.Define(kernel.Plugin{ID: "conformance/" + name, Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)}, Apply: p.apply(topics)})
	p.back(t)
	return p
}

func (p *caller) apply(topics []string) func(*kernel.Context, any) error {
	return func(c *kernel.Context, _ any) error {
		p.mu.Lock()
		p.c, p.view, p.db = c, events.Key.Of(c), sql.Key.Of(c)
		view := p.view
		p.mu.Unlock()
		for _, topic := range topics {
			if err := view.Subscribe(c, topic, p.handle); err != nil {
				return err
			}
		}
		return nil
	}
}

// copyIn mounts the plugin of p, whose row is known by now, once more in the tree of a tenant, as a
// plugin of tenant scope is, and subscribes it to topics there.
func (p *caller) copyIn(t *testing.T, tenant string, topics ...string) *caller {
	t.Helper()
	q := &caller{env: p.env, plugin: p.plugin, scope: p.scope}
	q.plugin.Apply = q.apply(topics)
	q.fiber = deftest.Tree(t, p.env.Root, tenant).Plugin(q.plugin, nil)
	deftest.Active(t, q.fiber)
	return q
}

func (p *caller) back(t *testing.T) {
	t.Helper()
	p.fiber, p.scope = p.env.Caller(t, p.plugin)
	deftest.Active(t, p.fiber)
}

func (p *caller) leave(t *testing.T) {
	t.Helper()
	deftest.Dispose(t, p.env.Root, p.fiber)
}

func (p *caller) handle(ctx context.Context, e events.Event) error {
	h, _ := tenants.FromContext(ctx)
	d := delivery{e, h.Tenant()}
	p.mu.Lock()
	p.calls = append(p.calls, d)
	verdict := p.verdict
	p.mu.Unlock()
	if verdict != nil {
		if err := verdict(e); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.taken = append(p.taken, d)
	return nil
}

// judge sets what the handler answers from now on; nil accepts every event.
func (p *caller) judge(verdict func(events.Event) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.verdict = verdict
}

func (p *caller) views() (*kernel.Context, events.Events, sql.DB) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.c, p.view, p.db
}

// called and took return the deliveries whose payload is one of payloads, all for none.
func (p *caller) called(payloads ...string) []delivery { return p.pick(&p.calls, payloads) }
func (p *caller) took(payloads ...string) []delivery   { return p.pick(&p.taken, payloads) }

func (p *caller) pick(from *[]delivery, payloads []string) []delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []delivery
	for _, d := range *from {
		if len(payloads) == 0 || slices.Contains(payloads, string(d.event.Payload)) {
			out = append(out, d)
		}
	}
	return out
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// emit commits one event in a transaction of p under tenant.
func (p *caller) emit(t *testing.T, tenant, topic, payload string) {
	t.Helper()
	_, view, db := p.views()
	if err := db.InTx(as(t, tenant), func(tx sql.Tx) error {
		return view.EmitTx(tx, events.Event{Topic: topic, Payload: []byte(payload)})
	}); err != nil {
		t.Fatalf("emit %s for %s: %v", payload, tenant, err)
	}
}

// states counts the state rows of p with the name, under tenant.
func (p *caller) states(t *testing.T, tenant, name string) (n int64) {
	t.Helper()
	_, _, db := p.views()
	ctx := as(t, tenant)
	if err := db.InTx(ctx, func(tx sql.Tx) (err error) {
		n, err = sql.Exec(ctx, tx, countState, StateRow{Name: name})
		return err
	}); err != nil {
		t.Fatalf("count the state %s of %s: %v", name, tenant, err)
	}
	return n
}

// wait settles the relay until ok holds.
func (env Env) wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		if err := env.Settle(t.Context()); err != nil {
			t.Fatalf("settle: %v", err)
		}
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("after %s: no %s", patience, what)
		}
	}
}

// drained asks the registered function and the method for one answer. A delivery may end
// between the two questions, so the method is held to the answers on both sides of it.
func (env Env) drained(t *testing.T, view events.Events) bool {
	t.Helper()
	registered := func() bool {
		ok, err := env.Drained(t.Context())
		if err != nil {
			t.Fatalf("the registered Drained(): %v", err)
		}
		return ok
	}
	before := registered()
	got, err := view.Drained(t.Context())
	if after := registered(); err != nil || got != before && got != after {
		t.Fatalf("Events.Drained() = %v, %v; the registered function said %v before and %v after", got, err, before, after)
	}
	return got
}

func (env Env) residue(t *testing.T, tenant, scope string) int {
	t.Helper()
	n, err := env.Residue(as(t, tenant), scope)
	if err != nil {
		t.Fatalf("residue of %s in %s: %v", scope, tenant, err)
	}
	return n
}

var errVerdict = errors.New("conformance: the handler refuses the event")

func refuse(events.Event) error { return errVerdict }

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "events", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "events.O1 a state change and its event commit together or not at all", func(t *testing.T) {
			env := mount(t)
			writer, reader := join(t, env, "writer"), join(t, env, "reader", work)
			_, view, db := writer.views()
			ctx := as(t, tenantA)
			change := func(name string, end error) error {
				return db.InTx(ctx, func(tx sql.Tx) error {
					if _, err := sql.Exec(ctx, tx, putState, StateRow{Name: name}); err != nil {
						return err
					}
					if err := view.EmitTx(tx, events.Event{Topic: work, Payload: []byte(name)}); err != nil {
						return err
					}
					return end
				})
			}
			if err := change("dropped", errVerdict); !errors.Is(err, errVerdict) {
				t.Fatalf("the transaction that fails = %v", err)
			}
			if err := change("kept", nil); err != nil {
				t.Fatal(err)
			}
			env.wait(t, "delivery of the committed event", func() bool { return len(reader.took("kept")) > 0 })
			// The dropped event was written first, so it would have come first.
			if got := reader.called("dropped"); len(got) > 0 {
				t.Errorf("an event of a rolled back transaction was delivered: %v", got)
			}
			if kept, dropped := writer.states(t, tenantA, "kept"), writer.states(t, tenantA, "dropped"); kept != 1 || dropped != 0 {
				t.Errorf("state rows: %d kept and %d dropped, want 1 and 0", kept, dropped)
			}
		})

		rec.Run(t, "events.O2 an emit without a tenant is refused and names rule 4", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			_, view, db := p.views()
			if err := db.InTx(t.Context(), func(tx sql.Tx) error {
				err := view.EmitTx(tx, events.Event{Topic: work, Payload: []byte("no tenant")})
				if !errors.Is(err, events.ErrRule4) || !strings.Contains(err.Error(), "rule 4") {
					t.Errorf("EmitTx in a transaction of sql with no handle = %v, want ErrRule4, which names the rule", err)
				}
				return nil
			}); err != nil {
				t.Errorf("the transaction = %v", err)
			}
			if err := view.EmitTx(nil, events.Event{Topic: work}); !errors.Is(err, events.ErrInvalidSpec) {
				t.Errorf("EmitTx on no transaction = %v", err)
			}
			if err := db.InTx(as(t, tenantA), func(tx sql.Tx) error {
				if err := view.EmitTx(tx, events.Event{}); !errors.Is(err, events.ErrTopicRequired) {
					t.Errorf("EmitTx with no topic = %v", err)
				}
				return nil
			}); err != nil {
				t.Error(err)
			}
			for what, topic := range badTopics {
				if err := db.InTx(tenantsfake.As(t.Context(), tenantA), func(tx sql.Tx) error {
					if err := view.EmitTx(tx, events.Event{Topic: topic}); !errors.Is(err, events.ErrTopicRequired) {
						t.Errorf("EmitTx of a topic with %s = %v, want ErrTopicRequired", what, err)
					}
					return nil
				}); err != nil {
					t.Errorf("the transaction of a refused topic with %s = %v", what, err)
				}
			}
			p.emit(t, tenantA, work, "last")
			env.wait(t, "delivery of the last event", func() bool { return len(p.took("last")) > 0 })
			if got := p.called("no tenant", ""); len(got) > 0 {
				t.Errorf("a refused emit was delivered: %v", got)
			}
		})

		rec.Run(t, "events.O3 a failed delivery and a restart deliver again under the same id", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			tries := 0
			p.judge(func(e events.Event) error {
				switch tries++; tries {
				case 1:
					return errVerdict
				case 2:
					panic("conformance: the handler panics")
				}
				return nil
			})
			p.emit(t, tenantA, work, "retried")
			env.wait(t, "delivery after an error and a panic", func() bool { return len(p.took("retried")) > 0 })
			if st, err := env.Provider.State(t.Context()); err != nil || st != kernel.Active {
				t.Fatalf("the provider is %s, %v, after a handler panicked", st, err)
			}
			p.judge(refuse)
			p.emit(t, tenantA, work, "restarted")
			env.wait(t, "first delivery before the restart", func() bool { return len(p.called("restarted")) > 0 })
			deftest.Dispose(t, env.Root, env.Provider)
			before := len(p.called("restarted"))
			p.judge(nil)
			env.Provider = env.Remount(t)
			env.wait(t, "delivery after the restart", func() bool { return len(p.took("restarted")) > 0 })
			if got := len(p.called("restarted")); got <= before {
				t.Errorf("%d calls after the restart, %d before", got, before)
			}
			for _, payload := range []string{"retried", "restarted"} {
				calls := p.called(payload)
				for _, d := range calls {
					if d.event.ID == "" || d.event.ID != calls[0].event.ID || d.event.Seq != calls[0].event.Seq {
						t.Errorf("%s: a delivery with id %q and seq %d after one with %q and %d", payload, d.event.ID, d.event.Seq, calls[0].event.ID, calls[0].event.Seq)
					}
				}
			}
			if a, b := p.took("retried")[0].event, p.took("restarted")[0].event; a.ID == b.ID {
				t.Errorf("two events share the id %q", a.ID)
			}
		})

		rec.Run(t, "events.O4 seq order is commit order within a tenant", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			for round := range 3 {
				commits := race(t, p, round)
				env.wait(t, "delivery of both events", func() bool { return len(p.took(commits[0])) > 0 && len(p.took(commits[1])) > 0 })
				first, second := p.took(commits[0])[0].event, p.took(commits[1])[0].event
				if first.Seq >= second.Seq {
					t.Fatalf("%s committed before %s and has seq %d, not below %d", first.Payload, second.Payload, first.Seq, second.Seq)
				}
			}
			var last int64
			for _, d := range p.took() { // no delivery failed, so the order is the relay's
				if d.event.Seq < last {
					t.Errorf("deliveries out of seq order: %v", p.took())
				}
				last = d.event.Seq
			}
			p.emit(t, tenantB, work, "other tenant")
			env.wait(t, "delivery for the other tenant", func() bool { return len(p.took("other tenant")) > 0 })
			if got := p.took("other tenant")[0]; got.event.Seq != 1 {
				t.Errorf("the first event of a tenant has seq %d, want a counter of its own from 1", got.event.Seq)
			}
		})

		rec.Run(t, "events.O5 a delivery carries the handle of the writing transaction", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			p.emit(t, tenantA, work, tenantB)
			env.wait(t, "delivery", func() bool { return len(p.took(tenantB)) > 0 })
			if got := p.took()[0]; got.tenant != tenantA {
				t.Errorf("delivered under %q, want %q, whatever the payload says", got.tenant, tenantA)
			}
		})

		rec.Run(t, "events.O6 subscribers acknowledge apart", func(t *testing.T) {
			env := mount(t)
			bad, good := join(t, env, "bad", work), join(t, env, "good", work)
			bad.judge(func(e events.Event) error {
				if strings.HasPrefix(string(e.Payload), "poison") {
					return errVerdict
				}
				return nil
			})
			bad.emit(t, tenantA, work, "poison")
			bad.emit(t, tenantA, work, "after")
			bad.emit(t, tenantB, work, "elsewhere")
			env.wait(t, "delivery to the good subscriber", func() bool { return len(good.took("poison", "after", "elsewhere")) >= 3 })
			env.wait(t, "delivery to the bad subscriber in another tenant", func() bool { return len(bad.took("elsewhere")) > 0 })
			env.wait(t, "failed delivery", func() bool { return len(bad.called("poison")) > 0 })
			if got := bad.took("poison", "after"); len(got) > 0 {
				t.Errorf("the bad subscriber took %v while its head fails", got)
			}
			bad.judge(nil)
			env.wait(t, "delivery to the bad subscriber once it accepts", func() bool { return len(bad.took("poison")) > 0 && len(bad.took("after")) > 0 })
		})

		rec.Run(t, "events.O7 topics with no subscriber hold nothing up", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			for i := range 25 {
				p.emit(t, []string{tenantA, tenantB}[i%2], "nobody", fmt.Sprint(i))
			}
			_, view, _ := p.views()
			if !env.drained(t, view) {
				t.Error("Drained() is false with events that nobody subscribes to")
			}
			p.emit(t, tenantA, work, "heard")
			env.wait(t, "delivery behind the unheard events", func() bool { return len(p.took("heard")) > 0 })
			env.wait(t, "true Drained()", func() bool { return env.drained(t, view) })
			if got := p.called(); len(got) != len(p.called("heard")) {
				t.Errorf("deliveries of a topic that the subscriber does not name: %v", got)
			}
		})

		rec.Run(t, "events.O8 the relay reaches two tenants and the caller path one", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			p.emit(t, tenantA, work, "a1")
			p.emit(t, tenantA, work, "a2")
			p.emit(t, tenantB, work, "b1")
			env.wait(t, "delivery for both tenants", func() bool {
				return len(p.took("a1")) > 0 && len(p.took("a2")) > 0 && len(p.took("b1")) > 0
			})
			for _, d := range p.took() {
				if want := map[byte]string{'a': tenantA, 'b': tenantB}[d.event.Payload[0]]; d.tenant != want {
					t.Errorf("%s was delivered under %s", d.event.Payload, d.tenant)
				}
			}
			for ctx, want := range map[context.Context]int{as(t, tenantA): 2, as(t, tenantB): 1, t.Context(): 0} {
				h, _ := tenants.FromContext(ctx)
				if n, err := env.CallerRows(ctx); err != nil || n != want {
					t.Errorf("the caller path sees %d events, %v, under the handle %q, want %d", n, err, h.Tenant(), want)
				}
			}
			if err := env.ReadOutside(t.Context()); err == nil {
				t.Error("the relay reads a table of another plugin")
			}
		})

		rec.Run(t, "events.O9 Drained is false with an unacknowledged event and true after", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			_, view, _ := p.views()
			if !env.drained(t, view) {
				t.Error("Drained() of an empty outbox is false")
			}
			p.judge(refuse)
			p.emit(t, tenantA, work, "held")
			if env.drained(t, view) {
				t.Error("Drained() is true before the first delivery")
			}
			env.wait(t, "failed delivery", func() bool { return len(p.called("held")) > 0 })
			if env.drained(t, view) {
				t.Error("Drained() is true with a delivery that failed")
			}
			p.judge(nil)
			env.wait(t, "true Drained()", func() bool { return env.drained(t, view) })
			if len(p.took("held")) == 0 {
				t.Error("Drained() is true and the event was never taken")
			}
		})

		rec.Run(t, "events.O10 the registered Drained answers after the provider quiesced", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			// leaves disposes of the provider and wants one answer in the disposer of the
			// registration, where the launcher asks, and after it.
			leaves := func(want bool, when string) {
				t.Helper()
				deftest.Dispose(t, env.Root, env.Provider)
				for where, ask := range map[string]func() (bool, error){"from the disposer": env.Disposed,
					"after the release": func() (bool, error) { return env.Drained(t.Context()) }} {
					if ok, err := ask(); err != nil || ok != want {
						t.Errorf("Drained() %s with %s = %v, %v; want %v", where, when, ok, err, want)
					}
				}
			}
			p.judge(refuse)
			p.emit(t, tenantB, work, "new") // the relay may not have seen the tenant yet
			leaves(false, "an event of a new tenant")
			env.Provider = env.Remount(t)
			env.wait(t, "failed delivery", func() bool { return len(p.called("new")) > 0 })
			leaves(false, "an event that its subscriber refused")
			p.judge(nil)
			env.Provider = env.Remount(t)
			env.wait(t, "true Drained()", func() bool { ok, err := env.Drained(t.Context()); return ok && err == nil })
			leaves(true, "nothing held")
		})

		rec.Run(t, "events.O11 a purge drops one scope of one tenant", func(t *testing.T) {
			env := mount(t)
			writer, gone, stays := join(t, env, "writer"), join(t, env, "gone", work), join(t, env, "stays", work)
			writer.emit(t, tenantA, work, "a")
			writer.emit(t, tenantB, work, "b")
			_, view, _ := writer.views()
			env.wait(t, "true Drained()", func() bool {
				return len(gone.took("a", "b")) >= 2 && len(stays.took("a", "b")) >= 2 && env.drained(t, view)
			})
			gone.leave(t)
			type at struct{ tenant, scope string }
			before := map[at]int{}
			for _, k := range []at{{tenantA, gone.scope}, {tenantB, gone.scope}, {tenantA, stays.scope}, {tenantB, stays.scope}} {
				if before[k] = env.residue(t, k.tenant, k.scope); before[k] == 0 {
					t.Errorf("%v holds no subscription after a delivery", k)
				}
			}
			if err := env.Purge(t.Context(), gone.scope); err == nil {
				t.Error("a purge with no tenant handle is accepted")
			}
			if err := env.Purge(as(t, tenantA), gone.scope); err != nil {
				t.Fatalf("purge: %v", err)
			}
			before[at{tenantA, gone.scope}] = 0
			for k, want := range before {
				if got := env.residue(t, k.tenant, k.scope); got != want {
					t.Errorf("%v holds %d subscriptions and acknowledgements after the purge, want %d", k, got, want)
				}
			}
			// The scope that was purged waits for nothing more in the tenant.
			writer.emit(t, tenantA, work, "later")
			env.wait(t, "delivery to the one that stays", func() bool { return len(stays.took("later")) > 0 })
			env.wait(t, "true Drained() after the purge", func() bool { return env.drained(t, view) })
			if got := env.residue(t, tenantA, gone.scope); got != 0 {
				t.Errorf("an event after the purge left %d subscriptions and acknowledgements of the purged scope", got)
			}
			// The purge of an emitter takes no event that a subscriber still waits for.
			stays.judge(refuse)
			writer.emit(t, tenantA, work, "orphan")
			env.wait(t, "failed delivery", func() bool { return len(stays.called("orphan")) > 0 })
			writer.leave(t)
			if err := env.Purge(as(t, tenantA), writer.scope); err != nil {
				t.Fatalf("purge of the emitter: %v", err)
			}
			stays.judge(nil)
			env.wait(t, "delivery of an event whose emitter was purged", func() bool { return len(stays.took("orphan")) > 0 })
		})

		rec.Run(t, "events.O12 a subscriber that left is not called and finds its events when it is back", func(t *testing.T) {
			env := mount(t)
			one, two, three := join(t, env, "one", work), join(t, env, "two", work), join(t, env, "three", work)
			all := []*caller{one, two, three}
			three.emit(t, tenantA, work, "first")
			env.wait(t, "delivery to all three", func() bool {
				return !slices.ContainsFunc(all, func(p *caller) bool { return len(p.took("first")) == 0 })
			})
			c, view, _ := three.views()
			accept := func(context.Context, events.Event) error { return nil }
			if err := view.Subscribe(c, work, accept); !errors.Is(err, events.ErrSubscribed) {
				t.Errorf("a second subscription of one scope to one topic = %v", err)
			}
			if err := view.Subscribe(c, "", accept); !errors.Is(err, events.ErrTopicRequired) {
				t.Errorf("Subscribe with no topic = %v", err)
			}
			for what, topic := range badTopics {
				if err := view.Subscribe(c, topic, accept); !errors.Is(err, events.ErrTopicRequired) {
					t.Errorf("Subscribe to a topic with %s = %v, want ErrTopicRequired", what, err)
				}
			}
			if err := view.Subscribe(c, "other", nil); !errors.Is(err, events.ErrInvalidSpec) {
				t.Errorf("Subscribe with no handler = %v", err)
			}
			one.leave(t)
			two.leave(t)
			three.emit(t, tenantA, work, "second")
			env.wait(t, "delivery to the one that stayed", func() bool { return len(three.took("second")) > 0 })
			if env.drained(t, view) {
				t.Error("Drained() is true while the event waits for two subscribers that left")
			}
			if got := append(one.called("second"), two.called("second")...); len(got) > 0 {
				t.Errorf("a subscriber that left was called: %v", got)
			}
			one.back(t)
			two.back(t)
			env.wait(t, "delivery to the two that are back", func() bool { return len(one.took("second")) > 0 && len(two.took("second")) > 0 })
			env.wait(t, "true Drained()", func() bool { return env.drained(t, view) })
			if a, b := one.took("second")[0].event.ID, three.took("second")[0].event.ID; a != b {
				t.Errorf("one event has the ids %q and %q", a, b)
			}
		})

		rec.Run(t, "events.O13 a provider mounted at run time writes the outbox and no other plugin does", func(t *testing.T) {
			env := mount(t)
			p := join(t, env, "both", work)
			p.emit(t, tenantA, work, "before")
			deftest.Dispose(t, env.Root, env.Provider)
			env.Provider = env.Remount(t)
			if err := env.WriteAs(as(t, tenantA), false, work); err == nil {
				t.Error("a plugin that is no provider of events called the write function")
			}
			if err := env.WriteAs(as(t, tenantA), true, work); err != nil {
				t.Errorf("the provider mounted at run time cannot call the write function: %v", err)
			}
			if err := env.WriteAs(t.Context(), true, work); err == nil {
				t.Error("the write function takes an event with no tenant")
			}
			if n, err := env.CallerRows(as(t, tenantA)); err != nil || n != 2 {
				t.Errorf("the outbox holds %d events, %v; want the two of the provider", n, err)
			}
			env.wait(t, "delivery of both", func() bool { return len(p.took()) >= 2 })
		})

		rec.Run(t, "events.O14 a subscriber that left finds the events of a tenant that it has not seen", func(t *testing.T) {
			env := mount(t)
			const news = "news"
			api, worker := join(t, env, "api"), join(t, env, "worker", work)
			_, view, _ := api.views()
			api.emit(t, tenantA, work, "one")
			env.wait(t, "delivery to the worker", func() bool { return len(worker.took("one")) > 0 })
			worker.leave(t)
			early := join(t, env, "early", news) // it leaves before any event of its topic
			early.leave(t)
			for _, e := range [][3]string{{tenantB, work, "two"}, {tenantA, news, "three"}} {
				env.wait(t, "true Drained() before "+e[2], func() bool { return env.drained(t, view) })
				api.emit(t, e[0], e[1], e[2])
				if env.drained(t, view) {
					t.Errorf("Drained() is true while the event %s of %s waits for a subscriber that left", e[2], e[0])
				}
				if err := env.Sweep(t.Context()); err != nil {
					t.Fatalf("sweep: %v", err)
				}
				back := map[string]*caller{work: worker, news: early}[e[1]]
				back.back(t)
				env.wait(t, "delivery of "+e[2]+" to the subscriber that is back", func() bool { return len(back.took(e[2])) > 0 })
			}
		})

		rec.Run(t, "events.O15 a purge in one tenant leaves a live subscriber the others", func(t *testing.T) {
			env := mount(t)
			writer, reader := join(t, env, "writer"), join(t, env, "reader", work)
			_, view, _ := writer.views()
			writer.emit(t, tenantA, work, "one")
			env.wait(t, "delivery before the purge", func() bool { return len(reader.took("one")) > 0 })
			if err := env.Purge(as(t, tenantA), reader.scope); err != nil {
				t.Fatalf("purge: %v", err)
			}
			reader.judge(refuse)
			writer.emit(t, tenantB, work, "two") // a tenant that it has no subscription in yet
			if env.drained(t, view) {
				t.Error("Drained() is true while the event of another tenant waits for a live subscriber")
			}
			if err := env.Sweep(t.Context()); err != nil {
				t.Fatalf("sweep: %v", err)
			}
			reader.judge(nil)
			env.wait(t, "delivery in another tenant after the purge", func() bool { return len(reader.took("two")) > 0 })
			writer.emit(t, tenantA, work, "three")
			env.wait(t, "delivery in the tenant after the purge", func() bool { return len(reader.took("three")) > 0 })
		})

		rec.Run(t, "events.O16 an event of a platformSql transaction is delivered with no handle", func(t *testing.T) {
			env := mount(t)
			writer, reader := join(t, env, "writer"), join(t, env, "reader", work)
			_, view, _ := writer.views()
			emit := func(open func(context.Context, func(sql.Tx) error) error, payload string, end error) {
				t.Helper()
				// The handle of the context is not the transaction's, which has none.
				if err := open(as(t, tenantA), func(tx sql.Tx) error {
					if err := view.EmitTx(tx, events.Event{Topic: work, Payload: []byte(payload)}); err != nil {
						return err
					}
					return end
				}); !errors.Is(err, end) {
					t.Fatalf("the transaction that emits %q = %v, want %v", payload, err, end)
				}
			}
			emit(env.Platform.InTx, "dropped", errVerdict)
			emit(env.Platform.InTx, "first", nil)
			emit(env.Platform.PlatformTx, "second", nil)
			writer.emit(t, tenantA, work, "tenant's")
			env.wait(t, "delivery of all three", func() bool {
				return len(reader.took("first")) > 0 && len(reader.took("second")) > 0 && len(reader.took("tenant's")) > 0
			})
			if got := reader.called("dropped"); len(got) > 0 {
				t.Errorf("an event of a rolled back transaction was delivered: %v", got)
			}
			for _, d := range reader.called() {
				want, seq := "", map[string]int64{"first": 1, "second": 2, "tenant's": 1}[string(d.event.Payload)]
				if string(d.event.Payload) == "tenant's" {
					want = tenantA
				}
				if d.tenant != want || d.event.Seq != seq {
					t.Errorf("delivered %s, want it under %q as number %d of its order", d, want, seq)
				}
			}
			env.wait(t, "true Drained()", func() bool { return env.drained(t, view) })
			// What the outbox holds for the platform is under its reserved id, and no tenant sees it.
			for tenant, want := range map[string]int{tenants.Platform: 2, tenantA: 1} {
				if n, err := env.CallerRows(as(t, tenant)); err != nil || n != want {
					t.Errorf("the caller path sees %d events, %v, under %q, want %d", n, err, tenant, want)
				}
			}
			reader.leave(t)
			for _, tenant := range []string{tenantA, tenants.Platform} {
				if n := env.residue(t, tenants.Platform, reader.scope); n == 0 {
					t.Fatal("the platform holds no subscription before its purge")
				}
				if err := env.Purge(as(t, tenant), reader.scope); err != nil {
					t.Fatalf("purge under %s: %v", tenant, err)
				}
			}
			if n := env.residue(t, tenants.Platform, reader.scope); n != 0 {
				t.Errorf("a purge of the platform left %d rows", n)
			}
		})

		rec.Run(t, "events.O17 a plugin of tenant scope subscribes in each tree, to the events of that tenant alone", func(t *testing.T) {
			env := mount(t)
			writer, plain := join(t, env, "writer"), join(t, env, "reader")
			a, b := plain.copyIn(t, tenantA, work), plain.copyIn(t, tenantB, work)
			for _, tenant := range []string{tenantA, tenantB} {
				writer.emit(t, tenant, work, "first")
			}
			env.wait(t, "delivery in each tree", func() bool { return len(a.took("first")) > 0 && len(b.took("first")) > 0 })
			b.leave(t)
			writer.emit(t, tenantB, work, "waits")
			writer.emit(t, tenantA, work, "next")
			env.wait(t, "delivery beside a tree with no copy", func() bool { return len(a.took("next")) > 0 })
			for range 20 {
				if err := env.Settle(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			again := plain.copyIn(t, tenantB, work)
			env.wait(t, "delivery once the copy is back", func() bool { return len(again.took("waits")) > 0 })
			for tenant, got := range map[string][]delivery{tenantA: a.called(), tenantB: append(b.called(), again.called()...)} {
				if len(got) != 2 || slices.ContainsFunc(got, func(d delivery) bool { return d.tenant != tenant }) {
					t.Errorf("the copies in the tree of %s got %v, want its two events, each once", tenant, got)
				}
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "events.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			env := mount(t)
			c, view, _ := join(t, env, "both", work).views()
			deftest.Dispose(t, env.Root, env.Provider)
			if err := deftest.ReadError(func() { events.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("key after release = %v", err)
			}
			if err := view.EmitTx(ended{}, events.Event{Topic: work}); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("EmitTx after release = %v", err)
			}
			if _, err := view.Drained(t.Context()); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Drained after release = %v", err)
			}
			if err := view.Subscribe(c, "late", func(context.Context, events.Event) error { return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Subscribe after release = %v", err)
			}
		})

		rec.Run(t, "events.G2 no side door", func(t *testing.T) {
			_, view, _ := join(t, mount(t), "both").views()
			if doors := deftest.SideDoors[events.Events](view); len(doors) > 0 {
				t.Errorf("methods outside events.Events: %v", doors)
			}
		})
	})
}

// ended is a transaction that a released provider must not touch.
type ended struct{ sql.Tx }

// race opens two transactions of one tenant. The first emits first, and the second commits
// first when the provider lets it: one that numbers events at the emit has to hold the
// second back until the first ended, and one that numbers them at the commit does not. It
// returns the payloads in commit order.
func race(t *testing.T, p *caller, round int) (order [2]string) {
	t.Helper()
	_, view, db := p.views()
	slow, quick := fmt.Sprintf("slow-%d", round), fmt.Sprintf("quick-%d", round)
	emit := func(tx sql.Tx, payload string) error {
		return view.EmitTx(tx, events.Event{Topic: work, Payload: []byte(payload)})
	}
	emitted, committed := make(chan struct{}), make(chan error, 1)
	order = [2]string{slow, quick}
	if err := db.InTx(as(t, tenantA), func(tx sql.Tx) error {
		if err := emit(tx, slow); err != nil {
			return err
		}
		go func() {
			committed <- db.InTx(as(t, tenantA), func(tx sql.Tx) error {
				defer close(emitted)
				return emit(tx, quick)
			})
		}()
		select {
		case <-emitted: // not held back, so its commit does not wait for this one
			order = [2]string{quick, slow}
			err := <-committed
			committed <- err
			return err
		case <-time.After(time.Second): // held back until this one ends
			return nil
		}
	}); err != nil {
		t.Fatalf("the slow transaction: %v", err)
	}
	if err := <-committed; err != nil {
		t.Fatalf("the quick transaction: %v", err)
	}
	return order
}
