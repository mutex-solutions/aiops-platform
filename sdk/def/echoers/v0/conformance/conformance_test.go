// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type echoFunc func(ctx context.Context, msg string) (string, error)

func (f echoFunc) Echo(ctx context.Context, msg string) (string, error) { return f(ctx, msg) }

// contribution mounts a plugin that registers what echoer returns for its context.
func contribution(echoer func(c *kernel.Context) echoers.Echoer) conformance.Mount {
	return func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		p := kernel.Define(kernel.Plugin{ID: "test/under-test", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
			Apply: func(c *kernel.Context, _ any) error { return echoers.Key.Of(c).Register(c, "under-test", echoer(c)) }})
		return conformance.Contribution(root.Plugin(p, nil)), root
	}
}

// correct is an echoer that keeps the contract.
func correct(c *kernel.Context) echoers.Echoer {
	return echoFunc(func(ctx context.Context, msg string) (string, error) {
		leave, ok := c.Enter()
		if !ok {
			return "", kernel.ErrInactive
		}
		defer leave()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "echo: " + msg, nil
	})
}

// An echoer that keeps the contract passes the obligations half.
func TestObligationsPassOnACorrectEchoer(t *testing.T) {
	conformance.Run(t, contribution(correct))
}

// The suite records the half it ran only when every case of it ran (ADR-060 decision
// 50): on a mount that skips each case after the first, as one that cannot set them up
// does, most of the half did not run, and nothing is recorded for the release build or
// step 5 of plugin check to attest.
func TestASuiteWithASkippedCaseRecordsNothing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(deftest.RecordVar, dir)
	mount := contribution(correct)
	t.Run("suite", func(t *testing.T) {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			if strings.Count(t.Name(), "/") > 1 {
				t.Skip("a case that this mount cannot set up")
			}
			return mount(t)
		})
	})
	if files, err := filepath.Glob(filepath.Join(dir, "*.json")); err != nil || len(files) > 0 {
		t.Errorf("the suite recorded %v (%v); a suite with a case that skipped records nothing", files, err)
	}
}

// The suite revision of definition.yaml is raised when the suite gains cases inside a
// minor (ADR-060 decision 10). Revision 4 is the five obligations and the sixteen guard
// cases of revision 3, the four guard cases of ADR-063 decision 14, a breaker that stays
// closed after its trial, and the three cases that hold a breaker to what it counts and
// to its row, guard-cancelled, guard-waiter and guard-row; revision 4 holds the guard to
// the row's activation and to what the cases of the deadline, the cap, the breaker,
// guard-cancelled and guard-row add (the suite's package doc). Revision 5 is the cases of
// revision 4, with guard-cancelled holding a run of failures that a call cancelled
// between them does not end. Revision 6 adds the
// case of two tenants and that of a row disabled for one to both halves, and guard-per-tenant.
// A case more or less is another revision.
func TestSuiteRevision(t *testing.T) {
	src, err := os.ReadFile("../definition.yaml")
	if err != nil {
		t.Fatal(err)
	}
	f, err := deftest.Parse(string(src))
	if err != nil || f.Suite != 6 || len(conformance.Obligations) != 7 || len(conformance.Guards) != 19 {
		t.Errorf("definition.yaml states suite revision %d (%v) for %d obligations and %d guard cases; revision 6 is 7 and 19",
			f.Suite, err, len(conformance.Obligations), len(conformance.Guards))
	}
}

const stubEnv = "ECHOERS_CONFORMANCE_STUB"

var failLine = regexp.MustCompile(`(?m)^\s+\S+\.go:\d+: (\S+): `)

