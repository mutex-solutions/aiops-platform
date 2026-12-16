// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// An explicitly initialized profile has the same bundles as a profile
// copied on first edit. It can keep a unit shared with dev (ADR-061
// decisions 17, 18 and 49).
func TestInitProfileKeepsBundlesAndSharedUnits(t *testing.T) {
	id := conformance.EchoRemote.ID
	row := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id, Enabled: true}
	f, p := fake.NewWith(fake.Config{
		Shipped: conformance.Shipped,
		Rendered: map[string]launch.Rendered{
			"ops": {Composition: launch.Composition{Rows: []launch.Row{row}}},
			"dev": {Composition: launch.Composition{Rows: []launch.Row{row}}},
		},
		Remote:  map[string]fake.Remote{id: {Profiles: []string{"dev"}}},
		Runtime: fake.Runtime{Kernel: "k", Running: []string{id}},
	})
	root := kerneltest.New(t)
	deftest.Active(t, root.Plugin(p, nil))
	_, _, ops := deftest.Consume(t, root, operations.Key)
	home := t.TempDir()
	q := operations.ProfileRequest{Home: home, Profile: "ops"}
	if ch, err := ops.InitProfile(t.Context(), q); err != nil || !slices.Equal(ch.Written, []string{filepath.Join(home, "profiles", "ops", "profile.yaml")}) {
		t.Fatalf("init ops: %+v, %v", ch, err)
	}
	if ch, err := ops.InitProfile(t.Context(), q); err != nil || len(ch.Written) != 0 {
		t.Fatalf("repeat init: %+v, %v; want no write", ch, err)
	}
	before, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "ops"})
	if err != nil || before.Remote.IDs[id].Pin == "" {
		t.Fatalf("expected the initial remote pin: %v", err)
	}
	ch, err := ops.Disable(t.Context(), operations.RowRequest{Home: home, Profile: "dev", Row: row.ID})
	if err != nil {
		t.Fatal(err)
	}
	after, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	expectfail.Run(t, "the fake initializes only the profile name, not its layer", func(t testing.TB) {
		if !slices.Equal(before.Bundles, []string{"aiops-core"}) || !slices.Equal(after.Bundles, before.Bundles) {
			t.Errorf("ops bundles before and after disabling dev: %q, %q; want [aiops-core]", before.Bundles, after.Bundles)
		}
		if ch.Unit.Outcome != operations.UnitLeft || before.Remote.IDs[id].Pin != after.Remote.IDs[id].Pin || len(f.Units()) != 0 {
			t.Errorf("disable dev: unit %+v, actions %q; want the unit and pin left for ops", ch.Unit, f.Units())
		}
	})
}
