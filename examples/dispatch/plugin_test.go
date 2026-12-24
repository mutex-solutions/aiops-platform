// SPDX-License-Identifier: Apache-2.0

package dispatch_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/examples/dispatch"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	echoconf "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	stampconf "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The config is the four limits of the guard, each positive, and nothing else.
func TestConfigIsChecked(t *testing.T) {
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
}

// limits is the config of the suites' mounts: a deadline and a rest short enough for
// the cases that wait for each. No case depends on either value.
var limits = map[string]any{"deadline": "100ms", "rest": "50ms"}

// The dispatcher passes the guard half of the echoers suite.
func TestEchoersGuard(t *testing.T) { echoconf.Run(t, MountEchoers) }

// MountEchoers mounts the dispatcher on a root of its own for the suite of echoers, as step 5 of plugin
// check does.
func MountEchoers(t *testing.T) (echoconf.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp)
	return echoconf.Dispatcher(root.Plugin(dispatch.Plugin, limits)), root
}

// The dispatcher passes the guard half of the stampers suite.
func TestStampersGuard(t *testing.T) { stampconf.Run(t, MountStampers) }

// MountStampers mounts the dispatcher on a root of its own for the suite of stampers, as step 5 of plugin
// check does.
func MountStampers(t *testing.T) (stampconf.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp)
	return stampconf.Dispatcher(root.Plugin(dispatch.Plugin, limits)), root
}

// A breaker that opens is in the log with the registry, the row that the loader names and the
// tenant (07-c4-plugin-sdk.md:1200, "the dispatcher falls back and the timeline says so"; the
// failure matrix reads the word breaker in the output, test/failure-matrix/matrix.yaml).
func TestABreakerThatOpensIsLogged(t *testing.T) {
	var out logs
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&out, nil) }))
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp, tenantsfake.Plugin)
	if err := root.Plugin(dispatch.Plugin, map[string]any{"breakAfter": int64(1)}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reg echoers.Registry
	row := root.Context().Intercept(composition.Key, composition.RowInfo{ID: "pack:mail"})
	if err := row.Plugin(kernel.Define(kernel.Plugin{ID: "test/down", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = echoers.Key.Of(c); return reg.Register(c, "mail", down{}) }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Echo(tenantsfake.As(t.Context(), "acme"), "mail", "hi"); err != errDown {
		t.Fatalf("Echo of a failing echoer = %v, want its error", err)
	}
	for _, part := range []string{"level=WARN", "breaker of a row opened", "registry=echoers", "tenant=acme", "row=pack:mail", "name=mail", "error=down"} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("the log does not say %q:\n%s", part, out.String())
		}
	}
}

// The row waits for a provider of tenants. Then a call for a tenant that the directory holds and
// one with no tenant are served, and one for a tenant that it does not hold is refused.
func TestACallIsForATenantOfTheDirectoryOrForNone(t *testing.T) {
	root := kerneltest.New(t)
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp)
	row := root.Plugin(dispatch.Plugin, nil)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := row.State(t.Context()); st != kernel.Pending || err != nil {
		t.Errorf("with no provider of tenants the row is %s, %v; want PENDING", st, err)
	}
	var reg echoers.Registry
	kerneltest.Mount(root, tenantsfake.Plugin)
	if err := row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/upper", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = echoers.Key.Of(c); return reg.Register(c, "up", upper{}) }}))
	for name, ctx := range map[string]context.Context{"acme": tenantsfake.As(t.Context(), "acme"), "no tenant": t.Context()} {
		if r, err := reg.Echo(ctx, "up", "hi"); r != "up:hi" || err != nil {
			t.Errorf("Echo for %s = %q, %v; want its answer", name, r, err)
		}
	}
	if r, err := reg.Echo(tenantsfake.As(t.Context(), "nobody"), "up", "hi"); !errors.Is(err, echoers.ErrUnknown) {
		t.Errorf("Echo for a tenant that is not there = %q, %v; want ErrUnknown", r, err)
	}
}

// A call that hangs keeps neither its contribution nor the dispatcher from unloading, however long
// the deadline of the row is: each waits for it, and one that is still there at its drain deadline
// has the process replaced.
func TestACallThatHangsEndsWithItsFibers(t *testing.T) {
	for i, what := range []string{"the dispatcher", "the echoer"} {
		var reg echoers.Registry
		root, h := kerneltest.New(t), hangs{make(chan struct{})}
		_, comp := compositionfake.New()
		kerneltest.Mount(root, comp, tenantsfake.Plugin)
		fibers := []*kernel.Fiber{root.Plugin(dispatch.Plugin, map[string]any{"deadline": "30s"}), root.Plugin(kernel.Define(kernel.Plugin{ID: "test/hangs", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
			Apply: func(c *kernel.Context, _ any) error { reg = echoers.Key.Of(c); return reg.Register(c, "hangs", h) }}), nil)}
		for _, f := range fibers {
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		answer := make(chan error, 1)
		go func() { _, err := reg.Echo(t.Context(), "hangs", "hi"); answer <- err }()
		<-h.entered
		begun := time.Now()
		if err := errors.Join(fibers[i].Dispose(t.Context()), fibers[i].Await(t.Context())); err != nil {
			t.Errorf("%s unloads with %v", what, err)
		}
		if err := <-answer; !errors.Is(err, guard.ErrLeaving) || time.Since(begun) > 8*time.Second {
			t.Errorf("%s unloads: the call that hung = %v after %s, want guard.ErrLeaving within a few seconds", what, err, time.Since(begun))
		}
	}
}

// hangs is an echoer that waits for the end of its context.
type hangs struct{ entered chan struct{} }

func (h hangs) Echo(ctx context.Context, _ string) (string, error) {
	close(h.entered)
	<-ctx.Done()
	return "", ctx.Err()
}

var errDown = errors.New("down")

type down struct{}

func (down) Echo(context.Context, string) (string, error) { return "", errDown }

type upper struct{}

func (upper) Echo(_ context.Context, msg string) (string, error) { return "up:" + msg, nil }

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

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A call for a tenant asks first whether the tree of the tenant is mounted, where the composition
// has tenant-trees, and is refused while it is not, also where the process has a contribution of
// that name. A call with no tenant reaches the process as before.
func TestACallForATenantWaitsForItsTree(t *testing.T) {
	root := kerneltest.New(t)
	_, comp := compositionfake.New()
	trees, tp := treesfake.New()
	kerneltest.Mount(root, comp, tenantsfake.Plugin, tp, dispatch.Plugin)
	var reg echoers.Registry
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/upper", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = echoers.Key.Of(c); return reg.Register(c, "up", upper{}) }}))
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	acme := tenantsfake.As(t.Context(), "acme")
	for _, mounted := range []bool{false, true} {
		trees.Set("acme", mounted)
		switch r, err := reg.Echo(acme, "up", "hi"); {
		case mounted && (r != "up:hi" || err != nil):
			t.Errorf("Echo with the tree of the tenant = %q, %v", r, err)
		case !mounted && (!errors.Is(err, echoers.ErrUnknown) || !errors.Is(err, tenanttrees.ErrNoTree)):
			t.Errorf("Echo with no tree of the tenant = %q, %v; want ErrUnknown and ErrNoTree", r, err)
		}
		if r, err := reg.Echo(t.Context(), "up", "hi"); r != "up:hi" || err != nil {
			t.Errorf("Echo with no tenant = %q, %v", r, err)
		}
	}
}
