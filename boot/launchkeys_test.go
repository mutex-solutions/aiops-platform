// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The two consumer-bound keys of launch 0.3, which boot provides (ADR-063 decision 57;
// ADR-041 decision 49; their notes of 2026-12-05).

// The value of a locked remote plugin that the function of the module table builds
// after boot reaches the handshake entry through remoteHandshake when it is a copy of
// the proxy plugin's value, which has its entry, and is refused when it has an entry of
// its own (ADR-034, S2b case 11). The entry judges against the plugin.yaml that install
// kept: its digest is admitted, and another digest is denied with check 3.
func TestTheGateKeyCarriesTheHandshakeEntryToTheProxyAlone(t *testing.T) {
	for name, c := range map[string]struct {
		own  bool
		want State
	}{"a copy of the proxy's value": {false, StateActive}, "a value with an entry of its own": {true, StateFailed}} {
		t.Run(name, func(t *testing.T) {
			r := newRemoteRun(t, remoteRunBundle)
			proxy := r.reg.Modules[RemoteID]
			defined := proxy.Plugin.(kernel.Plugin)
			defined.Inject = append(defined.Inject, kernel.Need(launch.RemoteHandshakeKey))
			proxy.Plugin, proxy.Needs = defined, append(proxy.Needs, launch.RemoteHandshakeKey.Name())
			r.reg.Modules[RemoteID] = proxy
			r.dist.Consumers = append(r.dist.Consumers, Binding{Key: launch.RemoteHandshakeKey.Name(), Plugins: []string{RemoteID}})
			verdicts := make(chan [2]error, 1)
			r.reg.Remote = func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
				m, err := ReadManifest("plugin.yaml", manifest, ManifestLenient)
				if err != nil {
					return kernel.Plugin{}, err
				}
				v := defined
				if c.own {
					v = kernel.Define(defined)
				}
				v.ID = m.ID
				v.Apply = func(ctx *kernel.Context, _ any) error {
					e, err := launch.RemoteHandshakeKey.Of(ctx).Entry(manifest)
					if err != nil {
						return err
					}
					verdicts <- [2]error{e.Verdict([]uint32{0}, []uint32{0}, digestOf(manifest), nil),
						e.Verdict([]uint32{0}, []uint32{0}, "sha256:"+hexA, nil)}
					return nil
				}
				return v, nil
			}
			r.install()
			r.trust()
			done := make(chan int, 1)
			go func() { done <- Run(t.Context(), r.opt) }()
			r.waitReady(t, done)
			if got := rowsByID(r.lastStatus().Rows)["echo:e1"].State; got != c.want {
				t.Errorf("the row of the remote plugin is %s, want %s; stderr:\n%s", got, c.want, r.errb.String())
			}
			if !c.own {
				select {
				case v := <-verdicts:
					var d *HandshakeDenial
					if v[0] != nil || !errors.As(v[1], &d) || d.GateCheck() != CheckRemoteProto {
						t.Errorf("the verdict of the kept digest is %v and of another %v; want nil and a denial of check 3", v[0], v[1])
					}
				case <-time.After(10 * time.Second):
					t.Error("the value of the remote plugin reached no handshake entry")
				}
			}
			if code := stopAndWait(t, r.fixture, done); code != ExitOK {
				t.Errorf("exit %d", code)
			}
		})
	}
}

// sidecarsRun is a run whose module table holds aiops/sidecars-static, which provides
// the keys provides with an availability check that counts its calls and keeps the value
// of sidecarsRecheck that it resolves, a consumer of each of those keys, user-0 of the
// first, and t/intruder, which needs sidecarsRecheck. Where held is set before the start,
// the provider says through Reported that it holds those instances after a report, and
// then, where then is set, that it holds those, and its check refuses every consumer.
type sidecarsRun struct {
	*fixture
	checks  map[string]*atomic.Int32
	recheck chan launch.SidecarsRecheck
	root    chan *kernel.Root
	held    map[string]time.Time
	then    map[string]time.Time
}

