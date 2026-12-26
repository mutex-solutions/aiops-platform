// SPDX-License-Identifier: Apache-2.0

package reload_test

import (
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestStatusDone(t *testing.T) {
	for s, want := range map[reload.Status]bool{
		reload.Queued: false, reload.Running: false, reload.Passed: true,
		reload.RolledBack: true, reload.RollbackFailed: true, reload.Rejected: true, reload.Abandoned: true,
	} {
		if s.Done() != want {
			t.Errorf("%s.Done() = %v, want %v", s, !want, want)
		}
	}
}

func TestKeyClassAndEvent(t *testing.T) {
	if reload.Key.Name() != "reload" || reload.Key.Major() != 0 {
		t.Fatalf("key = %s@%d", reload.Key.Name(), reload.Key.Major())
	}
	if reload.Applied.Name() != "composition/applied" || reload.Applied.Owner().Name() != "reload" {
		t.Fatalf("event = %s owned by %v", reload.Applied.Name(), reload.Applied.Owner())
	}
	if reload.Operation.Name() != "reload/operation" || reload.Operation.Owner().Name() != "reload" {
		t.Fatalf("event = %s owned by %v", reload.Operation.Name(), reload.Operation.Owner())
	}
	if reload.Committer.Name() != "reload/committer" || reload.Committer.Owner().Name() != "reload" {
		t.Fatalf("event = %s owned by %v", reload.Committer.Name(), reload.Committer.Owner())
	}
	_, prov := fake.New()
	want := kernel.Define(kernel.Plugin{ID: "aiops/listed",
		Inject: []kernel.Dep{kernel.Need(reload.Key)},
		Apply:  func(c *kernel.Context, _ any) error { _ = reload.Key.Of(c); return nil }})
	other := kernel.Define(kernel.Plugin{ID: "aiops/other",
		Inject: []kernel.Dep{kernel.Need(reload.Key)},
		Apply:  func(c *kernel.Context, _ any) error { _ = reload.Key.Of(c); return nil }})
	root := deftest.Bound(t, deftest.Config(nil, kernel.Bindings{reload.Key: {want}}))
	deftest.Active(t, root.Plugin(prov, nil))
	deftest.Active(t, root.Plugin(want, nil))
	err := deftest.Failure(t, root.Plugin(other, nil))
	if !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("unlisted consumer: err = %v, want ErrBinding", err)
	}
}

// A composition needs the key's provider wherever that row runs, and not where the row or
// a group above it is disabled.
func TestComposes(t *testing.T) {
	l, _ := launchfake.New()
	l.Modules = []launch.CatalogEntry{{ID: "aiops/store", Provides: []string{"other", "reload"}}, {ID: "aiops/none"}}
	row := func(id, plugin, parent string, on bool) launch.Row {
		return launch.Row{ID: id, Plugin: plugin, Parent: parent, Enabled: on, Roles: []string{"worker"}}
	}
	for name, tc := range map[string]struct {
		rows []launch.Row
		want bool
	}{
		"no row":              {nil, false},
		"no provider":         {[]launch.Row{row("a", "aiops/none", "", true), row("b", "acme/unknown", "", true)}, false},
		"an enabled provider": {[]launch.Row{row("a", "aiops/store", "", true)}, true},
		"a disabled provider": {[]launch.Row{row("a", "aiops/store", "", false)}, false},
		"under a group":       {[]launch.Row{row("g", "core:group", "", true), row("g:a", "aiops/store", "g", true)}, true},
		"under a disabled group": {[]launch.Row{row("g", "core:group", "", false), row("g:h", "core:group", "g", true),
			row("g:h:a", "aiops/store", "g:h", true)}, false},
	} {
		if got := reload.Composes(launch.Composition{Rows: tc.rows}, l, reload.Key); got != tc.want {
			t.Errorf("%s: Composes = %t, want %t", name, got, tc.want)
		}
	}
}
