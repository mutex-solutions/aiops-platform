// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// KernelFile is the file, beside the state file, in which the test binary records the
// kernel's own view of the tree: the oracle that the suites hold the loader's rows to,
// since the loader's records alone cannot show that they diverged from the kernel.
const KernelFile = "kernel.json"

// DisposedFile maps recently disposed fiber ids to the kernel's Leaked
// flag. A late disposer still reaches DISPOSED after it finally returns.
const DisposedFile = "disposed.json"

// Fiber is one fiber of the kernel that is not DISPOSED, root excluded.
type Fiber struct {
	ID     uint64 `json:"id"`
	Plugin string `json:"plugin"`
	State  string `json:"state"`
}

// RecordKernel is the test binary's boot.RunOptions.Kernel: it starts a goroutine of
// the process, outside the tree, that reads root.Inspect every 10ms and writes the
// live fibers to KernelFile and the archive's deadline verdicts to DisposedFile
// when they change, until the kernel refuses the read or stop is called.
// stop returns once the goroutine has ended, so no write follows it;
// serve.Run calls it once boot has returned. It writes the ledger of the kernel too, where
// the environment asks for it (LedgerFile).
func RecordKernel(root *kernel.Root, runDir string) (stop func()) {
	endLedger, err := recordLedger(root, runDir)
	if err != nil { // the reader of the file finds none
		fmt.Fprintln(os.Stderr, "test-state: the ledger of the kernel:", err)
		endLedger = func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var last []byte
		var retired map[uint64]bool
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			v, err := root.Inspect(ctx)
			if err != nil {
				return
			}
			fibers := []Fiber{}
			disposed := make(map[uint64]bool)
			for _, f := range v.Fibers {
				switch {
				case f.ID == 0:
					continue
				case f.State == kernel.Disposed:
					disposed[f.ID] = f.Leaked
				default:
					fibers = append(fibers, Fiber{ID: f.ID, Plugin: f.Plugin, State: string(f.State)})
				}
			}
			if !maps.Equal(retired, disposed) {
				data, _ := json.Marshal(disposed)
				if runfile.Write(runDir, DisposedFile, data) == nil {
					retired = disposed
				}
			}
			data, _ := json.Marshal(fibers)
			if !bytes.Equal(data, last) && runfile.Write(runDir, KernelFile, data) == nil {
				last = data
			}
		}
	}()
	return func() { cancel(); <-done; endLedger() }
}

// TreeProblems compares the rows the loader says are mounted with the kernel's fibers:
// for every plugin, the states of the kernel's fibers must be those of the mounted rows,
// one fiber per row, so a fiber with no mounted row, of a row the loader removed or
// forgot, is a problem too. The launcher's own fibers, the loader and boot's audit,
// run no row and are left out, and so is a fiber whose plugin holds a space or two
// slashes, which no plugin id and no row of the core does: a child that the fiber of a
// row mounted, as the proxy of a remote row mounts one for each registration of its
// instance, an effect of that fiber that is unwound with it. Those of tenant-trees are left out too: it
// has one for each tenant under its own id.
func TreeProblems(s State, fibers []Fiber) []string {
	rows, live := map[string][]string{}, map[string][]string{}
	for _, r := range s.Rows {
		if r.Mount == string(loaderdef.Mounted) && r.Plugin != treesPlugin {
			rows[r.Plugin] = append(rows[r.Plugin], r.State)
		}
	}
	for _, f := range fibers {
		if f.Plugin != "aiops/loader" && f.Plugin != treesPlugin && f.Plugin != "aiops/boot-audit" && strings.Count(f.Plugin, "/") < 2 && !strings.Contains(f.Plugin, " ") {
			live[f.Plugin] = append(live[f.Plugin], f.State)
			if _, ok := rows[f.Plugin]; !ok {
				rows[f.Plugin] = nil // a plugin with no row mounted has no fiber
			}
		}
	}
	var bad []string
	for _, p := range slices.Sorted(maps.Keys(rows)) {
		want, got := slices.Sorted(slices.Values(rows[p])), slices.Sorted(slices.Values(live[p]))
		if !slices.Equal(want, got) {
			bad = append(bad, fmt.Sprintf("plugin %s: the loader's mounted rows are %v, the kernel's fibers %v", p, want, got))
		}
	}
	return bad
}

const treesPlugin = "aiops/tenant-trees"
