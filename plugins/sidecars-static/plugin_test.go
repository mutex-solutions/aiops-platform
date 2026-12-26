// SPDX-License-Identifier: Apache-2.0

package sidecarsstatic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sidecarsstatic "github.com/mutex-solutions/aiops-platform/plugins/sidecars-static"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// rig is the row mounted on a root of a test with the fakes of clock and launch, over
// the endpoint table of a throwaway home. The recheck of the fake of launch counts each
// request of the row and notifies sidecars on the root, as boot's does, and fails the
// next request while lose is set; it keeps the instances that the row last said it holds
// after a report, but loses the next thing said while drop is set; the log of the kernel
// is kept.
type rig struct {
	tb    testing.TB
	home  string
	root  *kernel.Root
	clock *clockfake.Clock
	row   *kernel.Fiber
	logs  *logs
	asked atomic.Int32
	held  atomic.Pointer[map[string]time.Time]
	drop  atomic.Bool
	lose  atomic.Bool

	mu    sync.Mutex
	lines map[string][2]string // the address and the attempt value of each name
}

// newRig mounts the row, with a home when home is set.
func newRig(tb testing.TB, home bool) *rig {
	r := &rig{tb: tb, logs: &logs{}, lines: map[string][2]string{}}
	r.root = kerneltest.New(tb, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(r.logs, nil) }))
	clk, cp := clockfake.New()
	l, lp := launchfake.New()
	if home {
		r.home = tb.TempDir()
		l.Flags = map[string]string{"home": r.home}
	}
	l.RecheckFn = func() error {
		if r.asked.Add(1); r.lose.CompareAndSwap(true, false) {
			return errors.New("the request is lost")
		}
		return r.root.Notify(context.Background(), def.Key)
	}
	l.ReportedFn = func(held map[string]time.Time) {
		if !r.drop.CompareAndSwap(true, false) {
			r.held.Store(&held)
		}
	}
	r.clock = clk
	kerneltest.Mount(r.root, cp, lp)
	r.row = r.root.Plugin(sidecarsstatic.Plugin, nil)
	_ = r.row.Await(tb.Context())
	if home {
		r.until(r.row, kernel.Active)
	}
	return r
}

// Set writes the line of name and replaces the table by a rename, as aiopsctl does.
func (r *rig) Set(name, address, attempt string) {
	r.mu.Lock()
	r.lines[name] = [2]string{address, attempt}
	r.mu.Unlock()
	r.flush()
}

// Remove deletes the line of name in the same way.
func (r *rig) Remove(name string) {
	r.mu.Lock()
	delete(r.lines, name)
	r.mu.Unlock()
	r.flush()
}

func (r *rig) flush() {
	type line struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Attempt string `json:"attempt"`
	}
	r.mu.Lock()
	t := struct {
		TableVersion int    `json:"tableVersion"`
		Endpoints    []line `json:"endpoints"`
	}{TableVersion: 1, Endpoints: []line{}}
	for _, n := range slices.Sorted(func(yield func(string) bool) {
		for n := range r.lines {
			if !yield(n) {
				return
			}
		}
	}) {
		t.Endpoints = append(t.Endpoints, line{n, r.lines[n][0], r.lines[n][1]})
	}
	r.mu.Unlock()
	b, err := json.Marshal(t)
	if err != nil {
		r.tb.Fatal(err)
	}
	r.raw(string(b))
}

// raw writes the table file with the content given, by a rename.
func (r *rig) raw(content string) {
	tmp := filepath.Join(r.home, def.TableFile+".new")
	if err := errors.Join(os.MkdirAll(filepath.Dir(tmp), 0o700), os.WriteFile(tmp, []byte(content), 0o644)); err != nil {
		r.tb.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(r.home, def.TableFile)); err != nil {
		r.tb.Fatal(err)
	}
}

// waiter is a consumer of sidecars; got is what its last Apply resolved.
type waiter struct {
	f   *kernel.Fiber
	got atomic.Pointer[def.Sidecars]
}

// consumer mounts the consumer id, which names the instances given.
func (r *rig) consumer(id string, names ...string) *waiter {
	dep := kernel.Need(def.Key)
	if len(names) > 0 {
		dep = kernel.NeedWith(def.Key, def.Instances(names))
	}
	w := &waiter{}
	w.f = r.root.Plugin(kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{dep}, Apply: func(c *kernel.Context, _ any) error {
		sc := def.Key.Of(c)
		w.got.Store(&sc)
		return nil
	}}), nil)
	return w
}

