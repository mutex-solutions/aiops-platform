// SPDX-License-Identifier: Apache-2.0

package twotenants_test

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	commandsfake "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	fleettemplatesfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	llmprovidersfake "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	logsqueryfake "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	metricsqueryfake "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	stampersfake "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	tracerfake "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/twotenants"
)

// What Run looks up by method is what the fakes have: a log that calllog gives, and a driver.
var (
	_ twotenants.Recorder = (*kvfake.Fake)(nil)
	_ twotenants.Driver   = (*jobsfake.Fake)(nil)
)

// stubTB records failures, so a test can assert that Run fails; Fatalf ends the goroutine
// that runs Run, as testing.T's does.
type stubTB struct {
	testing.TB
	mu       sync.Mutex
	errs     []string
	cleanups []func()
}

func (s *stubTB) Helper()                  {}
func (s *stubTB) Context() context.Context { return context.Background() }
func (s *stubTB) Logf(string, ...any)      {}
func (s *stubTB) Cleanup(f func())         { s.cleanups = append(s.cleanups, f) }
func (s *stubTB) Failed() bool             { s.mu.Lock(); defer s.mu.Unlock(); return len(s.errs) > 0 }
func (s *stubTB) Errorf(f string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, fmt.Sprintf(f, a...))
}

func (s *stubTB) Fatalf(f string, a ...any) {
	s.Errorf(f, a...)
	runtime.Goexit()
}

// run runs twotenants.Run on a stub and returns what it reported.
func run(p kernel.Plugin, fakes ...twotenants.Fake) string {
	s := &stubTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		twotenants.Run(s, p, nil, fakes...)
	}()
	<-done
	for i := len(s.cleanups) - 1; i >= 0; i-- {
		s.cleanups[i]()
	}
	return strings.Join(s.errs, "\n")
}

// with is the fake that a New returned.
func with[F any](f F, p kernel.Plugin) twotenants.Fake { return twotenants.Fake{Plugin: p, Fake: f} }

// worker is a plugin with one job handler, which has the mint and kv.
func worker(work func(ctx context.Context, m tenants.Mint, store kv.KV, j jobs.Job) error) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/worker", Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(kv.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			mint, store := tenants.MintKey.Of(c), kv.Key.Of(c)
			return jobs.Key.Of(c).Handle(c, "work", func(ctx context.Context, j jobs.Job) error { return work(ctx, mint, store, j) })
		}})
}

func workerFakes() []twotenants.Fake {
	return []twotenants.Fake{with(jobsfake.New()), with(kvfake.New()), with(tenantsfake.New())}
}

// other is ctx under a handle that the plugin minted for a tenant of its choice.
func other(ctx context.Context, m tenants.Mint) context.Context {
	h, err := m.Mint("default")
	if err != nil {
		panic(err)
	}
	return tenants.With(ctx, h)
}

// want fails t unless Run reported the text, and "" stands for no report.
func want(t testing.TB, got, text string) {
	t.Helper()
	if text == "" && got != "" || !strings.Contains(got, text) {
		t.Errorf("Run reported:\n%s\nwant %q", got, text)
	}
}

// A plugin that passes the context of each call on is tenant-correct.
func TestRunPassesAPluginThatCarriesTheTenant(t *testing.T) {
	p := worker(func(ctx context.Context, _ tenants.Mint, store kv.KV, j jobs.Job) error {
		_, _, err := store.Get(ctx, "last")
		return errors.Join(err, store.Set(ctx, "last", j.Payload, 0))
	})
	want(t, run(p, workerFakes()...), "")
	twotenants.Run(t, p, nil, workerFakes()...)
}

// A plugin that takes tenantMint may act for a tenant of its own by itself, as a fan-out
// job of the platform does. Its entry points still act for the tenant of the call alone.
func TestRunPassesWhatAPluginDoesForATenantOfItsOwn(t *testing.T) {
	p := kernel.Define(kernel.Plugin{ID: "test/own", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			return kv.Key.Of(c).Set(other(c.Std(), tenants.MintKey.Of(c)), "beat", nil, 0)
		}})
	want(t, run(p, with(kvfake.New()), with(tenantsfake.New())), "")
}

// What such a plugin does by itself counts for no tenant: its goroutine may come to the tenants
// after the first of them was made and before the second one was.
func TestRunCountsNoCallThatAPluginMakesByItself(t *testing.T) {
	p := kernel.Define(kernel.Plugin{ID: "test/own", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			h, err := tenants.MintKey.Of(c).Mint("acme")
			return errors.Join(err, kv.Key.Of(c).Set(tenants.With(c.Std(), h), "beat", nil, 0))
		}})
	twotenants.Run(t, p, nil, with(kvfake.New()), with(tenantsfake.New()))
}

