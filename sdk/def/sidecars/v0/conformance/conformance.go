// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the sidecars definition, revision 2: what every
// provider of sidecars.Key and the fake must do (07-c4-plugin-sdk.md §8.2, T2 "every
// provider and the fake behave the same"). It holds the eight cases of ADR-047
// decision 61 and of the note of 2026-12-05 at decision 67, each named by its number
// there; revision 2 has case 6 hold a name that a report holds as not ready at a lookup
// as well as one whose line left (decision 62; the note of 2026-12-06 at decision 67). The obligations half holds a provider to whom it admits and what it answers:
// cases 1, 2, 3, 5 and 8. The guard half holds it to what it refuses and to its
// release: cases 4, 6 and 7. Each obligation has an id, the first word of its case's
// name.
//
// The suite moves no clock: the waits after which a provider offers an endpoint
// again are cases of the provider. It writes the table of a case through the Lines
// that Mount returns and then asks the kernel for the check, as a test does, with
// Root.Notify of sidecars.Key on the root (ADR-047 decision 67, its note of
// 2026-12-05), except in case 8, where the provider asks. The package imports the
// standard library, sdk/kernel and definitions only.
package conformance

import (
	"errors"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Lines writes the endpoint table of a case while the provider runs: a line of name
// with its address and attempt value, or no line of name.
type Lines interface {
	Set(name, address, attempt string)
	Remove(name string)
}

// Mount mounts a provider of sidecars.Key over an empty table of its own on a root of
// its own, and returns the root, the provider's fiber, ACTIVE, and the lines of its
// table. The provider asks the kernel for the availability check of sidecars with
// Root.Notify of sidecars.Key on that root. The suite mounts its consumers on the root
// and restarts the provider with Update.
type Mount func(t *testing.T) (root *kernel.Root, provider *kernel.Fiber, lines Lines)

// The instances, addresses and attempt values of every case.
const (
	a, b         = "conformance/a", "conformance/b"
	addr1, addr2 = "a.conformance.invalid:7443", "b.conformance.invalid:7443"
	try1, try2   = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
)

// Run runs the suite, each case on a provider and a table of its own.
func Run(t *testing.T, mount Mount) { RunThrough(t, mount, sidecars.Key.Of) }

// RunThrough is Run with the view that of gives a consumer, whose context needs sidecars.Key.
// A test of a bound view runs the suite through it.
func RunThrough(t *testing.T, mount Mount, of func(*kernel.Context) sidecars.Sidecars) {
	rec := deftest.Ran(t, "sidecars", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "sidecars.O1 a consumer whose instance has a line is admitted and looks the line up", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			w := u.waiter(a)
			u.is(w, kernel.Active)
			if e, err := w.endpoint(a); err != nil || e != (sidecars.Endpoint{Address: addr1, Attempt: try1}) {
				t.Errorf("Endpoint(%s) = %+v, %v; want %s and %s", a, e, err, addr1, try1)
			}
		})

		rec.Run(t, "sidecars.O2 a consumer whose instance has no line is PENDING until the check after the line", func(t *testing.T) {
			u := use(t, mount, of)
			w := u.waiter(a)
			u.is(w, kernel.Pending)
			u.lines.Set(a, addr1, try1)
			u.notify()
			u.is(w, kernel.Active)
		})

		rec.Run(t, "sidecars.O3 a report on the line's attempt holds the consumer back until another attempt", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			w := u.waiter(a)
			u.is(w, kernel.Active)
			w.report(a, try1)
			u.notify()
			u.is(w, kernel.Pending)
			u.lines.Set(a, addr1, try2)
			u.notify()
			u.is(w, kernel.Active)
		})

		rec.Run(t, "sidecars.O5 a report on one instance leaves a consumer of another admitted", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			u.lines.Set(b, addr2, try1)
			wa, wb := u.waiter(a), u.waiter(b)
			u.is(wa, kernel.Active)
			u.is(wb, kernel.Active)
			wa.report(a, try1)
			u.notify()
			u.is(wa, kernel.Pending)
			u.is(wb, kernel.Active)
		})

		rec.Run(t, "sidecars.O8 a line that leaves between the check and Apply leaves the consumer PENDING", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			var got atomic.Value
			f := u.root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/loses-its-line",
				Inject: []kernel.Dep{kernel.NeedWith(sidecars.Key, sidecars.Instances{a})},
				Apply: func(c *kernel.Context, _ any) error {
					u.lines.Remove(a)
					_, err := of(c).Endpoint(a)
					got.Store(errBox{err})
					if errors.Is(err, sidecars.ErrNotReady) { // not ready: no call, no error, and wait
						<-c.Std().Done()
						return nil
					}
					return err
				}}), nil)
			w := &waiter{f: f}
			u.is(w, kernel.Pending)
			if e, _ := got.Load().(errBox); !errors.Is(e.err, sidecars.ErrNotReady) {
				t.Errorf("Endpoint after the line left = %v, want ErrNotReady", e.err)
			}
			u.neverFailed(w)
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "sidecars.G4 a report on another attempt withdraws nothing", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			w := u.waiter(a)
			u.is(w, kernel.Active)
			w.report(a, try2)
			u.notify()
			u.is(w, kernel.Active)
		})

		rec.Run(t, "sidecars.G6 a name that is not ready and a name that was not declared are refused", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			u.lines.Set(b, addr2, try1)
			w := u.waiter(a)
			u.is(w, kernel.Active)
			if e, err := w.endpoint(b); err == nil || e != (sidecars.Endpoint{}) {
				t.Errorf("Endpoint(%s), which the consumer did not declare, = %+v, %v; want a refusal", b, e, err)
			}
			w.report(a, try1)
			if e, err := w.endpoint(a); !errors.Is(err, sidecars.ErrNotReady) || e != (sidecars.Endpoint{}) {
				t.Errorf("Endpoint(%s) after a report on its attempt = %+v, %v; want ErrNotReady", a, e, err)
			}
			u.lines.Remove(a)
			if e, err := w.endpoint(a); !errors.Is(err, sidecars.ErrNotReady) || e != (sidecars.Endpoint{}) {
				t.Errorf("Endpoint(%s) after its line left = %+v, %v; want ErrNotReady", a, e, err)
			}
		})

		rec.Run(t, "sidecars.G7 the value of a first activation answers ErrInactive after a restart of the provider", func(t *testing.T) {
			u := use(t, mount, of)
			u.lines.Set(a, addr1, try1)
			w := u.waiter(a)
			u.is(w, kernel.Active)
			kept := w.got.Load()
			if kept == nil {
				t.Fatal("the consumer never applied")
			}
			if err := u.provider.Update(t.Context(), nil); err != nil {
				t.Fatalf("restart the provider: %v", err)
			}
			deftest.Active(t, u.provider)
			if _, err := (*kept).Endpoint(a); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Endpoint on the value of the first activation = %v, want ErrInactive", err)
			}
			fresh := u.waiter(a)
			u.is(fresh, kernel.Active)
			if e, err := fresh.endpoint(a); err != nil || e.Address != addr1 {
				t.Errorf("Endpoint from a new consumer = %+v, %v; want %s", e, err, addr1)
			}
		})
	})
}

