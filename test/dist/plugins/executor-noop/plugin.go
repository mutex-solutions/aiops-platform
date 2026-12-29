// SPDX-License-Identifier: Apache-2.0

// Package executornoop is the no-op executor of the test distribution (ADR-066 decision 10): it keeps
// every obligation of an executor and writes to nothing but its own memory. Far is that memory, the
// far end of its calls, which counts what reaches it and can be made to fail as a real one does. It
// has two actions: mark, which can be undone, and poke, which cannot. So a composition of S5 has a
// write to approve, apply and read back before any row of a release makes one.
package executornoop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the executor is registered as.
const (
	ID   = "aiops-test/executor-noop"
	Name = "noop"
)

// The actions.
const (
	Mark = "mark" // writes the parameter mark on a workload
	Poke = "poke" // counts one up on a workload, as a restart does
)

// Config is the row config.
type Config struct {
	// Deadline is that of both actions, and Window how long the checks after a write may take.
	Deadline time.Duration `json:"deadline" default:"1m"`
	Window   time.Duration `json:"window" default:"5m"`
	// Writes is a file in which the far end puts a line for each write that reaches it, whoever made it
	// and whatever is on record of it, so that a test sees a write that went around the dispatcher.
	Writes string `json:"writes"`
}

// Plugin is the executor with a far end that no test reaches.
var _, Plugin = New()

// New returns the plugin with a far end of its own, which outlives its activations.
func New() (*Far, kernel.Plugin) {
	far := &Far{made: map[string]*object{}, spent: map[string]*changes.Receipt{}, hung: map[string]chan struct{}{}}
	return far, plugin.Define(plugin.Spec[Config]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(executors.Key)},
		Registers: []kernel.AnyKey{executors.Key},
		Validate:  func(cfg *Config) error { return cfg.spec().Check() },
		Apply: func(c *kernel.Context, cfg *Config) error {
			return executors.Key.Of(c).Register(c, Name, far.Executor(c, cfg))
		},
	})
}

// Executor returns an executor of far for the fiber of c, for a test plugin that is one but for a
// step of its own.
func (f *Far) Executor(c *kernel.Context, cfg *Config) executors.Executor {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = cfg.Writes
	return executor{c, f, cfg.spec()}
}

func (cfg *Config) spec() *executors.Spec {
	a := executors.ActionSpec{Name: Mark, Title: "Mark a workload", Tier: 1, Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: "put the mark back that was there before",
		Params:   json.RawMessage(`{"type":"object","properties":{"mark":{"type":"string","minLength":1,"maxLength":64}},"required":["mark"],"additionalProperties":false}`),
		Deadline: cfg.Deadline, Window: cfg.Window}
	b := a
	b.Name, b.Title, b.Rollback, b.Params = Poke, "Poke a workload", changes.Noop, json.RawMessage(`{"type":"object","additionalProperties":false}`)
	return &executors.Spec{Actions: []executors.ActionSpec{a, b}}
}

// object is a workload at the far end, which has every one that somebody names.
type object struct {
	Mark  string `json:"mark"`
	Pokes int    `json:"pokes"`
}

// Far is the far end.
type Far struct {
	// Admits, where it is set, says whether the far end takes the lease for a write.
	Admits func(tenant, change string, rollback bool, l credentials.Lease) bool

	mu          sync.Mutex
	made        map[string]*object          // by tenant and target
	spent       map[string]*changes.Receipt // by token: what the write of it gave
	all, writes int
	log         string // Config.Writes
	broken      bool
	blind       bool
	stalled     chan struct{}
	hung        map[string]chan struct{} // by tenant
	hanging     atomic.Int32
}

// Traffic returns how many requests reached the far end, and how many of them write.
func (f *Far) Traffic() (all, writes int) { f.mu.Lock(); defer f.mu.Unlock(); return f.all, f.writes }

// Break has the next write do a part of its work and fail.
func (f *Far) Break() { f.mu.Lock(); defer f.mu.Unlock(); f.broken = true }

// Blind has every read fail while on.
func (f *Far) Blind(on bool) { f.mu.Lock(); defer f.mu.Unlock(); f.blind = on }

// Lose has the far end forget what was written on the target of the tenant, as a controller does
// that puts its own state back.
func (f *Far) Lose(tenant string, target entity.Ref) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.made, tenant+" "+target.String())
}

// Stall has each request hang until release is called or its context ends.
func (f *Far) Stall() (release func()) {
	stop := make(chan struct{})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalled = stop
	return sync.OnceFunc(func() { f.mu.Lock(); defer f.mu.Unlock(); f.stalled = nil; close(stop) })
}

// Hang has each write for the tenant hang until release is called, whatever its context says.
func (f *Far) Hang(tenant string) (release func()) {
	stop := make(chan struct{})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hung[tenant] = stop
	return sync.OnceFunc(func() { f.mu.Lock(); defer f.mu.Unlock(); delete(f.hung, tenant); close(stop) })
}

// Hanging returns how many writes hang so now.
func (f *Far) Hanging() int { return int(f.hanging.Load()) }

var errFar = errors.New("executor-noop: the far end does not answer")

