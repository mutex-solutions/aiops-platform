// SPDX-License-Identifier: Apache-2.0

// Package core is the manager behind plugins/plugin-manager: core.go holds the row and runs an
// operation, journal.go the audit rows and the events, acts.go the acts, and purge.go a purge and its approval.
package core

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	askWait  = 5 * time.Second // for the answers to Drained
	tellWait = time.Second     // for the id of a submission as its caller left
	maxText  = 512             // bytes of a request string
)

// Apply provides the manager on c, whose activations share j.
func Apply(c *kernel.Context, j *Journal, registries []operations.Registry) error {
	cmd := launch.CmdlineKey.Of(c)
	home, _ := cmd.Flag("home") // with none the library refuses, by a usage error
	profile, _ := cmd.Flag("profile")
	trust, _ := cmd.Flag("trust")
	patches, _ := cmd.Flag("patch")
	m := &manager{act: c, ops: operations.Key.Of(c), queue: reload.Key.Of(c), inventory: plugininventory.Key.Of(c), index: pluginindex.Key.Of(c),
		rows: composition.Key.Of(c), chain: audit.Key.Of(c), platform: sql.PlatformKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		home: home, profile: profile, journal: j, authz: tenants.AuthzKey.Of(c), expiryChanged: make(chan struct{}, 1),
		progress: make(map[string]def.Act), progressWake: make(chan struct{}, 1)}
	m.acts = actStore{db: m.platform}
	m.caller = operations.Caller{Dial: m.dial, Trust: trust, Patches: lines(patches), Registries: registries}
	// None is a need: the row serves the rest without them.
	m.dialer.on = c.When([]kernel.Dep{kernel.Need(dialer.Key)}, func(w *kernel.Context) error { return m.dialer.hold(w, dialer.Key.Of(w)) })
	m.stores.on = c.When([]kernel.Dep{kernel.Need(durable.PurgeKey)}, func(w *kernel.Context) error { return m.stores.hold(w, durable.PurgeKey.Of(w)) })
	m.floor.on = c.When([]kernel.Dep{kernel.Need(approval.Key)}, func(w *kernel.Context) error { return m.floor.hold(w, approval.Key.Of(w)) })
	m.uses.on = c.When([]kernel.Dep{kernel.Need(limiter.Key)}, func(w *kernel.Context) error { return m.uses.hold(w, limiter.Key.Of(w)) })
	m.secrets.on = c.When([]kernel.Dep{kernel.Need(secrets.AdminKey)}, func(w *kernel.Context) error { return m.secrets.hold(w, secrets.AdminKey.Of(w)) })
	changed := def.Changed.Bind(c)
	c.Go("plugin-manager journal", func(ctx context.Context) error { m.write(ctx, changed); return nil })
	c.Go("plugin-manager acts", m.keepActs)
	c.Go("plugin-manager act progress", m.writeProgress)
	return def.Key.Provide(c, view{m})
}

// lines are the paths of a flag that holds one on each line.
func lines(flag string) []string {
	if flag == "" {
		return nil
	}
	return strings.Split(flag, "\n")
}

// maybe is a service that the row runs without.
type maybe[T any] struct {
	on *kernel.Fiber // ACTIVE while there is one
	at atomic.Pointer[T]
}

// hold keeps v for as long as w lives.
func (h *maybe[T]) hold(w *kernel.Context, v T) error {
	h.at.Store(&v)
	w.Defer("plugin-manager holds", func(context.Context) error { h.at.CompareAndSwap(&v, nil); return nil })
	return nil
}

// get returns the service, nil for none. It waits for a provider that has just been mounted.
func (h *maybe[T]) get(ctx context.Context) *T {
	if h.on.Await(ctx) != nil {
		return nil
	}
	return h.at.Load()
}

type manager struct {
	act           *kernel.Context
	ops           operations.Operations
	queue         reload.Reload
	inventory     plugininventory.Inventory
	index         pluginindex.Index
	rows          composition.Reader
	authz         tenants.Authz
	chain         audit.Audit
	platform      sql.Platform
	log           *slog.Logger
	home, profile string
	caller        operations.Caller // of each call: how this process dials, and what it was started with
	journal       *Journal
	acts          actStore
	actWrites     sync.Mutex // joins an insert to the journal before startup can close it
	expiryChanged chan struct{}
	progressMu    sync.Mutex
	progress      map[string]def.Act
	progressWake  chan struct{}

	dialer  maybe[dialer.Dialer]
	stores  maybe[durable.Purge]
	floor   maybe[approval.Approval]
	uses    maybe[limiter.Limiter]
	secrets maybe[secrets.Admin]
}

