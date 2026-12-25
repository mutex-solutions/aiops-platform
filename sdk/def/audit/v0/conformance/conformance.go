// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the audit definition: what every provider of audit.Key
// and the fake must do (00-decisions.md:226; 03-c3-kernel.md section 8.5;
// 07-c4-plugin-sdk.md section 8.2). The obligations half drives the append, the seal and the
// export with test plugins that have a table of their own; the guard half holds the provider
// to its release and its method set. The package imports the standard library, sdk/kernel
// and driver-free definitions only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts a provider of audit.Key on a root and a store of its own.
type Mount func(t *testing.T) Env

// Env is one provider under test and what the cases need around it. Every function is called
// from the goroutine of the case.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber // ACTIVE
	// Caller mounts p as the row of a plugin that is no provider of audit, known to
	// moduleTable, and returns its fiber, ACTIVE, and the plugin and the row that the
	// provider has to write for it: the ids of moduleTable and of composition. Root serves
	// sql to it, and its schema is StateSQL with the operations of State.
	Caller func(t *testing.T, p kernel.Plugin) (f *kernel.Fiber, plugin, row string)
	// Platform is a platformSql view on the store.
	Platform sql.Platform
	// Seal makes the provider seal the chain of the handle in ctx at once, as it does on its
	// own after its interval.
	Seal func(ctx context.Context) error
	// Change changes, and deletes, the event seq of the chain of the handle in ctx with the
	// role of the mounted provider, and returns the refusal of each.
	Change func(ctx context.Context, seq int64) (changed, deleted error)
	// View, when set, is laid over the view of each caller. A test of a bound view runs the
	// suite through it.
	View func(audit.Audit) audit.Audit
}

// StateSQL is the schema of a test plugin: the state that its records report.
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

const tenantA, tenantB = "tenant-a", "tenant-b"

var errVerdict = errors.New("conformance: the caller gives up")

// caller is one test plugin.
type caller struct {
	c           *kernel.Context
	view        audit.Audit
	db          sql.DB
	plugin, row string
}

func join(t *testing.T, env Env, name string) *caller {
	t.Helper()
	p := &caller{}
	f, plugin, row := env.Caller(t, kernel.Define(kernel.Plugin{ID: "conformance/" + name,
		Inject: []kernel.Dep{kernel.Need(audit.Key), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			p.c, p.view, p.db = c, audit.Key.Of(c), sql.Key.Of(c)
			return nil
		}}))
	deftest.Active(t, f)
	p.plugin, p.row = plugin, row
	if env.View != nil {
		p.view = env.View(p.view)
	}
	return p
}

func as(t *testing.T, id string) context.Context { return tenantsfake.As(t.Context(), id) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func record(object string) audit.Record {
	return audit.Record{Actor: "user:ada", Action: "toy.changed", Object: object, Detail: map[string]string{"change": object}}
}

// export reads a whole chain in pages of size, and verifies it.
func (p *caller) export(t *testing.T, tenant string, size int) []audit.Page {
	t.Helper()
	var pages []audit.Page
	for after := int64(0); ; {
		page, err := p.view.Export(as(t, tenant), after, size)
		must(t, err)
		pages = append(pages, page)
		if len(page.Events) < size {
			break
		}
		after = page.Events[size-1].Seq
	}
	if err := audit.Verify(pages[0], pages[1:]...); err != nil {
		t.Errorf("the export of %s in pages of %d does not verify: %v", tenant, size, err)
	}
	return pages
}

func events(pages []audit.Page) (all []audit.Event) {
	for _, p := range pages {
		all = append(all, p.Events...)
	}
	return all
}

// objects are the objects that the callers' events of a chain name, in seq order.
func (p *caller) objects(t *testing.T, tenant string) (out []string) {
	t.Helper()
	for _, e := range events(p.export(t, tenant, audit.MaxPage)) {
		if e.Action != audit.Sealed {
			out = append(out, e.Object)
		}
	}
	return out
}

func (p *caller) wantObjects(t *testing.T, tenant string, want ...string) {
	t.Helper()
	if got := p.objects(t, tenant); !slices.Equal(got, want) {
		t.Errorf("the chain of %s holds %q, want %q", tenant, got, want)
	}
}

func (p *caller) appendAll(t *testing.T, tenant string, objects ...string) {
	t.Helper()
	for _, o := range objects {
		must(t, p.db.InTx(as(t, tenant), func(tx sql.Tx) error { return p.view.AppendTx(tx, record(o)) }))
	}
}

func (p *caller) states(t *testing.T, tenant, name string) (n int64) {
	t.Helper()
	ctx := as(t, tenant)
	must(t, p.db.InTx(ctx, func(tx sql.Tx) (err error) {
		n, err = sql.Exec(ctx, tx, countState, StateRow{Name: name})
		return err
	}))
	return n
}

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "audit", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, Env)
		}{
			{"audit.O1 an append commits with the caller", joins},
			{"audit.O2 a rollback appends nothing and leaves no gap", rollsBack},
			{"audit.O3 Append is a commit of its own", ownCommit},
			{"audit.O4 two tenants have a chain each", twoTenants},
			{"audit.O5 a call with no tenant is refused", noTenant},
			{"audit.O6 a platformSql transaction appends to the chain of the platform", platform},
			{"audit.O7 a record that is no record is refused", refuses},
			{"audit.O8 the export computes the chain again and a change does not verify", recomputes},
			{"audit.O9 a sealed chain comes to rest", rests},
			{"audit.O10 writers at once leave no gap and lose nothing", writers},
			{"audit.O11 no event is changed or deleted", appendOnly},
			{"audit.O12 the bounds of an export", bounds},
			{"audit.O13 a transaction keeps each of its records in the order of the calls", several},
			{"audit.O14 the seqs of two open transactions follow their commits", commitOrder},
			{"audit.O15 an export beside appends and seals is of one state", oneState},
			{"audit.O16 a transaction that has ended takes no record", afterTheEnd},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "audit.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "audit.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[audit.Audit](join(t, mount(t), "caller").view); len(doors) > 0 {
				t.Errorf("methods outside audit.Audit: %v", doors)
			}
		})
	})
}

