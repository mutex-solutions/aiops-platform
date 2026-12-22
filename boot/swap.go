// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The check of a durable swap (ADR-064 decisions 30 and 31). A definition that the signed
// manifest serves as durable keeps rows, so its provider leaves a tree only when its
// Drained() is true: at admit, once more before the batch, and at last in the disposer of
// its registration, when the kernel has quiesced it and no write can follow.

// provision is one durable-class key that an active row provides.
type provision struct{ row, plugin, key string }

// durableKeys maps the name of each key of a durable-class definition that s serves to
// the name of the definition.
func durableKeys(s Serves) map[string]string {
	out := map[string]string{}
	for name, majors := range s.Definitions {
		for _, sd := range majors {
			for key := range sd.Classes {
				if sd.Durable {
					out[key] = name
				}
			}
		}
	}
	return out
}

// durables lists what the active rows of c provide of the durable-class keys, in the
// order of the rows.
func (p *profileContext) durables(c Composition) []provision {
	var out []provision
	active := ActiveRows(c, p.roles)
	for _, r := range c.Rows {
		for _, key := range sorted(p.mods[r.Plugin].Provides) {
			if p.drained.durable[key] != "" && active[r.ID] {
				out = append(out, provision{r.ID, r.Plugin, key})
			}
		}
	}
	return out
}

// swapped lists the provisions of from that to does not keep: its row is gone, disabled
// or runs another plugin. One with no successor is among them: a provider enabled later
// would start on an empty store.
func (p *profileContext) swapped(from, to Composition) []provision {
	kept := p.durables(to)
	return slices.DeleteFunc(p.durables(from), func(v provision) bool { return slices.Contains(kept, v) })
}

// undrained asks the provider of each of vs, and says which did not answer true.
func (d *drainedSet) undrained(ctx context.Context, vs []provision) error {
	var errs []error
	for _, v := range vs {
		if a := d.answer(ctx, v); !a.Drained {
			errs = append(errs, d.refusal(v, a))
		}
	}
	return errors.Join(errs...)
}

// answer asks the registrations of the plugin of v for its key. The rows of one plugin
// share its store, so each of them must say true.
func (d *drainedSet) answer(ctx context.Context, v provision) launch.DrainedAnswer {
	d.mu.Lock()
	fns := d.registered(v)
	d.mu.Unlock()
	a := launch.DrainedAnswer{Key: v.key, Row: v.row, Plugin: v.plugin, Registered: len(fns) > 0, Drained: len(fns) > 0}
	for _, fn := range fns {
		if ok, err := ask(ctx, fn); err != nil {
			a.Drained, a.Err = false, err.Error()
		} else if !ok {
			a.Drained = false
		}
	}
	return a
}

// registered lists the Drained() that the rows of the plugin of v hold for its key. d.mu
// is held.
func (d *drainedSet) registered(v provision) []launch.DrainedFunc {
	var fns []launch.DrainedFunc
	for id, fn := range d.reg {
		if id.drainedKey == d.id(v) {
			fns = append(fns, fn)
		}
	}
	return fns
}

// drainedBound is how long one Drained() has to answer. One that asks a store which does
// not answer would hold the operation, and the queue of reload has one worker.
const drainedBound = 5 * time.Second

