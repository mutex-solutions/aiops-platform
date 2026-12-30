// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory launcher of the launch definition: one value that
// serves every launch key, scripted by the test (07-c4-plugin-sdk.md:1410;
// 03-c3-kernel.md:81 "Launch services are definitions with fakes, so reload,
// readiness and config-refs mount alone in a test"). It imports the standard
// library, sdk/kernel and its definition only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Launcher serves every launch key. Set the exported fields before the plugin is
// mounted; the services read them and write only Current. The func fields script
// Compose, Admit, Plan and Commit, and a nil one returns the zero value and no error.
//
// ProfileContext keeps the rules of boot's: Commit takes only a composition that
// Compose returned, the committed one or one committed before, and Required is
// Needed, the distribution's set, plus the rows of Current marked required, both
// filtered by the role as boot.RequiredFor does (ADR-059 decision 15). RequiredOf
// applies the same rule to a composition that Commit would take.
type Launcher struct {
	ProfileName string
	RoleName    string
	LayerList   []launch.Layer
	Modules     []launch.CatalogEntry
	Installed   []launch.CatalogEntry    // of installed remote plugins, which Lookup finds and Entries does not list
	Keys        map[string]kernel.AnyKey // by key name, for Catalog.Key
	Signers     map[string]string        // by the id of the artifact, for Catalog.Signer and ProfileContext.Signed
	Carries     []launch.Carried         // for Catalog.Content
	Dist        string                   // the digest of the distribution, for ProfileContext.Signed
	Argv        []string
	Flags       map[string]string
	Switches    map[string]bool
	Environment map[string]string  // the environment of the process: Cmdline.Env serves its names with launch.EnvPrefix, Environ lists every one
	In          io.Reader          // for Cmdline.Stdin
	Out, ErrOut io.Writer          // for Cmdline.Stdout and Stderr
	WorkDir     string             // for Cmdline.Dir
	Current     launch.Composition // for ProfileContext.Committed; Commit sets it
	Box         launch.Toolbox     // what ProfileContext.Toolbox returns; nil answers ErrNotCarried from every part
	Needed      launch.RequiredSet // the distribution's required rows and keys, for ProfileContext.Required

	ComposeFn func(context.Context) (launch.Composition, error)
	AdmitFn   func(context.Context, launch.Composition) (launch.Admission, error)
	PlanFn    func(context.Context, launch.Composition, launch.Composition) (launch.Plan, error)
	CommitFn  func(launch.Composition) error // a non-nil error refuses the commit, before the digest is checked
	// HandshakeFn scripts RemoteHandshake.Entry, and RecheckFn SidecarsRecheck.Recheck
	// (added at 0.3). A nil HandshakeFn makes no entry, and a nil RecheckFn does nothing.
	// ReportedFn takes each call of SidecarsRecheck.Reported (added at 0.4), and a nil one
	// does nothing.
	HandshakeFn func(kept []byte) (launch.HandshakeEntry, error)
	RecheckFn   func() error
	ReportedFn  func(held map[string]time.Time)
	// Added at 0.7 (ADR-064 decisions 3 and 30). TableFn and SchemasFn script
	// ModuleTable and ModuleSchemas; DrainFn scripts Drained.Register; and
	// AvailabilityRecheckFn scripts AvailabilityRecheck.Recheck, and WithheldFn takes each call
	// of Withheld; a nil one does nothing.
	WithheldFn            func(why map[string]string)
	TableFn               func(kernel.Entry, string) (launch.ModuleInfo, bool)
	SchemasFn             func(kernel.Entry, string) (launch.Schema, bool)
	MountedFn             func() map[string]launch.MountedModule
	DrainFn               func(kernel.AnyKey, launch.DrainedFunc) error
	AvailabilityRecheckFn func(kernel.AnyKey) error
	// ModulesFn scripts ModuleTable.Modules, DrainedFn ProfileContext.Drained and
	// BeginSwapFn ProfileContext.BeginSwap. With a nil BeginSwapFn every swap is drained.
	ModulesFn   func() []launch.ModuleInfo
	DrainedFn   func(context.Context) []launch.DrainedAnswer
	BeginSwapFn func(ctx context.Context, from, to launch.Composition) (func(applied bool) error, error)

	mu      sync.Mutex
	waits   map[string]string // the last call of ModuleSchemas.Waits
	ready   bool
	ended   bool // End was called: Set does nothing
	boot    sync.Once
	booted  chan struct{}
	exit    sync.Once
	exited  chan struct{}
	exits   []launch.ExitRequest
	known   map[launch.Digest]bool // composed or replaced by a commit
	drained map[drainedKey]bool    // active Drained() registrations, by entry and key
	watched *Registration          // of Registration
	tapped  atomic.Pointer[slog.Handler]
}

