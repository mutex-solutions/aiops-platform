// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the pluginmanager definition: rows that a test puts
// there and artifacts that it offers, with the ends that it scripts, and what each operation left on
// the audit chain (07-c4-plugin-sdk.md §8.2). It imports the standard library, sdk/kernel and
// sdk/def only.
package fake

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds one site. Queue scripts how its operations end, as the fake of reload does.
type Fake struct {
	Queue *reloadfake.Reload

	mu       sync.Mutex
	rows     map[string]plugininventory.Row
	offered  map[string]operations.Inspected // by spec
	has      map[string]operations.Locked    // the artifacts installed, by id
	stored   map[string][]wire.Namespace
	approved map[string]bool          // the scopes whose purge somebody approved
	silent   map[string]chan struct{} // by the spec that a registry does not answer for
	dropping func()                   // of the next purge
	records  []audit.Record
	found    []operations.Found
	site     pluginmanager.Site
	changed  kernel.EventDispatcher[pluginmanager.Change]

	reviews map[string]pluginmanager.Review
	acts    map[string]*actRecord
	order   []string
	pending []*actRecord
	wake    chan struct{}
	holds   map[string]actHold

	settings map[string]operations.RowSettings
	saved    map[string]settingsUndo
	wants    map[string][]operations.Want
	secrets  map[string]bool
	formKey  sync.Once
	formSalt [32]byte
}

// New returns the fake with no row, and the plugin that provides pluginmanager.Key.
func New() (*Fake, kernel.Plugin) {
	q, _ := reloadfake.New()
	f := &Fake{Queue: q, rows: map[string]plugininventory.Row{}, offered: map[string]operations.Inspected{}, has: map[string]operations.Locked{},
		stored: map[string][]wire.Namespace{}, approved: map[string]bool{}, silent: map[string]chan struct{}{},
		reviews: map[string]pluginmanager.Review{}, acts: map[string]*actRecord{}, wake: make(chan struct{}, 1), holds: map[string]actHold{},
		settings: map[string]operations.RowSettings{}, saved: map[string]settingsUndo{}, wants: map[string][]operations.Want{}, secrets: map[string]bool{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/plugin-manager-fake", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.changed = pluginmanager.Changed.Bind(c)
			v := &view{f: f, act: c}
			v.authz.Follow(c, tenants.AuthzKey)
			c.Go("plugin manager fake acts", f.workActs)
			return pluginmanager.Key.Provide(c, v)
		}})
}

// Put adds the row, enabled where it is ACTIVE.
func (f *Fake) Put(r plugininventory.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[r.ID] = r.Clone()
}

// SetSite scripts the Site answer. Its contents are treated as immutable.
func (f *Fake) SetSite(site pluginmanager.Site) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.site = site
}

// Offer has the spec name the artifact in, and an index list found.
func (f *Fake) Offer(spec string, in operations.Inspected, found ...operations.Found) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offered[spec], f.found = in, append(f.found, found...)
}

// Silence has no registry answer for spec. asked is closed once an install asks for it.
func (f *Fake) Silence(spec string) (asked <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.silent[spec] = make(chan struct{})
	return f.silent[spec]
}

// Store says what the stores hold under scope.
func (f *Fake) Store(scope string, ns ...wire.Namespace) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored[scope] = ns
}

// Approve has the next purge of scope be approved.
func (f *Fake) Approve(scope string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approved[scope] = true
}

// Dropping has the stores call fn in the middle of the next purge.
func (f *Fake) Dropping(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropping = fn
}

// Records are the rows of the operations on the audit chain, oldest first.
func (f *Fake) Records() []audit.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records)
}

// Inventory is empty: no caller registers anything (ADR-060 decision 12).
func (*Fake) Inventory() []string { return nil }

type view struct {
	f     *Fake
	act   *kernel.Context
	authz calllog.Followed[tenants.Authz]
}

// enter is what each method does first.
func (v *view) enter(ctx context.Context) (func(), error) {
	return v.enterFor(ctx, tenants.ManagePlugins)
}

func (v *view) enterFor(ctx context.Context, permission tenants.Permission) (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("pluginmanager fake after release: %w", kernel.ErrInactive)
	}
	err := ctx.Err()
	if err == nil {
		who, ok := identities.FromContext(ctx)
		if a := v.authz.Get(); !ok || who.Subject() == "" {
			err = pluginmanager.ErrCaller
		} else if a == nil {
			err = tenants.ErrDenied
		} else {
			err = (*a).Check(ctx, who.Subject(), permission)
		}
	}
	if err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{operations.ErrRefused}, a...)...)
}

func (v *view) List(ctx context.Context) (out []plugininventory.Row, err error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(v.f.rows)) {
		out = append(out, v.f.rows[id].Clone())
	}
	return out, nil
}

func (v *view) Site(ctx context.Context) (pluginmanager.Site, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pluginmanager.Site{}, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return v.f.site, nil
}

func (v *view) Search(ctx context.Context, query string) (out []operations.Found, err error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if len(v.f.found) == 0 {
		return nil, operations.ErrNoIndex
	}
	return slices.DeleteFunc(slices.Clone(v.f.found), func(x operations.Found) bool { return !x.Matches(query) }), nil
}

