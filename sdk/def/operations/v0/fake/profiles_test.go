// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"path/filepath"
	"slices"
	"strings"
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
	if !slices.Equal(before.Bundles, []string{"aiops-core"}) || !slices.Equal(after.Bundles, before.Bundles) {
		t.Errorf("ops bundles before and after disabling dev: %q, %q; want [aiops-core]", before.Bundles, after.Bundles)
	}
	if ch.Unit.Outcome != operations.UnitLeft || before.Remote.IDs[id].Pin != after.Remote.IDs[id].Pin || len(f.Units()) != 0 {
		t.Errorf("disable dev: unit %+v, actions %q; want the unit and pin left for ops", ch.Unit, f.Units())
	}
}

// The shipped dev and cli profiles start with comments. Only their
// bundle lists belong in the Home reading, not the comment or brackets.
func TestInitProfileReadsTheShippedBundleList(t *testing.T) {
	_, p := fake.NewWith(fake.Config{Shipped: map[string][]byte{
		"profiles/dev/profile.yaml": []byte("# Developer profile\nbundles: [aiops-core, aiops-selfhost]\n"),
		"profiles/ops/profile.yaml": []byte("bundles: []\n"),
	}})
	root := kerneltest.New(t)
	deftest.Active(t, root.Plugin(p, nil))
	_, _, ops := deftest.Consume(t, root, operations.Key)
	home := t.TempDir()
	for profile, want := range map[string][]string{"dev": {"aiops-core", "aiops-selfhost"}, "ops": nil} {
		if _, err := ops.InitProfile(t.Context(), operations.ProfileRequest{Home: home, Profile: profile}); err != nil {
			t.Fatal(err)
		}
		got, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: profile})
		if err != nil {
			t.Fatal(err)
		}
		expectfail.Run(t, "profile comments and empty lists become bundle names in the fake", func(t testing.TB) {
			if !slices.Equal(got.Bundles, want) {
				t.Errorf("%s bundles %q; want %q", profile, got.Bundles, want)
			}
		})
	}
}

// A profile that cannot render names no plugin. Warn about that profile
// even on a no-op disable; a mere warning does not invalidate its rows.
func TestSharedUnitRequiresARenderableProfile(t *testing.T) {
	id := conformance.EchoRemote.ID
	for _, tc := range []struct {
		name                     string
		remove, noWrite, warning bool
		want                     string
	}{
		{"disable", false, false, false, operations.UnitStopped},
		{"no-op disable", false, true, false, ""},
		{"remove", true, false, false, operations.UnitStopped},
		{"warning only", false, false, true, operations.UnitLeft},
	} {
		row := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id, Enabled: true}
		dev := row
		dev.Enabled = !tc.noWrite
		f, p := fake.NewWith(fake.Config{
			Shipped: conformance.Shipped,
			Rendered: map[string]launch.Rendered{
				"dev": {Composition: launch.Composition{Rows: []launch.Row{dev}}},
				"ops": {Composition: launch.Composition{Rows: []launch.Row{row}}, Diagnostics: []launch.Diagnostic{{Text: "bad layer", Warning: tc.warning}}},
			},
			Remote:  map[string]fake.Remote{id: {Profiles: []string{"dev", "ops"}}},
			Runtime: fake.Runtime{Kernel: "k", Running: []string{id}},
		})
		root := kerneltest.New(t)
		deftest.Active(t, root.Plugin(p, nil))
		_, _, ops := deftest.Consume(t, root, operations.Key)
		home := t.TempDir()
		var ch operations.Change
		var err error
		if tc.remove {
			ch, err = ops.Remove(t.Context(), operations.RemoveRequest{Home: home, Profile: "dev", ID: id})
		} else {
			ch, err = ops.Disable(t.Context(), operations.RowRequest{Home: home, Profile: "dev", Row: row.ID})
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		after, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		noted := strings.Contains(strings.Join(ch.Notes, "\n"), "ops does not render, so no row of it is read as naming "+id)
		stopped := slices.Contains(f.Units(), "stop "+id)
		pinned := after.Remote.IDs[id].Pin != ""
		if ch.Unit.Outcome != tc.want || noted == tc.warning || stopped != (tc.want == operations.UnitStopped) || pinned != (tc.warning || tc.noWrite) {
			t.Errorf("%s: got unit %+v, notes %q, stopped=%t, pinned=%t; want outcome %q", tc.name, ch.Unit, ch.Notes, stopped, pinned, tc.want)
		}
	}
}