// A stub that answers "not implemented", as each stub of a fresh template does, fails
// every obligation with exactly one line that starts with its id (07-c4-plugin-sdk.md:1561,
// :1563). The suite runs in a child process, whose failure is the point.
func TestStubFailsOncePerObligation(t *testing.T) {
	if os.Getenv(stubEnv) == "1" {
		conformance.Run(t, contribution(func(*kernel.Context) echoers.Echoer {
			return echoFunc(func(context.Context, string) (string, error) { return "", errors.New("not implemented") })
		}))
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStubFailsOncePerObligation$", "-test.count=1")
	cmd.Env = append(os.Environ(), stubEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the obligations half passed a stub:\n%s", out)
	}
	var got []string
	for _, m := range failLine.FindAllStringSubmatch(string(out), -1) {
		got = append(got, m[1])
	}
	if !slices.Equal(got, conformance.Obligations) {
		t.Fatalf("failure lines name %v, want each of %v once:\n%s", got, conformance.Obligations, out)
	}
}

const unguardedEnv = "ECHOERS_CONFORMANCE_UNGUARDED"

// A dispatcher that keeps every rule of the registry and no part of the owner-side
// guard around a call (07-c4-plugin-sdk.md:520, M2) fails the guard half on the case
// of each part, with one line each: the lease on the contribution's fiber, the
// deadline, the cap, the breaker and the fallback (ADR-063 decision 14), and on the three
// cases that need a breaker to open, guard-cancelled from revision 5, whose failures with
// a cancelled call between each two open none, and guard-waiter and guard-row of revision
// 3. The suite runs in a child process, whose failure is the point.
func TestUnguardedDispatcherFailsTheGuardHalf(t *testing.T) {
	if os.Getenv(unguardedEnv) == "1" {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Dispatcher(root.Plugin(unguarded, nil)), root
		})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestUnguardedDispatcherFailsTheGuardHalf$", "-test.count=1")
	cmd.Env = append(os.Environ(), unguardedEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the guard half passed a dispatcher with no guard:\n%s", out)
	}
	var got []string
	for _, m := range failLine.FindAllStringSubmatch(string(out), -1) {
		got = append(got, m[1])
	}
	want := []string{"echoers/guard-lease", "echoers/guard-deadline", "echoers/guard-cap", "echoers/guard-breaker", "echoers/guard-fallback",
		"echoers/guard-cancelled", "echoers/guard-waiter", "echoers/guard-row", "echoers/guard-per-tenant"}
	if !slices.Equal(got, want) {
		t.Fatalf("failure lines name %v, want %v:\n%s", got, want, out)
	}
}

// unguarded provides echoers.Key with a registry per activation that calls
// an echoer with the caller's context and nothing around the call.
var unguarded = kernel.Define(kernel.Plugin{ID: "test/unguarded", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Provides: []kernel.AnyKey{echoers.Key},
	Apply: func(c *kernel.Context, _ any) error {
		return echoers.Key.Provide(c, &unguardedRegistry{newFiled(c, tenants.Key.Of(c))})
	}})

// entry is a contribution of a filed: with where names the node that registered it and with
// act its activation.
type entry struct {
	x          echoers.Echoer
	where, act string
}

// filed keeps every rule of the registry but those of a call.
type filed struct {
	act  *kernel.Context
	regs *tenants.Table[entry]
}

// noComposition is a composition with no generation.
type noComposition struct{ composition.Reader }

func (noComposition) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{}, false
}

func newFiled(c *kernel.Context, t tenants.Tenants) filed {
	return filed{act: c, regs: tenants.NewTable[entry](c, echoers.Key, t, noComposition{})}
}

func (r filed) Register(c *kernel.Context, name string, x echoers.Echoer) error {
	leave, ok := r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	return c.Effect(echoers.Label(name), func() (kernel.Disposer, error) {
		d, err := r.regs.Add(c, name, entry{x: x, where: fmt.Sprintf("%p", c), act: fmt.Sprintf("%p", c.Std())})
		if errors.Is(err, tenants.ErrName) {
			err = echoers.ErrName
		}
		return d, err
	})
}

// find returns what a call under ctx reaches.
func (r filed) find(ctx context.Context, name string) (tenants.Entry[entry], error) {
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return r.regs.LookupProcess(name)
	}
	return r.regs.Lookup(ctx, name)
}

func (r filed) Inventory() (names []string) {
	for _, reg := range r.regs.Inventory() {
		names = append(names, reg.Name)
	}
	return slices.Compact(names)
}

type unguardedRegistry struct{ filed }

func (r *unguardedRegistry) Echo(ctx context.Context, name, msg string) (string, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	e, err := r.find(ctx, name)
	if err != nil {
		return "", echoers.ErrUnknown
	}
	return e.Value.x.Echo(ctx, msg) // no lease, deadline, cap or breaker
}

const flawEnv = "ECHOERS_CONFORMANCE_FLAW"

