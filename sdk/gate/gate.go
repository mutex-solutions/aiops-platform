// SPDX-License-Identifier: Apache-2.0

// Package gate holds the third kind of hook, the monotonic one (07-c4-plugin-sdk.md §3.4).
// A definition declares an order over the verdicts of its gate; every listener that a check
// concerns runs, the strictest verdict wins and none may grant. A listener that the committed
// generation expects, and that is absent, failed or late, counts as the strictest verdict
// (ADR-066 decision 6). There is no option that turns a timeout into the loosest one.
//
// It is a library of the owner of a hook, built on kernel.Event: the kernel says which
// listeners an audience reaches, and the gate asks them.
package gate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The causes of a Fault that the gate itself finds. A check with no tenant handle has the
// cause tenants.ErrNoTenant, and one whose owner is leaving kernel.ErrInactive.
var (
	// ErrNoDeadline refuses a check whose context has no deadline: it could wait for ever.
	ErrNoDeadline = errors.New("the context of the check has no deadline")
	// ErrNoAudience refuses a check that names no audience, which would reach no listener.
	ErrNoAudience = errors.New("the check names no audience")
	// ErrNoGeneration refuses a check before a generation is committed: the listeners to
	// expect are not known.
	ErrNoGeneration = errors.New("no generation is committed")
	// ErrAbsent reports an expected row that is not ACTIVE, one that admission detached among
	// them, or that listens on fewer stages than it declares.
	ErrAbsent = errors.New("the expected listener is absent")
	// ErrNoAnswer reports a listener that had not answered when the context of the check
	// ended, and ErrNotAsked one whose turn had not come.
	ErrNoAnswer = errors.New("the listener did not answer in time")
	ErrNotAsked = errors.New("the time ended before the listener was asked")
	// ErrVerdict reports an answer that is no verdict of the gate.
	ErrVerdict = errors.New("the answer is no verdict of the gate")
	// ErrProcessOnly refuses a listener of a tenant's tree on a gate of ProcessOnly.
	ErrProcessOnly = errors.New("the gate admits rows of process scope only")
)

// MetricFaults counts the checks that a Fault made the strictest, by gate.
const MetricFaults = "aiops_gate_fault_total"

// Elsewhere takes the listeners of a plugin process, whose gates the kernel process checks: it has
// fn, the func(context.Context, A) (V, error) of a listener, asked over there from stage of the gate
// hook, as an effect of c's fiber.
type Elsewhere func(c *kernel.Context, hook, stage string, fn any) error

// ElsewhereKey is what sdk/remotehost puts an Elsewhere under, as an intercept of the context of
// the plugin, so that one plugin value listens in the same way in both runtimes (ADR-041 decision
// 35, the addition of 2026-12-01). Nothing provides it.
var ElsewhereKey = kernel.NewKey[Elsewhere]("gate.elsewhere", 0, kernel.InterceptConfig[Elsewhere]())

// hook makes a Gate a kernel.AnyHook and exports no field of it.
type hook = kernel.AnyHook

// Gate is a monotonic hook over the payload A and the verdicts V. Build it with New; it must
// not be copied. Its kernel event is not exported, so nothing dispatches it but Check, which
// is what stands in the place of kernel.Scoped (ADR-065 decision 7).
type Gate[A any, V comparable] struct {
	hook
	event       *kernel.Event[func(*seat[A, V])]
	verdicts    []V
	stages      []string
	processOnly bool
}

// seat is one listener. The payload of the kernel event takes the seats of a check.
type seat[A any, V comparable] struct {
	c     *kernel.Context
	stage int
	row   string // "" for a listener that no row holds
	fn    func(context.Context, A) (V, error)
}

// New declares the gate named "<owner noun>/<event>", which only the fiber that provides
// owner checks. verdicts are its verdicts, the loosest first, and stages the stages of the
// hook, none for kernel.DefaultStage. It panics on a bad definition, as kernel.NewEvent does,
// and on fewer than two verdicts or a repeated one.
func New[A any, V comparable](name string, owner kernel.AnyKey, verdicts []V, stages ...string) *Gate[A, V] {
	for i, v := range verdicts {
		if slices.Contains(verdicts[:i], v) {
			panic(fmt.Sprintf("gate %s: the verdict %v is there twice", name, v))
		}
	}
	if len(verdicts) < 2 {
		panic(fmt.Sprintf("gate %s: fewer than two verdicts", name))
	}
	if len(stages) == 0 {
		stages = []string{kernel.DefaultStage}
	}
	e := kernel.NewEvent[func(*seat[A, V])](name, kernel.OwnedBy(owner), kernel.Stages(stages...))
	return &Gate[A, V]{hook: e, event: e, verdicts: slices.Clone(verdicts), stages: slices.Clone(stages)}
}

