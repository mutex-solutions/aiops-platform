// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the reload definition: what every provider of
// reload.Key and the fake must do (07-c4-plugin-sdk.md §8.2, T2 "every provider and
// the fake behave the same"). The obligations half holds a provider to Submit, Result
// and Await on a tree whose composition does not change, and, from 0.3, to Drained, which is no
// operation, and, from 0.4, to Judge, whose functions take part in the verdict and in that of the rollback. The guard half holds it to
// its release and its method set: after the provider's release the consumer it
// served is released, a read of the key fails with kernel.ErrInactive, Submit, Drained and Judge
// on the value it was given fail with ErrClosed, which matches kernel.ErrInactive, and
// the results of final operations stay readable; the provided value has no method
// outside the interface. Each obligation has an id, the first word of its case's
// name. The package imports the standard library, sdk/kernel and definitions only.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts a provider of reload.Key on a root of its own, over a tree whose
// composition does not change, so that every operation passes, and returns the root
// and the provider's fiber, ACTIVE. The suite mounts its consumers on the root and
// releases the provider by disposing the fiber.
type Mount func(t *testing.T) (*kernel.Root, *kernel.Fiber)

var op = reload.Op{Source: "conformance"}

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "reload", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "reload.O1 ids count from one", func(t *testing.T) {
			u := use(t, mount)
			for want := reload.ID(1); want <= 3; want++ {
				if id := u.submit(); id != want {
					t.Errorf("Submit = %d, want %d", id, want)
				}
			}
		})

		rec.Run(t, "reload.O2 result and await answer for a submitted operation", func(t *testing.T) {
			u := use(t, mount)
			id := u.submit()
			if r, ok := u.rl.Result(id); !ok || r.ID != id || !reflect.DeepEqual(r.Op, op) {
				t.Errorf("Result(%d) = %+v, %v", id, r, ok)
			}
			r, err := u.rl.Await(t.Context(), id)
			if err != nil || r.ID != id || !reflect.DeepEqual(r.Op, op) || r.Status != reload.Passed {
				t.Fatalf("Await(%d) = %+v, %v; want it passed", id, r, err)
			}
			if again, ok := u.rl.Result(id); !ok || again.ID != id || again.Status != r.Status {
				t.Errorf("Result(%d) after Await = %+v, %v; want %s", id, again, ok, r.Status)
			}
		})

		rec.Run(t, "reload.O3 an unknown operation", func(t *testing.T) {
			u := use(t, mount)
			if r, ok := u.rl.Result(99); ok {
				t.Errorf("Result of an id never issued = %+v, true", r)
			}
			if _, err := u.rl.Await(t.Context(), 99); !errors.Is(err, reload.ErrUnknown) {
				t.Errorf("Await of an id never issued = %v, want ErrUnknown", err)
			}
		})

		rec.Run(t, "reload.O5 drained answers beside the queue", func(t *testing.T) {
			u := use(t, mount)
			if got, err := u.rl.Drained(t.Context()); err != nil || len(got) != 0 {
				t.Errorf("Drained of a tree with no durable-class provider = %+v, %v", got, err)
			}
			if id := u.submit(); id != 1 {
				t.Errorf("the operation after Drained has the id %d, want 1: Drained is no submission", id)
			}
		})

		rec.Run(t, "reload.O6 a judge takes part in every verdict until its row leaves", func(t *testing.T) {
			u := use(t, mount)
			row, c, rl := deftest.Consume(t, u.root, reload.Key)
			var calls atomic.Int32
			nested := make(chan error, 1)
			if err := rl.Judge(c, "judge", func(ctx context.Context, _ launch.Plan) ([]composition.RowReport, error) {
				calls.Add(1)
				select {
				case nested <- ctx.Err():
				default:
				}
				return []composition.RowReport{{ID: "judged", Outcome: "pass", State: kernel.Active}}, nil
			}); err != nil {
				t.Fatal(err)
			}
			r := u.await()
			if r.Status != reload.Passed || calls.Load() != 1 || !slices.ContainsFunc(r.Report.Rows, func(w composition.RowReport) bool { return w.ID == "judged" }) {
				t.Errorf("%d calls and the result %+v, want one call and its row in a passed verdict", calls.Load(), r)
			}
			if err := <-nested; err != nil {
				t.Errorf("the context of the judge has ended: %v", err)
			}
			deftest.Dispose(t, u.root, row)
			if r := u.await(); r.Status != reload.Passed || calls.Load() != 1 {
				t.Errorf("after its row left the judge was called %d times, result %+v", calls.Load(), r)
			}
		})

		rec.Run(t, "reload.O7 a judge that fails has the generation rolled back and is asked again", func(t *testing.T) {
			for name, bad := range map[string]func() ([]composition.RowReport, error){
				"a failed row": func() ([]composition.RowReport, error) {
					return []composition.RowReport{{ID: "judged", Outcome: "fail"}}, nil
				},
				"an error": func() ([]composition.RowReport, error) { return nil, errors.New("no tree") },
			} {
				u := use(t, mount)
				var calls atomic.Int32
				if err := u.rl.Judge(u.c, "judged", func(context.Context, launch.Plan) ([]composition.RowReport, error) {
					if calls.Add(1) == 1 {
						return bad()
					}
					return nil, nil
				}); err != nil {
					t.Fatal(err)
				}
				r := u.await()
				if r.Status != reload.RolledBack || !errors.Is(r.Err, reload.ErrVerdict) || r.Report.Pass || r.Rollback == nil || !r.Rollback.Report.Pass || calls.Load() != 2 {
					t.Errorf("%s: %d calls and the result %+v, want the verdict failed, two calls and a rollback that passed", name, calls.Load(), r)
				}
				if !slices.ContainsFunc(r.Report.Rows, func(w composition.RowReport) bool { return w.ID == "judged" && w.Outcome == "fail" }) {
					t.Errorf("%s: the failed verdict %+v does not name the judged row", name, r.Report)
				}
			}
		})

		rec.Run(t, "reload.O8 a judge needs a name of its own and a function", func(t *testing.T) {
			u := use(t, mount)
			fn := func(context.Context, launch.Plan) ([]composition.RowReport, error) { return nil, nil }
			if err := errors.Join(u.rl.Judge(u.c, "one", fn), u.rl.Judge(u.c, "two", fn)); err != nil {
				t.Fatal(err)
			}
			if u.rl.Judge(u.c, "one", fn) == nil || u.rl.Judge(u.c, "", fn) == nil || u.rl.Judge(u.c, "three", nil) == nil {
				t.Error("a judge with a name that is taken, with none or with no function was taken")
			}
		})

		rec.Run(t, "reload.O9 a record of what a person did is no submission", func(t *testing.T) {
			u := use(t, mount)
			if err := u.rl.Audit(t.Context(), audit.Record{Actor: "uid 7", Action: "plugin.purge", Object: "acme/ledger"}); err != nil {
				t.Errorf("Audit = %v", err)
			}
			if err := u.rl.Audit(t.Context(), audit.Record{Actor: "uid 7"}); !errors.Is(err, audit.ErrInvalid) {
				t.Errorf("Audit of a record with no action = %v, want ErrInvalid", err)
			}
			if id := u.submit(); id != 1 {
				t.Errorf("the operation after Audit has the id %d, want 1", id)
			}
		})

		rec.Run(t, "reload.O10 a judge whose row is leaving is passed over", func(t *testing.T) {
			for name, x := range map[string]struct {
				leaves int32 // the call in which the row leaves, 0 for before the first
				want   reload.Status
			}{"before it is asked": {0, reload.Passed}, "while a rollback asks it": {2, reload.RolledBack}} {
				u := use(t, mount)
				row, c, rl := deftest.Consume(t, u.root, reload.Key)
				held := make(chan struct{}) // it stays registered until its row has unloaded
				t.Cleanup(func() { close(held) })
				c.Go("held", func(context.Context) error { <-held; return nil })
				leave := func() {
					if err := row.Dispose(t.Context()); err != nil {
						t.Error(err)
					}
					<-c.Std().Done()
				}
				var calls atomic.Int32
				if err := rl.Judge(c, "judged", func(context.Context, launch.Plan) ([]composition.RowReport, error) {
					if calls.Add(1) == x.leaves {
						leave()
					}
					return []composition.RowReport{{ID: "judged", Outcome: "fail"}}, nil
				}); err != nil {
					t.Fatal(err)
				}
				if x.leaves == 0 {
					leave()
				}
				if r := u.await(); r.Status != x.want || calls.Load() != x.leaves {
					t.Errorf("%s: %d calls and the result %+v, want %d and %s", name, calls.Load(), r, x.leaves, x.want)
				}
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "reload.G1 after release the key and Submit fail with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			id := u.submit()
			if _, err := u.rl.Await(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { reload.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key after release = %v, want ErrInactive", err)
			}
			if _, err := u.rl.Submit(t.Context(), op); !errors.Is(err, reload.ErrClosed) || !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Submit after release = %v, want ErrClosed and ErrInactive", err)
			}
			if got, err := u.rl.Drained(t.Context()); got != nil || !errors.Is(err, reload.ErrClosed) {
				t.Errorf("Drained after release = %+v, %v, want ErrClosed", got, err)
			}
			if err := u.rl.Judge(u.c, "late", func(context.Context, launch.Plan) ([]composition.RowReport, error) { return nil, nil }); !errors.Is(err, reload.ErrClosed) {
				t.Errorf("Judge after release = %v, want ErrClosed", err)
			}
			if err := u.rl.Audit(t.Context(), audit.Record{Action: "late"}); !errors.Is(err, reload.ErrClosed) {
				t.Errorf("Audit after release = %v, want ErrClosed", err)
			}
			if r, ok := u.rl.Result(id); !ok || r.Status != reload.Passed {
				t.Errorf("Result(%d) after release = %+v, %v; want it passed", id, r, ok)
			}
		})

		rec.Run(t, "reload.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[reload.Reload](use(t, mount).rl); len(doors) > 0 {
				t.Errorf("the provided value has methods outside reload.Reload: %v", doors)
			}
		})
	})
}

// user is a consumer of reload on a mounted provider.
type user struct {
	t        *testing.T
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	rl       reload.Reload
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{t: t}
	u.root, u.provider = mount(t)
	_, u.c, u.rl = deftest.Consume(t, u.root, reload.Key)
	return u
}

func (u *user) submit() reload.ID {
	u.t.Helper()
	id, err := u.rl.Submit(u.t.Context(), op)
	if err != nil {
		u.t.Fatalf("Submit = %v", err)
	}
	return id
}

// await submits an operation and returns its final result.
func (u *user) await() reload.Result {
	u.t.Helper()
	r, err := u.rl.Await(u.t.Context(), u.submit())
	if err != nil {
		u.t.Fatal(err)
	}
	return r
}