// view is what the key serves.
type view struct{ m *manager }

// carried is the context of the activation with the values of a request.
type carried struct {
	context.Context
	of context.Context
}

func (c carried) Value(key any) any {
	if v := c.Context.Value(key); v != nil {
		return v
	}
	return c.of.Value(key)
}

func requestValues(ctx context.Context) context.Context {
	if c, ok := ctx.(carried); ok {
		return context.WithoutCancel(c.of)
	}
	return context.WithoutCancel(ctx)
}

// end is what a function of track came to.
type end[T any] struct {
	v   T
	err error
}

// track runs fn on a goroutine of the row, with the values of ctx and until the activation ends, or
// returns kernel.ErrInactive where that is unloading already, which Context.Go panics with.
func track[T any](m *manager, ctx context.Context, fn func(context.Context) (T, error)) (done chan end[T], err error) {
	return trackFor(m, ctx, tenants.ManagePlugins, fn)
}

func trackFor[T any](m *manager, ctx context.Context, p tenants.Permission, fn func(context.Context) (T, error)) (done chan end[T], err error) {
	if m.act.Std().Err() != nil {
		return nil, kernel.ErrInactive
	}
	who, ok := identities.FromContext(ctx)
	if !ok || who.Subject() == "" {
		return nil, def.ErrCaller
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := m.authz.Check(ctx, who.Subject(), p); err != nil {
		return nil, err
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", kernel.ErrInactive, p)
		}
	}()
	done = make(chan end[T], 1)
	m.act.Go("plugin-manager request", func(std context.Context) error {
		v, err := fn(carried{std, ctx})
		done <- end[T]{v, err}
		return nil
	})
	return done, nil
}

// read is track for a request that changes nothing, and that ends with ctx too.
func read[T any](v view, ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	return readFor(v, ctx, tenants.ManagePlugins, fn)
}

func readFor[T any](v view, ctx context.Context, p tenants.Permission, fn func(context.Context) (T, error)) (T, error) {
	var none T
	stop := make(chan context.CancelFunc, 1)
	done, err := trackFor(v.m, ctx, p, func(ctx context.Context) (T, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop <- cancel
		return fn(ctx)
	})
	if err != nil {
		return none, err
	}
	select {
	case e := <-done:
		if e.err != nil && v.m.act.Std().Err() != nil {
			return none, fmt.Errorf("%w: %w", kernel.ErrInactive, e.err)
		}
		return e.v, e.err
	case <-ctx.Done():
		(<-stop)()
		return none, ctx.Err()
	}
}

func (v view) List(ctx context.Context) ([]plugininventory.Row, error) {
	return read(v, ctx, v.m.inventory.List)
}

// Site has the library read the files, and adds the rows of the additions that are mounted.
func (v view) Site(ctx context.Context) (def.Site, error) {
	m := v.m
	return read(v, ctx, func(ctx context.Context) (def.Site, error) {
		site, err := m.site(ctx)
		if err != nil {
			return def.Site{}, err
		}
		ids := map[string]bool{}
		for _, a := range site.Added {
			for _, row := range a.Rows {
				ids[row.ID] = row.Enabled && row.Denied == ""
			}
		}
		rows, err := m.inventory.List(ctx)
		if err != nil {
			return def.Site{}, err
		}
		return def.Site{Site: site, Mounted: slices.DeleteFunc(append([]plugininventory.Row{}, rows...), func(row plugininventory.Row) bool { return !ids[row.ID] })}, nil
	})
}

func (m *manager) site(ctx context.Context) (operations.Site, error) {
	return m.ops.Site(ctx, operations.SiteRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile})
}

func (m *manager) callerFor(ctx context.Context) operations.Caller {
	c := m.caller
	who, ok := identities.FromContext(ctx)
	c.Actor, c.Person = who.Subject(), ok && !identities.IsSiteOperator(who)
	return c
}

func (v view) Search(ctx context.Context, query string) ([]operations.Found, error) {
	return read(v, ctx, func(ctx context.Context) ([]operations.Found, error) { return v.m.index.Search(ctx, query) })
}