// The reserved id of the platform is no tenant, so an entry point of a plugin that mints it may
// write what belongs to the platform. One with no tenantMint has no such handle of its own.
func TestRunPassesWhatAnEntryPointDoesForThePlatform(t *testing.T) {
	platform := func(ctx context.Context, store kv.KV) error {
		return store.Set(tenantsfake.As(ctx, tenants.Platform), "last", nil, 0)
	}
	want(t, run(worker(func(ctx context.Context, _ tenants.Mint, store kv.KV, _ jobs.Job) error { return platform(ctx, store) }), workerFakes()...), "")
	p := kernel.Define(kernel.Plugin{ID: "test/worker", Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return jobs.Key.Of(c).Handle(c, "work", func(ctx context.Context, _ jobs.Job) error { return platform(ctx, kv.Key.Of(c)) })
	}})
	want(t, run(p, with(jobsfake.New()), with(kvfake.New())), "called Set of aiops/kv-fake under platform while it was driven as acme")
}

func TestRunFailsOnACallUnderAnotherTenant(t *testing.T) {
	var first context.Context
	var held tenants.Handle
	for _, c := range []struct {
		name, want string
		work       func(ctx context.Context, m tenants.Mint, store kv.KV, j jobs.Job) error
	}{
		{"a tenant that the plugin minted", "called Set of aiops/kv-fake under default while it was driven as acme",
			func(ctx context.Context, m tenants.Mint, store kv.KV, _ jobs.Job) error {
				return store.Set(other(ctx, m), "last", nil, 0)
			}},
		{"the handle of the first call", "called Set of aiops/kv-fake under acme while it was driven as globex",
			func(ctx context.Context, _ tenants.Mint, store kv.KV, _ jobs.Job) error {
				if held.Tenant() == "" {
					held, _ = tenants.FromContext(ctx)
				}
				return store.Set(tenants.With(ctx, held), "last", nil, 0)
			}},
		{"the context of the first call", "called Set of aiops/kv-fake 2 times under acme and 0 under globex",
			func(ctx context.Context, _ tenants.Mint, store kv.KV, _ jobs.Job) error {
				if first == nil {
					first = context.WithoutCancel(ctx)
				}
				return store.Set(first, "last", nil, 0)
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			want(t, run(worker(c.work), workerFakes()...), c.want)
		})
	}
}

// A plugin with no entry point calls nothing under a tenant: without tenantMint it can hold
// a handle only by mistake.
func TestRunFailsOnACallUnderATenantAtTheMount(t *testing.T) {
	p := kernel.Define(kernel.Plugin{ID: "test/mounted", Inject: []kernel.Dep{kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return kv.Key.Of(c).Set(tenantsfake.As(c.Std(), "default"), "last", nil, 0)
	}})
	want(t, run(p, with(kvfake.New())), "called Set of aiops/kv-fake under default with no entry point driven as it")
}

func TestRunFailsOnACallWithNoTenant(t *testing.T) {
	p := worker(func(_ context.Context, _ tenants.Mint, store kv.KV, _ jobs.Job) error {
		_ = store.Set(context.Background(), "last", nil, 0) // the fake refuses it, and the plugin drops the error
		return nil
	})
	want(t, run(p, workerFakes()...), "called Set of aiops/kv-fake under no tenant")
	p = kernel.Define(kernel.Plugin{ID: "test/mounted", Inject: []kernel.Dep{kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
		_, _, _ = kv.Key.Of(c).Get(c.Std(), "last")
		return nil
	}})
	want(t, run(p, with(kvfake.New())), "called Get of aiops/kv-fake under no tenant")
}

type echo func(ctx context.Context, msg string) (string, error)

func (e echo) Echo(ctx context.Context, msg string) (string, error)  { return e(ctx, msg) }
func (e echo) Stamp(ctx context.Context, msg string) (string, error) { return e(ctx, msg) }
func (e echo) Run(ctx context.Context, _ commands.Invocation) error  { _, err := e(ctx, ""); return err }