type drainedKey struct {
	entry kernel.Entry
	key   string
}

var (
	_ launch.ProfileContext = (*Launcher)(nil)
	_ launch.Catalog        = (*Launcher)(nil)
	_ launch.Cmdline        = (*Launcher)(nil)
	_ launch.Ready          = (*Launcher)(nil)
	_ launch.KillSwitches   = (*Launcher)(nil)
	_ launch.AppExit        = (*Launcher)(nil)
)

// New returns an empty launcher and the plugin that provides the thirteen launch keys.
// Each call returns a new plugin value, which a test lists in the provider binding
// map to stand for the launcher. Each key serves a value with the methods of its own
// interface only: Exits is the test's (no side door, 07-c4-plugin-sdk.md §4.3). The
// profileContext of an activation refuses its calls once that activation is
// released, as served.
func New() (*Launcher, kernel.Plugin) {
	f := &Launcher{known: map[launch.Digest]bool{}, booted: make(chan struct{}), exited: make(chan struct{})}
	return f, kernel.Define(kernel.Plugin{
		ID: "aiops/launch-fake",
		Provides: []kernel.AnyKey{launch.ProfileContextKey, launch.CatalogKey, launch.CmdlineKey,
			launch.ReadyKey, launch.KillSwitchesKey, launch.AppExitKey, launch.RemoteHandshakeKey, launch.SidecarsRecheckKey,
			launch.ModuleTableKey, launch.ModuleSchemasKey, launch.DrainedKey, launch.AvailabilityRecheckKey, launch.LogTapKey},
		Apply: func(c *kernel.Context, _ any) error {
			for _, err := range []error{
				launch.ProfileContextKey.Provide(c, served{f, c.Std()}),
				launch.CatalogKey.Provide(c, struct{ launch.Catalog }{f}),
				launch.CmdlineKey.Provide(c, struct{ launch.Cmdline }{f}),
				launch.ReadyKey.Provide(c, struct{ launch.Ready }{f}),
				launch.KillSwitchesKey.Provide(c, struct{ launch.KillSwitches }{f}),
				launch.AppExitKey.Provide(c, struct{ launch.AppExit }{f}),
				launch.RemoteHandshakeKey.Provide(c, struct{ launch.RemoteHandshake }{handshake{f}}),
				launch.SidecarsRecheckKey.Provide(c, recheck{f, c.Std()}),
				launch.ModuleTableKey.Provide(c, struct{ launch.ModuleTable }{table{f}}),
				launch.ModuleSchemasKey.Provide(c, struct{ launch.ModuleSchemas }{schemas{f, c.Std()}}),
				launch.DrainedKey.Provide(c, drain{f}),
				launch.AvailabilityRecheckKey.Provide(c, availabilityRecheck{f, c.Std()}),
				launch.LogTapKey.Provide(c, logTap{f}),
			} {
				if err != nil {
					return err
				}
			}
			return nil
		},
	})
}

// LogHandler is the handler that a test gives the kernel as Config.LogHandler: what is
// attached to logTap gets the records of the root's logger, and nothing else does.
func (f *Launcher) LogHandler() slog.Handler { return logHandler{f: f} }

type logHandler struct {
	f    *Launcher
	with []func(slog.Handler) slog.Handler
}

func (logHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelInfo }

func (h logHandler) Handle(ctx context.Context, r slog.Record) error {
	p := h.f.tapped.Load()
	if p == nil {
		return nil
	}
	to := *p
	for _, with := range h.with {
		to = with(to)
	}
	return to.Handle(ctx, r)
}

func (h logHandler) WithAttrs(as []slog.Attr) slog.Handler {
	h.with = append(slices.Clip(h.with), func(to slog.Handler) slog.Handler { return to.WithAttrs(as) })
	return h
}

func (h logHandler) WithGroup(name string) slog.Handler {
	h.with = append(slices.Clip(h.with), func(to slog.Handler) slog.Handler { return to.WithGroup(name) })
	return h
}

type logTap struct{ f *Launcher }

func (l logTap) Attach(c *kernel.Context, h slog.Handler) error {
	return c.Effect("log tap", func() (kernel.Disposer, error) {
		if !l.f.tapped.CompareAndSwap(nil, &h) {
			return nil, errors.New("launch fake: a handler is attached to logTap already")
		}
		return func(context.Context) error { l.f.tapped.Store(nil); return nil }, nil
	})
}

type table struct{ f *Launcher }

func (t table) Lookup(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
	if t.f.TableFn == nil {
		return launch.ModuleInfo{}, false
	}
	m, ok := t.f.TableFn(entry, origin)
	m.Durable.Migrations, m.Durable.Migrator = nil, nil
	return m, ok
}