// request is one request to the far end about a target of the tenant of ctx.
func (f *Far) request(ctx context.Context, target entity.Ref, write bool, do func(*object) error) error {
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	stalled, hung := f.stalled, f.hung[h.Tenant()]
	f.mu.Unlock()
	if write && hung != nil {
		f.hanging.Add(1)
		<-hung
		f.hanging.Add(-1)
	}
	if stalled != nil {
		select {
		case <-stalled:
		case <-ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.all++
	if f.blind && !write {
		return errFar
	}
	at := h.Tenant() + " " + target.String()
	if f.made[at] == nil {
		f.made[at] = &object{}
	}
	if write {
		f.writes++
		if err := f.logs(at); err != nil {
			return err
		}
	}
	if err := do(f.made[at]); err != nil {
		return err
	}
	if write && f.broken {
		f.broken = false
		return errFar // and what do wrote is there
	}
	return nil
}

// logs writes the line of a write into the file that the config names. The lock is held.
func (f *Far) logs(line string) error {
	if f.log == "" {
		return nil
	}
	w, err := os.OpenFile(f.log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, line)
	return errors.Join(err, w.Close())
}

type executor struct {
	act  *kernel.Context
	far  *Far
	spec *executors.Spec
}

func (x executor) enter(ctx context.Context) (func(), error) {
	leave, ok := x.act.Enter()
	if !ok {
		return func() {}, fmt.Errorf("executor-noop after release: %w", kernel.ErrInactive)
	}
	return leave, ctx.Err()
}

func (x executor) Describe(ctx context.Context) (*executors.Spec, error) {
	leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	return x.spec, nil
}

// params are those of the action, "" for the mark of a poke.
func params(action string, raw json.RawMessage) (mark string, err error) {
	var p map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return "", fmt.Errorf("%w: they are no JSON object", executors.ErrParams)
	}
	mark, _ = p["mark"].(string)
	if want := map[string]int{Mark: 1, Poke: 0}[action]; len(p) != want || want == 1 && (mark == "" || len(mark) > 64) {
		return "", fmt.Errorf("%w: %s", executors.ErrParams, action)
	}
	return mark, nil
}

func (x executor) Plan(ctx context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	a, err := x.spec.Action(req.Action)
	if err == nil {
		err = a.Takes(req.Target)
	}
	if err == nil {
		_, err = params(req.Action, req.Params)
	}
	if err != nil {
		return nil, err
	}
	out := &executors.Plan{Resolved: json.RawMessage(`{"uid":"u-1"}`)}
	if err := x.far.request(ctx, req.Target, false, func(o *object) (err error) { out.PreState, err = json.Marshal(o); return err }); err != nil {
		return nil, err
	}
	return out, nil
}

func (x executor) Apply(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	mark, err := params(req.Plan.Action, req.Plan.Params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", executors.ErrRefused, err)
	}
	return x.writes(ctx, req, func(o *object) {
		if req.Plan.Action == Poke {
			o.Pokes++
		} else {
			o.Mark = mark
		}
	})
}

func (x executor) Rollback(ctx context.Context, req *executors.RollbackRequest) (*changes.Receipt, error) {
	if req.Plan.Action == Poke { // a noop: it sends nothing
		leave, err := x.enter(ctx)
		defer leave()
		if err != nil {
			return nil, err
		}
		return &changes.Receipt{Ref: changes.Noop}, nil
	}
	before, err := state(req.Plan.PreState)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", executors.ErrRefused, err)
	}
	return x.writes(ctx, (*executors.ApplyRequest)(req), func(o *object) { o.Mark = before.Mark })
}

// state reads the pre-state of a plan, which is none for a target that was not looked at.
func state(raw json.RawMessage) (o object, err error) {
	if len(raw) > 0 && json.Unmarshal(raw, &o) != nil {
		err = errors.New("the pre-state is no state")
	}
	return o, err
}

// writes makes one write for the token of req with the lease of the call. A token that was spent on a
// write has its receipt already.
func (x executor) writes(ctx context.Context, req *executors.ApplyRequest, do func(*object)) (receipt *changes.Receipt, err error) {
	leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	token := h.Tenant() + " " + string(req.Token)
	x.far.mu.Lock()
	receipt = x.far.spent[token]
	x.far.mu.Unlock()
	if receipt != nil {
		return receipt, nil
	}
	l, err := req.Lease(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", executors.ErrRefused, err)
	}
	if !l.Valid(time.Now()) || x.far.Admits != nil && !x.far.Admits(h.Tenant(), req.ChangeID, req.Plan.RollbackOf != "", l) {
		return nil, fmt.Errorf("%w: the far end does not take the lease", executors.ErrRefused)
	}
	err = x.far.request(ctx, req.Plan.Target, true, func(o *object) error {
		do(o)
		if !x.far.broken {
			receipt = &changes.Receipt{Ref: fmt.Sprintf("write-%d", x.far.writes), Detail: req.Plan.Action}
			x.far.spent[token] = receipt
		}
		return nil
	})
	return receipt, err
}

func (x executor) Verify(ctx context.Context, req *executors.ReadbackRequest) (*executors.Readback, error) {
	leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	before, err := state(req.Plan.PreState)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", executors.ErrSpec, err)
	}
	var now object
	if err := x.far.request(ctx, req.Plan.Target, false, func(o *object) error { now = *o; return nil }); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return &executors.Readback{State: executors.Unreadable, Detail: "the far end does not answer"}, nil
	}
	mark, _ := params(req.Plan.Action, req.Plan.Params)
	there := now.Mark == mark
	switch {
	case req.Plan.Action == Poke:
		there = now.Pokes > before.Pokes
	case req.Plan.RollbackOf != "":
		there = now.Mark == before.Mark
	}
	read := executors.Readback{State: executors.NotApplied, Detail: fmt.Sprintf("%d pokes", now.Pokes)}
	if there {
		read.State = executors.Applied
	}
	return &read, nil
}