func (w *waiter) endpoint(name string) (def.Endpoint, error) {
	if sc := w.got.Load(); sc != nil {
		return (*sc).Endpoint(name)
	}
	return def.Endpoint{}, errors.New("the consumer never applied")
}

func (w *waiter) report(name, attempt string) {
	if sc := w.got.Load(); sc != nil {
		(*sc).Report(name, attempt)
	}
}

// notify asks for the availability check of sidecars, as a test does.
func (r *rig) notify() {
	if err := r.root.Notify(r.tb.Context(), def.Key); err != nil {
		r.tb.Fatal(err)
	}
}

// until waits until f is in state want, which the row may reach on a goroutine of its
// own after a move of the clock, and fails the test after a bound.
func (r *rig) until(f *kernel.Fiber, want kernel.State) {
	r.tb.Helper()
	var st kernel.State
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		_ = r.root.Settle(r.tb.Context())
		if st, _ = f.State(r.tb.Context()); st == want {
			return
		}
	}
	r.tb.Fatalf("fiber %d is %s, want %s; log:\n%s", f.ID(), st, want, r.logs)
}

// reported waits until the row has last said that it holds want after a report, and
// fails the test after a bound.
func (r *rig) reported(want map[string]time.Time) {
	r.tb.Helper()
	var got map[string]time.Time
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if p := r.held.Load(); p != nil {
			if got = *p; maps.EqualFunc(got, want, time.Time.Equal) {
				return
			}
		}
	}
	r.tb.Fatalf("the row last said that it holds %v after a report, want %v", got, want)
}

// holding writes the line of name, mounts a consumer of it, reports the line and waits
// until the row has said that it holds name since the report, and returns the consumer.
func (r *rig) holding(name string) *waiter {
	r.tb.Helper()
	r.Set(name, addr1, try1)
	w := r.consumer("aiops-test/waits", name)
	r.until(w.f, kernel.Active)
	at := r.clock.Now()
	w.report(name, try1)
	r.until(w.f, kernel.Pending)
	r.reported(map[string]time.Time{name: at})
	return w
}

// due waits until the clock holds one timer and it falls due at at, and fails the test
// after a bound.
func (r *rig) due(at time.Time) {
	r.tb.Helper()
	want := []string{"at " + at.Format(time.RFC3339Nano)}
	var got []string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got = r.clock.Inventory(); len(got) == 1 && strings.HasSuffix(got[0], want[0]) {
			return
		}
	}
	r.tb.Fatalf("the timers of the clock are %q, want one %s", got, want[0])
}

// across holds the line of x by a second report, so that its wait is 10 s, has gone make
// the line unreadable and asks for the check, and wants the report kept: said to the
// launcher while the line is gone, holding x once its line is back with the attempt of
// the report until the wait of the report has passed, and doubled at the next report.
func (r *rig) across(gone func()) {
	r.tb.Helper()
	r.Set(x, addr1, try1)
	w := r.consumer("aiops-test/waits", x)
	r.until(w.f, kernel.Active)
	w.report(x, try1)
	r.until(w.f, kernel.Pending)
	r.due(r.clock.Now().Add(waits[0]))
	r.clock.Advance(waits[0])
	r.until(w.f, kernel.Active)
	at := r.clock.Now()
	w.report(x, try1)
	r.until(w.f, kernel.Pending)
	r.due(at.Add(waits[1]))
	said := func(when string) {
		r.tb.Helper()
		if p := r.held.Load(); p == nil || !maps.EqualFunc(*p, map[string]time.Time{x: at}, time.Time.Equal) {
			r.tb.Errorf("%s the row last said that it holds %v after a report, want %s at %v", when, p, x, at)
		}
	}
	gone()
	r.notify()
	r.due(at.Add(waits[0])) // the check of the name with no line comes first
	said("while the line is gone")
	r.Set(x, addr1, try1)
	r.notify()
	if err := r.root.Settle(r.tb.Context()); err != nil {
		r.tb.Fatal(err)
	}
	if st, _ := w.f.State(r.tb.Context()); st != kernel.Pending {
		r.tb.Fatalf("the line back with the attempt of the report before its wait has passed: the consumer is %s, want PENDING", st)
	}
	r.due(at.Add(waits[1]))
	said("once the line is back")
	r.clock.Advance(waits[1])
	r.until(w.f, kernel.Active)
	r.reported(map[string]time.Time{})
	w.report(x, try1)
	r.until(w.f, kernel.Pending)
	r.due(r.clock.Now().Add(waits[2]))
}