// errBox holds an error in an atomic.Value, which takes no nil interface.
type errBox struct{ err error }

// user is a case: a provider mounted over a table of its own.
type user struct {
	t        *testing.T
	root     *kernel.Root
	provider *kernel.Fiber
	lines    Lines
	of       func(*kernel.Context) sidecars.Sidecars
	n        int
}

func use(t *testing.T, mount Mount, of func(*kernel.Context) sidecars.Sidecars) *user {
	t.Helper()
	u := &user{t: t, of: of}
	u.root, u.provider, u.lines = mount(t)
	return u
}

// waiter is a consumer that names one instance; got is what its last Apply resolved.
type waiter struct {
	f   *kernel.Fiber
	got atomic.Pointer[sidecars.Sidecars]
}

// waiter mounts a consumer that names the instance and waits until its load is no
// longer in progress.
func (u *user) waiter(instance string) *waiter {
	u.t.Helper()
	u.n++
	w := &waiter{}
	w.f = u.root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/waits-" + strconv.Itoa(u.n),
		Inject: []kernel.Dep{kernel.NeedWith(sidecars.Key, sidecars.Instances{instance})},
		Apply: func(c *kernel.Context, _ any) error {
			sc := u.of(c)
			w.got.Store(&sc)
			return nil
		}}), nil)
	_ = w.f.Await(u.t.Context())
	return w
}

func (w *waiter) endpoint(name string) (sidecars.Endpoint, error) {
	sc := w.got.Load()
	if sc == nil {
		return sidecars.Endpoint{}, errors.New("conformance: the consumer never applied")
	}
	return (*sc).Endpoint(name)
}

func (w *waiter) report(name, attempt string) {
	if sc := w.got.Load(); sc != nil {
		(*sc).Report(name, attempt)
	}
}

// notify asks the kernel to run the availability check of sidecars again, as a test
// does.
func (u *user) notify() {
	u.t.Helper()
	if err := u.root.Notify(u.t.Context(), sidecars.Key); err != nil {
		u.t.Fatalf("Notify: %v", err)
	}
}

// is wants w's fiber in state want once the kernel has settled, with no error: a
// consumer that waits is never FAILED.
func (u *user) is(w *waiter, want kernel.State) {
	u.t.Helper()
	_ = u.root.Settle(u.t.Context())
	err := w.f.Await(u.t.Context())
	if st, serr := w.f.State(u.t.Context()); st != want || err != nil || serr != nil {
		u.t.Errorf("the consumer is %s (await: %v, state: %v), want %s", st, err, serr, want)
	}
}

// neverFailed wants no event of the kernel to have moved w's fiber to FAILED.
func (u *user) neverFailed(w *waiter) {
	u.t.Helper()
	events, err := u.root.Events(u.t.Context())
	if err != nil {
		u.t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == "state" && e.Fiber == w.f.ID() && e.State == kernel.Failed {
			u.t.Errorf("the consumer was FAILED on the way: %+v", e)
		}
	}
}
