// SPDX-License-Identifier: Apache-2.0

package reloadsocket

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/cycle"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const ledger = "acme/ledger"

// The lines of the wire, as ADR-062 decision 29 writes them.
func askPurge(scope string) string { return `{"v":1,"op":"purge","scope":"` + scope + `"}` + "\n" }

func purged(scope, namespaces string) string {
	return `{"v":1,"purged":{"scope":"` + scope + `","namespaces":[` + namespaces + `]}}`
}

// answers sends line and wants the one line want, after which the row closes.
func (w *world) answers(line, want string) {
	w.t.Helper()
	c := w.dial().send(line)
	if got, err := c.r.ReadString('\n'); err != nil || got != want+"\n" {
		w.t.Errorf("%s answers %q, %v; want %s", line, got, err, want)
	}
	c.closed()
}

// durable mounts the fake of durable, whose reconcilers of the kinds kv and blob call
// purge, and returns it with its fiber.
func (w *world) durable(purge func(ctx context.Context, kind durable.Kind, scope string) error) (*durablefake.Fake, *kernel.Fiber) {
	w.t.Helper()
	f, p := durablefake.New()
	fiber := w.root.Plugin(p, nil)
	w.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/stores", Inject: []kernel.Dep{kernel.Need(durable.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			var errs []error
			for _, k := range []durable.Kind{durable.KindKV, durable.KindBlob} {
				errs = append(errs, durable.Key.Of(c).Declare(c, k, func(ctx context.Context, op durable.Operation, scope string) error {
					if op != durable.OpPurge {
						return nil
					}
					return purge(ctx, k, scope)
				}))
			}
			return errors.Join(errs...)
		}}), nil)
	w.settle()
	return f, fiber
}