// Tenant B sees nothing of tenant A: neither an answer to B nor what the plugin writes for B
// holds what A sent, although each call is under B.
func TestRunFailsOnWhatAnotherTenantSent(t *testing.T) {
	var last string
	stale := echo(func(_ context.Context, msg string) (string, error) {
		defer func() { last = msg }()
		return last + msg, nil
	})
	p := kernel.Define(kernel.Plugin{ID: "test/stale", Inject: []kernel.Dep{kernel.Need(echoers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return echoers.Key.Of(c).Register(c, "stale", stale)
	}})
	want(t, run(p, with(echoersfake.New())), `the answer of "stale" to globex holds what acme sent`)
	var kept []byte
	p = worker(func(ctx context.Context, _ tenants.Mint, store kv.KV, j jobs.Job) error {
		defer func() { kept = j.Payload }()
		return store.Set(ctx, "last", append(slices.Clone(kept), j.Payload...), 0)
	})
	want(t, run(p, workerFakes()...), "called Set of aiops/kv-fake under globex with what acme sent")
}

// What a plugin keeps from the first tenant may also leave out what the second one needs: a
// table that is not keyed by the tenant, or a value that is read once for all.
func TestRunFailsOnATableThatIsNotKeyedByTheTenant(t *testing.T) {
	seen := map[string]bool{}
	p := kernel.Define(kernel.Plugin{ID: "test/seen", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
		store := kv.Key.Of(c)
		return events.Key.Of(c).Subscribe(c, "topic", func(ctx context.Context, e events.Event) error {
			if seen[e.ID] {
				return nil
			}
			seen[e.ID] = true
			return store.Set(ctx, "last", e.Payload, 0)
		})
	}})
	want(t, run(p, with(eventsfake.New()), with(kvfake.New())), "called Set of aiops/kv-fake 1 times under acme and 0 under globex")
	var credential []byte
	p = worker(func(ctx context.Context, _ tenants.Mint, store kv.KV, j jobs.Job) error {
		if credential == nil {
			credential = []byte("none")
			if _, _, err := store.Get(ctx, "credential"); err != nil {
				return err
			}
		}
		return store.Set(ctx, "last", j.Payload, 0)
	})
	want(t, run(p, workerFakes()...), "called Get of aiops/kv-fake 1 times under acme and 0 under globex")
}

// A plugin declares its durable kinds, and may register anything else, in the body of a When,
// which runs after the plugin is ACTIVE. The case waits for it, and has a durable registry
// for a plugin whose Spec lists none.
func TestRunDrivesWhatAWhenRegisters(t *testing.T) {
	p := kernel.Define(kernel.Plugin{ID: "test/when", Inject: []kernel.Dep{kernel.Need(kv.Key)}, Apply: func(c *kernel.Context, _ any) error {
		store := kv.Key.Of(c)
		c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(w *kernel.Context) error {
			return durable.Key.Of(w).Declare(w, "kind", func(context.Context, durable.Operation, string) error {
				return store.Delete(context.Background(), "last") // the tenant is lost
			})
		})
		return nil
	}})
	want(t, run(p, with(kvfake.New())), "called Delete of aiops/kv-fake under no tenant")
	p = kernel.Define(kernel.Plugin{ID: "test/when", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Need(jobs.Key)}, Apply: func(c *kernel.Context, _ any) error {
		store := kv.Key.Of(c)
		c.When([]kernel.Dep{kernel.Need(jobs.Key)}, func(w *kernel.Context) error {
			return jobs.Key.Of(w).Handle(w, "work", func(context.Context, jobs.Job) error { return store.Set(context.Background(), "last", nil, 0) })
		})
		return nil
	}})
	for range 20 {
		want(t, run(p, with(kvfake.New()), with(jobsfake.New())), "called Set of aiops/kv-fake under no tenant")
	}
}

// A plugin that lists a registry and registers nothing there has an entry point that the case
// did not reach.
func TestRunFailsOnAnEntryPointThatItDidNotReach(t *testing.T) {
	p := plugin.Define(plugin.Spec[struct{}]{ID: "test/idle", Inject: []kernel.Dep{kernel.Need(echoers.Key)}, Registers: []kernel.AnyKey{echoers.Key},
		Apply: func(*kernel.Context, *struct{}) error { return nil }})
	want(t, run(p, with(echoersfake.New())), "lists the registry echoers and registered nothing there")
}

