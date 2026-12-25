// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// lead is a leader on PostgreSQL and the fakes of its other needs, with what a test drives and reads.
type lead struct {
	t       testing.TB
	mem     *Memory
	d       sd.Durable
	caller  *kernel.Context // of a row that provides every kind
	comp    *compositionfake.Reader
	reload  *reloadfake.Reload
	loader  *loaderfake.Loader
	metrics *metricsfake.Fake
	info    launch.ModuleInfo
	entry   kernel.Entry
	rows    map[string]launch.MountedModule
}

// leadRows mounts a leader that finds a row of info mounted for each origin, "" for none.
func leadRows(t testing.TB, info launch.ModuleInfo, origins ...string) *lead {
	t.Helper()
	l := &lead{t: t, mem: NewMemory(), info: info}
	root := kerneltest.New(t)
	probe := kernel.Define(kernel.Plugin{ID: info.ID, Apply: func(c *kernel.Context, _ any) error { l.entry, _ = kernel.EntryOf(c); return nil }})
	if err := root.Plugin(probe, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	lf, launchP := launchfake.New()
	lf.MountedFn = func() map[string]launch.MountedModule { return l.rows }
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if e != l.entry {
			return launch.ModuleInfo{ID: "test/provider", Provides: []string{"kv", "blob", "jobs", "events", "secrets"}}, true
		}
		row := info
		if row.Scope = origin; origin == "" {
			row.Scope = info.ID
		}
		return row, true
	}
	lf.SchemasFn = func(kernel.Entry, string) (launch.Schema, bool) {
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, true
	}
	var compP, reloadP, loaderP, metricsP kernel.Plugin
	l.comp, compP = compositionfake.New()
	l.reload, reloadP = reloadfake.New()
	l.loader, loaderP = loaderfake.New()
	l.metrics, metricsP = metricsfake.New()
	l.comp.Mount(composition.ScopeProcess, l.mount(origins...))
	db := sqlfake.For(t, Plugin)
	_, tenantsP := tenantsfake.New()
	kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP, reloadP, loaderP, metricsP)
	active(t, root.Plugin(NewWithMemory(l.mem), onSite(db)))
	active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/provider", Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error { l.d, l.caller = sd.Key.Of(c), c; return nil }}), nil))
	return l
}

// mount makes the rows of info that the launcher answers for, one for each origin.
func (l *lead) mount(origins ...string) (rows []composition.Row) {
	l.rows = map[string]launch.MountedModule{}
	for i, origin := range origins {
		id := fmt.Sprintf("row-%d", i)
		l.rows[id] = launch.MountedModule{Entry: l.entry, Origin: origin}
		rows = append(rows, composition.Row{ID: id, Plugin: l.info.ID, Origin: origin, State: kernel.Pending})
	}
	return rows
}

// operate runs one reload that mounts rows and ends as status; a restored generation is
// the one committed before.
func (l *lead) operate(status reload.Status, rows []composition.Row) {
	l.t.Helper()
	old, _ := l.comp.Committed(composition.ScopeProcess)
	ctx := l.t.Context()
	err := l.reload.Progress(ctx, reload.Result{Status: reload.Running, Stage: reload.StageApply})
	l.comp.Mount(composition.ScopeProcess, rows)
	err = errors.Join(err, l.loader.Create(ctx, loader.EntrySpec{ID: fmt.Sprintf("op-%d", len(l.loader.Entries())), Plugin: l.info.ID, Enabled: true}))
	old.Scope = composition.ScopeProcess
	if status == reload.Passed {
		old.Rows = rows
	}
	l.comp.Commit(old)
	if err := errors.Join(err, l.reload.Progress(ctx, reload.Result{Status: status})); err != nil {
		l.t.Fatal(err)
	}
}

func recorded(mem *Memory, scopes ...string) []string {
	var out []string
	for _, scope := range scopes {
		for _, ns := range mem.Namespaces(scope, "default") {
			out = append(out, fmt.Sprintf("%s %s %s %s %s", ns.Scope, ns.Kind, ns.Name, ns.PluginID, ns.State))
		}
	}
	return out
}

func prefixes(kinds ...string) launch.Durable {
	var d launch.Durable
	for _, k := range kinds {
		d.Entries = append(d.Entries, map[string]any{"kind": k})
	}
	return d
}

// ADR-064 decision 26: two packs that instantiate one plugin share no entry.
func TestTwoArtifactsOfOnePluginGetTheirOwnScopes(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")}, "acme/one", "acme/two", "")
	var created []string
	if err := l.d.Declare(l.caller, sd.KindKV, func(_ context.Context, op sd.Operation, scope string) error {
		created = append(created, string(op)+" "+scope)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"create acme/one", "create acme/two", "create aiops/scoped"}; !slices.Equal(created, want) {
		t.Errorf("created %q, want %q", created, want)
	}
	want := []string{"acme/one kv acme/one aiops/scoped active", "acme/two kv acme/two aiops/scoped active", "aiops/scoped kv aiops/scoped aiops/scoped active"}
	if got := recorded(l.mem, "acme/one", "acme/two", "aiops/scoped"); !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}
}

