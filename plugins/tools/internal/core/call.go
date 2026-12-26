// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// attempt is one call on its way.
type attempt struct {
	tools.Call
	tenant  string
	subject string // of the run
	made    bool   // the tool was called
	by      string // the rows whose listeners denied it
	back    func() // gives back the places of the call
}

// The statuses of a record of a call whose answer nobody got.
const (
	cancelled = "cancelled" // the caller left
	withheld  = "withheld"  // the cap or the scrub could not be asked
	unasked   = "unasked"   // the table, the authorisation or the gate could not be asked
)

func (r registry) Invoke(ctx context.Context, run tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	d := r.d
	tenant, leave, err := d.enter(ctx, run)
	if err != nil {
		return nil, err
	}
	defer leave()
	a := &attempt{tenant: tenant, subject: run.Subject, Call: tools.Call{Run: run.ID, Pillar: run.Pillar, Kind: run.Kind, Actor: run.Actor, Tool: req.Name}, back: func() {}}
	defer func() { a.back() }() // behind the scrub, which takes seconds for an answer of a megabyte
	res, err := d.answer(ctx, a, run, req)
	status := cancelled
	if err == nil {
		status = string(res.Status)
		if err = d.finish(ctx, a, res); err != nil {
			status = withheld
		}
	} else if !a.made && ctx.Err() == nil {
		status = unasked
	}
	if failed := d.record(ctx, a, req, status); err == nil {
		err = failed
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

func refused(format string, args ...any) *tools.InvokeResult {
	return &tools.InvokeResult{Status: tools.Refused, Body: fmt.Sprintf(format, args...)}
}

// named reports whether s has the form of the name of a tool, which a record takes as it is.
func named(s string) bool {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	return s != "" && len(s) <= 64 && strings.Trim(s, letters) == ""
}

const tooMany = "Too many calls are under way at the moment. Ask for less at once."

// answer refuses the call, or makes it. The error is for a call that has no answer.
func (d *dispatcher) answer(ctx context.Context, a *attempt, run tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	e, err := d.table.Lookup(ctx, req.Name)
	offered := tools.Refused
	switch {
	case err == nil:
		if offered, err = d.offers(ctx, a.tenant, run, e); err != nil {
			return nil, err
		}
	case errors.Is(err, tenants.ErrNotMounted):
		offered = tools.Unavailable
	case !errors.Is(err, tenants.ErrUnknown) && !errors.Is(err, tenants.ErrDisabled):
		return nil, err
	}
	switch offered {
	case tools.Refused:
		return refused("This run is not offered a tool %.64q.", req.Name), nil
	case tools.Unavailable:
		return &tools.InvokeResult{Status: tools.Unavailable, Body: "The tool is not there at the moment."}, nil
	}
	s := e.Value.spec
	a.Effects, a.Signal = s.Effects, s.Signal
	if err := s.CheckArgs(req.Args); err != nil {
		return refused("The call is refused: %v.", err), nil
	}
	a.Operation = s.Operation(req.Args)
	if a.by, err = d.denied(ctx, a.Call); err != nil {
		return nil, err
	}
	if a.by != "" {
		return refused("A rule of this site does not allow the call."), nil
	}
	switch back, err := d.lease(ctx, run.ID); {
	case errors.Is(err, limiter.ErrLimit):
		return refused(tooMany), nil
	case err != nil:
		return nil, err
	default:
		a.back = back
	}
	return d.call(ctx, a, e, req)
}

// denied puts the call to the gate, and returns the rows that denied it, "" where it is allowed.
func (d *dispatcher) denied(ctx context.Context, call tools.Call) (string, error) {
	audience, err := d.tenants.Audience(ctx)
	if err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(ctx, hookTime)
	defer cancel()
	answer := d.gate.Check(within, audience, call)
	var by []string
	for _, v := range answer.Votes {
		if errors.Is(v.Err, gate.ErrNoGeneration) {
			return "", v.Err // the process still boots, and nobody was asked
		}
		if v.Verdict == tools.Deny {
			by = append(by, cmp.Or(v.Row, "a listener of no row"))
		}
	}
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case d.act.Std().Err() != nil:
		return "", kernel.ErrInactive
	}
	return strings.Join(by, ","), nil
}

// lease takes the places of a call, one of its run and one of its tenant, and returns what gives them
// back. It waits for them as long as the config says, and then returns limiter.ErrLimit.
func (d *dispatcher) lease(ctx context.Context, run string) (back func(), err error) {
	var held []limiter.Lease
	back = func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
		defer cancel()
		for _, l := range held {
			if err := l.Release(ctx, 0); err != nil {
				d.log.WarnContext(ctx, "the place of a call is given back later", "error", err)
			}
		}
	}
	end, pause := d.clk.Now().Add(d.Leases.Wait), 50*time.Millisecond
	for _, r := range []limiter.Request{{Name: "tools/run/" + run, Amount: 1, Limit: d.Leases.PerRun}, {Name: "tools/tenant", Amount: 1, Limit: d.Leases.PerTenant}} {
		for {
			l, err := d.leases.Acquire(d.act, ctx, r)
			if err == nil {
				held = append(held, l)
				break
			}
			if left := end.Sub(d.clk.Now()); errors.Is(err, limiter.ErrLimit) && left > 0 {
				if err = d.sleep(ctx, min(left, pause)); err == nil {
					pause = min(2*pause, 500*time.Millisecond)
					continue
				}
			}
			back()
			return nil, err
		}
	}
	return back, nil
}