func (t table) Modules() []launch.ModuleInfo {
	if t.f.ModulesFn == nil {
		return nil
	}
	out := slices.Clone(t.f.ModulesFn())
	for i := range out {
		out[i].Scope, out[i].Durable.Migrations, out[i].Durable.Migrator = "", nil, nil
	}
	slices.SortFunc(out, func(a, b launch.ModuleInfo) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

type schemas struct {
	f   *Launcher
	ctx context.Context
}

func (s schemas) Mounted() map[string]launch.MountedModule {
	if s.ctx.Err() != nil || s.f.MountedFn == nil {
		return nil
	}
	return maps.Clone(s.f.MountedFn())
}

func (s schemas) Waits(why map[string]string) error {
	if s.ctx.Err() != nil {
		return kernel.ErrInactive
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.waits = maps.Clone(why)
	return nil
}

func (s schemas) Lookup(entry kernel.Entry, origin string) (launch.Schema, bool) {
	if s.f.SchemasFn == nil {
		return launch.Schema{}, false
	}
	return s.f.SchemasFn(entry, origin)
}

type drain struct{ f *Launcher }

func (d drain) Register(c *kernel.Context, key kernel.AnyKey, fn launch.DrainedFunc) error {
	if c == nil || key == nil || key.Name() == "" {
		return errors.New("launch fake: drained needs a caller context and a key")
	}
	if fn == nil {
		return fmt.Errorf("launch fake: nil Drained() for key %q", key.Name())
	}
	if d.f.DrainFn != nil {
		if err := d.f.DrainFn(key, fn); err != nil {
			return err
		}
	}
	entry, _ := kernel.EntryOf(c)
	return c.Effect("drained "+key.Name(), func() (kernel.Disposer, error) {
		d.f.mu.Lock()
		defer d.f.mu.Unlock()
		w := d.f.watched
		if d.f.drained == nil {
			d.f.drained = map[drainedKey]bool{}
		}
		k := drainedKey{entry: entry, key: key.Name()}
		if d.f.drained[k] {
			return nil, fmt.Errorf("launch fake: drained key %q is registered already", key.Name())
		}
		d.f.drained[k] = true
		w.registers(fn)
		return func(ctx context.Context) error {
			w.leaves(ctx, fn)
			d.f.mu.Lock()
			delete(d.f.drained, k)
			d.f.mu.Unlock()
			return nil
		}, nil
	})
}

// Registration is the last registration of a Drained() with the fake. A nil one, of a fake
// that nobody watches, records nothing.
type Registration struct {
	mu     sync.Mutex
	fn     launch.DrainedFunc
	answer bool
	err    error
}

// Registration makes the disposer of each later registration ask its Drained(), as the
// launcher does while a swap takes the provider away, and returns what it records.
func (f *Launcher) Registration() *Registration {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = &Registration{err: errors.New("launch fake: no registration of Drained() has left")}
	return f.watched
}

func (r *Registration) registers(fn launch.DrainedFunc) {
	if r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.fn = fn
	}
}

func (r *Registration) leaves(ctx context.Context, fn launch.DrainedFunc) {
	if r != nil {
		ok, err := fn(ctx)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.answer, r.err = ok, err
	}
}

// Drained asks the function that was registered last, also after it left.
func (r *Registration) Drained(ctx context.Context) (bool, error) {
	r.mu.Lock()
	fn := r.fn
	r.mu.Unlock()
	if fn == nil {
		return false, errors.New("launch fake: no Drained() is registered")
	}
	return fn(ctx)
}

// Disposed is the answer in the disposer of the registration that left last: after the
// quiesce of its row, after the disposers of what the row opened since and before those of
// what it had open already. Without one it is an error.
func (r *Registration) Disposed() (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.answer, r.err
}

// Registers returns p with fn registered as its Drained() for key, for a fake of a
// definition, which registers nothing by itself.
func Registers(p kernel.Plugin, key kernel.AnyKey, fn launch.DrainedFunc) kernel.Plugin {
	apply := p.Apply // the copy keeps the entry of p
	p.Inject = append(slices.Clip(p.Inject), kernel.Need(launch.DrainedKey))
	p.Apply = func(c *kernel.Context, cfg any) error {
		if err := launch.DrainedKey.Of(c).Register(c, key, fn); err != nil {
			return err
		}
		return apply(c, cfg)
	}
	return p
}

// Inventory lists the keys registered with the current activations, sorted and
// without repeats.
func (d drain) Inventory() []string {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	seen := map[string]bool{}
	for k := range d.f.drained {
		seen[k.key] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type availabilityRecheck struct {
	f   *Launcher
	std context.Context
}

func (a availabilityRecheck) Recheck(key kernel.AnyKey) error {
	if a.std.Err() != nil {
		return kernel.ErrInactive
	}
	if a.f.AvailabilityRecheckFn != nil {
		return a.f.AvailabilityRecheckFn(key)
	}
	return nil
}

func (a availabilityRecheck) Withheld(why map[string]string) error {
	if a.std.Err() != nil {
		return kernel.ErrInactive
	}
	if a.f.WithheldFn != nil {
		a.f.WithheldFn(why)
	}
	return nil
}

// handshake is what an activation provides under remoteHandshake: HandshakeFn.
type handshake struct{ f *Launcher }

func (h handshake) Entry(kept []byte) (launch.HandshakeEntry, error) {
	if h.f.HandshakeFn == nil {
		return nil, errors.New("launch fake: no HandshakeFn, so no handshake entry")
	}
	return h.f.HandshakeFn(kept)
}

// recheck is what an activation provides under sidecarsRecheck: RecheckFn and
// ReportedFn, refused with kernel.ErrInactive once that activation is released, as the
// launcher's are.
type recheck struct {
	f   *Launcher
	std context.Context
}

func (r recheck) Recheck() error {
	if r.std.Err() != nil {
		return kernel.ErrInactive
	}
	if r.f.RecheckFn == nil {
		return nil
	}
	return r.f.RecheckFn()
}

func (r recheck) Reported(held map[string]time.Time) error {
	if r.std.Err() != nil {
		return kernel.ErrInactive
	}
	if r.f.ReportedFn != nil {
		r.f.ReportedFn(maps.Clone(held))
	}
	return nil
}

// served is what an activation provides under profileContext: the profileContext,
// whose methods with an error result return kernel.ErrInactive once that activation
// is released, as the launcher's do (07-c4-plugin-sdk.md:518).
type served struct {
	launch.ProfileContext
	std context.Context
}

func (s served) Compose(ctx context.Context) (launch.Composition, error) {
	if s.std.Err() != nil {
		return launch.Composition{}, kernel.ErrInactive
	}
	return s.ProfileContext.Compose(ctx)
}

func (s served) Admit(ctx context.Context, c launch.Composition) (launch.Admission, error) {
	if s.std.Err() != nil {
		return launch.Admission{}, kernel.ErrInactive
	}
	return s.ProfileContext.Admit(ctx, c)
}

func (s served) Plan(ctx context.Context, from, to launch.Composition) (launch.Plan, error) {
	if s.std.Err() != nil {
		return launch.Plan{}, kernel.ErrInactive
	}
	return s.ProfileContext.Plan(ctx, from, to)
}

func (s served) BeginSwap(ctx context.Context, from, to launch.Composition) (func(applied bool) error, error) {
	if s.std.Err() != nil {
		return nil, kernel.ErrInactive
	}
	return s.ProfileContext.BeginSwap(ctx, from, to)
}

func (s served) Commit(c launch.Composition) error {
	if s.std.Err() != nil {
		return kernel.ErrInactive
	}
	return s.ProfileContext.Commit(c)
}

func (s served) RequiredOf(c launch.Composition) (launch.RequiredSet, error) {
	if s.std.Err() != nil {
		return launch.RequiredSet{}, kernel.ErrInactive
	}
	return s.ProfileContext.RequiredOf(c)
}

// Exits returns the exit requests received so far, oldest first.
func (f *Launcher) Exits() []launch.ExitRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.exits)
}

// ProfileContext.

func (f *Launcher) Profile() string        { return f.ProfileName }
func (f *Launcher) Role() string           { return f.RoleName }
func (f *Launcher) Layers() []launch.Layer { return slices.Clone(f.LayerList) }

// Compose returns what ComposeFn does and remembers it, so that Commit takes it.
func (f *Launcher) Compose(ctx context.Context) (launch.Composition, error) {
	var c launch.Composition
	var err error
	if f.ComposeFn != nil {
		c, err = f.ComposeFn(ctx)
	}
	if err == nil {
		f.remember(c.Digest)
	}
	return c, err
}

func (f *Launcher) remember(d launch.Digest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.known[d] = true
}

func (f *Launcher) Admit(ctx context.Context, c launch.Composition) (launch.Admission, error) {
	if f.AdmitFn == nil {
		return launch.Admission{}, nil
	}
	return f.AdmitFn(ctx, c)
}

func (f *Launcher) Plan(ctx context.Context, from, to launch.Composition) (launch.Plan, error) {
	if f.PlanFn == nil {
		return launch.Plan{}, nil
	}
	return f.PlanFn(ctx, from, to)
}

func (f *Launcher) Drained(ctx context.Context) []launch.DrainedAnswer {
	if f.DrainedFn == nil {
		return nil
	}
	return f.DrainedFn(ctx)
}

func (f *Launcher) Waits() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.waits)
}

