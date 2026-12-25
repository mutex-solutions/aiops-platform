// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/mutex-solutions/aiops-platform/plugins/durable/internal/core"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// ADR-042 decision 3: a scope is in use while any row of the composition has it as its
// plugin or its artifact, whatever the row does now, and the refusal names the rows.
func TestPurgeRefusesAComposedRow(t *testing.T) {
	const id, pack = "aiops/scoped", "acme/pack"
	row := composition.Row{ID: "one", Plugin: id, State: kernel.Pending}
	in := composition.Row{ID: "two", Plugin: id, Origin: pack, State: kernel.Pending}
	other := composition.Row{ID: "other", Plugin: "aiops/other", State: kernel.Pending}
	lost := composition.Row{ID: "acme/pack:db", State: kernel.Pending, Denied: true} // of an artifact whose bundle does not compose
	process := func(rows, unmounted []composition.Row, uncomposed ...string) *composition.Generation {
		return &composition.Generation{Scope: composition.ScopeProcess, Rows: append(rows, other), Unmounted: unmounted, Uncomposed: uncomposed}
	}
	for name, c := range map[string]struct {
		g       *composition.Generation
		mounted []composition.Row
		scope   string
		rows    string // "" for a purge that runs
	}{
		"mounted":                   {process([]composition.Row{row}, nil), []composition.Row{row, other}, id, "[one]"},
		"disabled or of a role":     {process(nil, []composition.Row{row}), []composition.Row{other}, id, "[one], of which [one] are disabled"},
		"of a candidate":            {process(nil, nil), []composition.Row{other, row}, id, "[one]"},
		"by its artifact":           {process([]composition.Row{in}, nil), []composition.Row{in, other}, pack, "[two]"},
		"a plugin under a pack":     {process([]composition.Row{in}, nil), []composition.Row{in, other}, id, "[two]"},
		"two rows":                  {process([]composition.Row{row}, []composition.Row{in}), []composition.Row{row, other}, id, "[one two], of which [two] are disabled"},
		"of durable":                {process(nil, nil), []composition.Row{other}, ID, "[" + ID + "]"},
		"no composition to compare": {nil, nil, id, "no committed composition"},
		"in no row":                 {process(nil, nil), []composition.Row{other}, id, ""},
		"in a row that is lost":     {process(nil, []composition.Row{lost}, pack), []composition.Row{other}, id, "[acme/pack]"},
		"in a row of an artifact that did not compose": {process(nil, nil, pack), []composition.Row{other}, id, "[acme/pack]"}, // and is off
		"another artifact": {process([]composition.Row{in}, nil), []composition.Row{in, other}, "acme/two", ""},
	} {
		t.Run(name, func(t *testing.T) {
			db := sqlfake.For(t, Plugin)
			_, launchP := launchfake.New()
			comp, compP := compositionfake.New()
			_, tenantsP := tenantsfake.New()
			root := kerneltest.New(t)
			kerneltest.Mount(root, db.Plugin, launchP, compP, tenantsP)
			active(t, root.Plugin(NewWithMemory(NewMemory()), onSite(db)))
			if c.g != nil {
				comp.Commit(*c.g)
			}
			comp.Mount(composition.ScopeProcess, c.mounted)
			_, err := purgeOn(t, root).Purge(t.Context(), c.scope, "default")
			if c.rows == "" && err != nil || c.rows != "" && (!errors.Is(err, sd.ErrInUse) || !strings.Contains(err.Error(), c.rows)) {
				t.Errorf("Purge = %v, want it refused for %q", err, c.rows)
			}
		})
	}
}