// ProcessOnly makes g a gate of the ack path, which admits rows of process scope only and so
// never waits for a tenant's tree (07-c4-plugin-sdk.md §3.4). It returns g, for the
// declaration of the gate.
func (g *Gate[A, V]) ProcessOnly() *Gate[A, V] {
	g.processOnly = true
	return g
}

// Owner returns the key whose provider checks the gate.
func (g *Gate[A, V]) Owner() kernel.AnyKey { return g.event.Owner() }

// Use returns the HookUse that a plugin lists in its Hooks to listen on stage.
func (g *Gate[A, V]) Use(stage string) kernel.HookUse { return g.event.Use(stage) }

// On registers fn as a listener of stage, as an effect of c's fiber. It refuses what the On
// of a kernel.Event refuses, and fails the fiber then. fn can only restrict: its error, its
// panic, an answer after the context of the check ended and a verdict that the gate does not
// declare all count as the strictest verdict. The check does not wait for an fn that ignores
// its context, but the unload of the owner does; fn must not change the payload. In a plugin
// process fn is asked by the check of the kernel process.
func (g *Gate[A, V]) On(c *kernel.Context, stage string, fn func(context.Context, A) (V, error)) {
	if c == nil || fn == nil {
		g.event.On(c, stage, nil) // which refuses both
	}
	if to := kernel.Intercepts[Elsewhere](c, ElsewhereKey); len(to) > 0 {
		if err := to[len(to)-1](c, g.Name(), stage, fn); err != nil {
			panic(fmt.Errorf("gate %s: %w", g.Name(), err))
		}
		return
	}
	s := &seat[A, V]{c: c, stage: slices.Index(g.stages, stage), fn: fn}
	s.row, _ = composition.RowOf(c)
	if tenant, _ := split(s.row); g.processOnly && tenant != "" {
		panic(fmt.Errorf("gate %s: row %s: %w", g.Name(), s.row, ErrProcessOnly))
	}
	g.event.On(c, stage, func(_ context.Context, take func(*seat[A, V])) (any, error) { take(s); return nil, nil })
}

// Tenants is what a gate reads of the tenants key.
type Tenants interface {
	// Enabled reports whether the row, by its composed id, is enabled for the tenant whose
	// handle ctx carries.
	Enabled(ctx context.Context, row string) bool
}

// Checker checks one Gate for the activation that bound it, and dies with it: a check then
// gives the strictest verdict. It is safe for concurrent use. Only Bind makes one.
type Checker[A any, V comparable] struct {
	g       *Gate[A, V]
	c       *kernel.Context
	event   kernel.EventDispatcher[func(*seat[A, V])]
	tenants Tenants
	rows    composition.Reader
	log     *slog.Logger
	faults  metrics.Instrument
}

// Bind returns the Checker of g for c's fiber. The owner calls it once in its Apply, with its
// own bindings of the tenants and composition keys. It refuses a fiber that does not provide
// the owning key, with kernel.ErrNotOwner, and fails the fiber then. The plugin of the owner
// lists kernel.Need(kernel.LoggerKey) and kernel.Want(metrics.Key) in its Inject.
func (g *Gate[A, V]) Bind(c *kernel.Context, t Tenants, rows composition.Reader) Checker[A, V] {
	k := Checker[A, V]{g: g, c: c, event: g.event.Bind(c), tenants: t, rows: rows}
	if t == nil || rows == nil {
		panic(fmt.Errorf("gate %s: bound with no tenants or no composition", g.Name()))
	}
	k.log = kernel.LoggerKey.Of(c).For(c)
	k.faults = metrics.For(c).Counter(MetricFaults, "The checks of a gate that were denied because a listener was absent, failed or late.", "gate")
	return k
}

// Decision is the result of a check: the strictest of the votes, and the loosest verdict of
// the gate where there is none.
type Decision[V comparable] struct {
	Verdict V
	Votes   []Vote[V] // by stage, then plugin id; the expected rows that are absent last
}

// Vote is the verdict of one listener, or the strictest one in its place, and Err then says
// why: a *Fault. Row is the id of its row, "" for a listener that no row holds and for a
// check that the gate refused.
type Vote[V comparable] struct {
	Row     string
	Verdict V
	Err     error
}

// Fault is why the gate gave the strictest verdict in the place of a listener. It names the
// gate, the row and the state of the row, "" where the committed generation does not expect
// it (ADR-066 decision 6).
type Fault struct {
	Gate, Row string
	State     kernel.State
	Cause     error
}

func (f *Fault) Error() string {
	at := "gate " + f.Gate
	if f.Row != "" {
		at += ": row " + f.Row
	}
	if f.State != "" {
		at += " is " + string(f.State)
	}
	return fmt.Sprintf("%s: %v", at, f.Cause)
}