func (f *Launcher) BeginSwap(ctx context.Context, from, to launch.Composition) (func(applied bool) error, error) {
	if f.BeginSwapFn == nil {
		return func(bool) error { return nil }, nil
	}
	return f.BeginSwapFn(ctx, from, to)
}

func (f *Launcher) Committed() launch.Composition {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Current
}

// Commit makes c the committed composition, unless CommitFn refuses it or its digest
// is neither Current's nor one that Compose returned or Commit replaced.
func (f *Launcher) Commit(c launch.Composition) error {
	if f.CommitFn != nil {
		if err := f.CommitFn(c); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.knownLocked(c); err != nil {
		return err
	}
	f.known[f.Current.Digest], f.Current = true, c
	return nil
}

// knownLocked is the refusal of a composition that Commit does not take. f.mu is held.
func (f *Launcher) knownLocked(c launch.Composition) error {
	if c.Digest != f.Current.Digest && !f.known[c.Digest] {
		return fmt.Errorf("composition %x was not composed by this launcher (or was forgotten)", c.Digest[:6])
	}
	return nil
}

// Toolbox returns Box, or with none a toolbox whose every part answers ErrNotCarried.
func (f *Launcher) Toolbox() launch.Toolbox {
	if f.Box != nil {
		return f.Box
	}
	return notCarried{}
}

// notCarried is the toolbox of a fake that was given none.
type notCarried struct{ launch.NoTools }

func (notCarried) Render(context.Context, launch.RenderRequest) (launch.Rendered, error) {
	return launch.Rendered{}, launch.ErrNotCarried
}

func (notCarried) Gate(context.Context, launch.GateRequest) (launch.Verdict, error) {
	return launch.Verdict{}, launch.ErrNotCarried
}

func (notCarried) ReadManifest(context.Context, launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	return launch.ManifestSummary{}, nil, launch.ErrNotCarried
}

func (notCarried) ParseConfig(context.Context, []byte, bool) (any, error) {
	return nil, launch.ErrNotCarried
}

func (notCarried) Shipped(context.Context) (map[string][]byte, error) {
	return nil, launch.ErrNotCarried
}

func (notCarried) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{}, launch.ErrNotCarried
}