// The flaws of a guard: each is one departure from what the guard half holds a
// dispatcher to from suite revision 6, and sound is none.
const (
	sound            = "sound"
	countsCancelled  = "counts-cancelled"           // a call that ends with its caller's own context counts towards the breaker
	neverCloses      = "never-closes"               // a trial call that succeeds does not close the breaker
	forgivesDeadline = "forgives-deadline"          // a call that ends at the deadline does not count towards the breaker
	guardPerName     = "guard-per-name"             // each name has a guard of its own, where a row has one
	guardPerContext  = "guard-per-context"          // each context node that registered names has a guard, where the row's activation has one
	capPerName       = "cap-per-name"               // the breaker is the row's and each name has a cap of its own
	countsInFlight   = "counts-cancelled-in-flight" // a call whose caller cancels it in flight counts towards the breaker
	deadlineIfNone   = "deadline-if-none"           // the deadline is set only on a call whose caller set none
	keepsPlace       = "keeps-place"                // a call that fails keeps its place under the cap
	countsWithheld   = "counts-withheld"            // a call withheld at the cap counts towards the breaker
	restCloses       = "rest-closes"                // an open breaker closes when its rest ends, and every call is made
	notInARow        = "not-in-a-row"               // a success while the breaker is closed does not end a run of failures
	cancelledEnds    = "cancelled-ends-run"         // a call that ends with its caller's own context ends a run of failures
	oneForAll        = "one-guard-for-all-tenants"  // the cap and the breaker of a row are those of every tenant
	ignoresSwitch    = "ignores-the-switch"         // a row that is disabled for a tenant is called for it
	fallsThrough     = "falls-through"              // a call that finds nothing for its tenant takes the contribution of process scope
)

// A dispatcher that keeps the owner-side guard with one flaw fails the guard half on the
// cases of that flaw, with one line each, and on no other; the same dispatcher with no
// flaw passes. The suite runs in a child process, whose failure is the point.
func TestAFlawedGuardFailsItsCase(t *testing.T) {
	if f := os.Getenv(flawEnv); f != "" {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Dispatcher(root.Plugin(flawed(f), nil)), root
		})
		return
	}
	row := []string{"echoers/guard-cap", "echoers/guard-row"}
	wants := map[string][]string{sound: nil, countsCancelled: {"echoers/guard-cancelled"}, neverCloses: {"echoers/guard-breaker"},
		forgivesDeadline: {"echoers/guard-waiter"}, guardPerName: row, guardPerContext: row, capPerName: {"echoers/guard-cap"},
		countsInFlight: {"echoers/guard-cancelled"}, deadlineIfNone: {"echoers/guard-deadline"},
		keepsPlace: {"echoers/guard-breaker", "echoers/guard-row"}, countsWithheld: {"echoers/guard-cap"}, restCloses: {"echoers/guard-breaker"},
		notInARow: {"echoers/guard-row"}, cancelledEnds: {"echoers/guard-cancelled"},
		oneForAll: {"echoers/guard-per-tenant"}, ignoresSwitch: {"echoers/guard-disabled-for-tenant"},
		fallsThrough: {"echoers/guard-two-tenants", "echoers/guard-disabled-for-tenant"}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for f, want := range wants {
		wg.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestAFlawedGuardFailsItsCase$", "-test.count=1")
			cmd.Env = append(os.Environ(), flawEnv+"="+f)
			out, err := cmd.CombinedOutput()
			var got []string
			for _, m := range failLine.FindAllStringSubmatch(string(out), -1) {
				got = append(got, m[1])
			}
			mu.Lock()
			defer mu.Unlock()
			if (err == nil) != (want == nil) || !slices.Equal(got, want) {
				t.Errorf("a guard that is %s: the suite ended with %v and its failure lines name %v, want %v:\n%s", f, err, got, want, out)
			}
		})
	}
	wg.Wait()
}

// flawed provides echoers.Key with a registry per activation that keeps every rule of
// the registry and the owner-side guard, per row, with the one flaw named.
func flawed(flaw string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/flawed", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Provides: []kernel.AnyKey{echoers.Key},
		Apply: func(c *kernel.Context, _ any) error {
			t := tenants.Key.Of(c)
			if flaw == ignoresSwitch {
				t = everyRow{t}
			}
			return echoers.Key.Provide(c, &flawedRegistry{filed: newFiled(c, t), flaw: flaw, guards: map[string]*flawedGuard{}})
		}})
}