// drainer mounts a consumer of x that looks x up as it drains, once gate is closed, and
// returns it with the channel of what that lookup returned.
func (r *rig) drainer(gate <-chan struct{}) (*waiter, <-chan error) {
	looked := make(chan error, 1)
	w := &waiter{}
	w.f = r.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/waits", Inject: []kernel.Dep{kernel.NeedWith(def.Key, def.Instances{x})},
		Apply: func(c *kernel.Context, _ any) error {
			sc := def.Key.Of(c)
			w.got.Store(&sc)
			c.Go("looks up as it drains", func(ctx context.Context) error {
				<-ctx.Done()
				<-gate
				_, err := sc.Endpoint(x)
				select {
				case looked <- err:
				default:
				}
				return nil
			})
			return nil
		}}), nil)
	return w, looked
}

// draining waits until f is UNLOADING, which a drainer stays in until its gate is closed,
// with no settle, which would wait for that drain, and fails the test after a bound.
func (r *rig) draining(f *kernel.Fiber) {
	r.tb.Helper()
	var st kernel.State
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if st, _ = f.State(r.tb.Context()); st == kernel.Unloading {
			return
		}
	}
	r.tb.Fatalf("fiber %d is %s, want UNLOADING", f.ID(), st)
}

// looked waits for the lookup of a drainer, and fails the test if it returned an error
// or none came.
func (r *rig) looked(looked <-chan error) {
	r.tb.Helper()
	select {
	case err := <-looked:
		if err != nil {
			r.tb.Fatalf("the lookup in the drain: %v", err)
		}
	case <-time.After(10 * time.Second):
		r.tb.Fatal("the consumer made no lookup in its drain")
	}
}

// neverFailed wants no event of the kernel to have moved f to FAILED.
func (r *rig) neverFailed(f *kernel.Fiber) {
	r.tb.Helper()
	events, err := r.root.Events(r.tb.Context())
	if err != nil {
		r.tb.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == "state" && e.Fiber == f.ID() && e.State == kernel.Failed {
			r.tb.Errorf("fiber %d was FAILED on the way", f.ID())
		}
	}
}

// logs is the log of the kernel, which the row writes to.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// count is the number of lines of the log that hold every one of parts.
func (l *logs) count(parts ...string) int {
	n := 0
	for _, line := range strings.Split(l.String(), "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) && line != "" {
			n++
		}
	}
	return n
}

const (
	x, y         = "aiops-test/x", "aiops-test/y"
	addr1, addr2 = "x.invalid:7443", "x2.invalid:7443"
	try1, try2   = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
)

// The waits of ADR-041 decision 18, from 5 s doubling to 60 s.
var waits = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}