func joins(t *testing.T, env Env) {
	p, other := join(t, env, "caller"), join(t, env, "other")
	ctx := as(t, tenantA)
	r := record("one")
	must(t, p.db.InTx(ctx, func(tx sql.Tx) error {
		if err := p.view.AppendTx(tx, r); err != nil {
			return err
		}
		clear(r.Detail)                                              // the record is the caller's again
		_, err := sql.Exec(ctx, tx, putState, StateRow{Name: "one"}) // and so is the role
		return err
	}))
	other.appendAll(t, tenantA, "two")
	if n := p.states(t, tenantA, "one"); n != 1 {
		t.Errorf("%d state rows, want the one written beside the record", n)
	}
	got := events(p.export(t, tenantA, audit.MaxPage))
	if len(got) != 2 {
		t.Fatalf("the chain holds %d events, want 2", len(got))
	}
	for i, by := range []*caller{p, other} {
		e, want := got[i], record([]string{"one", "two"}[i])
		if e.Seq != int64(i+1) || e.Plugin != by.plugin || e.Row != by.row || e.At.IsZero() || time.Since(e.At).Abs() > time.Hour {
			t.Errorf("event %d: seq %d of plugin %q, row %q at %v; want plugin %q, row %q, now", i+1, e.Seq, e.Plugin, e.Row, e.At, by.plugin, by.row)
		}
		if e.Actor != want.Actor || e.Action != want.Action || e.Object != want.Object || !maps.Equal(e.Detail, want.Detail) || e.Digest != audit.Digest(want.Detail) {
			t.Errorf("event %d holds %+v with the digest %x, want %+v", i+1, e.Record, e.Digest, want)
		}
	}
	if p.plugin == other.plugin {
		t.Error("the environment names two plugins alike, so nothing is shown of the plugin of an event")
	}
}

func rollsBack(t *testing.T, env Env) {
	p := join(t, env, "caller")
	ctx := as(t, tenantA)
	p.appendAll(t, tenantA, "first")
	change := func() error {
		return p.db.InTx(ctx, func(tx sql.Tx) error {
			for _, o := range []string{"dropped", "dropped too"} {
				if err := p.view.AppendTx(tx, record(o)); err != nil {
					return err
				}
			}
			if _, err := sql.Exec(ctx, tx, putState, StateRow{Name: "dropped"}); err != nil {
				return err
			}
			return errVerdict
		})
	}
	wantErr(t, "the transaction that fails", change(), errVerdict)
	wantErr(t, "a second one", change(), errVerdict)
	p.appendAll(t, tenantA, "last")
	if n := p.states(t, tenantA, "dropped"); n != 0 {
		t.Errorf("%d state rows of a transaction that rolled back", n)
	}
	p.wantObjects(t, tenantA, "first", "last") // Verify refuses a gap
}

