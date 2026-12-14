// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Cell 20.3 needs the kernel's decision even if the recorder never saw
// UNLOADING. A late disposer and a prompt one both end up DISPOSED.
func TestRecordKernelDistinguishesLateDisposal(t *testing.T) {
	expectfail.Test(t, "teststate: the kernel record drops the deadline verdict on a disposed fiber", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			root, err := kernel.New(kernel.Config{LoadDeadline: time.Second, DrainDeadline: time.Second, DisposeDeadline: time.Second,
				ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64})
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close(context.Background())
			mount := func(delay time.Duration) *kernel.Fiber {
				p := kernel.Define(kernel.Plugin{ID: "test/disposer", Apply: func(c *kernel.Context, _ any) error {
					c.Defer("dispose", func(context.Context) error { time.Sleep(delay); return nil })
					return nil
				}})
				f := root.Plugin(p, nil)
				if err := f.Await(t.Context()); err != nil {
					t.Fatal(err)
				}
				return f
			}
			prompt, late, live := mount(400*time.Millisecond), mount(2*time.Second), mount(0)
			for _, f := range []*kernel.Fiber{prompt, late} {
				if err := f.Dispose(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			// Both callbacks have returned before recording starts. Await during
			// the overrun would instead report a still-blocked disposer.
			time.Sleep(3 * time.Second)
			for _, f := range []*kernel.Fiber{prompt, late} {
				if st, err := f.State(t.Context()); err != nil || st != kernel.Disposed {
					t.Fatalf("fiber %d: %s, %v", f.ID(), st, err)
				}
			}
			dir := t.TempDir()
			stop := RecordKernel(root, dir)
			time.Sleep(20 * time.Millisecond)
			stop()
			data, err := os.ReadFile(filepath.Join(dir, "disposed.json"))
			var disposed map[uint64]bool
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &disposed); err != nil {
				t.Fatal(err)
			}
			_, active := disposed[live.ID()]
			if leaked, ok := disposed[prompt.ID()]; !ok || leaked || !disposed[late.ID()] || active {
				t.Errorf("disposals %v, want %d on time, %d late, %d still active", disposed, prompt.ID(), late.ID(), live.ID())
			}
		})
	})
}