// Run drives each registration of a plugin as each tenant, also those of a row whose first
// ones fail or do not end, and the job and the event that an entry point leaves.
func TestRunDrivesEveryRegistration(t *testing.T) {
	var mu sync.Mutex
	var driven []string
	note := func(ctx context.Context, name string) {
		mu.Lock()
		defer mu.Unlock()
		h, _ := tenants.FromContext(ctx)
		driven = append(driven, h.Tenant()+" "+name)
	}
	failing := func(name string) echo {
		return func(ctx context.Context, msg string) (string, error) {
			note(ctx, name)
			return "", errors.New("refused")
		}
	}
	var names []string
	p := kernel.Define(kernel.Plugin{ID: "test/all", Inject: []kernel.Dep{kernel.Need(echoers.Key), kernel.Need(stampers.Key), kernel.Need(jobs.Key),
		kernel.Need(events.Key), kernel.Need(httpdef.Key), kernel.Need(commands.Key), kernel.Need(durable.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			queue := jobs.Key.Of(c)
			errs := []error{
				queue.Handle(c, "waits", func(ctx context.Context, _ jobs.Job) error { note(ctx, "job waits"); <-ctx.Done(); return ctx.Err() }),
				queue.Handle(c, "leaves", func(ctx context.Context, j jobs.Job) error {
					note(ctx, "job leaves")
					_, err := queue.Enqueue(ctx, jobs.Job{Kind: "left"})
					return err
				}),
				queue.Handle(c, "left", func(ctx context.Context, j jobs.Job) error {
					if len(j.Payload) == 0 {
						note(ctx, "job left behind")
					}
					return nil
				}),
				durable.Key.Of(c).Declare(c, "kind", func(ctx context.Context, op durable.Operation, _ string) error {
					note(ctx, "reconciler "+string(op))
					return nil
				}),
			}
			names = []string{"job waits", "job leaves", "job left behind", "reconciler purge", "command run it", "route a", "route b"}
			for i := range 5 {
				name := fmt.Sprint("n", i)
				errs = append(errs, echoers.Key.Of(c).Register(c, name, failing("echoer "+name)), stampers.Key.Of(c).Register(c, name, failing("stamper "+name)),
					events.Key.Of(c).Subscribe(c, name, func(ctx context.Context, _ events.Event) error {
						note(ctx, "topic "+name)
						return errors.New("refused")
					}))
				names = append(names, "echoer "+name, "stamper "+name, "topic "+name)
			}
			route := func(name string) nethttp.Handler {
				return nethttp.HandlerFunc(func(_ nethttp.ResponseWriter, r *nethttp.Request) { note(r.Context(), name) })
			}
			return errors.Join(append(errs, commands.Key.Of(c).Register(c, commands.Spec{Path: []string{"run", "it"}, Min: 1, Max: 1}, failing("command run it")),
				httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: "POST /v1/a/{id}/b/{rest...}", Permission: tenants.IncidentsView, Handler: route("route a")}),
				httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: "/v1/b/{$}", Permission: tenants.IncidentsView, Handler: route("route b")}))...)
		}})
	want(t, run(p, with(echoersfake.New()), with(stampersfake.New()), with(jobsfake.New()), with(eventsfake.New()), with(httpfake.New()),
		with(commandsfake.New()), with(durablefake.New())), "")
	var all []string
	for _, tenant := range []string{"acme", "globex"} {
		for _, name := range names {
			all = append(all, tenant+" "+name)
		}
	}
	slices.Sort(all)
	slices.Sort(driven)
	if got := slices.Compact(driven); len(all) == 0 || !slices.Equal(got, all) {
		t.Errorf("driven:\n%q\nwant\n%q", got, all)
	}
}

// A registry that Spec.Registers lists and whose fake cannot drive what it holds fails: the
// case would say nothing of those entry points.
func TestRunFailsOnARegistryThatItCannotDrive(t *testing.T) {
	rec, fake := echoersfake.New()
	p := plugin.Define(plugin.Spec[struct{}]{ID: "test/listed", Inject: []kernel.Dep{kernel.Need(echoers.Key)}, Registers: []kernel.AnyKey{echoers.Key},
		Apply: func(c *kernel.Context, _ *struct{}) error {
			return echoers.Key.Of(c).Register(c, "one", echo(func(_ context.Context, msg string) (string, error) { return msg, nil }))
		}})
	want(t, run(p, with(rec, fake)), "")
	want(t, run(p, twotenants.Fake{Plugin: fake, Fake: struct{}{}}), "the fake aiops/echoers-fake of the registry echoers has no Drive")
}

type verifier func(context.Context, *nethttp.Request) (identities.Claim, error)

func (verifier) Mine(context.Context, *nethttp.Request) bool { return true }

func (v verifier) Verify(ctx context.Context, r *nethttp.Request) (identities.Claim, error) {
	return v(ctx, r)
}

