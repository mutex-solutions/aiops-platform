// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"context"
	"log/slog"
	nethttp "net/http"
	"slices"
	"sync"
	"testing"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, over TCP on ports that the system picks.
func TestConformance(t *testing.T) { conformance.Run(t, MountHttp) }

// MountHttp is the mount that step 5 of plugin check looks up by its name.
func MountHttp(t *testing.T) *conformance.Subject {
	s := newSite(t, "")
	return &conformance.Subject{Site: s.rows, Provider: s.active(httpserver.New()), Do: s.do, Keep: s.keep, Active: s.activate}
}

// The suite with rows that are disabled where it wants none: a generation that holds a
// disabled row runs it no more than one without it. It leaves no record of the suite.
func TestSuiteWithDisabledRows(t *testing.T) {
	t.Setenv("AIOPS_SUITE_RECORD", "") // deftest.RecordVar, which only sdk/def may import
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		s := newSite(t, "")
		s.disables = true
		return &conformance.Subject{Site: s.rows, Provider: s.active(httpserver.New()), Do: s.do, Keep: s.keep, Active: s.activate}
	})
}

// site is a root with what the row needs: the launcher, a composition that a test commits,
// and a log handler that learns the address of each listener.
type site struct {
	t        *testing.T
	root     *kernel.Root
	rows     *conformance.Site
	comp     *compositionfake.Reader
	launcher *launchfake.Launcher

	mu    sync.Mutex
	addrs map[string]string // by listener, the last one opened
	gen   composition.Generation

	disables bool // keep disables a row that it does not hold
}

func newSite(t *testing.T, role string) *site {
	t.Helper()
	s := &site{t: t, addrs: map[string]string{}, gen: composition.Generation{Scope: composition.ScopeProcess}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = records{s} }))
	s.rows = conformance.NewSite(t, s.root)
	launcher, lp := launchfake.New()
	s.launcher = launcher
	launcher.TableFn, launcher.Flags = s.rows.Table(httpserver.ID), map[string]string{"role": role}
	comp, cp := compositionfake.New()
	s.comp = comp
	comp.Commit(s.gen)
	kerneltest.Mount(s.root, lp, cp)
	return s
}

const anyPort = "127.0.0.1:0"

func listen(public, internal, edge string) map[string]any {
	return map[string]any{"listen": map[string]any{"public": public, "internal": internal, "edge": edge}}
}

// active mounts p on ports that the system picks.
func (s *site) active(p kernel.Plugin) *kernel.Fiber {
	s.t.Helper()
	f := s.root.Plugin(p, listen(anyPort, anyPort, anyPort))
	if err := f.Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	return f
}

// keep holds a pending row of the plugin in the committed generation, or none, or a disabled one.
func (s *site) keep(plugin, origin string, held bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	is := func(r composition.Row) bool { return r.Plugin == plugin && r.Origin == origin }
	s.gen.Rows, s.gen.Unmounted = slices.DeleteFunc(s.gen.Rows, is), slices.DeleteFunc(s.gen.Unmounted, is)
	if held {
		s.gen.Rows = append(s.gen.Rows, composition.Row{ID: plugin + origin, Plugin: plugin, Origin: origin, State: kernel.Pending})
	} else if s.disables {
		s.gen.Unmounted = append(s.gen.Unmounted, composition.Row{ID: plugin + origin, Plugin: plugin, Origin: origin})
	}
	s.comp.Commit(s.gen)
}

// activate says in the committed generation whether the row that keep holds is ACTIVE.
func (s *site) activate(plugin, origin string, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.gen.Rows {
		if r.Plugin == plugin && r.Origin == origin {
			s.gen.Rows[i].State = map[bool]kernel.State{true: kernel.Active, false: kernel.Pending}[active]
		}
	}
	s.comp.Commit(s.gen)
}

func (s *site) addr(l httpdef.Listener) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addrs[string(l)]
}

// do sends r over TCP with its path as it stands and follows no redirect.
func (s *site) do(l httpdef.Listener, r *nethttp.Request) *nethttp.Response {
	s.t.Helper()
	r.RequestURI, r.URL.Scheme, r.URL.Host = "", "http", s.addr(l)
	if r.URL.Path == "*" {
		r.URL.Opaque = "*"
	}
	tr := &nethttp.Transport{DisableKeepAlives: true}
	res, err := tr.RoundTrip(r)
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

// records reads the records "http listener open" of the row.
type records struct{ s *site }

func (records) Enabled(context.Context, slog.Level) bool { return true }
func (r records) WithAttrs([]slog.Attr) slog.Handler     { return r }
func (r records) WithGroup(string) slog.Handler          { return r }
func (r records) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message != "http listener open" {
		return nil
	}
	at := map[string]string{}
	rec.Attrs(func(a slog.Attr) bool { at[a.Key] = a.Value.String(); return true })
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.addrs[at["listener"]] = at["addr"]
	return nil
}