func ownCommit(t *testing.T, env Env) {
	p := join(t, env, "caller")
	ctx := as(t, tenantA)
	wantErr(t, "the transaction that fails", p.db.InTx(ctx, func(sql.Tx) error {
		if err := p.view.Append(ctx, record("own")); err != nil {
			return err
		}
		return errVerdict
	}), errVerdict)
	p.wantObjects(t, tenantA, "own")
	if e := events(p.export(t, tenantA, 1))[0]; e.Plugin != p.plugin || e.Row != p.row {
		t.Errorf("the event is of plugin %q, row %q; want %q, %q", e.Plugin, e.Row, p.plugin, p.row)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	wantErr(t, "Append under a context that ended", p.view.Append(ended, record("late")), context.Canceled)
	p.wantObjects(t, tenantA, "own")
}

func twoTenants(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "same", "a")
	p.appendAll(t, tenantB, "same")
	must(t, p.view.Append(as(t, tenantB), record("b")))
	must(t, env.Seal(as(t, tenantA)))
	p.wantObjects(t, tenantA, "same", "a")
	p.wantObjects(t, tenantB, "same", "b")
	a, b := p.export(t, tenantA, audit.MaxPage)[0], p.export(t, tenantB, audit.MaxPage)[0]
	if a.Tenant != tenantA || b.Tenant != tenantB || a.Events[0].Seq != 1 || b.Events[0].Seq != 1 {
		t.Errorf("the chains are of %q from %d and of %q from %d, each counts from 1", a.Tenant, a.Events[0].Seq, b.Tenant, b.Events[0].Seq)
	}
	if a.Head.Seq != 2 || b.Head.Seq != 0 {
		t.Errorf("the seal of one tenant left the heads %d and %d, want 2 and 0", a.Head.Seq, b.Head.Seq)
	}
	moved := a
	moved.Tenant = tenantB
	wantErr(t, "the chain of one tenant under the id of another", audit.Verify(moved), audit.ErrBroken)
}

func noTenant(t *testing.T, env Env) {
	p := join(t, env, "caller")
	must(t, p.db.InTx(t.Context(), func(tx sql.Tx) error {
		wantErr(t, "AppendTx on a sql transaction with no handle", p.view.AppendTx(tx, record("x")), audit.ErrTenantRequired)
		return nil
	}))
	wantErr(t, "Append with no handle", p.view.Append(t.Context(), record("x")), audit.ErrTenantRequired)
	_, err := p.view.Export(t.Context(), 0, 1)
	wantErr(t, "Export with no handle", err, audit.ErrTenantRequired)
	wantErr(t, "AppendTx with no transaction", p.view.AppendTx(nil, record("x")), audit.ErrInvalid)
	p.wantObjects(t, audit.Platform)
}

func platform(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "of a tenant")
	for name, in := range map[string]func(context.Context, func(sql.Tx) error) error{
		"InTx": env.Platform.InTx, "PlatformTx": env.Platform.PlatformTx,
	} {
		before := p.objects(t, audit.Platform)
		wantErr(t, name+" that fails", in(t.Context(), func(tx sql.Tx) error {
			if err := p.view.AppendTx(tx, record("dropped")); err != nil {
				return err
			}
			return errVerdict
		}), errVerdict)
		must(t, in(t.Context(), func(tx sql.Tx) error { return p.view.AppendTx(tx, record(name)) }))
		p.wantObjects(t, audit.Platform, append(before, name)...)
	}
	must(t, env.Seal(as(t, audit.Platform)))
	pages := p.export(t, audit.Platform, 1)
	if pages[0].Tenant != audit.Platform || pages[len(pages)-1].Head.Seq != 2 {
		t.Errorf("the chain of the platform is of %q with the head %d, want %q and 2", pages[0].Tenant, pages[len(pages)-1].Head.Seq, audit.Platform)
	}
	p.wantObjects(t, tenantA, "of a tenant")
}

func refuses(t *testing.T, env Env) {
	p := join(t, env, "caller")
	for name, r := range map[string]audit.Record{
		"no action":               {Actor: "a", Object: "o"},
		"the action of a seal":    audit.Checkpoint{Seq: 1}.Record(),
		"a line break":            {Action: "a", Object: "one\ntwo"},
		"no UTF-8":                {Action: "a", Detail: map[string]string{"k": "\xff"}},
		"a detail without an end": {Action: "a", Detail: map[string]string{"k": strings.Repeat("x", 1<<20)}},
	} {
		must(t, p.db.InTx(as(t, tenantA), func(tx sql.Tx) error {
			wantErr(t, "AppendTx of a record with "+name, p.view.AppendTx(tx, r), audit.ErrInvalid)
			return nil
		}))
		wantErr(t, "Append of a record with "+name, p.view.Append(as(t, tenantA), r), audit.ErrInvalid)
	}
	must(t, p.view.Append(as(t, tenantA), audit.Record{Action: "bare"}))
	if got := events(p.export(t, tenantA, 10)); len(got) != 1 || got[0].Action != "bare" {
		t.Errorf("the chain holds %+v, want the one record that was taken", got)
	}
}