// Box is a toolbox for a test that gives the launcher one: ReadManifest answers the
// summary of the config, and every other part of the toolbox answers ErrNotCarried, as a
// fake that was given none answers them.
type Box struct {
	launch.NoTools
	Summary launch.ManifestSummary
}

func (Box) Render(context.Context, launch.RenderRequest) (launch.Rendered, error) {
	return launch.Rendered{}, launch.ErrNotCarried
}

func (Box) Gate(context.Context, launch.GateRequest) (launch.Verdict, error) {
	return launch.Verdict{}, launch.ErrNotCarried
}

func (b Box) ReadManifest(context.Context, launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	return b.Summary, nil, nil
}

func (Box) ParseConfig(context.Context, []byte, bool) (any, error) { return nil, launch.ErrNotCarried }

func (Box) Shipped(context.Context) (map[string][]byte, error) { return nil, launch.ErrNotCarried }

func (Box) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{}, launch.ErrNotCarried
}

// Tools stands for the parts of the toolbox that reach a container runtime, for a test
// that gives the launcher a Box (added at 0.5; ADR-061 decisions 46 and 47). Unit, Image,
// Boot and Store answer from the fields, which a test sets before the first call, and
// record each call in order; every other part answers ErrNotCarried. Unit keeps the
// container of each plugin id, which binds the directory of its instance in the home of
// the request: start runs it and attaches Kernel to its network, and stop removes it.
type Tools struct {
	launch.NoTools
	// NoRuntime makes each part answer an error that matches launch.ErrNoRuntime.
	NoRuntime bool
	// Kernel is the kernel container of the home, "" for none, and FromNone says that it
	// is in the no-network mode until its first attach.
	Kernel   string
	FromNone bool
	// Running are the plugin ids whose container runs before the first call, Systemd
	// those whose target is systemd, and Images the image reference by digest that the
	// container of an id runs.
	Running, Systemd []string
	Images           map[string]string
	// Refusals are what start of a plugin id refuses, and Fails what an action of Unit
	// fails with, by "<action> <id>".
	Refusals map[string]launch.UnitRefusal
	Fails    map[string]error
	// Layout is what Image answers, and Rows the rows that Boot reads.
	Layout launch.ImageLayout
	Rows   []launch.RowWait
	// StoreState is what Store answers to start (added at 0.7; ADR-064 decision 36).
	StoreState launch.StoreState

	mu                sync.Mutex
	calls             []string
	running, attached map[string]bool // by plugin id, from Running on the first call
	left              bool            // an attach took the kernel container out of the no-network mode
}

// call records the call and answers ErrNoRuntime where the host has none. t.mu is held.
func (t *Tools) call(c string) error {
	t.calls = append(t.calls, c)
	if t.running == nil {
		t.running, t.attached = map[string]bool{}, map[string]bool{}
		for _, id := range t.Running {
			t.running[id] = true
		}
	}
	if t.NoRuntime {
		return fmt.Errorf("%w: the fake holds none", launch.ErrNoRuntime)
	}
	return nil
}