func newSidecarsRun(t *testing.T, provides ...string) *sidecarsRun {
	r := &sidecarsRun{checks: map[string]*atomic.Int32{}, recheck: make(chan launch.SidecarsRecheck, 1), root: make(chan *kernel.Root, 1)}
	var keys []kernel.AnyKey
	for _, name := range provides {
		keys = append(keys, kernel.NewKey[string](name, 0))
		r.checks[name] = &atomic.Int32{}
	}
	static := kernel.Define(kernel.Plugin{ID: "aiops/sidecars-static", Provides: keys,
		Inject: []kernel.Dep{kernel.Need(launch.SidecarsRecheckKey)},
		Apply: func(c *kernel.Context, _ any) error {
			rc := launch.SidecarsRecheckKey.Of(c)
			r.recheck <- rc
			var errs []error
			if r.held != nil {
				errs = append(errs, rc.Reported(r.held))
			}
			if r.then != nil {
				errs = append(errs, rc.Reported(r.then))
			}
			for _, k := range keys {
				n := r.checks[k.Name()]
				errs = append(errs, k.(kernel.Key[string]).Provide(c, k.Name(), kernel.Available(func(*kernel.Context) bool { n.Add(1); return r.held == nil })))
			}
			return errors.Join(errs...)
		}})
	specs := []string{"id: static, plugin: aiops/sidecars-static, roles: [api]", "id: intruder, plugin: t/intruder, roles: [api]"}
	extra := []ModuleEntry{{ID: "aiops/sidecars-static", Module: "example.test/sidecars-static", Version: "v0.1.0", Plugin: static,
		Provides: provides, Needs: []string{launch.SidecarsRecheckKey.Name()}},
		toy(toySpec{id: "t/intruder", needs: []kernel.AnyKey{launch.SidecarsRecheckKey}})}
	for i, k := range keys {
		specs = append(specs, fmt.Sprintf("id: user-%d, plugin: t/user-%d, roles: [api]", i, i))
		extra = append(extra, toy(toySpec{id: fmt.Sprintf("t/user-%d", i), needs: []kernel.AnyKey{k}}))
	}
	r.fixture = newFixture(t, rows(specs...), extra...)
	r.dist.Consumers = append(r.dist.Consumers, Binding{Key: launch.SidecarsRecheckKey.Name(), Plugins: []string{"aiops/sidecars-static"}})
	r.opt.Kernel = func(k *kernel.Root) { r.root <- k }
	return r
}

// resolved returns the value of sidecarsRecheck that aiops/sidecars-static resolved, and
// ends the test when it resolved none.
func (r *sidecarsRun) resolved(t *testing.T) launch.SidecarsRecheck {
	t.Helper()
	select {
	case rc := <-r.recheck:
		return rc
	case <-time.After(10 * time.Second):
		t.Fatalf("aiops/sidecars-static resolved no sidecarsRecheck; stderr:\n%s", r.errb.String())
	}
	return nil
}

// The recheck that boot provides notifies the key sidecars alone, which it finds by its
// name in the key table, and only aiops/sidecars-static resolves it: the gate denies
// another row that needs it (check 7). With no key sidecars in the key table it says so.
func TestTheRecheckNotifiesSidecarsAlone(t *testing.T) {
	r := newSidecarsRun(t, "sidecars", "toy.other")
	done := r.start(t.Context())
	r.waitReady(t, done)
	root := <-r.root
	rc := r.resolved(t)
	rows := rowsByID(r.lastStatus().Rows)
	if rows["user-0"].State != StateActive || rows["intruder"].State == StateActive {
		t.Errorf("the consumer is %s and the intruder %s; want ACTIVE and not ACTIVE", rows["user-0"].State, rows["intruder"].State)
	}
	before := map[string]int32{"sidecars": r.checks["sidecars"].Load(), "toy.other": r.checks["toy.other"].Load()}
	if err := rc.Recheck(); err != nil {
		t.Fatalf("Recheck = %v", err)
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, o := r.checks["sidecars"].Load(), r.checks["toy.other"].Load(); s <= before["sidecars"] || o != before["toy.other"] {
		t.Errorf("after Recheck the checks of sidecars went from %d to %d and of toy.other from %d to %d; want sidecars alone",
			before["sidecars"], s, before["toy.other"], o)
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Errorf("exit %d", code)
	}

	r = newSidecarsRun(t, "toy.other")
	done = r.start(t.Context())
	r.waitReady(t, done)
	<-r.root
	if err := r.resolved(t).Recheck(); err == nil {
		t.Error("Recheck with no key sidecars in the key table = nil")
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Errorf("exit %d", code)
	}
}

// After a report the row of the instance that the provider of sidecars holds is PENDING
// and says what it waits for: the key, the instance and the time of the report, which
// the provider gives through Reported (ADR-041 decisions 18, "The report", and 37). The
// instance of a remote row is its plugin id (ADR-047 decision 64), so the provider of
// the case holds t/user-0, the plugin of the row user-0, and its check refuses it. What
// the provider says is whole at each call (launch 0.4), so an instance that has left
// what it said last is named no longer, while the check still refuses the row.
func TestAReportedInstanceIsNamedInTheStatusOfItsRow(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		then map[string]time.Time
		want bool // the status names the report
	}{
		{"a report", nil, true},
		{"a report and then none", map[string]time.Time{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newSidecarsRun(t, "sidecars")
			r.held, r.then = map[string]time.Time{"t/user-0": at}, c.then
			done := r.start(t.Context())
			r.waitReady(t, done)
			<-r.root
			r.resolved(t)
			want := []string{"sidecars: t/user-0 reported at 2026-12-06T10:00:00Z"}
			row := rowsByID(r.lastStatus().Rows)["user-0"]
			named := slices.ContainsFunc(row.WaitsFor, func(s string) bool { return strings.Contains(s, "reported at") })
			if row.State != StatePending || named != c.want || c.want && !slices.Equal(row.WaitsFor, want) {
				t.Errorf("the row user-0 is %s and waits for %q; want PENDING, and %q named %v", row.State, row.WaitsFor, want[0], c.want)
			}
			if code := stopAndWait(t, r.fixture, done); code != ExitOK {
				t.Errorf("exit %d", code)
			}
		})
	}
}