func recomputes(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "<one> & 1", "two")
	must(t, env.Seal(as(t, tenantA))) // the event 3
	p.appendAll(t, tenantA, "four", "five", "six")
	must(t, env.Seal(as(t, tenantA))) // the event 7
	p.appendAll(t, tenantA, "eight")
	page := p.export(t, tenantA, audit.MaxPage)[0]
	for size := 1; size <= 9; size++ {
		for _, part := range p.export(t, tenantA, size) {
			var want []audit.Checkpoint
			for _, c := range page.Checkpoints {
				if c.Seq > part.After && c.Seq <= part.After+int64(len(part.Events)) {
					want = append(want, c)
				}
			}
			if !slices.Equal(part.Checkpoints, want) || part.Head != page.Head {
				t.Errorf("the page of %d after %d holds the checkpoints %v and the head %v, want %v and %v", size, part.After, part.Checkpoints, part.Head, want, page.Head)
			}
		}
	}
	var at []int64
	for _, c := range page.Checkpoints {
		at = append(at, c.Seq)
	}
	if page.Head.Seq != 6 || !slices.Equal(at, []int64{2, 6}) || len(page.Events) != 8 {
		t.Fatalf("%d events with seals at %v and the head %d, want 8, [2 6] and 6", len(page.Events), at, page.Head.Seq)
	}
	for _, seal := range []int{2, 6} {
		if c, ok := page.Events[seal].Checkpoint(); !ok || c != page.Checkpoints[seal/4] {
			t.Errorf("the event %d is no event of the seal %+v: %+v", seal+1, page.Checkpoints[seal/4], page.Events[seal])
		}
	}

	for name, change := range map[string]func(*audit.Event){
		"time": func(e *audit.Event) { e.At = e.At.Add(time.Microsecond) }, "plugin": func(e *audit.Event) { e.Plugin += "x" },
		"row": func(e *audit.Event) { e.Row += "x" }, "actor": func(e *audit.Event) { e.Actor = "user:eve" },
		"action": func(e *audit.Event) { e.Action += "x" }, "object": func(e *audit.Event) { e.Object += "x" },
		"digest": func(e *audit.Event) { e.Digest[0]++ },
		"detail": func(e *audit.Event) { e.Detail = map[string]string{"change": "x"} },
		"detail and digest": func(e *audit.Event) {
			e.Detail = map[string]string{"change": "x"}
			e.Digest = audit.Digest(e.Detail)
		},
	} {
		for i := range page.Head.Seq {
			forged := page
			forged.Events = slices.Clone(page.Events)
			change(&forged.Events[i])
			if err := audit.Verify(forged); !errors.Is(err, audit.ErrBroken) {
				t.Errorf("a chain with another %s in the event %d verifies: %v", name, i+1, err)
			}
		}
	}
	short := page
	short.Events, short.Checkpoints = page.Events[:4], page.Checkpoints[:1]
	wantErr(t, "a chain that ends before its head", audit.Verify(short), audit.ErrPartial)
	first, err := p.view.Export(as(t, tenantA), 0, 2)
	must(t, err)
	wantErr(t, "a page that is followed by others", audit.Verify(first), audit.ErrPartial)
	last, err := p.view.Export(as(t, tenantA), 5, 9)
	must(t, err)
	if err := audit.Verify(last); err != nil {
		t.Errorf("a page that begins behind the event 5 does not verify from its Prev: %v", err)
	}
	wantErr(t, "two pages with a hole between them", audit.Verify(first, last), audit.ErrBroken)
}