// The reads, the readiness and the waits of the row (ADR-047 decisions 29, 41, 53, 54
// and 62 to 66; ADR-041 decision 18 with its note of 2026-11-29), each on a row of its
// own, on the fake of clock.
func TestTheRow(t *testing.T) {
	for _, c := range []struct {
		name string
		home bool
		run  func(r *rig)
	}{
		// Decision 41: an absent file is an empty table, and no fault.
		{"an absent file", true, func(r *rig) {
			w, plain := r.consumer("aiops-test/waits", x), r.consumer("aiops-test/plain")
			r.until(w.f, kernel.Pending)
			r.until(plain.f, kernel.Active)
			if r.logs.count("endpoint table") > 0 {
				r.tb.Errorf("an absent file was logged:\n%s", r.logs)
			}
		}},
		// Decisions 53 and 63: a row that booted with no line of its instance holds the name
		// and asks for the check 5 s after the refusal, so the line that a later write gives
		// is answered within one wait, with no command.
		{"a line written after the load", true, func(r *rig) {
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
			r.Set(x, addr1, try1)
			r.clock.Advance(waits[0])
			r.until(w.f, kernel.Active)
		}},
		// Decision 63: while the line stays missing the waits double to 60 s.
		{"a missing name", true, func(r *rig) {
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			for i, wait := range waits {
				r.due(r.clock.Now().Add(wait))
				before := r.asked.Load()
				r.clock.Advance(wait)
				for end := time.Now().Add(10 * time.Second); r.asked.Load() == before && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
				if r.asked.Load() == before {
					r.tb.Fatalf("wait %d: no check was asked for after %s", i, wait)
				}
			}
			r.until(w.f, kernel.Pending)
			r.neverFailed(w.f)
		}},
		// ADR-041 decision 18: a report holds the instance as not ready, and the row offers it
		// again 5 s later, the wait doubling to 60 s for each report that follows an offer by
		// less than 60 s; a report 60 s or more after an offer starts from 5 s again.
		{"a report", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			for _, wait := range waits {
				w.report(x, try1)
				r.until(w.f, kernel.Pending)
				r.due(r.clock.Now().Add(wait))
				r.clock.Advance(wait)
				r.until(w.f, kernel.Active)
			}
			r.clock.Advance(60 * time.Second)
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
		}},
		// ADR-041 decision 18, "The report": the row says through Reported which instances a
		// report holds, each with the time of the report on its clock, and an instance
		// leaves that set once it is offered again, so the launcher names it in the status
		// of its row while the hold lasts (its note of 2026-12-06).
		{"a report is said to the launcher until its offer", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			at := r.clock.Now()
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
			r.reported(map[string]time.Time{x: at})
			// A lookup of the instance that the report holds is not ready, and asks for the
			// check (decision 62).
			asked := r.asked.Load()
			if e, err := w.endpoint(x); !errors.Is(err, def.ErrNotReady) || r.asked.Load() == asked {
				r.tb.Errorf("Endpoint(%s) while a report holds it = %+v, %v, with %d checks asked for; want ErrNotReady and one more", x, e, err, r.asked.Load()-asked)
			}
			r.due(at.Add(waits[0]))
			r.clock.Advance(waits[0])
			r.until(w.f, kernel.Active)
			r.reported(map[string]time.Time{})
		}},
		// Launch 0.4: what the row says is whole at each call, so an activation of the row
		// says that it holds nothing when it starts and when it ends, and the launcher names
		// no report that a restart or an unload of the row left behind (ADR-041 decision 18,
		// its note of 2026-12-06; the eleventh addition under decision 35).
		{"a restart of the row while a report holds", true, func(r *rig) {
			w := r.holding(x)
			if err := r.row.Update(r.tb.Context(), nil); err != nil {
				r.tb.Fatal(err)
			}
			r.until(w.f, kernel.Active) // the new activation holds nothing
			r.reported(map[string]time.Time{})
		}},
		// The start of an activation says that it holds nothing by itself, so a restart at
		// which the launcher does not hear the end of the old activation leaves no report
		// named either.
		{"a restart whose old activation ends unheard", true, func(r *rig) {
			w := r.holding(x)
			r.drop.Store(true) // the first thing said from the restart on
			if err := r.row.Update(r.tb.Context(), nil); err != nil {
				r.tb.Fatal(err)
			}
			r.until(w.f, kernel.Active)
			r.reported(map[string]time.Time{})
		}},
		{"an unload of the row while a report holds", true, func(r *rig) {
			r.holding(x)
			if err := r.row.Dispose(r.tb.Context()); err != nil {
				r.tb.Fatal(err)
			}
			if err := r.row.Await(r.tb.Context()); err != nil {
				r.tb.Fatal(err)
			}
			r.reported(map[string]time.Time{})
		}},
		// ADR-041 decision 18: a report holds only against the attempt value that it names,
		// so a report on another attempt value, as a late one on an attempt that a plugin
		// enable replaced, neither holds the instance nor ends a report that holds.
		{"a report on another attempt", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			w.report(x, try2)
			r.notify()
			r.until(w.f, kernel.Active)
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
			w.report(x, try2)
			r.notify()
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
		}},
		// Decision 54: the row keeps no copy of the table, so the next lookup returns a
		// replaced attempt value, of the file that a rename put in place after the check.
		{"a replaced attempt", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			r.Set(x, addr2, try2)
			if e, err := w.endpoint(x); err != nil || e != (def.Endpoint{Address: addr2, Attempt: try2}) {
				r.tb.Errorf("Endpoint after the file was replaced = %+v, %v; want %s and %s", e, err, addr2, try2)
			}
		}},
		// Decisions 62 and 66: a file that is not the closed form makes no instance ready;
		// the row stays ACTIVE, every consumer that names an instance is PENDING and none
		// FAILED, each fault is logged once with the path, and the repair admits.
		{"a file not of the closed form", true, func(r *rig) {
			w, plain := r.consumer("aiops-test/waits", x), r.consumer("aiops-test/plain")
			r.until(plain.f, kernel.Active)
			bad := []string{
				`not a table`,
				`{"endpoints": []}`,
				`{"tableVersion": 2, "endpoints": []}`,
				`{"tableVersion": 1, "endpoints": [], "more": 1}`,
				`{"tableVersion": 1, "endpoints": [{"name": "` + x + `", "address": "` + addr1 + `"}]}`,
				`{"tableVersion": 1, "endpoints": [{"name": "` + x + `", "address": "x.invalid", "attempt": "` + try1 + `"}]}`,
				`{"tableVersion": 1, "endpoints": [{"name": "` + x + `", "address": "` + addr1 + `", "attempt": "ABC"}]}`,
				`{"tableVersion": 1, "endpoints": [{"name": "` + x + `", "address": "` + addr1 + `", "attempt": "` + try1 + `"}, ` +
					`{"name": "` + x + `", "address": "` + addr2 + `", "attempt": "` + try2 + `"}]}`,
			}
			for _, content := range bad {
				r.raw(content)
				r.notify()
				r.notify()
				r.until(w.f, kernel.Pending)
			}
			if n := r.logs.count("endpoint table", filepath.Join(r.home, def.TableFile)); n != len(bad) {
				r.tb.Errorf("%d lines of the log name a fault of the table with its path, want %d, one for each fault:\n%s", n, len(bad), r.logs)
			}
			r.Set(x, addr1, try1)
			r.notify()
			r.until(w.f, kernel.Active)
			r.until(r.row, kernel.Active)
			r.neverFailed(w.f)
			r.neverFailed(r.row)
		}},
		// Decisions 62 and 66: the closed form is one object with nothing but white space
		// after it, and no object names a member twice, which encoding/json would read as
		// its last value. A stray bracket or brace after the table, the start of a second
		// table after it, and a member named twice at the top or in a line are each a fault,
		// logged once with the path, at which the instance is not ready.
		{"bytes after the table and a member named twice", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			line := `{"name": "` + x + `", "address": "` + addr1 + `", "attempt": "` + try1 + `"}`
			table := `{"tableVersion": 1, "endpoints": [` + line + `]}`
			bad := []string{
				table + `]`,
				table + "\n}",
				table + "\n]\n" + `{"tableVersion": 1, "endp`,
				`{"tableVersion": 2, "tableVersion": 1, "endpoints": [` + line + `]}`,
				`{"tableVersion": 1, "endpoints": [{"name": "` + y + `", ` + line[1:] + `]}`,
			}
			for _, content := range bad {
				r.raw(content)
				if e, err := w.endpoint(x); !errors.Is(err, def.ErrNotReady) {
					r.tb.Fatalf("Endpoint on the file %q = %+v, %v; want ErrNotReady", content, e, err)
				}
				// The check that the lookup asked for has read the fault once the consumer
				// is PENDING; a good file, read by the next check, comes between two faults,
				// so that each is logged and no read of one ends after the repair.
				r.until(w.f, kernel.Pending)
				r.Set(x, addr1, try1)
				r.notify()
				r.until(w.f, kernel.Active)
			}
			if n := r.logs.count("endpoint table", filepath.Join(r.home, def.TableFile)); n != len(bad) {
				r.tb.Errorf("%d lines of the log name a fault of the table with its path, want %d, one for each fault:\n%s", n, len(bad), r.logs)
			}
			r.neverFailed(w.f)
		}},
		// Decisions 29, 62 and 66, with the one dialler of the endpoint, the TLS dial of
		// ADR-041 decision 28: an address is a host, an IP address or a name of letters,
		// digits, '-', '_' and '.', and a port of 1 to 65535 in decimal digits, as that dial
		// reads it, so a line whose address it refuses is a fault of the closed form: no
		// instance is ready, the consumer is PENDING and never FAILED, each fault is logged
		// once with the path, and the repair admits.
		{"an address that the TLS dial refuses", true, func(r *rig) {
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			path := filepath.Join(r.home, def.TableFile)
			bad := []string{"x.invalid:+7443", " x.invalid:7443", "x invalid:7443", "x/y:7443"}
			for i, a := range bad {
				// The line of x follows i lines of names that sort before it, so the fault of
				// each address names another line and has a text of its own, which the row
				// logs once; a check runs after a notification, so the case notifies until
				// the row has logged the fault.
				r.mu.Lock()
				for j := range i {
					r.lines["aiops-test/a"+strconv.Itoa(j)] = [2]string{addr2, try2}
				}
				r.mu.Unlock()
				r.Set(x, a, try1)
				for end := time.Now().Add(10 * time.Second); r.logs.count(path, "endpoint "+strconv.Itoa(i+1)+":") == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					r.notify()
				}
				r.until(w.f, kernel.Pending)
			}
			if n := r.logs.count("endpoint table", path); n != len(bad) {
				r.tb.Errorf("%d lines of the log name a fault of the table with its path, want %d, one for each address:\n%s", n, len(bad), r.logs)
			}
			r.Set(x, addr1, try1)
			r.notify()
			r.until(w.f, kernel.Active)
			r.neverFailed(w.f)
		}},
		// Decisions 62, 63 and 66: a check that reads a fault holds each name that it refuses
		// as one with no line, on the waits, so the repair of a file that was damaged at the
		// check is answered within one wait, with no command.
		{"a repair after a damaged file", true, func(r *rig) {
			r.raw(`not a table`)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
			r.Set(x, addr1, try1)
			r.clock.Advance(waits[0])
			r.until(w.f, kernel.Active)
			if n := r.logs.count("holds no line"); n != 0 {
				r.tb.Errorf("a fault was logged as a name with no line:\n%s", r.logs)
			}
		}},
		// The same when the waits of a missing name meet a fault: the check of the offer reads
		// it, and the next wait follows.
		{"a fault at the offer of a missing name", true, func(r *rig) {
			r.flush()
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
			r.raw(`not a table`)
			before := r.asked.Load()
			r.clock.Advance(waits[0])
			for end := time.Now().Add(10 * time.Second); r.asked.Load() == before && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond)
			}
			r.due(r.clock.Now().Add(waits[1]))
			r.Set(x, addr1, try1)
			r.clock.Advance(waits[1])
			r.until(w.f, kernel.Active)
		}},
		// Decision 62: a name that a check refused for a fault of the file, of which the
		// repaired file holds no line, is logged once as a name with no line, at the first
		// check that reads the table, and its waits go on.
		{"a missing name after a repaired file", true, func(r *rig) {
			r.raw(`not a table`)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
			r.Set(y, addr1, try1)
			r.clock.Advance(waits[0])
			r.due(r.clock.Now().Add(waits[1]))
			r.notify()
			r.until(w.f, kernel.Pending)
			if n := r.logs.count("holds no line", x); n != 1 {
				r.tb.Errorf("%d lines of the log say that the table holds no line of %s, want 1:\n%s", n, x, r.logs)
			}
		}},
		// ADR-041 decision 18: a report asks for the check whatever the table holds, so a
		// report after the line of the instance left the table, or after the file was
		// damaged, leaves the consumer PENDING, as the check refuses it.
		{"a report after its line left", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			r.Remove(x)
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
		}},
		{"a report on a damaged file", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			r.raw(`not a table`)
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
			r.neverFailed(w.f)
		}},
		// ADR-041 decision 18, "What clears a report": a line with another attempt value, or
		// an offer with no report for 60 s, and nothing else, so a check that finds no line
		// of a name that a report holds, or that reads a fault, keeps the report, its time
		// and its wait (ADR-047 decision 62; launch 0.4).
		{"a report across a damaged file", true, func(r *rig) { r.across(func() { r.raw(`not a table`) }) }},
		{"a report across a line that leaves and comes back", true, func(r *rig) { r.across(func() { r.Remove(x) }) }},
		// Decisions 63 and 66: a lookup leaves a name that a check held for want of a line, or
		// for a fault, to the check that the offer of the hold asks for, so a consumer that
		// the check refused and that looks the name up as it drains, after the repair, is
		// admitted within one wait.
		{"a lookup in the drain of a consumer that a check refused", true, func(r *rig) {
			r.Set(x, addr1, try1)
			repaired := make(chan struct{})
			w, looked := r.drainer(repaired)
			r.until(w.f, kernel.Active)
			r.raw(`not a table`)
			at := r.clock.Now()
			r.notify()
			r.due(at.Add(waits[0]))
			r.Set(x, addr1, try1)
			close(repaired)
			r.looked(looked)
			r.until(w.f, kernel.Pending)
			r.clock.Advance(waits[0])
			r.until(w.f, kernel.Active)
		}},
		// ADR-041 decision 18, "What clears a report", with decisions 63 and 66: a lookup
		// that finds the line of a name that a report holds with another attempt value drops
		// the report and logs the return, and asks for the check and offers again 5 s later,
		// as the report did, so a consumer that the report left PENDING and that looks the
		// name up as it drains is admitted within one wait, even where the check that the
		// lookup asks for is lost.
		{"a lookup in the drain of a consumer that a report refused", true, func(r *rig) {
			r.Set(x, addr1, try1)
			written := make(chan struct{})
			w, looked := r.drainer(written)
			r.until(w.f, kernel.Active)
			w.report(x, try1)
			r.draining(w.f) // the check that the report asked for has refused the consumer
			r.due(r.clock.Now().Add(waits[0]))
			r.clock.Advance(time.Second) // the offer of the lookup is not the one of the report
			r.Set(x, addr2, try2)
			asked := r.asked.Load()
			r.lose.Store(true)
			close(written)
			r.looked(looked)
			if r.asked.Load() == asked {
				r.tb.Errorf("the lookup that dropped the report of %s asked for no check", x)
			}
			r.until(w.f, kernel.Pending)
			r.reported(map[string]time.Time{})
			r.due(r.clock.Now().Add(waits[0]))
			r.clock.Advance(waits[0])
			r.until(w.f, kernel.Active)
			if n := r.logs.count("offered again", x); n != 1 {
				r.tb.Errorf("%d lines of the log say that %s is offered again, want 1:\n%s", n, x, r.logs)
			}
		}},
		// Decision 61: Report of a name that the consumer did not declare is refused, so no
		// consumer holds back the instance of another.
		{"a report of a name that the consumer did not declare", true, func(r *rig) {
			r.Set(x, addr1, try1)
			r.Set(y, addr2, try2)
			wx, wy := r.consumer("aiops-test/x", x), r.consumer("aiops-test/y", y)
			r.until(wx.f, kernel.Active)
			r.until(wy.f, kernel.Active)
			wx.report(y, try2)
			r.notify()
			if e, err := wy.endpoint(y); err != nil || e != (def.Endpoint{Address: addr2, Attempt: try2}) {
				r.tb.Errorf("Endpoint(%s) of its consumer after a report of it by another = %+v, %v; want %s and %s", y, e, err, addr2, try2)
			}
			r.until(wy.f, kernel.Active)
		}},
		// ADR-041 decision 18: the wait doubles once for the reports that follow one offer, so
		// a report of the attempt that a report holds, made before the offer of that hold, as
		// the second consumer of one instance makes it, keeps the doubled wait, and the
		// provider logs the report once.
		{"a second report before the offer", true, func(r *rig) {
			r.Set(x, addr1, try1)
			a, b := r.consumer("aiops-test/a", x), r.consumer("aiops-test/b", x)
			r.until(a.f, kernel.Active)
			r.until(b.f, kernel.Active)
			a.report(x, try1)
			r.until(b.f, kernel.Pending)
			r.due(r.clock.Now().Add(waits[0]))
			r.clock.Advance(waits[0])
			r.until(a.f, kernel.Active)
			r.until(b.f, kernel.Active)
			at := r.clock.Now()
			a.report(x, try1)
			r.until(b.f, kernel.Pending)
			r.due(at.Add(waits[1]))
			r.clock.Advance(time.Second)
			b.report(x, try1)
			if n := r.logs.count("a report holds", x); n != 1 {
				r.tb.Errorf("%d lines of the log say that a report holds %s, want 1:\n%s", n, x, r.logs)
			}
			r.clock.Advance(waits[0])
			if err := r.root.Settle(r.tb.Context()); err != nil {
				r.tb.Fatal(err)
			}
			if st, _ := a.f.State(r.tb.Context()); st != kernel.Pending {
				r.tb.Errorf("%s after the offer, before the doubled wait has passed: the consumer is %s, want PENDING", waits[0]+time.Second, st)
			}
			r.due(at.Add(waits[1]))
			r.clock.Advance(waits[1] - waits[0] - time.Second)
			r.until(a.f, kernel.Active)
			r.until(b.f, kernel.Active)
		}},
		// Decision 65: with no home the row fails at its load and names what it lacks.
		{"no home", false, func(r *rig) {
			r.until(r.row, kernel.Failed)
			if err := r.row.Await(r.tb.Context()); err == nil || !strings.Contains(err.Error(), "home") {
				r.tb.Errorf("the load with no home failed with %v, want an error that names the home", err)
			}
		}},
		// Decision 62: one log line for a report and one for a return, not for each offer or
		// each report of one series, and one for a name with no line.
		{"one log line for each", true, func(r *rig) {
			r.Set(x, addr1, try1)
			w := r.consumer("aiops-test/waits", x)
			r.until(w.f, kernel.Active)
			// The clock moves once the row holds the timer of the offer, at the first wait and
			// then at the doubled one, as the row sets it after a read of the clock of its own.
			for i := range 2 {
				w.report(x, try1)
				r.until(w.f, kernel.Pending)
				r.due(r.clock.Now().Add(waits[i]))
				r.clock.Advance(time.Minute)
				r.until(w.f, kernel.Active)
			}
			w.report(x, try1)
			r.until(w.f, kernel.Pending)
			r.Set(x, addr1, try2)
			r.notify()
			r.until(w.f, kernel.Active)
			missing := r.consumer("aiops-test/missing", y)
			r.until(missing.f, kernel.Pending)
			r.notify()
			r.notify()
			for what, n := range map[string]int{"a report holds": r.logs.count("a report holds", x), "offered again": r.logs.count("offered again", x),
				"holds no line": r.logs.count("holds no line", y)} {
				if n != 1 {
					r.tb.Errorf("%d lines of the log say %q, want 1:\n%s", n, what, r.logs)
				}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.run(newRig(t, c.home))
		})
	}
}

