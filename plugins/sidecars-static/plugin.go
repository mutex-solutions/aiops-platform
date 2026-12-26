// SPDX-License-Identifier: Apache-2.0

// Package sidecarsstatic is the row sidecars-static, the provider of the sidecars key
// on a self-host (ADR-063 decision 39; ADR-047 decisions 29, 53, 54 and 61 to 67;
// ADR-041 decisions 18 and 49). It names the endpoint of each shared plugin instance
// from the endpoint table $AIOPS_HOME/remote/sidecars.json, which aiopsctl and the plugin manager
// write, or where that is absent from $AIOPS_HOME/sidecars.json, where it was before S6a; it never
// dials or probes an instance.
//
// It reads the home from cmdline and fails its load with none. It keeps no copy of the
// table: it opens and reads the file at each availability check of sidecars and again
// at each Endpoint, so a file that a rename replaced is read as the new one, and an
// absent file is an empty table. It accepts the closed form alone; at an answer whose
// read finds another form, or no file it can read, no instance is ready, the row stays
// ACTIVE and logs the path and the fault once for each fault.
//
// An instance is ready when the table holds its line and no report holds against the
// attempt value of that line, or the wait of the report has passed. After a report the
// row asks for the check again through sidecarsRecheck and offers the endpoint again
// after 5 s, the wait doubling to 60 s for each report that follows an offer by less
// than 60 s; a report of the attempt that a report holds, before the offer of that hold,
// as the second consumer of an instance makes it, keeps that hold, its time and its
// wait. A line with another attempt value is ready at once. A name that a check
// refused for want of a line, or for a fault of the file, is held in the same way and
// checked again 5 s later, the wait doubling to 60 s while the line stays missing or the
// fault lasts, so a repaired file is answered within a minute; a report that held the
// name holds on across it, with its time and its wait. A lookup that finds no line, or
// a line that is not ready, returns ErrNotReady and asks for the check, and no lookup
// drops a hold of a check. A lookup that drops a report, as a check does, asks for the
// check and offers again 5 s later, as a report does, so a consumer that the report
// left PENDING is admitted within one wait even where that request fails. The waits run
// on the clock it injects, from one tracked goroutine, which also says through
// sidecarsRecheck which instances a report holds until they are offered again, each
// with the time of its report, so that the launcher names them in the status of their
// rows (launch 0.4; ADR-041 decision 18, "The report").
package sidecarsstatic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/sidecars-static"

// Config is the config of the row, which has none (ADR-047 decision 65).
type Config struct{}

// The waits of ADR-041 decision 18, values of this row by its note of 2026-12-05.
const (
	firstOffer = 5 * time.Second  // the wait after a report, or after a refusal for want of a line
	lastOffer  = 60 * time.Second // the longest wait
	offerReset = 60 * time.Second // a report this long after an offer waits firstOffer again
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(clock.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.SidecarsRecheckKey),
		kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{def.Key},
	Apply:    apply,
})

func apply(c *kernel.Context, _ *Config) error {
	home, ok := launch.CmdlineKey.Of(c).Flag("home")
	if !ok || home == "" {
		return fmt.Errorf("%s: no home (--home or $AIOPS_HOME), so no endpoint table <home>/%s (ADR-047 decision 65)", ID, def.TableFile)
	}
	r := &row{act: c, clk: clock.Key.Of(c), ask: launch.SidecarsRecheckKey.Of(c), log: kernel.LoggerKey.Of(c).For(c),
		paths: [2]string{filepath.Join(home, def.TableFile), filepath.Join(home, def.TableBefore)}, holds: map[string]*hold{}, wake: make(chan struct{}, 1)}
	if err := def.Key.ProvideFor(c, func(caller *kernel.Context) def.Sidecars {
		return view{r: r, names: names(caller)}
	}, kernel.Available(func(caller *kernel.Context) bool { return r.admits(names(caller)) })); err != nil {
		return err
	}
	c.Go("sidecars-static offers", r.offers)
	return nil
}

// names returns the instances that the consumer caller names in its need: of the key, or of its
// bound form for a copy in the tree of a tenant, which waits for the key beside it
// (ADR-065, the addition on T10).
func names(caller *kernel.Context) []string {
	var out []string
	for _, k := range []kernel.AnyKey{def.Key, def.Bound} {
		for _, in := range kernel.Intercepts[def.Instances](caller, k) {
			out = append(out, in...)
		}
	}
	return out
}

