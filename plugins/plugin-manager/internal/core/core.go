// SPDX-License-Identifier: Apache-2.0

// Package core is the manager behind plugins/plugin-manager: core.go holds the row and runs an
// operation, journal.go the audit rows and the events, and purge.go a purge and its approval.
package core

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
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
func Apply(c *kernel.Context, j *Journal) error {
	cmd := launch.CmdlineKey.Of(c)
	home, _ := cmd.Flag("home") // with none the library refuses, by a usage error
	profile, _ := cmd.Flag("profile")
	trust, _ := cmd.Flag("trust")
	patches, _ := cmd.Flag("patch")
	m := &manager{act: c, ops: operations.Key.Of(c), queue: reload.Key.Of(c), inventory: plugininventory.Key.Of(c), index: pluginindex.Key.Of(c),
		rows: composition.Key.Of(c), chain: audit.Key.Of(c), platform: sql.PlatformKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		home: home, profile: profile, journal: j, authz: tenants.AuthzKey.Of(c)}
	m.caller = operations.Caller{Dial: m.dial, Trust: trust, Patches: lines(patches)}
	// None of the four is a need: the row serves the rest without them.
	m.dialer.on = c.When([]kernel.Dep{kernel.Need(dialer.Key)}, func(w *kernel.Context) error { return m.dialer.hold(w, dialer.Key.Of(w)) })
	m.stores.on = c.When([]kernel.Dep{kernel.Need(durable.PurgeKey)}, func(w *kernel.Context) error { return m.stores.hold(w, durable.PurgeKey.Of(w)) })
	m.floor.on = c.When([]kernel.Dep{kernel.Need(approval.Key)}, func(w *kernel.Context) error { return m.floor.hold(w, approval.Key.Of(w)) })
	m.uses.on = c.When([]kernel.Dep{kernel.Need(limiter.Key)}, func(w *kernel.Context) error { return m.uses.hold(w, limiter.Key.Of(w)) })
	changed := def.Changed.Bind(c)
	c.Go("plugin-manager journal", func(ctx context.Context) error { m.write(ctx, changed); return nil })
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

	dialer maybe[dialer.Dialer]
	stores maybe[durable.Purge]
	floor  maybe[approval.Approval]
	uses   maybe[limiter.Limiter]
}

// dial is how the library reaches a registry or an index: with no credential, and not at all while
// there is no dialer.
func (m *manager) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if d := m.dialer.get(ctx); d != nil {
		return (*d).DialContext(ctx, network, address)
	}
	return nil, fmt.Errorf("%w: no dialer is composed, and the kernel reaches a registry or an index through it alone: aiopsctl pulls the artifact on the host (ADR-067 decision 4)", operations.ErrRefused)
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

// end is what a function of track came to.
type end[T any] struct {
	v   T
	err error
}

