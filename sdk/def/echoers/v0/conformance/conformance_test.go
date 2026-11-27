// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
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
// minor (ADR-060 decision 10). Revision 3 is the five obligations and sixteen guard
// cases: the four guard cases of ADR-063 decision 14, a breaker that stays closed after
// its trial, and the three cases that hold a breaker to what it counts and to its row,
// guard-cancelled, guard-waiter and guard-row. A case more or less is another revision.
func TestSuiteRevision(t *testing.T) {
	expectfail.Run(t, "the suite is at revision 2, with thirteen guard cases", func(t testing.TB) {
		src, err := os.ReadFile("../definition.yaml")
		if err != nil {
			t.Fatal(err)
		}
		f, err := deftest.Parse(string(src))
		if err != nil || f.Suite != 3 || len(conformance.Obligations) != 5 || len(conformance.Guards) != 16 {
			t.Errorf("definition.yaml states suite revision %d (%v) for %d obligations and %d guard cases; revision 3 is 5 and 16",
				f.Suite, err, len(conformance.Obligations), len(conformance.Guards))
		}
	})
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
// deadline, the cap, the breaker and the fallback (ADR-063 decision 14), and on the two
// cases of revision 3 that need a breaker to open, guard-waiter and guard-row. It
// passes guard-cancelled: with no breaker, a cancelled call opens none. The suite runs
// in a child process, whose failure is the point.
func TestUnguardedDispatcherFailsTheGuardHalf(t *testing.T) {
	if os.Getenv(unguardedEnv) == "1" {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Dispatcher(root.Plugin(unguarded, nil)), root
		})
		return
	}
	expectfail.Run(t, "the guard half has no case guard-cancelled, guard-waiter or guard-row", func(t testing.TB) {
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
			"echoers/guard-waiter", "echoers/guard-row"}
		last := append(slices.Clone(want[1:5]), "echoers/guard-cancelled", "echoers/guard-waiter", "echoers/guard-row")
		if !slices.Equal(got, want) || !slices.Equal(conformance.Guards[len(conformance.Guards)-7:], last) {
			t.Fatalf("failure lines name %v, want %v, and the last seven cases of %v are not %v:\n%s", got, want, conformance.Guards, last, out)
		}
	})
}

// unguarded provides echoers.Key with a registry per activation that calls
// an echoer with the caller's context and nothing around the call.
var unguarded = kernel.Define(kernel.Plugin{ID: "test/unguarded", Provides: []kernel.AnyKey{echoers.Key},
	Apply: func(c *kernel.Context, _ any) error {
		return echoers.Key.Provide(c, &unguardedRegistry{act: c, regs: map[string]echoers.Echoer{}})
	}})

type unguardedRegistry struct {
	act  *kernel.Context
	mu   sync.Mutex
	regs map[string]echoers.Echoer
}

func (r *unguardedRegistry) Register(c *kernel.Context, name string, x echoers.Echoer) error {
	leave, ok := r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" {
		return echoers.ErrName
	}
	return c.Effect(echoers.Label(name), func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.regs[name] != nil {
			return nil, echoers.ErrName
		}
		r.regs[name] = x
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.regs, name)
			return nil
		}, nil
	})
}

func (r *unguardedRegistry) Echo(ctx context.Context, name, msg string) (string, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	r.mu.Lock()
	x := r.regs[name]
	r.mu.Unlock()
	if x == nil {
		return "", echoers.ErrUnknown
	}
	return x.Echo(ctx, msg) // no lease, deadline, cap or breaker
}

func (r *unguardedRegistry) Inventory() []string {
	leave, ok := r.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.regs))
}

const flawEnv = "ECHOERS_CONFORMANCE_FLAW"

// The flaws of a guard: each is one departure from what the guard half holds a
// dispatcher to from suite revision 3, and sound is none.
const (
	sound            = "sound"
	countsCancelled  = "counts-cancelled"  // a call that ends with its caller's own context counts towards the breaker
	neverCloses      = "never-closes"      // a trial call that succeeds does not close the breaker
	forgivesDeadline = "forgives-deadline" // a call that ends at the deadline does not count towards the breaker
	guardPerName     = "guard-per-name"    // each name has a guard of its own, where a row has one
)