// ADR-042 decision 4, step 2: a purge asks every reconciler, also for a scope with nothing on
// record, so that state which its plugin did not declare does not stay. It has no name to
// answer for that state, and plugin purge says so.
func TestPurgeAsksEveryReconcilerWithoutARecord(t *testing.T) {
	root, _, _, _ := mountProvider(t)
	var asked []string
	active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/kv", Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return sd.Key.Of(c).Declare(c, sd.KindKV, func(_ context.Context, op sd.Operation, scope string) error {
				if op == sd.OpPurge {
					asked = append(asked, scope)
				}
				return nil
			})
		}}), nil))
	if dropped, err := purgeOn(t, root).Purge(t.Context(), "acme/undeclared", "default"); err != nil || len(dropped) != 0 || !slices.Equal(asked, []string{"acme/undeclared"}) {
		t.Errorf("Purge = %v, %v, and kv was asked for %q; want no name and the scope asked for", dropped, err, asked)
	}
}

// ADR-064 decision 3: who declares is read from the view that durable gave the consumer,
// and never from the context that Declare receives.
func TestDeclareReadsItsCallerFromTheView(t *testing.T) {
	root, _, lf, _ := mountProvider(t)
	provides := map[kernel.Entry]string{}
	lf.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "test/" + provides[e], Provides: []string{provides[e]}}, true
	}
	views, contexts := map[string]sd.Durable{}, map[string]*kernel.Context{}
	for _, key := range []string{"kv", "blob"} {
		active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/" + key, Inject: []kernel.Dep{kernel.Need(sd.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				entry, _ := kernel.EntryOf(c)
				provides[entry], views[key], contexts[key] = key, sd.Key.Of(c), c
				return nil
			}}), nil))
	}
	nothing := func(context.Context, sd.Operation, string) error { return nil }
	if err := views["blob"].Declare(contexts["kv"], sd.KindKV, nothing); !errors.Is(err, core.ErrKindNotProvided) {
		t.Errorf("a provider of blob that hands over the context of one of kv declares kv: %v, want ErrKindNotProvided", err)
	}
	if err := views["kv"].Declare(contexts["blob"], sd.KindKV, nothing); err != nil {
		t.Errorf("the provider of kv = %v", err)
	}
}

// A candidate that is restored may have brought records under two scopes: job kinds stay
// the plugin's, and a prefix is its artifact's (ADR-064 decisions 26 and 28).
func TestRestoredCandidateDetachesBothScopes(t *testing.T) {
	info := launch.ModuleInfo{ID: "aiops/scoped", Durable: prefixes("kv")}
	info.Durable.Entries = append(info.Durable.Entries, map[string]any{"kind": "jobKind", "name": "scan", "class": "report"})
	l := leadRows(t, info)
	rows := l.mount("acme/pack")
	l.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: rows}) // composed and disabled
	l.operate(reload.RolledBack, rows)
	want := []string{"acme/pack kv acme/pack aiops/scoped detached", "aiops/scoped jobs scoped aiops/scoped detached"}
	if got := recorded(l.mem, "acme/pack", info.ID); !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}
}

// ADR-062 decision 29: a purge ends with its context, also while it waits for the lock that
// another purge or an expansion holds, so the row that asked for it unloads at once.
func TestPurgeStopsWaitingWithItsContext(t *testing.T) {
	root, _, _, _ := mountProvider(t)
	began, release := make(chan struct{}), make(chan struct{})
	active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/kv", Inject: []kernel.Dep{kernel.Need(sd.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return sd.Key.Of(c).Declare(c, sd.KindKV, func(_ context.Context, op sd.Operation, _ string) error {
				if op == sd.OpPurge {
					close(began)
					<-release // a store that does not answer
				}
				return nil
			})
		}}), nil))
	p := purgeOn(t, root)
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := p.Purge(t.Context(), "aiops/one", "default"); first <- err }()
	<-began
	ctx, cancel := context.WithCancel(t.Context())
	go func() { _, err := p.Purge(ctx, "aiops/two", "default"); second <- err }()
	cancel()
	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("a purge whose context ended = %v, want it canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a purge whose context ended still waits for the one before it")
	}
	close(release)
	if err := <-first; err != nil {
		t.Errorf("the purge that ran = %v", err)
	}
}
