// SPDX-License-Identifier: Apache-2.0

//go:build race

package fake_test

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake reads what its container runtime runs under its lock, so concurrent writers
// on homes of their own, which the suite admits, race on nothing: Start and RenewKernel
// beside one another, under the race detector, which this file alone is built for.
func TestStartAndRenewKernelRaceOnNothing(t *testing.T) {
	expectfail.Test(t, "Start and RenewKernel read the maps of the runtime after the lock: round 1 of group 3 fixes it", func(t *testing.T) {
		remote := map[string]fake.Remote{"acme/a": {Profiles: []string{"dev"}}, "acme/b": {Profiles: []string{"dev"}}}
		_, p := fake.NewWith(fake.Config{Remote: remote, Runtime: fake.Runtime{Kernel: "k"}})
		root := kerneltest.New(t)
		deftest.Active(t, root.Plugin(p, nil))
		_, _, ops := deftest.Consume(t, root, operations.Key)
		var wg sync.WaitGroup
		for range 8 {
			home := filepath.Join(t.TempDir(), "home")
			wg.Go(func() {
				for range 20 {
					_, _ = ops.Start(t.Context(), operations.StartRequest{Home: home, ID: "acme/a"})
					_, _ = ops.RenewKernel(t.Context(), operations.RenewKernelRequest{Home: home})
				}
			})
		}
		wg.Wait()
	})
}