// row is one activation of the row.
type row struct {
	act   *kernel.Context
	clk   clock.Clock
	ask   launch.SidecarsRecheck
	log   *slog.Logger
	paths [2]string     // of the table, and of the one that is read where the first is absent
	wake  chan struct{} // one slot: the holds changed

	mu    sync.Mutex
	holds map[string]*hold
	again time.Time // the offer that a lookup which dropped a report timed; zero with none
	fault string    // the fault of the file logged last; "" after a read with none
}

// hold is a name that the row holds as not ready: one with a report against attempt at
// the time at, or one that a check refused for want of a line or for a fault of the
// file; fault says that a fault made it and no line of the log has named the name since.
// It offers the name again at until; offered is when it last did, zero before. A hold of
// a check keeps in report the report that held the name, which only the two things of
// ADR-041 decision 18 clear, until a check finds the line again.
type hold struct {
	attempt string
	at      time.Time
	missing bool
	fault   bool
	wait    time.Duration
	until   time.Time
	offered time.Time
	report  *hold
}

// line is a line of the table.
type line struct{ address, attempt string }

// admits is the availability check of a consumer that names names: each is ready at a
// read of the table made for this answer.
func (r *row) admits(names []string) bool {
	if len(names) == 0 {
		return true
	}
	t, ok := r.read()
	now := r.clk.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	all := ok
	for _, n := range names {
		all = r.ready(t, n, now, true) && all
	}
	return all
}

// ready reports whether name is ready in the table t at now, and keeps the holds of
// name: a check drops the hold of a check whose line came back, and puts back the report
// that it kept; it drops a report whose line holds another attempt value, or whose offer
// was made offerReset ago with no report since; and, at a check, it holds a name with no
// line, or one that a fault (t nil) refuses, keeping the report that held it, and
// doubles its wait once it was offered, so the check after the line is written, or the
// file repaired, comes within one wait. A lookup leaves a hold of a check, and the
// report that it keeps, to the check that their offers ask for. r.mu is held.
func (r *row) ready(t map[string]line, name string, now time.Time, check bool) bool {
	h := r.holds[name]
	l, ok := t[name]
	// A name with no line is logged once, at the first check that reads a table; a fault
	// is logged once, by read.
	if !ok && check && t != nil && (h == nil || !h.missing || h.fault) {
		r.log.Info("sidecars-static: the table holds no line of the instance, which is checked again on the waits", "instance", name)
		if h != nil {
			h.fault = false
		}
	}
	if ok && h != nil && h.missing {
		if check {
			delete(r.holds, name)
			if h.report != nil {
				r.hold(name, h.report)
			}
		}
		h = h.report
	}
	switch {
	case !ok && check && (h == nil || !h.missing):
		r.hold(name, &hold{missing: true, fault: t == nil, wait: firstOffer, until: now.Add(firstOffer), report: h})
		return false
	case !ok && check && !h.offered.IsZero():
		r.hold(name, &hold{missing: true, fault: h.fault, wait: min(2*h.wait, lastOffer), until: now.Add(min(2*h.wait, lastOffer)), report: h.report})
		return false
	case !ok:
		return false
	case h == nil:
		return true
	case h.attempt != l.attempt || !h.offered.IsZero() && now.Sub(h.offered) >= offerReset:
		if r.holds[name] == h { // a lookup leaves a report that a hold of a check keeps
			delete(r.holds, name)
			r.poke()
			r.log.Info("sidecars-static: the instance is offered again", "instance", name)
		}
		return true
	}
	return !now.Before(h.until)
}

// hold keeps h for name and wakes the goroutine of the offers. r.mu is held.
func (r *row) hold(name string, h *hold) {
	r.holds[name] = h
	r.poke()
}

// poke wakes the goroutine of the offers, whose holds changed.
func (r *row) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// report holds name against attempt when the table holds a line of name with that
// attempt value. A report of the attempt of a report that holds name and was not offered
// keeps that hold, its time and its wait, so the wait doubles once for the reports that
// follow one offer and the report is logged once.
func (r *row) report(name, attempt string) {
	t, _ := r.read()
	if l, ok := t[name]; !ok || l.attempt != attempt {
		return
	}
	now := r.clk.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	wait := firstOffer
	h := r.holds[name]
	if h != nil && h.missing {
		h = h.report
	}
	if h != nil && h.attempt == attempt && h.offered.IsZero() {
		return
	}
	if h != nil && h.attempt == attempt && now.Sub(h.offered) < offerReset {
		wait = min(2*h.wait, lastOffer)
	}
	if wait == firstOffer {
		r.log.Info("sidecars-static: a report holds the instance as not ready", "instance", name, "attempt", attempt)
	}
	r.hold(name, &hold{attempt: attempt, at: now, wait: wait, until: now.Add(wait)})
}