// A verifier is asked with no handle, as at a real request, and what it keeps of the
// credential of one tenant is found in its answer to the other.
func TestRunDrivesAVerifier(t *testing.T) {
	verify := func(v func(kv.KV) verifier) kernel.Plugin {
		return plugin.Define(plugin.Spec[struct{}]{ID: "test/verifier", Inject: []kernel.Dep{kernel.Need(identities.Key), kernel.Need(kv.Key)}, Registers: []kernel.AnyKey{identities.Key},
			Apply: func(c *kernel.Context, _ *struct{}) error {
				return identities.Key.Of(c).Register(c, "one", v(kv.Key.Of(c)))
			}})
	}
	fakes := func() []twotenants.Fake { return []twotenants.Fake{with(identitiesfake.New()), with(kvfake.New())} }
	want(t, run(verify(func(kv.KV) verifier {
		return func(context.Context, *nethttp.Request) (identities.Claim, error) {
			return identities.Claim{}, identities.ErrNotMine
		}
	}), fakes()...), "")
	want(t, run(verify(func(store kv.KV) verifier {
		return func(ctx context.Context, _ *nethttp.Request) (identities.Claim, error) {
			_, _, err := store.Get(ctx, "session")
			return identities.Claim{}, err
		}
	}), fakes()...), "called Get of aiops/kv-fake under no tenant")
	want(t, run(verify(func(kv.KV) verifier {
		var first string
		return func(_ context.Context, r *nethttp.Request) (identities.Claim, error) {
			if first == "" {
				first = r.Header.Get("Authorization")
			}
			return identities.Claim{Tenant: "acme", Issuer: "corp", Subject: first}, nil
		}
	}), fakes()...), "to globex holds what acme sent")
}

type tmpl func(context.Context, fleettemplates.Values) (string, error)

func (f tmpl) Body(ctx context.Context, v fleettemplates.Values) (string, error) { return f(ctx, v) }

// A template and a provider of models are driven too. The text of the tenant is in the string
// and in the list of the one and in the prompt of the other, so what either keeps is found.
func TestRunDrivesATemplateAndAProviderOfModels(t *testing.T) {
	fields := []byte(`{"type":"object","additionalProperties":false,"properties":{"level":{"type":"string","default":"info"},"paths":{"type":"array","items":{"type":"string"},"default":[]}}}`)
	both := func(body func(fleettemplates.Values) string, complete func(string) string) kernel.Plugin {
		return plugin.Define(plugin.Spec[struct{}]{ID: "test/both", Inject: []kernel.Dep{kernel.Need(fleettemplates.Key), kernel.Need(llmproviders.Key)},
			Registers: []kernel.AnyKey{fleettemplates.Key, llmproviders.Key},
			Apply: func(c *kernel.Context, _ *struct{}) error {
				spec := fleettemplates.Spec{Name: "one", Feature: "one", Floor: fleettemplates.TierC, Fields: fields, Digest: "1", Receivers: []fleettemplates.Signal{fleettemplates.Logs}}
				return errors.Join(fleettemplates.Key.Of(c).Register(c, spec, tmpl(func(_ context.Context, v fleettemplates.Values) (string, error) { return body(v), nil })),
					llmproviders.Key.Of(c).Register(c, "one", model(complete)))
			}})
	}
	fakes := func() []twotenants.Fake {
		return []twotenants.Fake{with(fleettemplatesfake.New()), with(llmprovidersfake.New())}
	}
	var bodies, prompts int
	want(t, run(both(func(v fleettemplates.Values) string { bodies++; return v.Fields["level"] + v.Fields["paths"] },
		func(prompt string) string { prompts++; return prompt }), fakes()...), "")
	if bodies != 2 || prompts != 2 {
		t.Errorf("the template was driven %d times and the provider %d times, want 2 each", bodies, prompts)
	}
	first := func() func(string) string {
		var kept string
		return func(s string) string {
			if kept == "" {
				kept = s
			}
			return kept
		}
	}
	for _, field := range []string{"level", "paths"} {
		keep := first()
		want(t, run(both(func(v fleettemplates.Values) string { return keep(v.Fields[field]) }, func(string) string { return "" }), fakes()...),
			"by aiops/fleettemplates-fake: the answer of \"one\" to globex holds what acme sent")
	}
	want(t, run(both(func(fleettemplates.Values) string { return "" }, first()), fakes()...),
		"by aiops/llmproviders-fake: the answer of \"one\" to globex holds what acme sent")
}

// model is a provider that answers a prompt with a text and serves nothing else.
type model func(prompt string) string