// The rows of two plugins under one artifact share its scope, and so its entries.
func TestTwoPluginsOfOneArtifactShareItsScope(t *testing.T) {
	m := NewMemory()
	for _, id := range []string{"aiops/one", "aiops/two"} {
		if err := m.RecordNamespace(id, "acme/pack", "default", sd.KindKV, "acme/pack"); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := recorded(m, "acme/pack"), []string{"acme/pack kv acme/pack aiops/one active"}; !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}
}

// ADR-064 decision 9: durable calls each reconciler with the handle of the tenant.
func TestCreateCarriesTheTenantHandle(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("blob")}, "")
	tenant := ""
	if err := l.d.Declare(l.caller, sd.KindBlob, func(ctx context.Context, _ sd.Operation, _ string) error {
		h, _ := tenants.FromContext(ctx)
		tenant = h.Tenant()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if tenant != "default" {
		t.Errorf("the reconciler got the handle of %q, want default", tenant)
	}
}

// A namespace that its reconciler cannot create costs the row that needs it alone, and is
// asked for again when the composition changes.
func TestAFailedCreateCostsItsOwnRow(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")})
	var created []string
	broken := true
	if err := l.d.Declare(l.caller, sd.KindKV, func(_ context.Context, _ sd.Operation, scope string) error {
		created = append(created, scope)
		if broken && scope == "acme/one" {
			return kernel.ErrInactive // as a provider that is unloading, which ends no pass
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	l.operate(reload.Passed, l.mount("acme/one", "acme/two"))
	broken = false
	l.operate(reload.Passed, l.mount("acme/one", "acme/two"))
	if want := []string{"acme/one", "acme/two", "acme/one"}; !slices.Equal(created, want) {
		t.Errorf("created %q, want %q", created, want)
	}
}

// ADR-064 decisions 9 and 26: the registry holds each namespace of a mounted row, also of
// a kind that no provider reconciles yet, so that a later purge can name it. A schema and
// job kinds stay the plugin's; a subscriber owns its acknowledgements.
func TestExpandRecordsNamespaces(t *testing.T) {
	info := launch.ModuleInfo{ID: "acme/full", Inject: []string{"events", "sql"}, Durable: prefixes("kv", "blob", "secretScope")}
	for _, name := range []string{"scan", "report"} {
		info.Durable.Entries = append(info.Durable.Entries, map[string]any{"kind": "jobKind", "name": name, "class": "report"})
	}
	l := leadRows(t, info, "acme/pack")
	want := []string{
		"acme/full jobs acme__full acme/full active",
		"acme/pack blob acme/pack acme/full active", "acme/pack events acme/pack acme/full active",
		"acme/pack kv acme/pack acme/full active", "acme/pack secrets acme/pack acme/full active",
	}
	if got := recorded(l.mem, "acme/full", "acme/pack"); !slices.Equal(got, want) {
		t.Errorf("recorded\n%q, want\n%q", got, want)
	}
}

// ADR-064 decision 28: what was created for a candidate that is restored stays and is
// recorded detached, and a later generation that holds the row attaches it again. The
// namespaces of a committed row are left alone.
func TestRestoredCandidateDetachesItsNamespaces(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")}, "acme/one")
	want := func(one, two string) {
		t.Helper()
		got := recorded(l.mem, "acme/one", "acme/two")
		if want := []string{"acme/one kv acme/one aiops/scoped " + one, "acme/two kv acme/two aiops/scoped " + two}; !slices.Equal(got, want) {
			t.Errorf("recorded %q, want %q", got, want)
		}
	}
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: l.mount("acme/one")})
	l.operate(reload.RolledBack, l.mount("acme/one", "acme/two"))
	want("active", "detached")
	l.operate(reload.RolledBack, l.mount("acme/one", "acme/two"))
	want("active", "detached")
	l.operate(reload.Passed, l.mount("acme/one", "acme/two"))
	want("active", "active")
}

// A row of tenant scope runs as its copies in the trees, and the generation names it among the
// rows that the process does not mount. What was detached is attached again while it runs so,
// and a row that only a denial or an operator keeps from running attaches nothing (ADR-065
// decision 5).
func TestARowOfTenantScopeIsAttached(t *testing.T) {
	l := leadRows(t, launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")}, "acme/one")
	state := func(when, state string, mark func(*composition.Row)) {
		t.Helper()
		row := composition.Row{ID: "each", Plugin: "aiops/scoped", Origin: "acme/one", State: kernel.Pending}
		mark(&row)
		l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{row}})
		l.operate(reload.RolledBack, nil)
		if got, want := recorded(l.mem, "acme/one"), []string{"acme/one kv acme/one aiops/scoped " + state}; !slices.Equal(got, want) {
			t.Errorf("%s: recorded %q, want %q", when, got, want)
		}
	}
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	l.operate(reload.RolledBack, l.mount("acme/one")) // of a candidate that is restored
	state("disabled", "detached", func(*composition.Row) {})
	state("denied", "detached", func(r *composition.Row) { r.Scoped, r.Denied = true, true })
	state("in the trees", "active", func(r *composition.Row) { r.Scoped = true })
	state("disabled again", "active", func(*composition.Row) {}) // a disable keeps
}