func (t *Tools) Unit(_ context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := cmp.Or(t.call("Unit "+q.Action+" "+q.ID), t.Fails[q.Action+" "+q.ID]); err != nil {
		return launch.UnitReport{}, err
	}
	var started *launch.UnitStarted
	switch q.Action {
	case "start":
		if r, ok := t.Refusals[q.ID]; ok {
			return launch.UnitReport{}, &r
		}
		started = &launch.UnitStarted{Instance: "running", Kernel: "none"}
		if !t.running[q.ID] {
			started.Instance, t.running[q.ID] = "started", true
		}
		switch {
		case t.Kernel == "":
		case t.attached[q.ID]:
			started.Kernel = "already-attached"
		default:
			started.Kernel, started.FromNone, t.attached[q.ID], t.left = "attached", t.FromNone && !t.left, true, true
		}
	case "stop":
		delete(t.running, q.ID)
		delete(t.attached, q.ID)
	case "state", "pull":
	default:
		return launch.UnitReport{}, fmt.Errorf("launch fake: Unit has no action %q", q.Action)
	}
	r := launch.UnitReport{Target: "compose", Attached: t.attached[q.ID], Started: started}
	if slices.Contains(t.Systemd, q.ID) {
		r.Target = "systemd"
	}
	if t.Kernel != "" {
		r.Kernels = []string{t.Kernel}
	}
	if t.running[q.ID] {
		r.Container = &launch.UnitContainer{Name: q.ID, Running: true, Image: t.Images[q.ID], HostUID: -1,
			Binds: []launch.Bind{{Source: filepath.Join(q.Home, "remote", "instances", filepath.FromSlash(q.ID)), Target: "/aiops/identity", ReadOnly: true}}}
	}
	return r, nil
}

func (t *Tools) Image(_ context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Layout, t.call("Image " + q.Dir)
}

func (t *Tools) Boot(_ context.Context, q launch.BootRequest) (launch.BootState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.call("Boot " + q.Action); err != nil {
		return launch.BootState{}, err
	}
	return launch.BootState{Container: t.Kernel, Rows: slices.Clone(t.Rows)}, nil
}

func (t *Tools) Store(_ context.Context, q launch.StoreRequest) (launch.StoreState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := cmp.Or(t.call("Store "+q.Action), t.Fails[q.Action], t.Fails["store "+q.Action]); err != nil {
		return launch.StoreState{}, err
	}
	switch q.Action {
	case "start":
		return t.StoreState, nil
	case "stop", "clean":
		return launch.StoreState{}, nil
	default:
		return launch.StoreState{}, fmt.Errorf("launch fake: Store has no action %q", q.Action)
	}
}

// Calls returns the calls of Unit, Image, Boot and Store, oldest first: "Unit <action>
// <id>", "Image <dir>", "Boot <action>" and "Store <action>".
func (t *Tools) Calls() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.calls)
}

// Required is RequiredOf(Current).
func (f *Launcher) Required() launch.RequiredSet { return f.requiredOf(f.Committed()) }

// RequiredOf is the required set of c, a composition that Commit would take.
func (f *Launcher) RequiredOf(c launch.Composition) (launch.RequiredSet, error) {
	f.mu.Lock()
	err := f.knownLocked(c)
	f.mu.Unlock()
	if err != nil {
		return launch.RequiredSet{}, err
	}
	return f.requiredOf(c), nil
}

// Signed is the digest and the Signers of the test, for a composition that Commit would take.
func (f *Launcher) Signed(c launch.Composition) (launch.Signed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.knownLocked(c); err != nil {
		return launch.Signed{}, err
	}
	return launch.Signed{Distribution: f.Dist, Signers: maps.Clone(f.Signers)}, nil
}