// offers is the tracked goroutine that offers each held name again at its time: it
// waits on the clock for the earliest offer that is due, marks each due hold offered and
// asks for the check, once for all of them. It says which names a report holds that were
// not offered since when it starts, each time that changes, and, empty, when the
// activation ends, since what it says is whole at each call (launch 0.4), so neither a
// restart nor an unload of the row leaves a report named that no longer holds.
func (r *row) offers(ctx context.Context) error {
	var said map[string]time.Time // nil until the first call
	say := func(held map[string]time.Time) {
		if err := r.ask.Reported(held); err != nil && !errors.Is(err, kernel.ErrInactive) {
			r.log.Warn("sidecars-static: the instances that a report holds were not said to the launcher", "error", err)
		}
		said = held
	}
	defer func() { say(map[string]time.Time{}) }()
	for {
		if held := r.reported(); said == nil || !maps.EqualFunc(held, said, time.Time.Equal) {
			say(held)
		}
		var fire <-chan time.Time
		var stop func() bool
		if at, ok := r.next(); ok {
			t, err := r.clk.After(r.act, at.Sub(r.clk.Now()))
			if err != nil {
				return nil // the activation is unloading
			}
			fire, stop = t.C(), t.Stop
		}
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return nil
		case <-r.wake:
			if stop != nil {
				stop()
			}
		case now := <-fire:
			if r.offer(now) {
				r.recheck()
			}
		}
	}
}

// reported returns each name that a report holds and that was not offered since, with
// the time of the report.
func (r *row) reported() map[string]time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]time.Time{}
	for name, h := range r.holds {
		if h.missing {
			h = h.report
		}
		if h != nil && h.offered.IsZero() {
			out[name] = h.at
		}
	}
	return out
}

// next returns the earliest time at which a hold that was not offered is due, a report
// that a hold of a check keeps among them, or the offer of a lookup.
func (r *row) next() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.again
	for _, h := range r.holds {
		for _, h := range []*hold{h, h.report} {
			if h != nil && h.offered.IsZero() && (at.IsZero() || h.until.Before(at)) {
				at = h.until
			}
		}
	}
	return at, !at.IsZero()
}

// offer marks each hold that is due at now offered, a report that a hold of a check keeps
// among them, ends the offer of a lookup that is due, and reports whether one was.
func (r *row) offer(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	due := !r.again.IsZero() && !now.Before(r.again)
	if due {
		r.again = time.Time{}
	}
	for _, h := range r.holds {
		for _, h := range []*hold{h, h.report} {
			if h != nil && h.offered.IsZero() && !now.Before(h.until) {
				h.offered, due = now, true
			}
		}
	}
	return due
}

// recheck asks the kernel to run the availability check of sidecars again.
func (r *row) recheck() {
	if err := r.ask.Recheck(); err != nil && !errors.Is(err, kernel.ErrInactive) {
		r.log.Warn("sidecars-static: the check of sidecars was not asked for", "error", err)
	}
}

// read opens and reads the table, an absent file as an empty table. A file that it
// cannot read or that is not the closed form gives nil and false, and its fault is
// logged once.
func (r *row) read() (map[string]line, bool) {
	path := r.paths[0]
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if old, oerr := os.ReadFile(r.paths[1]); !errors.Is(oerr, fs.ErrNotExist) {
			path, b, err = r.paths[1], old, oerr
		}
	}
	var t map[string]line
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t, err = map[string]line{}, nil
	case err == nil:
		t, err = parse(b)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.fault = ""
		return t, true
	}
	if f := err.Error(); f != r.fault {
		r.fault = f
		r.log.Warn("sidecars-static: the endpoint table is not read, so no instance is ready", "path", path, "fault", f)
	}
	return nil, false
}

// parse reads the closed form of the table (ADR-047 decisions 29, 53, 55 and 62): one
// object with exactly tableVersion, which is 1, and endpoints, each an object with
// exactly name, which no other line has, address, <host>:<port>, and attempt, 32
// lower-case hexadecimal digits.
func parse(b []byte) (map[string]line, error) {
	var top map[string]json.RawMessage
	if err := strict(b, &top); err != nil {
		return nil, err
	}
	if len(top) != 2 || top["tableVersion"] == nil || top["endpoints"] == nil {
		return nil, errors.New("the table is not one object with exactly tableVersion and endpoints")
	}
	if v := string(bytes.TrimSpace(top["tableVersion"])); v != "1" {
		return nil, fmt.Errorf("tableVersion is %.20s, not 1", v)
	}
	if e := bytes.TrimSpace(top["endpoints"]); len(e) == 0 || e[0] != '[' {
		return nil, errors.New("endpoints is not a list")
	}
	var es []map[string]string
	if err := strict(top["endpoints"], &es); err != nil {
		return nil, fmt.Errorf("endpoints: %w", err)
	}
	t := map[string]line{}
	for i, e := range es {
		name, hasName := e["name"]
		address, hasAddress := e["address"]
		attempt, hasAttempt := e["attempt"]
		if len(e) != 3 || !hasName || !hasAddress || !hasAttempt || name == "" {
			return nil, fmt.Errorf("endpoint %d is not an object with exactly name, address and attempt", i+1)
		}
		if !hostPort(address) {
			return nil, fmt.Errorf("endpoint %d: the address is not <host>:<port>", i+1)
		}
		if len(attempt) != 32 || strings.Trim(attempt, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("endpoint %d: the attempt is not 32 lower-case hexadecimal digits", i+1)
		}
		if _, dup := t[name]; dup {
			return nil, fmt.Errorf("endpoint %d: another line has its name", i+1)
		}
		t[name] = line{address, attempt}
	}
	return t, nil
}