func (v view) Inspect(ctx context.Context, spec, index string) (operations.Inspected, error) {
	return read(v, ctx, func(ctx context.Context) (operations.Inspected, error) {
		if err := noPath(spec); err != nil {
			return operations.Inspected{}, err
		}
		out, err := v.m.ops.Inspect(ctx, operations.SpecRequest{Caller: v.m.callerFor(ctx), Home: v.m.home, Spec: spec, Index: index})
		return out, named(err)
	})
}

func (v view) Review(ctx context.Context, spec, index string) (def.Review, error) {
	m := v.m
	return read(v, ctx, func(ctx context.Context) (def.Review, error) {
		if err := noPath(spec); err != nil {
			return def.Review{}, err
		}
		out, err := m.ops.Review(ctx, operations.ReviewRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile, Spec: spec, Index: index})
		return out, named(err)
	})
}

func (v view) Operation(ctx context.Context, id reload.ID) (def.Result, error) {
	return read(v, ctx, func(ctx context.Context) (def.Result, error) {
		r, err := v.m.queue.Await(ctx, id)
		if err == nil { // whoever hears it finds the files as they stay
			err = v.m.journal.settled(ctx, id)
		}
		if err != nil {
			return def.Result{}, err
		}
		return wire.EncodeResult(r), nil
	})
}

func (v view) Drained(ctx context.Context) ([]wire.Drained, error) {
	return read(v, ctx, func(ctx context.Context) ([]wire.Drained, error) {
		ctx, cancel := context.WithTimeout(ctx, askWait)
		defer cancel()
		as, err := v.m.queue.Drained(ctx)
		if err != nil {
			return nil, err
		}
		return wire.EncodeDrained(as), nil
	})
}

func (v view) Install(ctx context.Context, r def.InstallRequest, told def.Told) (operations.Change, error) {
	target := r.Spec
	if r.Spec == "" && r.Incoming != "" {
		target = r.Incoming
	}
	return v.m.change(ctx, changeRequest{do: def.Install, target: target, spec: r.Spec, index: r.Index, incoming: r.Incoming}, r.AcceptLoss, told, nil)
}

func (v view) Enable(ctx context.Context, row string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, changeRequest{do: def.Enable, target: row, rows: []string{row}}, acceptLoss, told, nil)
}

func (v view) Disable(ctx context.Context, row string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, changeRequest{do: def.Disable, target: row, rows: []string{row}}, acceptLoss, told, nil)
}

func (v view) Remove(ctx context.Context, id string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, changeRequest{do: def.Remove, target: id}, acceptLoss, told, nil)
}

type changeRequest struct {
	do, target, spec, index, incoming, digest string
	rows                                      []string
	settings                                  []operations.RowConfig
	on                                        bool
	keep, back                                string
}

func (m *manager) callChange(ctx context.Context, c operations.Caller, q changeRequest) (operations.Change, error) {
	switch q.do {
	case def.Install:
		ch, err := m.ops.Install(ctx, operations.InstallRequest{Caller: c, Home: m.home, Profile: m.profile, Spec: q.spec, Index: q.index, Incoming: q.incoming, Digest: q.digest})
		return ch, named(err)
	case def.Enable, def.Disable:
		r := operations.RowRequest{Caller: c, Home: m.home, Profile: m.profile, Row: q.rows[0], More: q.rows[1:]}
		if q.do == def.Enable {
			return m.ops.Enable(ctx, r)
		}
		return m.ops.Disable(ctx, r)
	case def.Remove:
		return m.ops.Remove(ctx, operations.RemoveRequest{Caller: c, Home: m.home, Profile: m.profile, ID: q.target})
	case def.Configure:
		return m.ops.Configure(ctx, operations.ConfigureRequest{Caller: c, Home: m.home, Profile: m.profile, Rows: q.settings, On: q.on, Keep: q.keep, Back: q.back})
	}
	return operations.Change{}, operations.ErrUsage
}