func (m model) Complete(_ context.Context, r *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	return &llmproviders.CompletionResponse{Message: llmproviders.Message{Role: llmproviders.Assistant, Text: m(r.Messages[0].Text)}}, nil
}
func (model) Stream(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
	return llmproviders.ErrRequest
}
func (model) Embed(context.Context, *llmproviders.EmbedRequest) (*llmproviders.EmbedResponse, error) {
	return nil, llmproviders.ErrRequest
}
func (model) Models(context.Context) ([]llmproviders.Model, error) { return nil, errors.New("down") }

// calls are the methods by which a plugin acts for a tenant, per definition, each as one
// call under ctx. A call that a fake does not record is one that no case judges.
func calls(c *kernel.Context, ctx context.Context) map[string]func() {
	drop := func(...any) {}
	desc := metrics.Desc{Name: "aiops_test_calls_total", Help: "A test.", Kind: metrics.Counter}
	return map[string]func(){
		"Append of aiops/audit-fake":            func() { drop(audit.Key.Of(c).Append(ctx, audit.Record{Action: "k"})) },
		"AppendTx of aiops/audit-fake":          func() { drop(audit.Key.Of(c).AppendTx(tx{ctx}, audit.Record{Action: "k"})) },
		"Export of aiops/audit-fake":            func() { drop(audit.Key.Of(c).Export(ctx, 0, 1)) },
		"DialContext of aiops/dialer-fake":      func() { drop(dialer.Key.Of(c).DialContext(ctx, "tcp", "a.example.com:443")) },
		"Instant of aiops/metricsquery-fake":    func() { drop(metricsquery.Key.Of(c).Instant(ctx, "k", time.Now())) },
		"Range of aiops/metricsquery-fake":      func() { drop(metricsquery.Key.Of(c).Range(ctx, "k", metricsquery.Range{})) },
		"LabelNames of aiops/metricsquery-fake": func() { drop(metricsquery.Key.Of(c).LabelNames(ctx, metricsquery.Selection{})) },
		"LabelValues of aiops/metricsquery-fake": func() {
			drop(metricsquery.Key.Of(c).LabelValues(ctx, "k", metricsquery.Selection{}))
		},
		"Series of aiops/metricsquery-fake":   func() { drop(metricsquery.Key.Of(c).Series(ctx, metricsquery.Selection{})) },
		"Range of aiops/logsquery-fake":       func() { drop(logsquery.Key.Of(c).Range(ctx, "k", logsquery.Range{})) },
		"LabelNames of aiops/logsquery-fake":  func() { drop(logsquery.Key.Of(c).LabelNames(ctx, "k", logsquery.Range{})) },
		"LabelValues of aiops/logsquery-fake": func() { drop(logsquery.Key.Of(c).LabelValues(ctx, "k", "k", logsquery.Range{})) },
		"Patterns of aiops/logsquery-fake":    func() { drop(logsquery.Key.Of(c).Patterns(ctx, "k", logsquery.Range{})) },
		"Put of aiops/blob-fake":              func() { drop(blob.Key.Of(c).Put(ctx, "k", nil)) },
		"Get of aiops/blob-fake":              func() { drop(blob.Key.Of(c).Get(ctx, "k")) },
		"Delete of aiops/blob-fake":           func() { drop(blob.Key.Of(c).Delete(ctx, "k")) },
		"Get of aiops/kv-fake":                func() { drop(kv.Key.Of(c).Get(ctx, "k")) },
		"Delete of aiops/kv-fake":             func() { drop(kv.Key.Of(c).Delete(ctx, "k")) },
		"SetTx of aiops/kv-fake":              func() { drop(kv.Key.Of(c).SetTx(tx{ctx}, "k", nil, 0)) },
		"DeleteTx of aiops/kv-fake":           func() { drop(kv.Key.Of(c).DeleteTx(tx{ctx}, "k")) },
		"Get of aiops/secrets-fake":           func() { drop(secrets.Key.Of(c).Get(ctx, "k")) },
		"Put of aiops/secrets-fake":           func() { drop(secrets.Key.Of(c).Put(ctx, "k", nil)) },
		"Delete of aiops/secrets-fake":        func() { drop(secrets.Key.Of(c).Delete(ctx, "k")) },
		"Wrap of aiops/kek-fake":              func() { drop(kek.Key.Of(c).Wrap(ctx, nil)) },
		"Unwrap of aiops/kek-fake":            func() { drop(kek.Key.Of(c).Unwrap(ctx, nil)) },
		"Allow of aiops/limiter-fake":         func() { drop(limiter.Key.Of(c).Allow(ctx, "k", limiter.Rate{Limit: 1, Per: time.Second, Burst: 1}, 1)) },
		"Acquire of aiops/limiter-fake": func() {
			drop(limiter.Key.Of(c).Acquire(c, ctx, limiter.Request{Name: "k", Amount: 1, Limit: 1}))
		},
		"Enqueue of aiops/jobs-fake":   func() { drop(jobs.Key.Of(c).Enqueue(ctx, jobs.Job{Kind: "k"})) },
		"EnqueueTx of aiops/jobs-fake": func() { drop(jobs.Key.Of(c).EnqueueTx(tx{ctx}, jobs.Job{Kind: "k"})) },
		"Schedule of aiops/jobs-fake":  func() { drop(jobs.Key.Of(c).Schedule(c, ctx, jobs.Schedule{ID: "k", Kind: "k", Cron: "* * * * *"})) },
		"Cancel of aiops/jobs-fake":    func() { drop(jobs.Key.Of(c).Cancel(ctx, "k")) },
		"Snooze of aiops/jobs-fake":    func() { drop(jobs.Key.Of(c).Snooze(ctx, "k", time.Now())) },
		"EmitTx of aiops/events-fake":  func() { drop(events.Key.Of(c).EmitTx(tx{ctx}, events.Event{Topic: "k"})) },
		"Record of aiops/tenants-fake": func() { drop(tenants.Key.Of(c).Record(ctx)) },
		"Check of aiops/tenants-fake":  func() { drop(tenants.AuthzKey.Of(c).Check(ctx, "sam", tenants.IncidentsView)) },
		"Echo of aiops/echoers-fake":   func() { drop(echoers.Key.Of(c).Echo(ctx, "k", "")) },
		"Stamp of aiops/stampers-fake": func() { drop(stampers.Key.Of(c).Stamp(ctx, "k", "")) },
		"Record of aiops/metrics-fake": func() {
			in, err := metrics.Key.Of(c).Register(c, desc)
			if err != nil {
				panic(err)
			}
			in.Record(ctx, 1)
		},
		"Record of aiops/tracer-fake": func() { drop(tracer.Key.Of(c).Record(ctx, tracer.SpanData{Name: "k"})) },
	}
}