func (v *view) Inspect(ctx context.Context, spec, _ string) (operations.Inspected, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return operations.Inspected{}, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return v.f.at(spec, "")
}

// at is the artifact of a spec or, with none, of a digest. f.mu is held.
func (f *Fake) at(spec, digest string) (operations.Inspected, error) {
	if _, _, ok := operations.IndexSpec(spec); spec != "" && !ok && !strings.HasPrefix(spec, "oci://") || spec == "" && digest == "" {
		return operations.Inspected{}, fmt.Errorf("%w: %q is no spec", operations.ErrUsage, spec)
	}
	for at, in := range f.offered {
		if spec != "" && at == spec || spec == "" && in.Digest == digest {
			return in, nil
		}
	}
	return operations.Inspected{}, refused("nothing is offered as %s%s", spec, digest)
}

func (v *view) Install(ctx context.Context, r pluginmanager.InstallRequest, told pluginmanager.Told) (operations.Change, error) {
	return v.change(ctx, pluginmanager.Install, reload.CommandInstall, r.Spec+r.Incoming, r.AcceptLoss, told, func(ch *operations.Change) (func(), error) {
		in, err := v.f.at(r.Spec, r.Incoming)
		if err != nil {
			return nil, err
		}
		ch.Artifact, ch.Verdict = operations.Locked{ID: in.ID, Digest: in.Digest}, launch.Verdict{Entry: "plugin install"}
		return func() {
			v.f.has[in.ID] = ch.Artifact
			for _, row := range in.Rows {
				id := operations.Group(in.ID) + ":" + row.ID
				v.f.rows[id] = plugininventory.Row{ID: id, Plugin: row.Plugin, Origin: in.ID, State: kernel.Pending}
			}
		}, nil
	})
}

func (v *view) Enable(ctx context.Context, row string, told pluginmanager.Told, acceptLoss ...string) (operations.Change, error) {
	return v.set(ctx, pluginmanager.Enable, reload.CommandEnable, row, kernel.Active, acceptLoss, told)
}

func (v *view) Disable(ctx context.Context, row string, told pluginmanager.Told, acceptLoss ...string) (operations.Change, error) {
	return v.set(ctx, pluginmanager.Disable, reload.CommandDisable, row, kernel.Pending, acceptLoss, told)
}

func (v *view) set(ctx context.Context, operation, command, row string, to kernel.State, acceptLoss []string, told pluginmanager.Told) (operations.Change, error) {
	return v.change(ctx, operation, command, row, acceptLoss, told, func(*operations.Change) (func(), error) {
		x, ok := v.f.rows[row]
		if !ok {
			return nil, refused("the site composes no row %q", row)
		}
		if to != kernel.Active && x.Plugin == "aiops/plugin-manager" {
			return nil, refused("%s is the plugin manager itself", row)
		}
		return func() { x.State = to; v.f.rows[row] = x; v.f.setSettingsEnabled(row, to == kernel.Active) }, nil
	})
}

func (v *view) Remove(ctx context.Context, id string, told pluginmanager.Told, acceptLoss ...string) (operations.Change, error) {
	return v.change(ctx, pluginmanager.Remove, reload.CommandRemove, id, acceptLoss, told, func(ch *operations.Change) (func(), error) {
		held, ok := v.f.has[id]
		if !ok {
			return nil, refused("the site does not install %s", id)
		}
		ch.Artifact = held
		return func() {
			delete(v.f.has, id)
			maps.DeleteFunc(v.f.settings, func(_ string, row operations.RowSettings) bool { return row.Added == id })
			maps.DeleteFunc(v.f.rows, func(_ string, r plugininventory.Row) bool { return r.Origin == id })
		}, nil
	})
}

// change runs an operation: plan says what it would do, which is done where the queue says that it
// passed. Once it is submitted it goes on when ctx ends, and before that it ends with ctx.
func (v *view) change(ctx context.Context, operation, command, target string, acceptLoss []string, told pluginmanager.Told, plan func(*operations.Change) (func(), error)) (operations.Change, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return operations.Change{}, err
	}
	who, _ := identities.FromContext(ctx)
	if target == "" {
		leave()
		return operations.Change{}, operations.ErrUsage
	}
	type end struct {
		ch  operations.Change
		err error
	}
	first, done := make(chan wire.Result, 1), make(chan end, 1)
	v.act.Go("pluginmanager fake", func(std context.Context) error {
		defer leave()
		ch, outcome := operations.Change{}, operations.SubmitRefused
		v.f.mu.Lock()
		if asked := v.f.silent[target]; asked != nil {
			delete(v.f.silent, target)
			close(asked)
			v.f.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-std.Done():
			}
			v.f.mu.Lock()
		}
		apply, err := plan(&ch)
		v.f.mu.Unlock()
		if left := ctx.Err(); left != nil { // whatever the plan says: nobody asks any more
			err = left
		}
		if err == nil {
			apply, outcome, err = v.f.submit(std, reload.Op{Source: reload.SourcePrefix + command, Actor: who.Subject(), AcceptLoss: acceptLoss}, &ch, apply, first)
		}
		if ch.Artifact.ID != "" {
			target = ch.Artifact.ID
		}
		v.f.ends(std, audit.Record{Actor: who.Subject(), Action: operation, Object: target, Detail: map[string]string{"outcome": outcome, "digest": ch.Artifact.Digest}}, apply, err == nil)
		done <- end{ch, err}
		return nil
	})
	tell := func(r wire.Result) {
		if told != nil {
			told(r)
		}
	}
	for {
		select {
		case r := <-first:
			tell(r)
		case e := <-done:
			select {
			case r := <-first:
				tell(r)
			default:
			}
			return e.ch, e.err
		case <-ctx.Done():
			return operations.Change{}, ctx.Err()
		}
	}
}

