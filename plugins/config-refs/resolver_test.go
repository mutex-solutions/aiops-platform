// SPDX-License-Identifier: Apache-2.0

package configrefs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	refsdef "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// secretWorld is a root with config-refs, whose recheck reaches the kernel as the
// launcher's does and whose file root holds the file a.
type secretWorld struct {
	root *kernel.Root
	mu   sync.Mutex
	asks []string // the keys that config-refs asked to check again
}

func newSecretWorld(t *testing.T) *secretWorld {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("file-value"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &secretWorld{root: kerneltest.New(t)}
	l, lp := fake.New()
	l.Flags = map[string]string{"refs-dir": dir}
	l.AvailabilityRecheckFn = func(k kernel.AnyKey) error {
		w.mu.Lock()
		w.asks = append(w.asks, k.Name())
		w.mu.Unlock()
		return w.root.Notify(context.Background(), k)
	}
	kerneltest.Mount(w.root, lp)
	if err := w.root.Plugin(configrefs.Plugin, map[string]any{"maxFileBytes": int64(64)}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return w
}

// row mounts a row that needs configRefsReady, as the launcher makes one, with the
// intercept of a row that waits for the resolver when wait is set.
func (w *secretWorld) row(t *testing.T, wait bool, cfg any) (*target, *kernel.Fiber) {
	t.Helper()
	g := &target{}
	p := g.plugin()
	p.Inject = []kernel.Dep{kernel.Need(configrefs.ReadyKey)}
	c := w.root.Context()
	if wait {
		c = c.Intercept(configrefs.ReadyKey, configrefs.Wait{Secret: true})
	}
	f := c.Plugin(p, cfg)
	_ = w.root.Settle(t.Context()) // the error of a row that failed is the caller's to read
	return g, f
}

// resolver mounts a plugin that registers r, and returns its fiber once it is ACTIVE.
func (w *secretWorld) resolver(t *testing.T, r refsdef.Resolve) *kernel.Fiber {
	t.Helper()
	f := w.root.Plugin(kernel.Define(kernel.Plugin{ID: "t/secrets", Inject: []kernel.Dep{kernel.Need(refsdef.ResolversKey)},
		Apply: func(c *kernel.Context, _ any) error { return refsdef.ResolversKey.Of(c).Register(c, "secret", r) }}), nil)
	if err := w.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.State(t.Context()); st != kernel.Active {
		t.Fatalf("the resolver's row is %s, want ACTIVE", st)
	}
	return f
}

func (w *secretWorld) state(t *testing.T, f *kernel.Fiber, want kernel.State) {
	t.Helper()
	if st, _ := f.State(t.Context()); st != want {
		t.Fatalf("the row is %s, want %s", st, want)
	}
}

// rowRef is a secret reference as the launcher leaves it in a row's config: with the
// entry of the row.
func (w *secretWorld) rowRef(t *testing.T, name string) launch.Ref {
	t.Helper()
	return launch.Ref{Scheme: "secret", Name: name, Entry: entryOf(t, w.root), Origin: "acme/pack"}
}

// entryOf is the entry of a plugin that it mounts on root.
func entryOf(t *testing.T, root *kernel.Root) (entry kernel.Entry) {
	t.Helper()
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "t/entry", Apply: func(c *kernel.Context, _ any) error {
		entry, _ = kernel.EntryOf(c)
		return nil
	}}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return entry
}

func held(_ context.Context, _ kernel.Entry, _, name string) (string, error) {
	return "value-of-" + name, nil
}

// A row that the launcher marked waits for the resolver of secret references, and is
// ACTIVE with the resolved value once one registers, with no other event (ADR-064
// decision 38). It keeps running while the resolver's row is away.
func TestRowWaitsForTheResolver(t *testing.T) {
	w := newSecretWorld(t)
	g, row := w.row(t, true, map[string]any{"password": w.rowRef(t, "db")})
	w.state(t, row, kernel.Pending)
	if g.got.Load() != nil {
		t.Fatal("the row was applied before a resolver registered")
	}
	f := w.resolver(t, held)
	w.state(t, row, kernel.Active)
	if got := g.config().(map[string]any)["password"]; got != "value-of-db" {
		t.Errorf("password = %v, want the resolver's value", got)
	}
	if err := errors.Join(f.Dispose(t.Context()), w.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	w.state(t, row, kernel.Active)
	// A row that mounts meanwhile waits for the next one.
	_, late := w.row(t, true, map[string]any{"password": w.rowRef(t, "db")})
	w.state(t, late, kernel.Pending)
	w.resolver(t, held)
	w.state(t, late, kernel.Active)
}

// A row whose references are all of other schemes needs no resolver: the rows that a
// resolver needs hold file references, and would wait for themselves.
func TestRowWithAFileReferenceDoesNotWait(t *testing.T) {
	w := newSecretWorld(t)
	g, row := w.row(t, false, map[string]any{"a": ref("file", "a")})
	w.state(t, row, kernel.Active)
	if got := g.config().(map[string]any)["a"]; got != "file-value" {
		t.Errorf("a = %v", got)
	}
}

// The unload of the resolver's row ends a resolve that waits for its store. The row that
// asked fails for the lack of a resolver, which restart-policy mends, and not for the store;
// one that mounts while the resolver leaves waits for the next.
func TestAResolverThatLeavesIsNoStoreThatFails(t *testing.T) {
	w := newSecretWorld(t)
	in, ended, let := make(chan struct{}), make(chan struct{}), make(chan struct{})
	f := w.resolver(t, func(ctx context.Context, _ kernel.Entry, _, _ string) (string, error) {
		close(in)
		<-ctx.Done()
		close(ended)
		<-let
		return "", ctx.Err()
	})
	ref := w.rowRef(t, "db")
	mount := func() chan *kernel.Fiber {
		row := make(chan *kernel.Fiber, 1)
		go func() { _, f := w.row(t, true, map[string]any{"password": ref}); row <- f }()
		return row
	}
	first := mount()
	<-in
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the resolve does not end with the row of the resolver")
	}
	late := mount()
	time.Sleep(50 * time.Millisecond) // its check runs while the resolver leaves
	close(let)
	row := <-first
	w.state(t, row, kernel.Failed)
	if err := row.Await(t.Context()); !errors.Is(err, refsdef.ErrUnresolved) || !strings.Contains(err.Error(), "no resolver of `secret` is ACTIVE") || strings.Contains(err.Error(), "store") {
		t.Errorf("the row failed with %v; want the lack of a resolver", err)
	}
	if err := row.Dispose(t.Context()); err != nil { // Settle reports a row that failed
		t.Fatal(err)
	}
	row = <-late
	w.state(t, row, kernel.Pending)
	w.resolver(t, held)
	w.state(t, row, kernel.Active)
}

// Register asks for the check of configRefsReady again, once, when the resolver answers
// already; the end of the resolver's fiber asks for none.
func TestRegisterRechecksReady(t *testing.T) {
	w := newSecretWorld(t)
	f := w.resolver(t, held)
	if err := errors.Join(f.Dispose(t.Context()), w.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Equal(w.asks, []string{configrefs.ReadyKey.Name()}) {
		t.Errorf("the keys asked again are %v, want configRefsReady once", w.asks)
	}
}

// The error of a reference that a resolver does not resolve says why and holds no value,
// whatever the resolver returns beside its error; a panic is such an error.
func TestSecretErrorHoldsNoValue(t *testing.T) {
	errStore := errors.New("connection refused")
	w := newSecretWorld(t)
	w.resolver(t, func(_ context.Context, _ kernel.Entry, _, name string) (string, error) {
		switch name {
		case "absent":
			return secretValue, refsdef.ErrUnresolved
		case "panics":
			panic(secretValue)
		}
		return secretValue, errStore
	})
	none := w.rowRef(t, "db")
	none.Entry = kernel.Entry{}
	refused := w.rowRef(t, "db")
	refused.Refused = "the reason of the launcher"
	for _, tc := range []struct {
		ref   launch.Ref
		why   string
		cause error
	}{
		{w.rowRef(t, "absent"), "the row's scope holds no secret of that name", nil},
		{w.rowRef(t, "db"), "the secret store failed: connection refused", errStore},
		{w.rowRef(t, "panics"), "the secret store failed: the resolver panicked", nil},
		{none, "the reference names no row", nil},
		{refused, "the reason of the launcher", nil},
	} {
		g, f := w.row(t, true, map[string]any{"a": tc.ref})
		err := f.Await(t.Context())
		if !errors.Is(err, refsdef.ErrUnresolved) || tc.cause != nil && !errors.Is(err, tc.cause) {
			t.Fatalf("%s: err = %v, want ErrUnresolved and %v", tc.ref.Name, err, tc.cause)
		}
		if msg := err.Error(); !strings.Contains(msg, tc.why) || !strings.Contains(msg, "${secret:"+tc.ref.Name+"}") || strings.Contains(msg, secretValue) {
			t.Errorf("%s: message %q, want %q, the reference and no value", tc.ref.Name, msg, tc.why)
		}
		if g.got.Load() != nil {
			t.Errorf("%s: Apply ran", tc.ref.Name)
		}
	}
}
