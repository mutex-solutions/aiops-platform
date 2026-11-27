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
// minor (ADR-060 decision 10). Revision 2 is the five obligations and the thirteen
// guard cases, the last four of them the guard cases of ADR-063 decision 14: a case
// more or less is another revision.
func TestSuiteRevision(t *testing.T) {
	expectfail.Run(t, "definition.yaml states suite revision 1", func(t testing.TB) {
		src, err := os.ReadFile("../definition.yaml")
		if err != nil {
			t.Fatal(err)
		}
		f, err := deftest.Parse(string(src))
		if err != nil || f.Suite != 2 || len(conformance.Obligations) != 5 || len(conformance.Guards) != 13 {
			t.Errorf("definition.yaml states suite revision %d (%v) for %d obligations and %d guard cases; revision 2 is 5 and 13",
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
// deadline, the cap, the breaker and the fallback (ADR-063 decision 14). The suite
// runs in a child process, whose failure is the point.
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
	want := []string{"echoers/guard-lease", "echoers/guard-deadline", "echoers/guard-cap", "echoers/guard-breaker", "echoers/guard-fallback"}
	if !slices.Equal(got, want) || !slices.Equal(conformance.Guards[len(conformance.Guards)-4:], want[1:]) {
		t.Fatalf("failure lines name %v, want %v, whose last four end %v:\n%s", got, want, conformance.Guards, out)
	}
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
