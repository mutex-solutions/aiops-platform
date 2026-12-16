// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A failed restart keeps the write but reports no successful start.
// Only a failed stop leaves the old instance running (ADR-061 decision 45).
func TestStartDoesNotReportAFailedRestartAsSuccessful(t *testing.T) {
	id := conformance.EchoRemote.ID
	const name = "remote-plugin-acme--echo-remote-1076b3611030feea"
	for _, tc := range []struct {
		stage, target, command string
	}{
		{"stop", "compose", "example-runtime restart " + name},
		{"stop", "systemd", "systemctl restart " + name},
		{"start", "compose", ""},
	} {
		rt := fake.Runtime{Program: "example-runtime", Kernel: "kernel", Running: []string{id}, StopFails: tc.stage == "stop", RestartFails: tc.stage == "start"}
		if tc.target == "systemd" {
			rt.Systemd = []string{id}
		}
		f, p := fake.NewWith(fake.Config{Shipped: conformance.Shipped, Runtime: rt,
			Remote: map[string]fake.Remote{id: {Profiles: []string{"dev"}, NoPin: true, NoEndpoint: true}}})
		root := kerneltest.New(t)
		deftest.Active(t, root.Plugin(p, nil))
		_, _, ops := deftest.Consume(t, root, operations.Key)
		home := t.TempDir()
		got, err := ops.Start(t.Context(), operations.StartRequest{Home: home, ID: id})
		if err == nil || !strings.Contains(err.Error(), "the "+tc.stage+" of "+id+" fails") {
			t.Fatalf("%s: expected the %s failure, got %v", tc.target, tc.stage, err)
		}
		after, readErr := ops.Home(t.Context(), operations.HomeRequest{Home: home, Profile: "dev"})
		if r := after.Remote.IDs[id]; readErr != nil || r.Pin == "" || r.Endpoint == "" || len(got.Change.Written) == 0 {
			t.Fatalf("%s: the write was not kept: %v", tc.stage, readErr)
		}
		want := []string{"state " + id, "stop " + id}
		if tc.stage == "start" {
			want = append(want, "start "+id)
		}
		if !slices.Equal(f.Units(), want) {
			t.Fatalf("%s: actions %q, want %q", tc.stage, f.Units(), want)
		}
		expectfail.Run(t, "the fake reports a failed restart as successful", func(t testing.TB) {
			if got.ID != id || got.Target != tc.target || got.Outcome != "" || got.Image != "" || got.Kernel != "" || got.KernelContainer != "" {
				t.Errorf("%s on %s: outcome %q, image %q, kernel %q, container %q; want no successful start", tc.stage, tc.target, got.Outcome, got.Image, got.Kernel, got.KernelContainer)
			}
			if tc.stage == "stop" && (!strings.Contains(err.Error(), "its instance was not stopped") || !strings.Contains(err.Error(), tc.command)) {
				t.Errorf("%s: %v; want the stop failure and %q", tc.target, err, tc.command)
			}
		})
	}
}
