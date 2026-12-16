// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// Enable and Disable write only a departure from the bundle layers (ADR-061 decision
// 17), so a row that the layers already give the requested value writes nothing and
// submits nothing, and a refusal of the socket cannot affect it. A genuine departure
// still submits, a remote enable still checks its endpoint and pin before any write,
// and a remote disable that writes nothing still answers the shared unit left
// (ADR-061 decision 49; ADR-063 decision 68; §4 (cd)).
func TestRowWithoutDepartureSkipsSubmissionLikeLibrary(t *testing.T) {
	id := conformance.EchoRemote.ID
	clock := launch.Row{ID: "clock", Plugin: "aiops/clock", Enabled: true}
	clockOff := launch.Row{ID: "clock", Plugin: "aiops/clock"}
	remoteOff := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id}
	remoteOn := launch.Row{ID: conformance.RemoteRow, Plugin: id, Origin: id, Enabled: true}
	cases := []struct {
		name     string
		rows     map[string][]launch.Row
		remote   map[string]fake.Remote
		row      string
		enable   bool
		wantErr  error
		wantUnit operations.UnitDone
	}{
		{
			name:   "already enabled",
			rows:   map[string][]launch.Row{"dev": {clock}},
			row:    "clock",
			enable: true,
		},
		{
			name: "already disabled",
			rows: map[string][]launch.Row{"dev": {clockOff}},
			row:  "clock",
		},
		{
			name:    "genuine enable departure",
			rows:    map[string][]launch.Row{"dev": {clockOff}},
			row:     "clock",
			enable:  true,
			wantErr: operations.ErrSubmission,
		},
		{
			name:    "genuine disable departure",
			rows:    map[string][]launch.Row{"dev": {clock}},
			row:     "clock",
			wantErr: operations.ErrSubmission,
		},
		{
			name:    "remote enable without pin",
			rows:    map[string][]launch.Row{"dev": {remoteOn}},
			remote:  map[string]fake.Remote{id: {Profiles: []string{"dev"}, NoPin: true}},
			row:     conformance.RemoteRow,
			enable:  true,
			wantErr: operations.ErrRefused,
		},
		{
			name:    "remote enable without endpoint",
			rows:    map[string][]launch.Row{"dev": {remoteOn}},
			remote:  map[string]fake.Remote{id: {Profiles: []string{"dev"}, NoEndpoint: true}},
			row:     conformance.RemoteRow,
			enable:  true,
			wantErr: operations.ErrRefused,
		},
		{
			name: "remote disable without departure, another profile enables it",
			rows: map[string][]launch.Row{
				"dev": {remoteOff},
				"ops": {remoteOn},
			},
			remote:   map[string]fake.Remote{id: {Profiles: []string{"dev", "ops"}}},
			row:      conformance.RemoteRow,
			wantUnit: operations.UnitDone{ID: id, Outcome: operations.UnitLeft},
		},
		{
			name:   "remote disable without departure, nothing else enables it",
			rows:   map[string][]launch.Row{"dev": {remoteOff}},
			remote: map[string]fake.Remote{id: {Profiles: []string{"dev"}}},
			row:    conformance.RemoteRow,
		},
	}
	expectfail.Run(t, "the fake submits Enable and non-remote Disable without a layer departure", func(t testing.TB) {
		for _, tc := range cases {
			rendered := map[string]launch.Rendered{}
			for profile, rows := range tc.rows {
				rendered[profile] = launch.Rendered{Composition: launch.Composition{Rows: rows}}
			}
			f, p := fake.NewWith(fake.Config{
				Shipped:  conformance.Shipped,
				Rendered: rendered,
				Remote:   tc.remote,
				Socket:   operations.SubmitRefused,
			})
			root := kerneltest.New(t)
			deftest.Active(t, root.Plugin(p, nil))
			_, _, ops := deftest.Consume(t, root, operations.Key)
			home := filepath.Join(t.TempDir(), "home")
			q := operations.RowRequest{Home: home, Profile: "dev", Row: tc.row}
			before, err := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
			if err != nil {
				t.Fatal(err)
			}
			call := ops.Disable
			if tc.enable {
				call = ops.Enable
			}
			ch, err := call(t.Context(), q)
			after, homeErr := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
			if homeErr != nil {
				t.Fatal(homeErr)
			}
			if !reflect.DeepEqual(after, before) {
				t.Errorf("%s: the home changed: before %+v, after %+v; want nothing written", tc.name, before, after)
			}
			if len(f.Units()) != 0 {
				t.Errorf("%s: the runtime called %q; want no unit action", tc.name, f.Units())
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("%s: %v; want %v", tc.name, err, tc.wantErr)
				}
				if tc.wantErr == operations.ErrSubmission && ch.Error == nil {
					t.Errorf("%s: %+v; want the error line of the refused submission", tc.name, ch)
				}
				if tc.wantErr == operations.ErrRefused && ch.Result != nil {
					t.Errorf("%s: %+v; want no submission", tc.name, ch)
				}
				continue
			}
			if err != nil || ch.Error != nil || ch.Result != nil || ch.Outcome != "" || ch.Reason != "" || len(ch.IDs) != 0 || len(ch.Written) != 0 || ch.Unit != tc.wantUnit {
				t.Errorf("%s: %+v, %v; want no write or submission, and unit %+v", tc.name, ch, err, tc.wantUnit)
			}
		}
	})
}