// submit asks the queue once, and returns apply where the operation passed.
func (f *Fake) submit(ctx context.Context, op reload.Op, ch *operations.Change, apply func(), first chan<- wire.Result) (func(), string, error) {
	id, err := f.Queue.Submit(ctx, op)
	if err != nil {
		ch.Error = wire.EncodeError(err)
		return nil, operations.SubmitRefused, fmt.Errorf("%w: %s: %w", operations.ErrSubmission, operations.SubmitRefused, err)
	}
	ch.IDs = append(ch.IDs, id)
	if now, ok := f.Queue.Result(id); ok && !now.Status.Done() {
		first <- wire.EncodeResult(now)
	}
	r, err := f.Queue.Await(ctx, id)
	if err != nil {
		return nil, operations.VerdictUnknown, fmt.Errorf("%w: %s: %w", operations.ErrSubmission, operations.VerdictUnknown, err)
	}
	w := wire.EncodeResult(r)
	if ch.Result, ch.Last = &w, r.Status; r.Status != reload.Passed {
		return nil, string(r.Status), fmt.Errorf("%w: %s", operations.ErrSubmission, r.Status)
	}
	return apply, string(r.Status), nil
}

// ends writes the record, does what the operation came to, and says that something changed.
func (f *Fake) ends(ctx context.Context, r audit.Record, apply func(), completed bool) {
	f.mu.Lock()
	if completed && apply != nil {
		apply()
	}
	f.records = append(f.records, r)
	f.mu.Unlock()
	if completed {
		_ = f.changed.Emit(ctx, kernel.Unscoped, pluginmanager.Change{Operation: r.Action, Target: r.Object, Outcome: r.Detail["outcome"], Digest: r.Detail["digest"]})
	}
}

// Purge answers a caller who leaves with the error of ctx, and goes on.
func (v *view) Purge(ctx context.Context, r pluginmanager.PurgeRequest) (operations.Purged, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return operations.Purged{}, err
	}
	who, _ := identities.FromContext(ctx)
	if err := operations.PurgeForm(operations.PurgeRequest{Scope: r.Scope, Confirm: true, ExternalCleared: r.ExternalCleared}); err != nil {
		leave()
		return operations.Purged{}, err
	}
	var out operations.Purged
	done := make(chan struct{})
	v.act.Go("pluginmanager fake", func(std context.Context) error {
		defer leave()
		out, err = v.f.purge(std, who.Subject(), r.Scope)
		close(done)
		return nil
	})
	select {
	case <-done:
		return out, err
	case <-ctx.Done():
		return operations.Purged{}, ctx.Err()
	}
}

func (f *Fake) purge(ctx context.Context, by, scope string) (operations.Purged, error) {
	f.mu.Lock()
	ns, approved, dropping := f.stored[scope], f.approved[scope], f.dropping
	if approved {
		f.dropping = nil
	}
	if len(ns) > 0 {
		delete(f.approved, scope) // no other purge has it
	}
	f.mu.Unlock()
	if approved && dropping != nil {
		dropping()
	}
	outcome, err := "purged", ctx.Err()
	switch {
	case !approved:
		outcome, err = "not-approved", fmt.Errorf("%w: it waits as an approval", pluginmanager.ErrApproval)
	case len(ns) == 0:
		outcome, err = operations.SubmitRefused, refused("nothing is recorded for %s", scope)
	case err != nil:
		outcome = wire.CauseNotPurged
	}
	f.ends(ctx, audit.Record{Actor: by, Action: pluginmanager.Purge, Object: scope, Detail: map[string]string{"outcome": outcome}},
		func() { delete(f.stored, scope) }, err == nil)
	if err != nil {
		return operations.Purged{}, err
	}
	return operations.Purged{Scope: scope, Namespaces: ns}, nil
}

func (v *view) Operation(ctx context.Context, id reload.ID) (pluginmanager.Result, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return pluginmanager.Result{}, err
	}
	defer leave()
	r, err := v.f.Queue.Await(ctx, id)
	if err != nil {
		return pluginmanager.Result{}, err
	}
	return wire.EncodeResult(r), nil
}

func (v *view) Drained(ctx context.Context) ([]wire.Drained, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	as, err := v.f.Queue.Drained(ctx)
	return wire.EncodeDrained(as), err
}