// change runs an operation of the library that submits. told hears it on the goroutine of the
// caller, and no more once the method has returned.
func (m *manager) change(ctx context.Context, q changeRequest, acceptLoss []string, told def.Told, act *activity) (operations.Change, error) {
	results := make(chan def.Result, 2) // one of each submission
	queue := &following{Reload: m.queue, j: m.journal}
	caller := m.callerFor(ctx)
	caller.Reload, caller.AcceptLoss, caller.Told = queue, acceptLoss, func(r def.Result) { results <- r }
	return run(m, ctx, q.do, q.target, results, told, queue, act != nil, func(ctx context.Context, ready error) (operations.Change, entry, error) {
		if act != nil {
			return m.performAct(ctx, act, caller, queue, ready)
		}
		if ready != nil {
			return operations.Change{}, entry{}, ready
		}
		if q.do == def.Install && (q.spec != "" || q.incoming == "") {
			if err := noPath(q.spec); err != nil {
				return operations.Change{}, ended(q.do, "", operations.Change{}, err), err
			}
		}
		ch, err := m.callChange(ctx, caller, q)
		return ch, ended(q.do, q.target, ch, err), err
	})
}

// execute joins the same turn and journal for a call that waits and an act that does not.
func execute[T any](m *manager, std, work context.Context, queue *following, fn func(context.Context, error) (T, entry, error)) (T, error) {
	if queue != nil {
		defer queue.done()
	}
	var ready error
	select {
	case m.journal.turn <- struct{}{}:
		defer func() { <-m.journal.turn }()
		if ready = m.journal.settled(work, 0); ready == nil && work.Err() != nil {
			ready = work.Err()
		}
	case <-work.Done():
		ready = work.Err()
	}
	v, e, err := fn(work, ready)
	if e.record.Action != "" {
		who, _ := identities.FromContext(std)
		e.record.Actor = who.Subject()
		if e.awaits {
			e.from = requestValues(std)
		}
		if late := m.journal.add(std, e); late != nil {
			if e.change.Operation == def.Configure {
				m.log.Warn("the audit row of an operation is late", "operation", e.change.Operation, "target", e.change.Target)
			} else {
				m.log.Warn("the audit row of an operation is late", "operation", e.change.Operation, "target", e.change.Target, "error", late)
			}
		}
	}
	return v, err
}

// run runs an operation of who stands in ctx on a goroutine of the row, which goes on when ctx
// ends: a client that left asks for the result again, and the files are restored where they have to
// be. Until queue, nil for what submits nothing, has submitted it has no id to ask by, and ends with
// ctx. One that was submitted a moment ago has its id told first, or its answer given. It ends with the
// activation. The entry that fn returns is on the chain, or known to be late, before the operation is
// answered, and queue is told then.
func run[T any](m *manager, ctx context.Context, command, target string, results chan def.Result, told def.Told, queue *following, onRow bool, fn func(context.Context, error) (T, entry, error)) (T, error) {
	if onRow { // Start is already on a tracked goroutine of this row.
		return execute(m, ctx, ctx, queue, fn)
	}
	var none T
	var stop context.CancelFunc
	begun := make(chan struct{})
	done, err := track(m, ctx, func(std context.Context) (T, error) {
		var work context.Context
		work, stop = context.WithCancel(std)
		defer stop()
		close(begun)
		if !oneLine(target) {
			return none, fmt.Errorf("%w: %s takes one line of text of at most %d bytes", operations.ErrUsage, command, maxText)
		}
		return execute(m, std, work, queue, fn)
	})
	if err != nil {
		return none, err
	}
	heard := int32(0)
	tell := func(r def.Result) {
		if heard++; told != nil {
			told(r)
		}
	}
	gone, late := ctx.Done(), (<-chan time.Time)(nil)
	for {
		select {
		case r := <-results:
			tell(r)
		case e := <-done:
			for {
				select {
				case r := <-results:
					tell(r)
					continue
				default:
				}
				return e.v, e.err
			}
		case <-gone:
			if queue == nil || queue.leave() {
				if queue != nil {
					<-begun
					stop()
				}
				return none, ctx.Err()
			}
			gone, late = nil, time.After(tellWait)
		case <-late:
			return none, ctx.Err()
		}
		// The caller asks by the id of the last submission, so it hears that one still.
		if gone == nil && heard >= queue.state.Load() {
			return none, ctx.Err()
		}
	}
}

// noPath refuses a host path or userinfo before the spec can enter a record (ADR-067 decision 4).
func noPath(spec string) error {
	if _, _, ok := operations.IndexSpec(spec); ok || operations.BundleName(spec) || operations.OCISpec(spec) {
		return nil
	}
	return fmt.Errorf("%w: use a registry reference without credentials, <id>@<version> of an index, or a bundle of the release", operations.ErrUsage)
}

func oneLine(s string) bool {
	return s != "" && len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}
