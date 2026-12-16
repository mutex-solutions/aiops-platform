// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Without a confirmed result the profile edit and stop stand, but the
// remote files stay until removal is confirmed (ADR-061 decisions 17,
// 18 and 49). The pin goes with the profile edit, not with file cleanup.
func TestRemoveKeepsRemoteFilesWithoutAConfirmedResult(t *testing.T) {
	id := conformance.EchoRemote.ID
	for _, socket := range []string{operations.NoFinalResult, operations.VerdictUnknown, operations.ReasonNoAnswer} {
		s := mount(t, conformance.Setup{
			Shipped: conformance.Shipped, Rendered: conformance.Rendered, Socket: socket,
			Remote: map[string]conformance.Remote{id: {Profiles: []string{"dev"}, Enabled: []string{"dev"}}},
		})
		s.Runtime(conformance.Runtime{Kernel: "kernel", Running: []string{id}})
		_, _, ops := deftest.Consume(t, s.Root, operations.Key)
		q := operations.HomeRequest{Home: s.Home, Profile: "dev"}
		before, err := ops.Home(t.Context(), q)
		want := before.Remote.IDs[id]
		if err != nil || !want.Unit || want.Endpoint == "" || want.Pin == "" || before.Remote.Kernel == "" {
			t.Fatalf("%s: expected an installed remote plugin: %v", socket, err)
		}
		ch, err := ops.Remove(t.Context(), operations.RemoveRequest{Home: s.Home, Profile: "dev", ID: id})
		if !errors.Is(err, operations.ErrSubmission) || ch.Unit.Outcome != operations.UnitStopped || !slices.Contains(s.Units(), "stop "+id) {
			t.Fatalf("%s: Remove = %+v, %v; want an unconfirmed submission and a stopped unit", socket, ch.Unit, err)
		}
		after, err := ops.Home(t.Context(), q)
		if err != nil || slices.Contains(after.Bundles, id) || len(after.Locked) != 0 || after.Remote.IDs[id].Pin != "" {
			t.Fatalf("%s: expected the profile edit and revocation to stand: %v", socket, err)
		}
		want.Pin = ""
		if after.Remote.IDs[id] != want || after.Remote.Kernel != before.Remote.Kernel {
			t.Errorf("%s: the unit, endpoint and kernel identity must survive an unconfirmed removal", socket)
		}
	}
}

// Socket replaces Result. A socket outcome is not a final response, even
// when the default setup would otherwise return a passed generation.
func TestRemoveSocketOverridesTheConfiguredResult(t *testing.T) {
	id := conformance.EchoRemote.ID
	for _, socket := range []string{operations.NoFinalResult, operations.VerdictUnknown, operations.ReasonNoAnswer, operations.SubmitRefused} {
		s := mount(t, conformance.Setup{
			Shipped: conformance.Shipped, Rendered: conformance.Rendered,
			Socket: socket, Result: conformance.Passed,
			Remote: map[string]conformance.Remote{id: {Profiles: []string{"dev"}}},
		})
		_, _, ops := deftest.Consume(t, s.Root, operations.Key)
		ch, err := ops.Remove(t.Context(), operations.RemoveRequest{Home: s.Home, Profile: "dev", ID: id})
		if !errors.Is(err, operations.ErrSubmission) {
			t.Fatalf("%s: expected a submission error, got %v", socket, err)
		}
		expectfail.Run(t, "the socket outcome also returns the configured final result", func(t testing.TB) {
			if ch.Result != nil {
				t.Errorf("%s: returned an unrelated final result with the socket outcome", socket)
			}
		})
	}
}