// track runs fn on a goroutine of the row, with the values of ctx and until the activation ends, or
// returns kernel.ErrInactive where that is unloading already, which Context.Go panics with.
func track[T any](m *manager, ctx context.Context, fn func(context.Context) (T, error)) (done chan end[T], err error) {
	who, ok := identities.FromContext(ctx)
	if !ok {
		return nil, def.ErrCaller
	}
	if err := m.authz.Check(ctx, who.Subject(), tenants.ManagePlugins); err != nil {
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
	var none T
	stop := make(chan context.CancelFunc, 1)
	done, err := track(v.m, ctx, func(ctx context.Context) (T, error) {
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
		site, err := m.ops.Site(ctx, operations.SiteRequest{Caller: m.caller, Home: m.home, Profile: m.profile})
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

func (v view) Search(ctx context.Context, query string) ([]operations.Found, error) {
	return read(v, ctx, func(ctx context.Context) ([]operations.Found, error) { return v.m.index.Search(ctx, query) })
}

func (v view) Inspect(ctx context.Context, spec, index string) (operations.Inspected, error) {
	return read(v, ctx, func(ctx context.Context) (operations.Inspected, error) {
		if err := noPath(spec); err != nil {
			return operations.Inspected{}, err
		}
		return v.m.ops.Inspect(ctx, operations.SpecRequest{Caller: v.m.caller, Home: v.m.home, Spec: spec, Index: index})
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
	if r.Spec != "" || r.Incoming == "" {
		if err := noPath(r.Spec); err != nil {
			return operations.Change{}, err
		}
	} else {
		target = r.Incoming
	}
	return v.m.change(ctx, def.Install, target, r.AcceptLoss, told, func(ctx context.Context, c operations.Caller) (operations.Change, error) {
		return v.m.ops.Install(ctx, operations.InstallRequest{Caller: c, Home: v.m.home, Profile: v.m.profile, Spec: r.Spec, Index: r.Index, Incoming: r.Incoming})
	})
}

func (v view) Enable(ctx context.Context, row string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, def.Enable, row, acceptLoss, told, func(ctx context.Context, c operations.Caller) (operations.Change, error) {
		return v.m.ops.Enable(ctx, operations.RowRequest{Caller: c, Home: v.m.home, Profile: v.m.profile, Row: row})
	})
}

func (v view) Disable(ctx context.Context, row string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, def.Disable, row, acceptLoss, told, func(ctx context.Context, c operations.Caller) (operations.Change, error) {
		return v.m.ops.Disable(ctx, operations.RowRequest{Caller: c, Home: v.m.home, Profile: v.m.profile, Row: row})
	})
}

func (v view) Remove(ctx context.Context, id string, told def.Told, acceptLoss ...string) (operations.Change, error) {
	return v.m.change(ctx, def.Remove, id, acceptLoss, told, func(ctx context.Context, c operations.Caller) (operations.Change, error) {
		return v.m.ops.Remove(ctx, operations.RemoveRequest{Caller: c, Home: v.m.home, Profile: v.m.profile, ID: id})
	})
}

// change runs an operation of the library that submits. told hears it on the goroutine of the
// caller, and no more once the method has returned.
func (m *manager) change(ctx context.Context, command, target string, acceptLoss []string, told def.Told, fn func(context.Context, operations.Caller) (operations.Change, error)) (operations.Change, error) {
	results := make(chan def.Result, 2)   // one of each submission
	who, _ := identities.FromContext(ctx) // run refuses a request of nobody
	queue := &following{Reload: m.queue, j: m.journal}
	caller := m.caller
	caller.Reload, caller.Actor, caller.AcceptLoss, caller.Told = queue, who.Subject(), acceptLoss, func(r def.Result) { results <- r }
	return run(m, ctx, command, target, results, told, queue, func(ctx context.Context) (operations.Change, entry, error) {
		ch, err := fn(ctx, caller)
		return ch, ended(command, target, ch, err), err
	})
}

// run runs an operation of who stands in ctx on a goroutine of the row, which goes on when ctx
// ends: a client that left asks for the result again, and the files are restored where they have to
// be. Until queue, nil for what submits nothing, has submitted it has no id to ask by, and ends with
// ctx. One that was submitted a moment ago has its id told first, or its answer given. It ends with the
// activation. The entry that fn returns is on the chain, or known to be late, before the operation is
// answered, and queue is told then.
func run[T any](m *manager, ctx context.Context, command, target string, results chan def.Result, told def.Told, queue *following, fn func(context.Context) (T, entry, error)) (T, error) {
	var none T
	who, ok := identities.FromContext(ctx)
	if !ok || who.Subject() == "" {
		return none, def.ErrCaller
	}
	if !oneLine(target) {
		return none, fmt.Errorf("%w: %s takes one line of text of at most %d bytes", operations.ErrUsage, command, maxText)
	}
	var stop context.CancelFunc
	begun := make(chan struct{})
	done, err := track(m, ctx, func(std context.Context) (T, error) {
		var work context.Context
		work, stop = context.WithCancel(std)
		defer stop()
		close(begun)
		if err := m.journal.settled(work, 0); err != nil {
			return none, err
		}
		v, e, err := fn(work)
		ctx := std // the record of an operation that ended with its caller is written too
		e.record.Actor = who.Subject()
		if late := m.journal.add(ctx, e); late != nil {
			m.log.Warn("the audit row of an operation is late", "operation", command, "target", target, "error", late)
		}
		if queue != nil {
			queue.done()
		}
		return v, err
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

// noPath refuses a spec that is a path of the host, which no request may name (ADR-067 decision 4). The name of
// a bundle of the release is none.
func noPath(spec string) error {
	if operations.BundleName(spec) {
		return nil
	}
	if _, _, ok := operations.IndexSpec(spec); !ok && (!strings.HasPrefix(spec, "oci://") || !oneLine(spec)) {
		return fmt.Errorf("%w: %q is no spec: oci:// and a reference, <id>@<version> of an index, or a bundle of the release", operations.ErrUsage, spec)
	}
	return nil
}

func oneLine(s string) bool {
	return s != "" && len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}