// tx is a transaction of the tenant of ctx.
type tx struct{ ctx context.Context }

func (t tx) Tenant() tenants.Handle { h, _ := tenants.FromContext(t.ctx); return h }
func (tx) AfterCommit(func())       {}
func (tx) OnRollback(func())        {}

// Each fake with a tenant-facing call records the tenant of each. Those that a definition
// admits with no tenant are recorded under a tenant alone.
func TestEachFakeRecordsTheTenant(t *testing.T) {
	optional := []string{"Allow of aiops/limiter-fake", "Record of aiops/metrics-fake", "Record of aiops/tracer-fake",
		"Echo of aiops/echoers-fake", "Stamp of aiops/stampers-fake", "DialContext of aiops/dialer-fake"}
	for _, tenant := range []string{"default", ""} {
		var made []string
		p := kernel.Define(kernel.Plugin{ID: "test/calls", Inject: []kernel.Dep{kernel.Need(blob.Key), kernel.Need(kv.Key), kernel.Need(secrets.Key), kernel.Need(kek.Key),
			kernel.Need(limiter.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(echoers.Key),
			kernel.Need(stampers.Key), kernel.Need(metrics.Key), kernel.Need(tracer.Key), kernel.Need(audit.Key), kernel.Need(dialer.Key),
			kernel.Need(metricsquery.Key), kernel.Need(logsquery.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				ctx := c.Std()
				if tenant != "" {
					ctx = tenantsfake.As(ctx, tenant)
				}
				for name, call := range calls(c, ctx) {
					made = append(made, name)
					call()
				}
				_, err := tenants.Key.Of(c).List(c.Std()) // of the platform
				return err
			}})
		got := run(p, with(blobfake.New()), with(kvfake.New()), with(secretsfake.New()), with(kekfake.New()), with(limiterfake.New()), with(jobsfake.New()),
			with(eventsfake.New()), with(tenantsfake.New()), with(echoersfake.New()), with(stampersfake.New()), with(metricsfake.New()), with(tracerfake.New()),
			with(auditfake.New()), with(dialerfake.New()), with(metricsqueryfake.New()), with(logsqueryfake.New()))
		for _, name := range made {
			report := "called " + name + " under " + tenant
			if tenant == "" {
				report += "no tenant"
			}
			if strings.Contains(got, report) == (tenant == "" && slices.Contains(optional, name)) {
				t.Errorf("under %q, %s is reported: %t\n%s", tenant, name, strings.Contains(got, report), got)
			}
		}
		if len(made) == 0 || strings.Contains(got, "List of") {
			t.Errorf("%d calls made; List needs no tenant:\n%s", len(made), got)
		}
	}
}

// The fake of sql records the transactions of the caller path, on sql and on sqlDriver, and
// none of the platform's or of the maintenance role.
func TestRunJudgesTransactions(t *testing.T) {
	nothing := func(sql.Tx) error { return nil }
	for _, c := range []struct {
		name, want string
		call       func(ctx context.Context, db sql.DB, drv driver.Driver, platform sql.Platform) error
	}{
		{"the tenant of the call", "", func(ctx context.Context, db sql.DB, drv driver.Driver, platform sql.Platform) error {
			return errors.Join(db.InTx(ctx, nothing), drv.InTx(ctx, nothing), platform.InTx(context.Background(), nothing), drv.Maintain(context.Background(), nothing))
		}},
		{"no tenant", "called InTx of aiops/sql-fake under no tenant", func(_ context.Context, db sql.DB, _ driver.Driver, _ sql.Platform) error {
			return db.InTx(context.Background(), nothing)
		}},
		{"another tenant on sqlDriver", "called InTx of aiops/sql-fake under default while it was driven as acme", func(ctx context.Context, _ sql.DB, drv driver.Driver, _ sql.Platform) error {
			return drv.InTx(tenantsfake.As(ctx, "default"), nothing)
		}},
	} {
		var failed error
		p := plugin.Define(plugin.Spec[struct{}]{ID: "acme/rows", Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(sql.Key), kernel.Need(driver.DriverKey), kernel.Need(sql.PlatformKey)},
			Durable: durable.Spec{JobKinds: []durable.JobKind{{Name: "work", Class: durable.QueueReport}}, Schema: &durable.Schema{Version: 1,
				Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "CREATE TABLE rows (tenant_id text NOT NULL)"}}}},
			Apply: func(k *kernel.Context, _ *struct{}) error {
				db, drv, platform := sql.Key.Of(k), driver.DriverKey.Of(k), sql.PlatformKey.Of(k)
				return jobs.Key.Of(k).Handle(k, "work", func(ctx context.Context, _ jobs.Job) error {
					err := c.call(ctx, db, drv, platform)
					failed = errors.Join(failed, err)
					return err
				})
			}})
		b := sqlfake.For(t, p)
		if got := run(p, with(jobsfake.New()), twotenants.Fake{Plugin: b.Plugin, Fake: b.Fake}); failed != nil {
			t.Errorf("%s: %v", c.name, failed)
		} else {
			want(t, got, c.want)
		}
	}
}