// The copy of a row in the tree of a tenant names its instance with the bound key and waits for
// this one beside it, so it is held back as a row of the process is that names it here (ADR-065,
// the addition on T10).
func TestAnInstanceNamedWithTheBoundKey(t *testing.T) {
	r := newRig(t, true)
	f := r.root.Context().Intercept(def.Bound, def.Instances{x}).Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/copy",
		Inject: []kernel.Dep{kernel.Need(def.Key)}, Apply: func(*kernel.Context, any) error { return nil }}), nil)
	r.until(f, kernel.Pending)
	r.Set(x, addr1, try1)
	r.notify()
	r.until(f, kernel.Active)
}

// A home of before S6a has its table beside remote/, and the row reads it there until a write puts one
// at the new place, which it then reads alone (ADR-067 decision 2). A fault is logged with the path
// of the file that has it.
func TestTheTableOfBeforeIsRead(t *testing.T) {
	r := newRig(t, true)
	const x = "aiops-test/x"
	before := filepath.Join(r.home, def.TableBefore)
	writes := func(p, address string) {
		t.Helper()
		body := `{"tableVersion":1,"endpoints":[{"name":"` + x + `","address":"` + address + `","attempt":"0123456789abcdef0123456789abcdef"}]}`
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	address := func() string {
		t.Helper()
		w := r.consumer("aiops-test/reads", x)
		r.until(w.f, kernel.Active)
		defer func() { _ = w.f.Dispose(context.Background()) }()
		e, err := w.endpoint(x)
		if err != nil {
			t.Fatal(err)
		}
		return e.Address
	}
	writes(before, "before:7443")
	if got := address(); got != "before:7443" {
		t.Errorf("the endpoint is %q, want that of the table of before", got)
	}
	writes(filepath.Join(r.home, def.TableFile), "after:7443")
	if got := address(); got != "after:7443" {
		t.Errorf("the endpoint is %q, want that of the table in remote/", got)
	}
	if err := errors.Join(os.Remove(filepath.Join(r.home, def.TableFile)), os.WriteFile(before, []byte("none"), 0o600)); err != nil {
		t.Fatal(err)
	}
	w := r.consumer("aiops-test/waits", x)
	r.until(w.f, kernel.Pending)
	if r.logs.count("endpoint table", before) == 0 {
		t.Errorf("no line of the log names %s:\n%s", before, r.logs)
	}
}
