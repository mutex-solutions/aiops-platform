// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/loader"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// every is a tenants key for which each row is enabled.
type every struct{}

func (every) Enabled(context.Context, string) bool { return true }

// A listener of a gate that admission detached is expected still, so the gate denies until
// the row is ACTIVE or an operator disables it (ADR-066 decision 6). So is one of remote code whose
// value the launcher cannot build: what its manifest lists is known all the same. The loader and the gate
// are the real ones, on the rows as boot commits them (TestCommittedMarksWhatAdmissionDetached).
func TestAGateExpectsTheListenerThatAdmissionDetached(t *testing.T) {
	key := kernel.NewKey[string]("changes", 0)
	changes := gate.New[int, string]("changes/pre-dispatch", key, []string{"allow", "deny"})
	declared := []string{changes.Name()}
	freeze := launch.Row{ID: "freeze", Plugin: "t/freeze", Hooks: declared}
	for name, c := range map[string]struct {
		rows []launch.Row
		lost []string
		want string
	}{
		"no listener":              {nil, nil, "allow"},
		"ACTIVE":                   {[]launch.Row{{ID: "freeze", Plugin: "t/freeze", Enabled: true, Hooks: declared}}, nil, "deny"},
		"disabled by the operator": {[]launch.Row{freeze}, nil, "allow"},
		"denied":                   {[]launch.Row{{ID: "freeze", Plugin: "t/freeze", Denied: true, Hooks: declared}}, nil, "deny"},
		"in a denied group": {[]launch.Row{{ID: "g", Plugin: loaderdef.GroupPlugin, Denied: true, Hooks: []string{}},
			{ID: "g:freeze", Plugin: "t/freeze", Parent: "g", Enabled: true, Hooks: declared}}, nil, "deny"},
		"denied, of a missing module":        {[]launch.Row{{ID: "ghost", Plugin: "t/ghost", Denied: true}}, nil, "deny"},
		"denied, with no listener":           {[]launch.Row{{ID: "other", Plugin: "t/other", Denied: true, Hooks: []string{}}}, nil, "allow"},
		"of an artifact with no bundle left": {nil, []string{"pack:freeze"}, "deny"},
		"its value does not build":           {[]launch.Row{{ID: "freeze", Plugin: "t/remote", Enabled: true, Hooks: declared}}, nil, "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			root := kerneltest.New(t)
			l, launcher := launchfake.New()
			l.RoleName = launch.RoleAll
			l.Current = launch.Composition{Digest: launch.Digest{1}, Rows: c.rows, Lost: c.lost}
			specs := make([]loaderdef.EntrySpec, len(c.rows))
			for i, r := range c.rows {
				specs[i] = loaderdef.EntrySpec{ID: r.ID, Plugin: r.Plugin, Parent: r.Parent, Enabled: r.Enabled}
			}
			listener := kernel.Define(kernel.Plugin{ID: "t/freeze", Hooks: []kernel.HookUse{changes.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
				changes.On(c, kernel.DefaultStage, func(context.Context, int) (string, error) { return "deny", nil })
				return nil
			}})
			var check gate.Checker[int, string]
			owner := kernel.Define(kernel.Plugin{ID: "t/owner", Provides: []kernel.AnyKey{key},
				Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
				Apply: func(c *kernel.Context, _ any) error {
					if err := key.Provide(c, ""); err != nil {
						return err
					}
					check = changes.Bind(c, every{}, composition.Key.Of(c))
					return nil
				}})
			for _, m := range []struct {
				p   kernel.Plugin
				cfg any
			}{{launcher, nil}, {loader.New(), loader.Config{Rows: specs, Batch: root.Batch, Plugins: map[string]kernel.Plugin{"t/freeze": listener},
				Remote: func(string, func(string)) (kernel.Plugin, error) {
					return kernel.Plugin{}, errors.New("a stage that the gate does not have")
				}}}, {owner, nil}} {
				if err := root.Plugin(m.p, m.cfg).Await(t.Context()); err != nil {
					t.Fatalf("%s: %v", m.p.ID, err)
				}
			}
			if err := root.Settle(t.Context()); err != nil && !strings.Contains(err.Error(), "does not have") { // the FAILED row
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), 10*time.Second)
			defer cancel()
			if d := check.Check(ctx, []kernel.Audience{kernel.Unscoped}, 1); d.Verdict != c.want {
				t.Errorf("the gate answers %+v, want %s", d, c.want)
			}
		})
	}
}