func (d *dispatcher) sleep(ctx context.Context, pause time.Duration) error {
	t, err := d.clk.After(d.act, pause)
	if err != nil {
		return kernel.ErrInactive
	}
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	}
}

// call makes the one call under the guard of the row.
func (d *dispatcher) call(ctx context.Context, a *attempt, e tenants.Entry[tool], req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	held, stop := guard.While(ctx, e.Std, d.act.Std())
	defer stop()
	var res *tools.InvokeResult
	err := d.calls.Do(held, a.tenant, rowOf(e), e.Enter, func(ctx context.Context) error {
		a.made = true
		res = tools.Answer(e.Value.Invoke(ctx, &tools.InvokeRequest{ID: req.ID, Name: req.Name, Args: slices.Clone(req.Args), Subject: a.subject}))
		if res.Status.Failure() { // a refused call says nothing against the tool
			return fmt.Errorf("the tool ended as %s", res.Status) // for the log, which holds no text of a call
		}
		return nil
	}, "name", e.Name)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case res != nil:
		return res, nil
	case a.made: // it panicked
		return tools.Answer(nil, err), nil
	case errors.Is(err, guard.ErrBusy):
		return refused(tooMany), nil
	case errors.Is(err, guard.ErrOpen):
		return &tools.InvokeResult{Status: tools.Unavailable, Body: "The tool failed several times in a row and is left alone for a moment."}, nil
	}
	return &tools.InvokeResult{Status: tools.Unavailable, Body: "The tool is not there at the moment."}, nil
}

// finish asks for the cap, scrubs all that leaves with res and cuts it. With an error nothing of res
// may leave.
//
// The scrub is before the cut. A cut could leave a part of an identifier that the scrub knows only
// whole, and the whole text, which the run keeps, is scrubbed too.
//
// ponytail: pii-pseudonym takes some four seconds for a megabyte, so an answer of MaxBody holds its
// places for half a minute. Give the model its part first and scrub the rest behind it when a tool
// with such answers shows it.
func (d *dispatcher) finish(ctx context.Context, a *attempt, res *tools.InvokeResult) error {
	most, err := d.cap(ctx, a, res)
	if err != nil {
		return err
	}
	parts := []*string{&res.Body}
	for i := range res.Notes {
		parts = append(parts, &res.Notes[i])
	}
	if ref := res.Reference; ref != nil {
		ref.Tool, ref.Operation = a.Tool, a.Operation
		parts = append(parts, &ref.Query, &ref.Link)
	}
	replaced := false
	for _, p := range parts {
		if *p == "" {
			continue
		}
		clean, err := d.pii.Scrub(ctx, *p)
		if err != nil {
			return err
		}
		replaced = replaced || clean != *p
		*p = clean
	}
	res.Finish(most, replaced)
	return nil
}

// cap is the most bytes that the model sees of res: that of the row, or a lower one of a listener.
func (d *dispatcher) cap(ctx context.Context, a *attempt, res *tools.InvokeResult) (int, error) {
	most := d.MaxOutput
	audience, err := d.tenants.Audience(ctx)
	if err != nil {
		return 0, err
	}
	within, cancel := context.WithTimeout(gate.For(ctx, d.tenants), hookTime)
	defer cancel()
	for _, to := range audience {
		given := most
		said, err := d.caps.RunWith(within, to, tools.Answered{Call: a.Call, Status: res.Status, Bytes: len(res.Body)},
			func(context.Context, tools.Answered) (int, error) { return given, nil })
		if err != nil {
			return 0, err
		}
		most = max(tools.MinOutput, min(given, said))
	}
	return most, nil
}

// record writes the call to the audit chain of the tenant, with no text of it. The end of the
// caller's context does not stop it: a call that was made, or that its caller ended, is on record,
// or its caller gets no answer.
func (d *dispatcher) record(ctx context.Context, a *attempt, req *tools.InvokeRequest, status string) error {
	name, object := a.Tool, a.Tool
	if a.Effects == "" { // no tool that is offered: the name is what a model wrote
		name = "unknown"
		if !named(object) {
			object = mark(object)
		}
	}
	d.count.Record(ctx, 1, name, status)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	r := audit.Record{Actor: a.Actor, Action: tools.Audited, Object: object, Detail: map[string]string{"run": a.Run, "pillar": a.Pillar,
		"kind": a.Kind, "status": status, "arguments": mark(string(req.Args))}}
	if a.Actor == tools.PlatformActor {
		r.Actor = ""
	}
	if a.Operation != "" {
		r.Detail["operation"] = a.Operation
	}
	if a.by != "" {
		r.Detail["deniedBy"] = a.by
	}
	if err := d.audit.Append(ctx, r); err != nil {
		return fmt.Errorf("tools: the call is not on record: %w", err)
	}
	return nil
}

// mark is one value for each text, and says nothing of it.
func mark(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}