// hostPort says whether address is a host and a port as the TLS dial, the one dialler of
// an endpoint, reads them (ADR-041 decision 28): the host an IP address, with its zone
// where it has one, or a name of letters, digits, '-', '_' and '.', and the port 1 to
// 65535 in decimal digits. A plugin imports no package of sdk/remote, so this is the
// grammar of kernelside.hostPort written again.
func hostPort(address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, perr := strconv.ParseUint(port, 10, 16)
	_, notIP := netip.ParseAddr(host)
	name := host != "" && strings.Trim(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == ""
	return err == nil && perr == nil && n != 0 && (notIP == nil || name)
}

// strict decodes one JSON value of b into v, with nothing but white space after it, and
// refuses an object of b that names a member twice, whose last value v would hold.
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("not JSON of the closed form: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("bytes after the JSON value")
	}
	return once(b)
}

// once refuses a member name given twice in one object of b, a JSON value: it walks the
// tokens with one set of names for each object that is open, and none for a list.
func once(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	var open []map[string]bool
	name := false // the next token of the innermost object is a member name
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if s, ok := tok.(string); ok && name {
			if open[len(open)-1][s] {
				return errors.New("an object names a member twice")
			}
			open[len(open)-1][s], name = true, false
			continue
		}
		switch tok {
		case json.Delim('{'):
			open, name = append(open, map[string]bool{}), true
			continue
		case json.Delim('['):
			open, name = append(open, nil), false
			continue
		case json.Delim('}'), json.Delim(']'):
			open = open[:len(open)-1]
		}
		// A value has ended: an object that holds it reads a member name next.
		name = len(open) > 0 && open[len(open)-1] != nil
	}
}

// view is what the row provides to one consumer.
type view struct {
	r     *row
	names []string
}

func (v view) Endpoint(name string) (def.Endpoint, error) {
	e, ready, ask, err := v.lookup(name)
	if ask {
		v.r.recheck()
	}
	if err == nil && !ready {
		err = fmt.Errorf("%s: %q: %w", ID, name, def.ErrNotReady)
	}
	return e, err
}

// lookup reads the table again and returns the line of a declared name, whether it is
// ready, and whether to ask for the check: when it is not, or when it dropped a report,
// whose offer it then times.
func (v view) lookup(name string) (e def.Endpoint, ready, ask bool, err error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return def.Endpoint{}, false, false, kernel.ErrInactive
	}
	defer leave()
	if !slices.Contains(v.names, name) {
		return def.Endpoint{}, false, false, fmt.Errorf("%s: the consumer did not declare the instance %q in its need", ID, name)
	}
	t, _ := v.r.read()
	now := v.r.clk.Now()
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	_, held := v.r.holds[name]
	if !v.r.ready(t, name, now, false) {
		return def.Endpoint{}, false, true, nil
	}
	if _, ok := v.r.holds[name]; held && !ok {
		v.r.again = now.Add(firstOffer)
		ask = true
	}
	l := t[name]
	return def.Endpoint{Address: l.address, Attempt: l.attempt}, true, ask, nil
}

// Report holds a declared name against attempt where the table holds that line, and asks
// for the check whatever the table holds, while the activation is live (ADR-041 decision
// 18), as the check refuses a name whose line left or whose table cannot be read.
func (v view) Report(name, attempt string) {
	if v.hold(name, attempt) {
		v.r.recheck()
	}
}

// hold holds a declared name against attempt, while the activation is live, and says
// whether the name is declared and the activation live.
func (v view) hold(name, attempt string) bool {
	leave, ok := v.r.act.Enter()
	if !ok {
		return false
	}
	defer leave()
	if !slices.Contains(v.names, name) {
		return false
	}
	v.r.report(name, attempt)
	return true
}
