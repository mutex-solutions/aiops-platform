// SPDX-License-Identifier: Apache-2.0

package oncallproviderexternal_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/oncallreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/on-call-provider-external"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "write the cassette of the suite again, from the engine in memory")

const (
	suiteFile = "testdata/suite.cassette.jsonl"
	suiteNote = "The exchanges of the suite of oncallProviders, one list for each of its cases, with the engine in memory of internal/oncallreplay: go test ./plugins/on-call-provider-external -run Records -update writes them. No output of a server is in it."

	service = "11111111-1111-4111-8111-111111111111" // the policy of these tests
	monitor = "22222222-2222-4222-8222-222222222222"
	direct  = "33333333-3333-4333-8333-333333333333"
	href    = "https://oncall.example.com/api/v2/heartbeat/"
)

// people are the ids of who is asked one after the other.
var people = []string{"amy", "ben"}

// site is a root with the fakes of what the row needs beside its registry.
type site struct {
	*testing.T
	root     *kernel.Root
	dialer   *dialerfake.Fake
	secrets  *secretsfake.Fake
	sidecars *sidecarsfake.Sidecars
}

func around(t *testing.T, with ...kerneltest.Option) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t, with...)}
	var dp, sp, cp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: external.ID, Scope: external.ID}, true
	})
	s.sidecars, cp = sidecarsfake.New()
	s.sidecars.Recheck = func() { _ = s.root.Notify(context.Background(), sidecars.Key) }
	kerneltest.Mount(s.root, dp, sp, cp)
	for _, tenant := range []string{"acme", "globex"} {
		s.key(tenant, oncallreplay.Key)
	}
	return s
}

func (s *site) key(tenant, key string) {
	s.secrets.Seed(tenant, external.ID, "", external.APIKey, []byte(key))
}

// bound mounts the row with the bound views of one tenant and no tree, as plugin check does: the tenant of
// a call is then that of its handle.
func (s *site) bound(cfg map[string]any) *kernel.Fiber {
	s.Helper()
	_, views := treesfake.NewBound(external.Plugin)
	kerneltest.Mount(s.root, views)
	return s.root.Plugin(external.Plugin, cfg)
}

