// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// The ledger file is there only where the environment asks for it. It holds each event of a
// restart with its time, the end of the drain among them, in the order of the kernel, so
// that restartgate reads the restart of a fiber from it.
func TestLedgerTellsTheDrainOfAFiber(t *testing.T) {
	for _, on := range []string{"", "1"} {
		t.Setenv(LedgerVar, on)
		root, err := kernel.New(kernel.Config{LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
			ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64})
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "run")
		stop := RecordKernel(root, dir)
		f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/row", Apply: func(c *kernel.Context, _ any) error {
			c.Defer("disposer", func(context.Context) error { return nil })
			return nil
		}}), nil)
		requested := time.Now()
		for _, step := range []func() error{func() error { return f.Await(t.Context()) }, func() error { return f.Update(t.Context(), nil) },
			func() error { return f.Await(t.Context()) }, func() error { return root.AwaitObservers(t.Context()) }} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
		stop()
		if err := root.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, LedgerFile))
		if on == "" {
			if !os.IsNotExist(err) {
				t.Errorf("with no variable the file reads %q, %v", data, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var events []restartgate.Event
		for line := range bytes.Lines(data) {
			var e restartgate.Event
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatalf("%s: %v", line, err)
			}
			if n := len(events); n > 0 && e.Sequence != events[n-1].Sequence+1 {
				t.Errorf("event %d follows event %d", e.Sequence, events[n-1].Sequence)
			}
			events = append(events, e)
		}
		fibers := restartgate.Fibers(events, requested)
		if len(fibers) != 1 || fibers[0].Plugin != "test/row" || fibers[0].Unloading.IsZero() || fibers[0].Drained.Before(fibers[0].Unloading) ||
			fibers[0].Unloaded.Before(fibers[0].Drained) {
			t.Errorf("the ledger tells of %+v", fibers)
		}
	}
}