// What one tenant sent is found in a row of another tenant too, as text and as bytes: sql is
// the store of every stateful plugin.
func TestRunFailsOnARowThatHoldsWhatAnotherTenantSent(t *testing.T) {
	type text struct {
		Body string `sql:"body"`
	}
	type bytes struct {
		Body []byte `sql:"body"`
	}
	keepsRows(t, "text", func(b []byte) text { return text{string(b)} })
	keepsRows(t, "bytea", func(b []byte) bytes { return bytes{b} })
}

// keepsRows runs a plugin that inserts, for a tenant, what it was sent before.
func keepsRows[R any](t *testing.T, column string, rowOf func([]byte) R) {
	insert := sql.Insert[R, R]("keep", "rows")
	var kept []byte
	p := plugin.Define(plugin.Spec[struct{}]{ID: "acme/rows", Inject: []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(sql.Key)},
		Durable: durable.Spec{JobKinds: []durable.JobKind{{Name: "work", Class: durable.QueueReport}}, Schema: &durable.Schema{Version: 1,
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{insert}},
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "CREATE TABLE rows (tenant_id text NOT NULL, body " + column + ")"}}}},
		Apply: func(k *kernel.Context, _ *struct{}) error {
			db := sql.Key.Of(k)
			return jobs.Key.Of(k).Handle(k, "work", func(ctx context.Context, j jobs.Job) error {
				defer func() { kept = j.Payload }()
				if kept == nil {
					kept = j.Payload
				}
				return db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, insert, rowOf(kept)); return err })
			})
		}})
	b := sqlfake.For(t, p)
	want(t, run(p, with(jobsfake.New()), twotenants.Fake{Plugin: b.Plugin, Fake: b.Fake}), "a row of globex in acme__rows.rows holds what acme sent")
}