func (f *Fault) Unwrap() error { return f.Cause }

// Check asks every listener that one of aud reaches and that is of the tenant whose handle
// ctx carries, or of process scope and enabled for it, each once, by stage and then plugin
// id, and returns the strictest verdict. aud is what the tenants key builds from the handle.
// The votes of the rows of the committed generation that declare the gate, for that tenant,
// are expected: one that is missing is the strictest. ctx must have a deadline, which bounds
// the check whatever a listener does. Each Fault is logged at error, and a check that has one
// is counted in MetricFaults.
func (k Checker[A, V]) Check(ctx context.Context, aud []kernel.Audience, a A) Decision[V] {
	order := k.g.verdicts
	d := Decision[V]{Verdict: order[0], Votes: k.poll(ctx, aud, a)}
	faulty := false
	for _, v := range d.Votes {
		if slices.Index(order, v.Verdict) > slices.Index(order, d.Verdict) {
			d.Verdict = v.Verdict
		}
		if f, ok := v.Err.(*Fault); ok {
			faulty = true
			k.log.ErrorContext(ctx, "a gate counts a listener as the strictest verdict",
				"gate", f.Gate, "row", f.Row, "state", string(f.State), "error", f.Cause.Error())
		}
	}
	if faulty {
		k.faults.Record(ctx, 1, k.g.Name())
	}
	return d
}

// fault is the strictest verdict in the place of the listener of row.
func (k Checker[A, V]) fault(row string, state kernel.State, cause error) Vote[V] {
	return Vote[V]{row, k.g.verdicts[len(k.g.verdicts)-1], &Fault{k.g.Name(), row, state, cause}}
}

// poll returns the votes of a check, those of the expected rows that are absent among them.
func (k Checker[A, V]) poll(ctx context.Context, aud []kernel.Audience, a A) []Vote[V] {
	refuse := func(cause error) []Vote[V] { return []Vote[V]{k.fault("", "", cause)} }
	h, _ := tenants.FromContext(ctx)
	if _, ok := ctx.Deadline(); !ok {
		return refuse(ErrNoDeadline)
	}
	if h.Tenant() == "" {
		return refuse(tenants.ErrNoTenant)
	}
	if len(aud) == 0 {
		return refuse(ErrNoAudience)
	}
	// The states are read before the listeners are: a row that leaves in between is missed
	// below, and one that arrives in between is asked and still denied once.
	want, plugins, ok := k.expected(ctx, h.Tenant())
	if !ok {
		return refuse(ErrNoGeneration)
	}
	var seats []*seat[A, V]
	for _, to := range aud {
		// The copy of the row of an artifact in a tree is reached twice (ADR-065 decision 7).
		if err := k.event.Emit(ctx, to, func(s *seat[A, V]) {
			if !slices.Contains(seats, s) {
				seats = append(seats, s)
			}
		}); err != nil {
			return refuse(err)
		}
	}
	seats = slices.DeleteFunc(seats, func(s *seat[A, V]) bool { return !k.concerns(ctx, h.Tenant(), s.row) })
	slices.SortStableFunc(seats, func(a, b *seat[A, V]) int { // stable: one plugin keeps the order of the kernel
		_, ra := split(a.row)
		_, rb := split(b.row)
		return cmp.Or(cmp.Compare(a.stage, b.stage), strings.Compare(plugins[ra], plugins[rb]))
	})
	states, on := map[string]kernel.State{}, map[string]map[int]bool{} // by row: its state, the stages it listens on
	for _, r := range want {
		states[r.ID], on[r.ID] = r.State, map[int]bool{}
	}
	for _, s := range seats {
		if on[s.row] != nil {
			on[s.row][s.stage] = true
		}
	}
	votes := k.ask(ctx, seats, states, a)
	for _, r := range want {
		stages := 0 // a row names the hook once for each stage that its plugin declares
		for _, h := range r.Hooks {
			if h == k.g.Name() {
				stages++
			}
		}
		if r.State != kernel.Active || len(on[r.ID]) < stages {
			cause := ErrAbsent
			if r.Denied {
				cause = fmt.Errorf("%w: admission detached the row", ErrAbsent)
			}
			votes = append(votes, k.fault(r.ID, r.State, cause))
		}
	}
	return votes
}

