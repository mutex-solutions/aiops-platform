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
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A Disable of a remote row that writes no departure revokes nothing and leaves the
// unit as the library does: empty where nothing enables the plugin, and left where
// another profile renders the row enabled; a genuine departure still revokes the pin
// and stops the unit (§4 (cc); ADR-061 decisions 17 and 49; ADR-063 decision 68).
func TestDisableWithoutWriteKeepsPinLikeLibrary(t *testing.T) {
	id := conformance.EchoRemote.ID
	disabled := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id}
	enabled := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id, Enabled: true}
	cases := []struct {
		name     string
		profiles []string
		enabled  []string
		rendered map[string]launch.Rendered
		wantUnit operations.UnitDone
		wantPin  bool
		wantStop bool
	}{
		{
			name:     "unchanged disabled row",
			profiles: []string{"dev"},
			rendered: map[string]launch.Rendered{"dev": {Composition: launch.Composition{Rows: []launch.Row{disabled}}}},
			wantUnit: operations.UnitDone{},
			wantPin:  true,
		},
		{
			name:     "unchanged disabled row, another profile enables it",
			profiles: []string{"dev", "ops"},
			rendered: map[string]launch.Rendered{
				"dev": {Composition: launch.Composition{Rows: []launch.Row{disabled}}},
				"ops": {Composition: launch.Composition{Rows: []launch.Row{enabled}}},
			},
			wantUnit: operations.UnitDone{ID: id, Outcome: operations.UnitLeft},
			wantPin:  true,
		},
		{
			name:     "genuine departure",
			profiles: []string{"dev"},
			enabled:  []string{"dev"},
			rendered: map[string]launch.Rendered{"dev": {Composition: launch.Composition{Rows: []launch.Row{disabled}}}},
			wantUnit: operations.UnitDone{ID: id, Outcome: operations.UnitStopped, Target: "compose"},
			wantStop: true,
		},
		{
			name:     "genuine departure, another profile enables it",
			profiles: []string{"dev", "ops"},
			enabled:  []string{"dev"},
			rendered: map[string]launch.Rendered{
				"dev": {Composition: launch.Composition{Rows: []launch.Row{disabled}}},
				"ops": {Composition: launch.Composition{Rows: []launch.Row{enabled}}},
			},
			wantUnit: operations.UnitDone{ID: id, Outcome: operations.UnitLeft},
			wantPin:  true,
		},
	}
	for _, tc := range cases {
		f, p := fake.NewWith(fake.Config{
			Shipped:  conformance.Shipped,
			Rendered: tc.rendered,
			Remote:   map[string]fake.Remote{id: {Profiles: tc.profiles, Enabled: tc.enabled}},
			Runtime:  fake.Runtime{Kernel: "k", Running: []string{id}},
		})
		root := kerneltest.New(t)
		fb := root.Plugin(p, nil)
		deftest.Active(t, fb)
		_, _, ops := deftest.Consume(t, root, operations.Key)
		home := filepath.Join(t.TempDir(), "home")
		before, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		ch, err := ops.Disable(t.Context(), operations.RowRequest{Home: home, Profile: "dev", Row: conformance.RemoteRow})
		after, homeErr := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
		if homeErr != nil {
			t.Fatal(homeErr)
		}
		kept := before.Remote.IDs[id].Pin == after.Remote.IDs[id].Pin
		if err != nil || ch.Unit != tc.wantUnit || kept != tc.wantPin || before.Remote.IDs[id].Pin == "" ||
			slices.Contains(f.Units(), "stop "+id) != tc.wantStop {
			t.Errorf("%s: Disable = %+v, %v, units %q, pin kept %v; want unit %+v, pin kept %v, stop %v",
				tc.name, ch, err, f.Units(), kept, tc.wantUnit, tc.wantPin, tc.wantStop)
		}
	}
}

// A remote disable with nothing to write does not submit a generation
// (ADR-061 decision 17), so a refusal of the process cannot affect it.
func TestDisableWithoutWriteDoesNotSubmit(t *testing.T) {
	id := conformance.EchoRemote.ID
	row := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id}
	f, p := fake.NewWith(fake.Config{
		Shipped:  conformance.Shipped,
		Rendered: map[string]launch.Rendered{"dev": {Composition: launch.Composition{Rows: []launch.Row{row}}}},
		Remote:   map[string]fake.Remote{id: {Profiles: []string{"dev"}}},
		Process:  operations.SubmitRefused,
	})
	root := kerneltest.New(t)
	deftest.Active(t, root.Plugin(p, nil))
	_, _, ops := deftest.Consume(t, root, operations.Key)
	ch, err := ops.Disable(t.Context(), operations.RowRequest{Home: filepath.Join(t.TempDir(), "home"), Profile: "dev", Row: row.ID})
	if err != nil || ch.Error != nil || ch.Result != nil || ch.Outcome != "" || len(ch.Written) != 0 || len(f.Units()) != 0 {
		t.Errorf("Disable without a departure: %+v, %v; want no write, submission or unit action", ch, err)
	}
}

// The fake writes the disable of a row that its Rendered lists as lost, as the library does:
// a gate expects the row until an operator disables it (ADR-066 decision 6).
func TestDisableOfALostRow(t *testing.T) {
	_, p := fake.NewWith(fake.Config{
		Shipped:  conformance.Shipped,
		Rendered: map[string]launch.Rendered{"dev": {Composition: launch.Composition{Lost: []string{"pack:echo"}}}},
	})
	root := kerneltest.New(t)
	deftest.Active(t, root.Plugin(p, nil))
	_, _, ops := deftest.Consume(t, root, operations.Key)
	for _, row := range []string{"pack:echo", "pack"} {
		home := filepath.Join(t.TempDir(), "home")
		ch, err := ops.Disable(t.Context(), operations.RowRequest{Home: home, Profile: "dev", Row: row})
		h, herr := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
		if on, held := h.Enabled[row]; err != nil || herr != nil || on || !held {
			t.Errorf("Disable of %s = %+v, %v; want the departure written", row, ch, err)
		}
	}
}