func (w *world) settle() {
	w.t.Helper()
	if err := w.root.Settle(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

// removed composes a row of ledger with the kinds and takes it away again, so that its
// namespaces stay on record.
func removed(t *testing.T, f *durablefake.Fake, kinds ...durable.Kind) {
	t.Helper()
	row := durablefake.Row{ID: "ledger", Plugin: ledger, Kinds: kinds}
	if err := errors.Join(f.Compose(t.Context(), row), f.Compose(t.Context())); err != nil {
		t.Fatal(err)
	}
}

const both = `{"kind":"blob","name":"acme/ledger"},{"kind":"kv","name":"acme/ledger"}`

// purge runs durablePurge for the scope of the request and the tenant default, and answers
// in one line what it dropped, and with an empty list a scope with nothing on record. It
// submits nothing (ADR-062 decision 29; ADR-064 decision 32).
func TestPurgeOverTheSocket(t *testing.T) {
	w := newWorld(t)
	w.serve(short)
	var calls []string
	f, _ := w.durable(func(ctx context.Context, kind durable.Kind, scope string) error {
		h, _ := tenants.FromContext(ctx)
		calls = append(calls, string(kind)+" "+scope+" "+h.Tenant())
		return nil
	})
	removed(t, f, durable.KindKV, durable.KindBlob)
	w.answers(askPurge(ledger), purged(ledger, both))
	if want := []string{"blob acme/ledger default", "kv acme/ledger default"}; !slices.Equal(calls, want) {
		t.Errorf("the reconcilers were called with %q, want %q", calls, want)
	}
	w.answers(askPurge(ledger), purged(ledger, ""))
	w.answers(askPurge("acme/mistyped"), purged("acme/mistyped", ""))

	// A plugin id has at most 257 bytes.
	longest := strings.Repeat("o", 128) + "/" + strings.Repeat("n", 128)
	w.answers(askPurge(longest), purged(longest, ""))
	called := len(calls)
	for _, bad := range []string{`{"v":1,"op":"purge"}`, `{"v":1,"op":"purge","scope":""}`, strings.TrimSpace(askPurge(longest + "n")),
		`{"v":1,"op":"purge","scope":"acme/ledger","command":"plugin remove"}`, `{"v":1,"op":"purge","scope":"acme/ledger","id":7}`} {
		w.dial().send(bad+"\n").refused("request", "purge takes a scope")
	}
	if len(calls) != called || len(w.rl.Submissions()) != 0 {
		t.Errorf("a refused purge called %q, and the purges submitted %v", calls[called:], w.rl.Submissions())
	}
}

// With no durable row the row is ACTIVE, serves its other requests and answers unavailable
// to purge; it serves purge while a durable row does.
func TestPurgeWithoutDurable(t *testing.T) {
	w := newWorld(t)
	w.serve(short)
	w.dial().send(askPurge(ledger)).refused("unavailable", "no durable row serves this process")
	w.dial().send(submitEnable).result("passed")
	_, fiber := w.durable(func(context.Context, durable.Kind, string) error { return nil })
	w.answers(askPurge(ledger), purged(ledger, ""))
	if err := errors.Join(fiber.Dispose(t.Context()), fiber.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.dial().send(askPurge(ledger)).refused("unavailable", "no durable row serves this process")
}

// A refusal of durable has its cause and names the rows or the kind, or says why it does not
// lead, which is not the answer of a process without a durable row; and any other failure
// has none, after which the same request finishes the purge.
func TestPurgeCauses(t *testing.T) {
	w := newWorld(t)
	w.serve(short)
	var fail error
	f, _ := w.durable(func(context.Context, durable.Kind, string) error { return fail })
	if err := f.Compose(t.Context(), durablefake.Row{ID: "books", Plugin: ledger, Kinds: []durable.Kind{durable.KindKV, durable.KindBlob}, Unmounted: true}); err != nil {
		t.Fatal(err)
	}
	w.dial().send(askPurge(ledger)).refused("in-use", "row books")
	removed(t, f, durable.KindKV, durable.KindBlob, durable.KindSecrets)
	w.dial().send(askPurge(ledger)).refused("no-reconciler", "kind secrets of acme/ledger")

	f, _ = func() (*durablefake.Fake, *kernel.Fiber) { // a leader whose registry holds no kind secrets
		w = newWorld(t)
		w.serve(short)
		return w.durable(func(context.Context, durable.Kind, string) error { return fail })
	}()
	removed(t, f, durable.KindKV, durable.KindBlob)
	fail = errors.New("the store is away")
	c := w.dial().send(askPurge(ledger))
	if r := c.reply(); r.Error == nil || len(r.Error.Causes) != 0 || !strings.Contains(r.Error.Text, "the store is away") {
		t.Errorf("a purge that failed answers %+v, want its text and no cause", r)
	}
	c.closed()
	fail = fmt.Errorf("%w: the database is away", durable.ErrNotLeading)
	w.dial().send(askPurge(ledger)).refused("unavailable", "the database is away")
	fail = nil
	w.answers(askPurge(ledger), purged(ledger, both))
}

// A client that goes away does not stop its purge, as it does not stop a submission
// (ADR-062 decision 29).
func TestPurgeGoesOnWhenTheClientLeaves(t *testing.T) {
	w := newWorld(t)
	w.serve(short)
	began, release, ended := make(chan struct{}, 4), make(chan struct{}), make(chan error, 4)
	f, _ := w.durable(func(ctx context.Context, _ durable.Kind, _ string) error {
		began <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		ended <- ctx.Err()
		return ctx.Err()
	})
	removed(t, f, durable.KindKV)
	c := w.dial().send(askPurge(ledger))
	wait(t, began)
	_ = c.conn.Close()
	select {
	case err := <-ended:
		t.Fatalf("the purge ended with its client: %v", err)
	case <-time.After(10 * short.notice):
	}
	close(release)
	for range 2 { // the kinds blob and kv
		if err := <-ended; err != nil {
			t.Errorf("a reconciler of a purge whose client left: %v", err)
		}
	}
	w.answers(askPurge(ledger), purged(ledger, "")) // it waits for the first, which finished
}

// The unload of the row ends the purge that it runs, and does not wait for the store.
func TestPurgeEndsWithTheRow(t *testing.T) {
	w := newWorld(t, kerneltest.WithDeadlines(10*time.Second, time.Second, 10*time.Second))
	row := w.serve(short)
	began := make(chan struct{}, 4)
	f, _ := w.durable(func(ctx context.Context, _ durable.Kind, _ string) error {
		began <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	removed(t, f, durable.KindKV)
	c := w.dial().send(askPurge(ledger))
	wait(t, began)
	if err := errors.Join(row.Dispose(t.Context()), row.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	if st, _ := row.State(t.Context()); st != kernel.Disposed {
		t.Errorf("row is %s, want DISPOSED", st)
	}
	// The row closes the connection as it unloads, before or after the line of an error with
	// no cause; neither says that the scope is purged.
	if line, err := c.r.ReadBytes('\n'); err == nil {
		if r, err := reload.DecodeReply(line); err != nil || r.Error == nil || len(r.Error.Causes) != 0 {
			t.Errorf("a purge that the unload ended answers %s, %v; want an error with no cause or none", line, err)
		}
		c.closed()
	}
}

// The generated cycle test mounts the row without durable; this one with it (ADR-062
// decision 29).
func TestCycleWithDurable(t *testing.T) {
	l, lp := launchfake.New()
	r, rp := reloadfake.New()
	d, dp := durablefake.New()
	cycle.Run(t, New(), map[string]any{"dir": "testdata/run"}, nil, cycle.Fake{Plugin: lp, Inventory: l.Inventory},
		cycle.Fake{Plugin: rp, Inventory: r.Inventory}, cycle.Fake{Plugin: dp, Inventory: d.Inventory})
}

func wait(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatal("no reconciler was called within 10s")
	}
}