func rests(t *testing.T, env Env) {
	p := join(t, env, "caller")
	seal := func() { t.Helper(); must(t, env.Seal(as(t, tenantA))) }
	seal()
	p.wantObjects(t, tenantA)
	p.appendAll(t, tenantA, "one")
	seal()
	seal()
	seal()
	if got := events(p.export(t, tenantA, 10)); len(got) != 2 || got[1].Action != audit.Sealed {
		t.Errorf("three seals of one event left %d events, want it and one seal", len(got))
	}
	p.appendAll(t, tenantA, "three")
	seal()
	if page := p.export(t, tenantA, 10)[0]; len(page.Events) != 4 || page.Head.Seq != 3 {
		t.Errorf("%d events with the head %d after one more, want 4 and 3", len(page.Events), page.Head.Seq)
	}
}

func writers(t *testing.T, env Env) {
	p := join(t, env, "caller")
	const each = 8
	var wg sync.WaitGroup
	defer wg.Wait() // also when a seal fails
	for w := range 4 {
		wg.Go(func() {
			ctx := as(t, []string{tenantA, tenantB}[w%2])
			for i := range each {
				if err := p.db.InTx(ctx, func(tx sql.Tx) error { return p.view.AppendTx(tx, record(fmt.Sprintf("%d-%d", w, i))) }); err != nil {
					t.Errorf("writer %d: %v", w, err)
				}
			}
		})
	}
	for range each {
		must(t, env.Seal(as(t, tenantA)))
	}
	wg.Wait()
	must(t, env.Seal(as(t, tenantA)))
	for id, two := range map[string][2]int{tenantA: {0, 2}, tenantB: {1, 3}} {
		got := p.objects(t, id) // which verifies the chain, seals and seqs included
		if len(got) != 2*each {
			t.Errorf("the chain of %s holds %d events, want %d", id, len(got), 2*each)
		}
		for _, w := range two {
			last := -1
			for i := range each { // what one writer commits in order has seqs in order
				at := slices.Index(got, fmt.Sprintf("%d-%d", w, i))
				if at <= last {
					t.Errorf("the event %d of the writer %d is at %d, behind %d", i, w, at, last)
				}
				last = at
			}
		}
	}
}

func several(t *testing.T, env Env) {
	p, other := join(t, env, "caller"), join(t, env, "other")
	by := []*caller{p, other, p}
	want := []string{"one", "two", "three"}
	must(t, p.db.InTx(as(t, tenantA), func(tx sql.Tx) error {
		for i, c := range by {
			if err := c.view.AppendTx(tx, record(want[i])); err != nil {
				return err
			}
		}
		return nil
	}))
	p.wantObjects(t, tenantA, want...)
	for i, e := range events(p.export(t, tenantA, audit.MaxPage)) {
		if i < len(by) && (e.Plugin != by[i].plugin || e.Row != by[i].row) {
			t.Errorf("the event %q is of plugin %q, row %q; want %q, %q", e.Object, e.Plugin, e.Row, by[i].plugin, by[i].row)
		}
	}
}

// commitOrder holds two transactions of one chain open at once, the first with a record that
// the second appends behind. A provider that numbers a record at its append holds the second
// back until the first ended, and one that numbers it at the commit does not; what an export
// between the two commits holds never changes afterwards.
func commitOrder(t *testing.T, env Env) {
	p := join(t, env, "caller")
	for name, secondFirst := range map[string]bool{"in the order of the appends": false, "in the other order": true} {
		early, late := name+": early", name+": late"
		before := p.objects(t, tenantA)
		appended, end, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		finish := sync.OnceValue(func() error { close(end); return <-ended })
		defer func() { _ = finish() }() // also when a read fails
		var between []string
		want := []string{early, late}
		err := p.db.InTx(as(t, tenantA), func(tx sql.Tx) error {
			if err := p.view.AppendTx(tx, record(early)); err != nil {
				close(ended)
				return err
			}
			go func() {
				ended <- p.db.InTx(as(t, tenantA), func(tx sql.Tx) error {
					err := p.view.AppendTx(tx, record(late))
					close(appended)
					<-end
					return err
				})
			}()
			select {
			case <-appended:
			case <-time.After(time.Second): // held back until this one ends
				return nil
			}
			if !secondFirst {
				return nil
			}
			want = []string{late, early}
			err := finish()
			between = p.objects(t, tenantA)
			return err
		})
		if between == nil {
			between = p.objects(t, tenantA)
		}
		must(t, errors.Join(err, finish()))
		if got := append(before, want[0]); !slices.Equal(between, got) {
			t.Errorf("commits %s: the chain holds %q between them, want %q", name, between, got)
		}
		p.wantObjects(t, tenantA, append(before, want...)...)
	}
}