// expected returns the rows of the committed generation that declare the gate and concern
// tenant, and the plugin of every row by its composed id. A row of tenant scope stands for
// its copy in the tenant's tree, which only Mounted lists. A row that admission detached is
// expected until an operator disables it, and declares every gate where nothing says which:
// its listener would else leave with it, and the gate give a looser verdict for it. ok is
// false with no generation.
//
// ponytail: a reader walks every row and asks the kernel for each state, once per check. A
// Declaring that filters first is the cure if a gate on the ack path shows it.
func (k Checker[A, V]) expected(ctx context.Context, tenant string) (want []composition.Row, plugins map[string]string, ok bool) {
	gen, ok := k.rows.Committed(composition.ScopeProcess)
	plugins = map[string]string{}
	declares := func(r composition.Row) bool {
		return slices.Contains(r.Hooks, k.g.Name()) || r.Denied && r.Hooks == nil
	}
	take := func(r composition.Row) {
		if declares(r) && k.concerns(ctx, tenant, r.ID) {
			want = append(want, r)
		}
	}
	for _, r := range gen.Rows {
		plugins[r.ID] = r.Plugin
		take(r)
	}
	var mounted []composition.Row
	for _, r := range gen.Unmounted {
		plugins[r.ID] = r.Plugin
		if !r.Scoped && r.Denied {
			take(r)
		}
		if !r.Scoped || k.g.processOnly || !declares(r) {
			continue
		}
		if mounted == nil {
			mounted = k.rows.Mounted(composition.ScopeProcess)
		}
		r.ID = "@" + tenant + "/" + r.ID
		if i := slices.IndexFunc(mounted, func(m composition.Row) bool { return m.ID == r.ID && m.Plugin == r.Plugin }); i >= 0 {
			r.State = mounted[i].State
		}
		take(r)
	}
	return want, plugins, ok
}

// concerns reports whether the row id has a say in a check of tenant: it is of process scope
// or of that tenant's tree, and enabled for the tenant.
func (k Checker[A, V]) concerns(ctx context.Context, tenant, id string) bool {
	in, row := split(id)
	return (in == "" || in == tenant) && (row == "" || k.tenants.Enabled(ctx, row))
}

// split reads the id of the copy of a row in the tree of a tenant, "@<tenant>/<row id>"
// (ADR-065 decision 5). tenant is "" for the id of a row of process scope.
func split(id string) (tenant, row string) {
	if copied, ok := strings.CutPrefix(id, "@"); ok {
		tenant, row, _ = strings.Cut(copied, "/")
		return tenant, row
	}
	return "", id
}

// ask waits for the owner's tracked goroutine to finish or for ctx.Done. The clock decides
// whether to ask the next listener or accept a verdict, even if the timer has not run yet.
// What a listener answers later is dropped.
func (k Checker[A, V]) ask(ctx context.Context, seats []*seat[A, V], states map[string]kernel.State, a A) []Vote[V] {
	if len(seats) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// A context hears of its deadline once its timer has run, which on a busy host is later. The clock decides.
	over := func() bool { end, _ := ctx.Deadline(); return ctx.Err() != nil || !time.Now().Before(end) }
	var (
		mu    sync.Mutex
		votes []Vote[V]
		asked int
		ended bool
		done  = make(chan struct{})
	)
	refused := k.track(func(std context.Context) error {
		defer close(done)
		defer context.AfterFunc(std, func() { cancel(kernel.ErrInactive) })() // the owner unloads
		for _, s := range seats {
			mu.Lock()
			if ended = ended || over(); ended {
				mu.Unlock()
				return nil
			}
			asked++
			mu.Unlock()
			v, err := s.call(ctx, a)
			if err == nil && !slices.Contains(k.g.verdicts, v) {
				err = fmt.Errorf("%w: %v", ErrVerdict, v)
			}
			vote := Vote[V]{Row: s.row, Verdict: v}
			if err != nil {
				vote = k.fault(s.row, states[s.row], err)
			}
			mu.Lock()
			if ended = ended || err == nil && over(); !ended {
				votes = append(votes, vote)
			}
			mu.Unlock()
		}
		return nil
	})
	if refused != nil {
		cancel(refused)
	} else {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	mu.Lock()
	defer mu.Unlock()
	ended = true
	for i := len(votes); i < len(seats); i++ {
		cause := ErrNotAsked
		if i < asked {
			cause = ErrNoAnswer
		}
		votes = append(votes, k.fault(seats[i].row, states[seats[i].row], fmt.Errorf("%w: %w", cause, cmp.Or(context.Cause(ctx), context.DeadlineExceeded))))
	}
	return votes
}

// track starts run as tracked work of the owner, and returns why the kernel refuses it: the
// owner is leaving.
func (k Checker[A, V]) track(run func(context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", kernel.ErrInactive, p)
		}
	}()
	k.c.Go("gate "+k.g.Name(), run)
	return nil
}

// call runs the listener under a lease of its fiber, as a dispatch of the kernel does.
func (s *seat[A, V]) call(ctx context.Context, a A) (v V, err error) {
	leave, ok := s.c.Enter()
	if !ok {
		return v, kernel.ErrInactive
	}
	defer leave()
	defer func() {
		if p := recover(); p != nil {
			err = &kernel.PanicError{Value: p}
		}
	}()
	return s.fn(ctx, a)
}