// provides mounts the row beside the fake dispatcher, and returns its provider.
func (s *site) provides(cfg map[string]any) oncallproviders.Provider {
	s.Helper()
	reg, p := fake.New()
	kerneltest.Mount(s.root, p)
	must(s, s.bound(cfg).Await(s.Context()))
	must(s, s.root.Settle(s.Context()))
	out, ok := reg.Contribution(external.Name)
	if !ok {
		s.Fatalf("the row registers %q", reg.Inventory())
	}
	return out
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func as(t testing.TB, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// watched is the config with both monitors.
func watched(url string) map[string]any {
	return map[string]any{"endpoint": url + "/", "heartbeat": map[string]any{"monitor": monitor, "direct": direct}}
}

// upstream is the engine in memory with one policy and the two monitors.
func upstream(t testing.TB) *oncallreplay.Engine {
	e := oncallreplay.New(t, external.Document)
	e.Pager(service, people)
	e.Watches(monitor, oncallreplay.Monitor{Href: href + monitor, Minutes: 10})
	e.Watches(direct, oncallreplay.Monitor{Href: href + direct, Minutes: 10})
	return e
}

// caseOf is the case of the suite that a mount is for. The first mount comes before the first case.
func caseOf(t testing.TB) string {
	if _, name, sub := strings.Cut(t.Name(), "/"); sub {
		return name[strings.LastIndex(name, "/")+1:]
	}
	return "register"
}

// The suite of the definition runs on the row against the cassette: each request is the recorded one.
func TestConformance(t *testing.T) { conformance.Run(t, MountOncallproviders) }

// MountOncallproviders is the mount that step 5 of plugin check looks up by its name.
func MountOncallproviders(t *testing.T) (conformance.Subject, *kernel.Root) {
	r := oncallreplay.Play(t, oncallreplay.Load(t, suiteFile), caseOf(t))
	s := around(t)
	nothing := func(string, string) {} // the recording has what became of it
	return conformance.Contribution(s.bound(watched(r.URL())), conformance.Known{Policy: service, Steps: people, Lapse: nothing,
		Answer: func(string, string, string) {},
		Rang:   func(tenant, incident string) []string { return r.Rang(tenant+"/"+incident, people) }}), s.root
}

// The same suite runs on the engine in memory, which takes the steps itself, and what is said there is the
// cassette, line by line.
func TestTheEngineRecordsTheSuite(t *testing.T) {
	var lines []string
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		e, name := upstream(t), caseOf(t)
		e.Record(func(x oncallreplay.Exchange) {
			x.Case = name
			b, err := json.Marshal(x)
			if err != nil {
				t.Error(err)
			}
			lines = append(lines, string(b))
		})
		s := around(t)
		return conformance.Contribution(s.bound(watched(e.URL())), conformance.Known{Policy: service, Steps: people,
			Lapse: func(tenant, incident string) { e.Lapse(tenant + "/" + incident) },
			Answer: func(tenant, incident, by string) {
				e.Answer(tenant+"/"+incident, oncallreplay.Acknowledged, by, "Web")
			},
			Rang: func(tenant, incident string) []string { a, _ := e.Of(tenant + "/" + incident); return a.Rang }}), s.root
	})
	if t.Failed() {
		return
	}
	got := oncallreplay.Header(suiteNote) + "\n" + strings.Join(lines, "\n") + "\n"
	if *update {
		must(t, os.WriteFile(suiteFile, []byte(got), 0o644))
	}
	if held, err := os.ReadFile(suiteFile); err != nil || string(held) != got {
		t.Errorf("%s is not what the suite says to the engine, %v: write it again with -update and read the difference", suiteFile, err)
	}
}

// tree mounts what tenant-trees is for one tenant, and the row in it as the loader does.
func (s *site) tree(tenant string, cfg map[string]any) *kernel.Fiber {
	s.Helper()
	var roots tenants.Roots
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/roots-" + tenant, Inject: []kernel.Dep{kernel.Need(tenants.RootsKey)},
		Apply: func(c *kernel.Context, _ any) error { roots = tenants.RootsKey.Of(c); return nil }}))
	h, _ := tenants.FromContext(as(s, tenant))
	at, err := roots.Tree(h)
	must(s, err)
	rows := make(chan *kernel.Fiber, 1)
	must(s, at.Plugin(kernel.Define(kernel.Plugin{ID: "test/tree-" + tenant, Provides: []kernel.AnyKey{secrets.Bound, sidecars.Bound}, Apply: func(c *kernel.Context, _ any) error {
		realm := c.Isolate(secrets.Bound).Isolate(sidecars.Bound)
		realm.Plugin(kernel.Define(kernel.Plugin{ID: "test/views-" + tenant, Inject: []kernel.Dep{kernel.Need(secrets.Key), kernel.Need(sidecars.Key)},
			Provides: []kernel.AnyKey{secrets.Bound, sidecars.Bound}, Apply: func(c *kernel.Context, _ any) error {
				return errors.Join(secrets.Bound.ProvideFor(c, func(*kernel.Context) secrets.Secrets { return secrets.Bind(c, secrets.Key.Of(c), h) }),
					sidecars.Bound.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return sidecars.Bind(c, caller) }))
			}}), nil)
		rows <- realm.Intercept(composition.Key, composition.RowInfo{ID: "@" + tenant + "/" + external.Name}).Plugin(external.Plugin, cfg)
		return nil
	}}), nil).Await(s.Context()))
	row := <-rows
	must(s, s.root.Settle(s.Context()))
	if st, err := row.State(s.Context()); st != kernel.Active {
		s.Fatalf("the row in the tree of %s is %s, %v", tenant, st, err)
	}
	return row
}