// oneState exports a chain over and over while it grows. Every page is the last one, so it
// verifies: a head or a seal of another state than its events names an event that it lacks.
func oneState(t *testing.T, env Env) {
	p := join(t, env, "caller")
	stop, reads := make(chan struct{}), make(chan struct{}, 1)
	go func() {
		defer close(reads)
		for {
			page, err := p.view.Export(as(t, tenantA), 0, audit.MaxPage)
			if err == nil {
				err = audit.Verify(page)
			}
			if err != nil {
				t.Errorf("an export of %d events with the head %d beside a seal: %v", len(page.Events), page.Head.Seq, err)
				return
			}
			select {
			case <-stop:
				return
			case reads <- struct{}{}:
			default:
			}
		}
	}()
	defer func() {
		close(stop)
		for range reads { // until the reader ended
		}
	}()
	for i := range 40 {
		p.appendAll(t, tenantA, fmt.Sprint(i))
		must(t, env.Seal(as(t, tenantA)))
		<-reads
	}
}

func afterTheEnd(t *testing.T, env Env) {
	p := join(t, env, "caller")
	for chain, in := range map[string]func(context.Context, func(sql.Tx) error) error{tenantA: p.db.InTx, audit.Platform: env.Platform.InTx} {
		for end, want := range map[string]error{"a commit": nil, "a rollback": errVerdict} {
			var kept sql.Tx
			var after error
			wantErr(t, end, in(as(t, tenantA), func(tx sql.Tx) error {
				kept = tx
				tx.AfterCommit(func() { after = p.view.AppendTx(tx, record("in a callback")) })
				return want
			}), want)
			if want == nil {
				wantErr(t, "AppendTx in a callback of the commit", after, audit.ErrInvalid)
			}
			wantErr(t, "AppendTx after "+end, p.view.AppendTx(kept, record("late")), audit.ErrInvalid)
		}
		p.wantObjects(t, chain)
	}
}

func appendOnly(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "one", "two")
	must(t, env.Seal(as(t, tenantA)))
	before := p.export(t, tenantA, 10)[0]
	for seq := int64(1); seq <= 3; seq++ {
		if changed, deleted := env.Change(as(t, tenantA), seq); changed == nil || deleted == nil {
			t.Errorf("the event %d was changed (%v) or deleted (%v)", seq, changed, deleted)
		}
	}
	after := p.export(t, tenantA, 10)[0]
	if len(after.Events) != len(before.Events) || after.Head != before.Head {
		t.Errorf("%d events with the head %d, want %d and %d", len(after.Events), after.Head.Seq, len(before.Events), before.Head.Seq)
	}
}

func bounds(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "one", "two")
	for _, c := range []struct {
		after int64
		limit int
		want  int // events; -1: refused
	}{{0, 1, 1}, {0, audit.MaxPage, 2}, {1, 5, 1}, {2, 5, 0}, {3, 5, -1}, {-1, 5, -1}, {0, 0, -1}, {0, audit.MaxPage + 1, -1}} {
		page, err := p.view.Export(as(t, tenantA), c.after, c.limit)
		if c.want < 0 {
			wantErr(t, fmt.Sprintf("Export(%d, %d)", c.after, c.limit), err, audit.ErrInvalid)
		} else if err != nil || len(page.Events) != c.want || page.After != c.after {
			t.Errorf("Export(%d, %d) = %d events after %d, %v; want %d", c.after, c.limit, len(page.Events), page.After, err, c.want)
		}
	}
	if page, err := p.view.Export(as(t, tenantB), 0, 5); err != nil || len(page.Events) != 0 || page.Tenant != tenantB {
		t.Errorf("the export of a chain with no event = %+v, %v", page, err)
	}
}

func released(t *testing.T, env Env) {
	p := join(t, env, "caller")
	p.appendAll(t, tenantA, "one")
	deftest.Dispose(t, env.Root, env.Provider)
	wantErr(t, "the key after release", deftest.ReadError(func() { audit.Key.Of(p.c) }), kernel.ErrInactive)
	h, _ := tenants.FromContext(as(t, tenantA))
	wantErr(t, "AppendTx after release", p.view.AppendTx(ended{h: h}, record("x")), kernel.ErrInactive)
	wantErr(t, "Append after release", p.view.Append(as(t, tenantA), record("x")), kernel.ErrInactive)
	_, err := p.view.Export(as(t, tenantA), 0, 1)
	wantErr(t, "Export after release", err, kernel.ErrInactive)
}

// ended is a transaction in which a released provider must write nothing.
type ended struct {
	sql.Tx
	h tenants.Handle
}

func (e ended) Tenant() tenants.Handle { return e.h }