// ask calls a Drained(), whose panic is an error: a provider must not end reload.
func ask(ctx context.Context, fn launch.DrainedFunc) (ok bool, err error) {
	defer func() {
		if v := recover(); v != nil {
			ok, err = false, fmt.Errorf("Drained() panicked: %v", v)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, drainedBound)
	defer cancel()
	return fn(ctx)
}

func (d *drainedSet) id(v provision) drainedKey {
	return drainedKey{entry: d.cat.entryByID[v.plugin], key: v.key}
}

// refusal is the error of an answer that is not true.
func (d *drainedSet) refusal(v provision, a launch.DrainedAnswer) error {
	why := "is false for"
	switch {
	case !a.Registered:
		why = "counts as false, as its provider registered no Drained(), for"
	case a.Err != "":
		why = "failed with " + a.Err + " for"
	}
	return d.notDrained(v, why)
}

func (d *drainedSet) notDrained(v provision, why string) error {
	def := d.durable[v.key]
	return fmt.Errorf("%w: Drained() of %q %s row %q (%s): stop what writes to it and let it drain; --accept-loss %s is unavailable until an audit provider exists (S5)",
		launch.ErrNotDrained, def, why, v.row, v.plugin, def)
}

// swap is one swap that BeginSwap started and its end has not closed.
type swap struct {
	left chan struct{} // pinged as an armed registration leaves
	errs []error       // the answers of the disposers that are not true
}

// arm makes the disposers of the registrations of gone ask once more, and returns the end
// of the swap to a composition that provides kept.
func (d *drainedSet) arm(ctx context.Context, gone, kept []provision) func(applied bool) error {
	s := &swap{left: make(chan struct{}, 1)}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, v := range gone {
		d.armed[d.id(v)] = armed{s, v}
	}
	return func(applied bool) error {
		var errs []error
		for _, v := range gone {
			if applied && !d.awaitLeft(ctx, s, v, kept) {
				errs = append(errs, d.notDrained(v, "gave no answer after the batch for"))
			}
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, v := range gone {
			delete(d.armed, d.id(v))
		}
		if !applied {
			return nil
		}
		return errors.Join(append(s.errs, errs...)...)
	}
}

// awaitLeft waits until the plugin of v has no more registrations for its key than rows in
// kept: the others left, each with its answer. The deadlines of the kernel bound it, since
// a provider that does not end is a leak, which ends the process and with it ctx.
func (d *drainedSet) awaitLeft(ctx context.Context, s *swap, v provision, kept []provision) bool {
	stay := 0
	for _, k := range kept {
		if k.plugin == v.plugin && k.key == v.key {
			stay++
		}
	}
	for {
		d.mu.Lock()
		n := len(d.registered(v))
		d.mu.Unlock()
		if n <= stay {
			return true
		}
		select {
		case <-s.left:
		case <-ctx.Done():
			return false
		}
	}
}

// leave ends a registration. Where a swap takes the provider away, it asks fn first, with
// the context of the disposer: the kernel runs it after the provider quiesced and before
// what the provider opened earlier is closed.
func (d *drainedSet) leave(ctx context.Context, id drainedID, fn launch.DrainedFunc) {
	d.mu.Lock()
	a, asks := d.armed[id.drainedKey]
	d.mu.Unlock()
	var err error
	if asks {
		if ok, failed := ask(ctx, fn); failed != nil {
			err = d.notDrained(a.v, "failed with "+failed.Error()+" after the quiesce of")
		} else if !ok {
			err = d.notDrained(a.v, "is false after the quiesce of")
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.reg, id)
	if asks {
		if err != nil {
			a.s.errs = append(a.s.errs, err)
		}
		ping(a.s.left)
	}
}

// Drained is the answer of each durable-class key and row of the committed composition.
func (p *profileContext) Drained(ctx context.Context) []launch.DrainedAnswer {
	if p.released() != nil {
		return nil
	}
	p.mu.Lock()
	c := p.committed
	p.mu.Unlock()
	var out []launch.DrainedAnswer
	for _, v := range p.durables(c) {
		out = append(out, p.drained.answer(ctx, v))
	}
	return out
}

// BeginSwap checks the providers that to takes away from from and arms their
// registrations (launch.ProfileContext).
func (p *profileContext) BeginSwap(ctx context.Context, from, to launch.Composition) (func(applied bool) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := p.lookup(from, false)
	if err != nil {
		return nil, err
	}
	t, err := p.lookup(to, false)
	if err != nil {
		return nil, err
	}
	// Armed before it is asked: a provider that leaves by itself after its answer, and may
	// not come back before the batch, has then given its last one.
	gone := p.swapped(f, t)
	end := p.drained.arm(ctx, gone, p.durables(t))
	if err := p.drained.undrained(ctx, gone); err != nil {
		_ = end(false)
		return nil, err
	}
	return end, nil
}
