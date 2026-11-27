// SPDX-License-Identifier: Apache-2.0

package dispatch_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/examples/dispatch"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	echoconf "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	stampconf "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The config is the four limits of the guard, each positive, and nothing else.
func TestConfigIsChecked(t *testing.T) {
	expectfail.Run(t, "the config of the dispatcher is a stub that nothing checks", func(t testing.TB) {
		if _, err := dispatch.Plugin.Decode(map[string]any{"deadline": "1s", "inFlight": int64(2), "breakAfter": int64(1), "rest": "30s"}); err != nil {
			t.Errorf("a good config: %v", err)
		}
		for _, tc := range []struct {
			raw  map[string]any
			want string
		}{
			{map[string]any{"color": "red"}, "invalid config: config.color: unknown field"},
			{map[string]any{"deadline": "0s"}, "invalid config: deadline is not positive"},
			{map[string]any{"inFlight": int64(0)}, "invalid config: inFlight is not positive"},
			{map[string]any{"breakAfter": int64(-1)}, "invalid config: breakAfter is not positive"},
			{map[string]any{"rest": "-1s"}, "invalid config: rest is not positive"},
		} {
			if _, err := dispatch.Plugin.Decode(tc.raw); err == nil || err.Error() != tc.want {
				t.Errorf("Decode(%v) = %v, want %q", tc.raw, err, tc.want)
			}
		}
		if _, err := plugin.Describe[dispatch.Config](); err != nil {
			t.Error(err)
		}
	})
}

// limits is the config of the suites' mounts: a deadline and a rest short enough for
// the cases that wait for each. No case depends on either value.
var limits = map[string]any{"deadline": "100ms", "rest": "50ms"}

// The dispatcher passes the guard half of the echoers suite.
func TestEchoersGuard(t *testing.T) {
	expectfail.Test(t, "the dispatcher has no deadline, cap, breaker or fallback", func(t *testing.T) { echoconf.Run(t, MountEchoers) })
}

// MountEchoers mounts the dispatcher on a root of its own for the suite of echoers, as step 5 of plugin
// check does.
func MountEchoers(t *testing.T) (echoconf.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return echoconf.Dispatcher(root.Plugin(dispatch.Plugin, limits)), root
}

// The dispatcher passes the guard half of the stampers suite.
func TestStampersGuard(t *testing.T) {
	expectfail.Test(t, "the dispatcher has no deadline, cap, breaker or fallback", func(t *testing.T) { stampconf.Run(t, MountStampers) })
}

// MountStampers mounts the dispatcher on a root of its own for the suite of stampers, as step 5 of plugin
// check does.
func MountStampers(t *testing.T) (stampconf.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return stampconf.Dispatcher(root.Plugin(dispatch.Plugin, limits)), root
}

// flaky is an echoer of the test that fails until ok is set.
type flaky struct{ ok atomic.Bool }

func (f *flaky) Echo(_ context.Context, msg string) (string, error) {
	if f.ok.Load() {
		return "flaky:" + msg, nil
	}
	return "", errors.New("down")
}

// logs is the log of a test, which any goroutine writes.
type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// has reports whether one line of the log holds every part.
func (l *logs) has(parts ...string) bool {
	for line := range strings.SplitSeq(l.String(), "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
			return true
		}
	}
	return false
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// world mounts the dispatcher with cfg and one row, test/flaky, that registers each name
// with an echoer of its own. It returns the registry, the echoers and the log.
func world(t *testing.T, cfg map[string]any, names ...string) (echoers.Registry, map[string]*flaky, *logs) {
	t.Helper()
	out := &logs{}
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(out, nil) }))
	if err := root.Plugin(dispatch.Plugin, cfg).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reg echoers.Registry
	xs := map[string]*flaky{}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/flaky", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg = echoers.Key.Of(c)
			for _, n := range names {
				xs[n] = &flaky{}
				if err := reg.Register(c, n, xs[n]); err != nil {
					return err
				}
			}
			return nil
		}}))
	return reg, xs, out
}

// No caller is told that a breaker opened or closed, so the dispatcher says both in
// its log, with the registry and the name of the call (07-c4-plugin-sdk.md:1200,
// "the dispatcher falls back and the timeline says so"; the failure matrix reads the
// word breaker in the output, test/failure-matrix/matrix.yaml).
func TestBreakerIsLogged(t *testing.T) {
	expectfail.Test(t, "the dispatcher has no breaker", func(t *testing.T) {
		reg, xs, out := world(t, map[string]any{"breakAfter": int64(2), "rest": "1ms"}, "flaky")
		for range 2 {
			if _, err := reg.Echo(t.Context(), "flaky", "hi"); err == nil || err.Error() != "down" {
				t.Fatalf("Echo of a failing echoer = %v, want its error", err)
			}
		}
		if !out.has("level=WARN", "breaker", "opened", "registry=echoers", "name=flaky", "error=down") {
			t.Errorf("after two failed calls in a row the log does not say that the breaker opened:\n%s", out)
		}
		xs["flaky"].ok.Store(true)
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			if r, err := reg.Echo(t.Context(), "flaky", "hi"); r == "flaky:hi" && err == nil {
				break
			} else if r != "hi" || err != nil || time.Now().After(end) {
				t.Fatalf("with the echoer answering again Echo = %q, %v; want the fallback, then the reply of a trial call", r, err)
			}
		}
		if !out.has("level=INFO", "breaker", "closed", "registry=echoers", "name=flaky") {
			t.Errorf("after a trial call succeeded the log does not say that the breaker closed:\n%s", out)
		}
	})
}

// The guard is per row (07-c4-plugin-sdk.md:520): the names one row registered share
// its breaker and its cap, since the row is what fails. The row is the context that
// registered them, the one identity of a fiber a registry holds.
func TestGuardIsPerRow(t *testing.T) {
	expectfail.Test(t, "the dispatcher has no breaker", func(t *testing.T) {
		reg, xs, _ := world(t, map[string]any{"breakAfter": int64(2), "rest": "1h"}, "x", "y")
		xs["y"].ok.Store(true)
		for range 2 {
			if _, err := reg.Echo(t.Context(), "x", "hi"); err == nil {
				t.Fatal("Echo of a failing echoer returned no error")
			}
		}
		if r, err := reg.Echo(t.Context(), "y", "hi"); r != "hi" || err != nil {
			t.Errorf("with the breaker of its row open, Echo(y) = %q, %v; want the fallback hi", r, err)
		}
	})
}