// everyRow is a directory for which each row is enabled for every tenant.
type everyRow struct{ tenants.Tenants }

func (everyRow) Enabled(context.Context, string) bool         { return true }
func (everyRow) Switch(context.Context, string) (bool, error) { return true, nil }

// The limits of the flawed guard. Its rest is long enough that a case reads an open
// breaker as open within it.
const (
	flawedDeadline = 200 * time.Millisecond
	flawedInFlight = 4
	flawedBreak    = 3
	flawedRest     = 300 * time.Millisecond
)

// flawedGuard is the guard of a row for one tenant. As in sdk/guard, opened counts how often its
// breaker opened, and a call admitted before it last opened says nothing of the row:
// only a trial closes it.
type flawedGuard struct {
	flying, failed, opened int
	until                  time.Time
}

type flawedRegistry struct {
	filed
	flaw   string
	mu     sync.Mutex
	guards map[string]*flawedGuard
}

// guard returns the guard of key, with r.mu held.
func (r *flawedRegistry) guard(key string) *flawedGuard {
	if r.guards[key] == nil {
		r.guards[key] = &flawedGuard{}
	}
	return r.guards[key]
}

func (r *flawedRegistry) Echo(ctx context.Context, name, msg string) (string, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	e, err := r.find(ctx, name)
	if err != nil && r.flaw == fallsThrough {
		e, err = r.regs.LookupProcess(name)
	}
	if err != nil {
		return "", echoers.ErrUnknown
	}
	h, _ := tenants.FromContext(ctx)
	key := h.Tenant() + "/" + cmp.Or(e.Row, e.Value.act)
	switch r.flaw {
	case guardPerName:
		key = h.Tenant() + "/" + name
	case guardPerContext:
		key = h.Tenant() + "/" + e.Value.where
	case oneForAll:
		key = cmp.Or(e.Row, e.Value.act)
	}
	r.mu.Lock()
	g, now := r.guard(key), time.Now()
	flying := &g.flying
	if r.flaw == capPerName {
		flying = &r.guard("the cap of " + h.Tenant() + "/" + name).flying
	}
	if r.flaw == restCloses && g.failed >= flawedBreak && !now.Before(g.until) {
		g.failed = 0
	}
	withheld := *flying == flawedInFlight || g.failed >= flawedBreak && now.Before(g.until)
	if withheld && r.flaw == countsWithheld && *flying == flawedInFlight {
		g.fail(now)
	}
	epoch := g.opened
	if !withheld {
		*flying++
		g.until = now.Add(flawedRest)
	}
	r.mu.Unlock()
	if withheld {
		return msg, nil // the fallback
	}
	out, made, early := "", false, ctx.Err() != nil
	err = echoers.ErrUnknown
	if done, ok := e.Enter(); ok {
		within, cancel := context.WithTimeout(ctx, flawedDeadline)
		if _, set := ctx.Deadline(); set && r.flaw == deadlineIfNone {
			cancel()
			within, cancel = context.WithCancel(ctx)
		}
		out, err = e.Value.x.Echo(within, msg)
		made = true
		cancel()
		done()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !(r.flaw == keepsPlace && err != nil && ctx.Err() == nil) {
		*flying--
	}
	counts := (ctx.Err() == nil || r.flaw == countsCancelled || r.flaw == countsInFlight && !early) &&
		!(r.flaw == forgivesDeadline && errors.Is(err, context.DeadlineExceeded))
	open := g.failed >= flawedBreak
	switch {
	case !made, epoch != g.opened:
	case (err == nil || r.flaw == cancelledEnds && ctx.Err() != nil) && !(r.flaw == neverCloses && open) && !(r.flaw == notInARow && !open):
		g.failed = 0
	case err != nil && counts:
		g.fail(time.Now())
	}
	return out, err
}

// fail counts a failure of the row at now: the breaker rests from now, and opens at the
// failure that reaches flawedBreak.
func (g *flawedGuard) fail(now time.Time) {
	if g.failed++; g.failed == flawedBreak {
		g.opened++
	}
	g.until = now.Add(flawedRest)
}