// A dispatcher that keeps the owner-side guard with one flaw fails the guard half on the
// case of that flaw, with one line, and on no other; the same dispatcher with no flaw
// passes. The suite runs in a child process, whose failure is the point.
func TestAFlawedGuardFailsItsCase(t *testing.T) {
	if f := os.Getenv(flawEnv); f != "" {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			root := kerneltest.New(t)
			return conformance.Dispatcher(root.Plugin(flawed(f), nil)), root
		})
		return
	}
	expectfail.Run(t, "the guard half passes a guard with any of the four flaws", func(t testing.TB) {
		wants := map[string][]string{sound: nil, countsCancelled: {"echoers/guard-cancelled"}, neverCloses: {"echoers/guard-breaker"},
			forgivesDeadline: {"echoers/guard-waiter"}, guardPerName: {"echoers/guard-row"}}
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
	})
}

// flawed provides echoers.Key with a registry per activation that keeps every rule of
// the registry and the owner-side guard, per row, with the one flaw named.
func flawed(flaw string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/flawed", Provides: []kernel.AnyKey{echoers.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return echoers.Key.Provide(c, &flawedRegistry{act: c, flaw: flaw, regs: map[string]*flawedEntry{}})
		}})
}

// The limits of the flawed guard.
const (
	flawedDeadline = 200 * time.Millisecond
	flawedInFlight = 4
	flawedBreak    = 3
	flawedRest     = 50 * time.Millisecond
)

type flawedGuard struct {
	flying, failed int
	until          time.Time
}

type flawedEntry struct {
	c *kernel.Context
	x echoers.Echoer
	g *flawedGuard
}

type flawedRegistry struct {
	act  *kernel.Context
	flaw string
	mu   sync.Mutex
	regs map[string]*flawedEntry
}

func (r *flawedRegistry) Register(c *kernel.Context, name string, x echoers.Echoer) error {
	leave, ok := r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" {
		return echoers.ErrName
	}
	e := &flawedEntry{c: c, x: x, g: &flawedGuard{}}
	return c.Effect(echoers.Label(name), func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.regs[name] != nil {
			return nil, echoers.ErrName
		}
		for _, o := range r.regs {
			if o.c == c && r.flaw != guardPerName {
				e.g = o.g
			}
		}
		r.regs[name] = e
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.regs[name] == e {
				delete(r.regs, name)
			}
			return nil
		}, nil
	})
}

func (r *flawedRegistry) Echo(ctx context.Context, name, msg string) (string, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	r.mu.Lock()
	e := r.regs[name]
	now := time.Now()
	withheld := e != nil && (e.g.flying == flawedInFlight || e.g.failed >= flawedBreak && now.Before(e.g.until))
	if e != nil && !withheld {
		e.g.flying++
		e.g.until = now.Add(flawedRest)
	}
	r.mu.Unlock()
	if e == nil {
		return "", echoers.ErrUnknown
	}
	if withheld {
		return msg, nil // the fallback
	}
	out, err, made := "", echoers.ErrUnknown, false
	if done, ok := e.c.Enter(); ok {
		within, cancel := context.WithTimeout(ctx, flawedDeadline)
		out, err = e.x.Echo(within, msg)
		made = true
		cancel()
		done()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e.g.flying--
	counts := (ctx.Err() == nil || r.flaw == countsCancelled) && !(r.flaw == forgivesDeadline && errors.Is(err, context.DeadlineExceeded))
	switch {
	case !made:
	case err == nil && r.flaw != neverCloses:
		e.g.failed = 0
	case err != nil && counts:
		e.g.failed++
		e.g.until = time.Now().Add(flawedRest)
	}
	return out, err
}

func (r *flawedRegistry) Inventory() []string {
	leave, ok := r.act.Enter()
	if !ok {
		return nil
	}
	defer leave()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.regs))
}
