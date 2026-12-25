// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tenantlifecycle definition: a tenant is made by one
// pass over the listeners of tenant/create, under its handle; a step that fails is asked for
// again, and after the last attempt every listener undoes its own (00-decisions.md section
// 5.6; ADR-065 decision 11). Each case mounts a provider of its own. The hooks are values of
// the process, so no case runs beside another.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantlifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is a provider under test.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Settle returns once the saga of every tenant is final.
	Settle func(t *testing.T)
}

// Mount mounts on a root of its own the listeners, each as a row of the committed composition
// whose id is that of the plugin, and a provider that is to make the tenants, with two
// attempts at least.
type Mount func(t *testing.T, tenants []string, listeners []kernel.Plugin) *Site

// calls is what the listeners of a case were asked, in order: "<listener> <tenant>", with
// " undo" behind it for an undo.
type calls struct {
	mu  sync.Mutex
	all []string
}

func (l *calls) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.all
	l.all = nil
	return out
}

// listener records what it is asked and answers with answer, nil for success.
func (l *calls) listener(id string, answer func(tenant string, undo bool) error) kernel.Plugin {
	return deftest.Plugin(id, nil, nil, []kernel.HookUse{tenantlifecycle.Create.Use(kernel.DefaultStage)}, func(c *kernel.Context) error {
		tenantlifecycle.Listen(c, tenantlifecycle.Create, func(ctx context.Context, s tenantlifecycle.Step) error {
			h, _ := tenants.FromContext(ctx)
			what := id + " " + h.Tenant()
			if s.Undo {
				what += " undo"
			}
			l.mu.Lock()
			l.all = append(l.all, what)
			l.mu.Unlock()
			if answer == nil {
				return nil
			}
			return answer(h.Tenant(), s.Undo)
		})
		return nil
	})
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "tenantlifecycle", "obligations", "guard")
	boom := errors.New("boom")
	status := func(t *testing.T, s *Site, tenant string) tenantlifecycle.Status {
		t.Helper()
		_, _, v := deftest.Consume(t, s.Root, tenantlifecycle.Key)
		st, err := v.Status(tenantsfake.As(t.Context(), tenant))
		if err != nil {
			t.Fatalf("Status of %s: %v", tenant, err)
		}
		if st.Saga != tenantlifecycle.SagaCreate || st.UpdatedAt.IsZero() {
			t.Errorf("Status of %s = %+v; want the saga create with a time", tenant, st)
		}
		return st
	}
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "tenantlifecycle.O1 each listener is asked once, in order, under the tenant", func(t *testing.T) {
			var l calls
			s := mount(t, []string{"default", "acme"}, []kernel.Plugin{l.listener("test/b", nil), l.listener("test/a", nil)})
			s.Settle(t)
			got := l.take()
			for _, id := range []string{"default", "acme"} {
				of := slices.DeleteFunc(slices.Clone(got), func(c string) bool { return !strings.HasSuffix(c, " "+id) })
				if want := []string{"test/a " + id, "test/b " + id}; !slices.Equal(of, want) {
					t.Errorf("for %s the listeners were asked %q; want %q", id, of, want)
				}
				if st := status(t, s, id); st.State != tenantlifecycle.Done || st.Attempts != 1 || st.Detail != "" {
					t.Errorf("Status of %s = %+v; want it done at the first attempt", id, st)
				}
			}
			if len(got) != 4 {
				t.Errorf("the listeners were asked %q; want each once for each tenant", got)
			}
		})
		rec.Run(t, "tenantlifecycle.O2 a step that fails is asked for again, from the first", func(t *testing.T) {
			var l calls
			once := true
			s := mount(t, []string{"acme"}, []kernel.Plugin{l.listener("test/a", nil), l.listener("test/b", func(string, bool) error {
				if once {
					once = false
					return boom
				}
				return nil
			}), l.listener("test/c", nil)})
			s.Settle(t)
			if got, want := l.take(), []string{"test/a acme", "test/b acme", "test/a acme", "test/b acme", "test/c acme"}; !slices.Equal(got, want) {
				t.Errorf("the listeners were asked %q; want %q", got, want)
			}
			if st := status(t, s, "acme"); st.State != tenantlifecycle.Done || st.Attempts != 2 || st.Detail != "" {
				t.Errorf("Status = %+v; want it done at the second attempt", st)
			}
		})
		rec.Run(t, "tenantlifecycle.O6 a step that waits uses no attempt", func(t *testing.T) {
			var l calls
			waits := 8 // more than a provider has attempts here
			s := mount(t, []string{"acme"}, []kernel.Plugin{l.listener("test/a", func(string, bool) error {
				if waits--; waits >= 0 {
					return fmt.Errorf("%w: no key", tenantlifecycle.ErrNotYet)
				}
				return nil
			}), l.listener("test/b", nil)})
			s.Settle(t)
			if got := l.take(); len(got) != 10 || slices.Contains(got, "test/a acme undo") || got[9] != "test/b acme" {
				t.Errorf("the listeners were asked %q; want the first one nine times and then the other", got)
			}
			if st := status(t, s, "acme"); st.State != tenantlifecycle.Done || st.Attempts != 1 || st.Detail != "" {
				t.Errorf("Status = %+v; want it done at the first attempt", st)
			}
		})
		for name, answer := range map[string]func(string, bool) error{
			"error": func(_ string, undo bool) error { return map[bool]error{false: boom}[undo] },
			"panic": func(_ string, undo bool) error {
				if !undo {
					panic(boom)
				}
				return nil
			},
		} {
			rec.Run(t, "tenantlifecycle.O3 after the last attempt every listener undoes its step: "+name, func(t *testing.T) {
				var l calls
				s := mount(t, []string{"acme", "globex"}, []kernel.Plugin{l.listener("test/a", nil),
					l.listener("test/b", func(tenant string, undo bool) error {
						if tenant != "acme" {
							return nil
						}
						return answer(tenant, undo)
					}), l.listener("test/c", nil)})
				s.Settle(t)
				got := slices.DeleteFunc(l.take(), func(c string) bool { return strings.Contains(c, "globex") })
				undone := []string{"test/a acme undo", "test/b acme undo", "test/c acme undo"}
				if n := len(got) - len(undone); n < 4 || !slices.Equal(got[n:], undone) || slices.ContainsFunc(got[:n], func(c string) bool {
					return c != "test/a acme" && c != "test/b acme"
				}) {
					t.Errorf("the listeners were asked %q; want a and b twice or more, then %q", got, undone)
				}
				if st := status(t, s, "acme"); st.State != tenantlifecycle.Failed || st.Attempts != 1 ||
					!strings.Contains(st.Detail, "test/b") || !strings.Contains(st.Detail, "boom") {
					t.Errorf("Status = %+v; want it failed, undone at the first attempt, with the row and its error", st)
				}
				if st := status(t, s, "globex"); st.State != tenantlifecycle.Done {
					t.Errorf("Status of the other tenant = %+v; want it done", st)
				}
			})
		}
		rec.Run(t, "tenantlifecycle.O4 an undo that fails keeps no other from being asked", func(t *testing.T) {
			var l calls
			s := mount(t, []string{"acme"}, []kernel.Plugin{l.listener("test/a", func(_ string, undo bool) error {
				if undo {
					return errors.New("stays")
				}
				return boom
			}), l.listener("test/b", nil)})
			s.Settle(t)
			got := l.take()
			if n := len(got); n < 2 || got[n-1] != "test/b acme undo" || got[n-2] != "test/a acme undo" {
				t.Errorf("the listeners were asked %q; want both to undo at the end", got)
			}
			if st := status(t, s, "acme"); st.State != tenantlifecycle.Failed || !strings.Contains(st.Detail, "boom") || !strings.Contains(st.Detail, "; undo: ") || !strings.Contains(st.Detail, "stays") {
				t.Errorf("Status = %+v; want it failed with both errors", st)
			}
		})
		rec.Run(t, "tenantlifecycle.O5 a status needs a tenant and a saga of it", func(t *testing.T) {
			s := mount(t, nil, nil)
			_, _, v := deftest.Consume(t, s.Root, tenantlifecycle.Key)
			ended, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
			cancel()
			for want, ctx := range map[error]context.Context{
				tenantlifecycle.ErrTenantRequired: t.Context(), tenantlifecycle.ErrNotFound: tenantsfake.As(t.Context(), "acme"), context.Canceled: ended,
			} {
				if st, err := v.Status(ctx); !errors.Is(err, want) || st != (tenantlifecycle.Status{}) {
					t.Errorf("Status = %+v, %v; want %v", st, err, want)
				}
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "tenantlifecycle.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			s := mount(t, nil, nil)
			_, c, v := deftest.Consume(t, s.Root, tenantlifecycle.Key)
			deftest.Dispose(t, s.Root, s.Provider)
			if err := deftest.ReadError(func() { tenantlifecycle.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("the key = %v, want ErrInactive", err)
			}
			if _, err := v.Status(tenantsfake.As(t.Context(), "acme")); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Status = %v, want ErrInactive", err)
			}
		})
		rec.Run(t, "tenantlifecycle.G2 no side door", func(t *testing.T) {
			_, _, v := deftest.Consume(t, mount(t, nil, nil).Root, tenantlifecycle.Key)
			if doors := deftest.SideDoors[tenantlifecycle.Lifecycle](v); len(doors) > 0 {
				t.Errorf("provided value methods outside the definition: %v", doors)
			}
		})
		rec.Run(t, "tenantlifecycle.G3 a listener in the tree of a tenant fails its fiber", func(t *testing.T) {
			var l calls
			s := mount(t, nil, nil)
			err := deftest.Failure(t, inTree(s.Root, l.listener("test/a", nil)))
			if !errors.Is(err, tenantlifecycle.ErrInTree) {
				t.Errorf("the fiber failed with %v, want ErrInTree", err)
			}
		})
	})
}

// inTree mounts p as the copy of its row in the tree of a tenant.
func inTree(root *kernel.Root, p kernel.Plugin) *kernel.Fiber {
	return root.Context().Intercept(composition.Key, composition.RowInfo{ID: "@acme/" + p.ID}).Plugin(p, nil)
}