// requiredOf is Needed plus the rows of cur marked required, sorted. For a role other
// than RoleAll ("" is RoleAll) a row of cur whose roles do not name it drops out, and
// so does a key whose provider rows in cur all run elsewhere.
func (f *Launcher) requiredOf(cur launch.Composition) launch.RequiredSet {
	runs := func(r launch.Row) bool {
		return f.RoleName == "" || f.RoleName == launch.RoleAll || len(r.Roles) == 0 || slices.Contains(r.Roles, f.RoleName)
	}
	rows := slices.Clone(f.Needed.Rows)
	for _, r := range cur.Rows {
		if r.Required {
			rows = append(rows, r.ID)
		}
	}
	rows = slices.DeleteFunc(rows, func(id string) bool {
		i := slices.IndexFunc(cur.Rows, func(r launch.Row) bool { return r.ID == id })
		return i >= 0 && !runs(cur.Rows[i])
	})
	keys := slices.DeleteFunc(slices.Clone(f.Needed.Keys), func(k string) bool {
		providers, local := 0, 0
		for _, r := range cur.Rows {
			if e, _ := f.Lookup(r.Plugin); slices.Contains(e.Provides, k) {
				providers++
				if runs(r) {
					local++
				}
			}
		}
		return providers > 0 && local == 0
	})
	slices.Sort(rows)
	slices.Sort(keys)
	return launch.RequiredSet{Rows: slices.Compact(rows), Keys: keys}
}

// Catalog.

func (f *Launcher) Entries() []launch.CatalogEntry { return slices.Clone(f.Modules) }

func (f *Launcher) Lookup(id string) (launch.CatalogEntry, bool) {
	for _, e := range slices.Concat(f.Modules, f.Installed) {
		if e.ID == id {
			return e, true
		}
	}
	return launch.CatalogEntry{}, false
}

func (f *Launcher) Signer(id string) string { return f.Signers[id] }

// Content is what the test set with Carry, or Carries.
func (f *Launcher) Content() []launch.Carried {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Carries)
}

// Carry sets what Content returns.
func (f *Launcher) Carry(c ...launch.Carried) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Carries = c
}

func (f *Launcher) Key(name string) (kernel.AnyKey, bool) {
	k, ok := f.Keys[name]
	return k, ok
}

// Cmdline.

func (f *Launcher) Args() []string { return slices.Clone(f.Argv) }

func (f *Launcher) Flag(name string) (string, bool) {
	v, ok := f.Flags[name]
	return v, ok
}

// Env serves Environ for a name with launch.EnvPrefix; any other name is not set.
func (f *Launcher) Env(name string) (string, bool) {
	if !strings.HasPrefix(name, launch.EnvPrefix) {
		return "", false
	}
	v, ok := f.Environment[name]
	return v, ok
}

func (f *Launcher) Stdin() io.Reader  { return f.In }
func (f *Launcher) Stdout() io.Writer { return f.Out }
func (f *Launcher) Stderr() io.Writer { return f.ErrOut }
func (f *Launcher) Dir() string       { return f.WorkDir }

// Environ lists Environment as "NAME=value", sorted.
func (f *Launcher) Environ() []string {
	var out []string
	for n, v := range f.Environment {
		out = append(out, n+"="+v)
	}
	slices.Sort(out)
	return out
}

// Ready.

func (f *Launcher) Set()  { f.setReady(true, false) }
func (f *Launcher) Drop() { f.setReady(false, false) }

// End ends the latch, as the launcher does when the process stops: it drops it, and
// Set does nothing from then on.
func (f *Launcher) End() { f.setReady(false, true) }

func (f *Launcher) setReady(v, end bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = f.ended || end
	f.ready = v && !f.ended
}

func (f *Launcher) IsReady() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ready
}

// Boot closes the channel of Booted, as the launcher does once the tree has settled;
// a second call changes nothing.
func (f *Launcher) Boot() { f.boot.Do(func() { close(f.booted) }) }

func (f *Launcher) Booted() <-chan struct{} { return f.booted }

// Inventory lists what the callers left behind: "ready" while the latch is set
// (ADR-060 decision 12).
func (f *Launcher) Inventory() []string {
	if f.IsReady() {
		return []string{"ready"}
	}
	return nil
}

// KillSwitches.

func (f *Launcher) On(name string) bool { return f.Switches[name] }

// AppExit.

func (f *Launcher) RequestExit(r launch.ExitRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exits = append(f.exits, r)
	f.exit.Do(func() { close(f.exited) })
}

// ExitRequested is closed at the first exit request, so a test waits for one without
// polling Exits.
func (f *Launcher) ExitRequested() <-chan struct{} { return f.exited }
