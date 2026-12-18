// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// slowTree is the tree as the row reads it while the kernel unloads it on a loaded
// machine: each read of the state of a row is a round trip to the owner of the kernel,
// which takes cost. Locate makes one, and Committed two for each of rows, the state and
// the effects, as the loader's do. It says on entered that a read began.
type slowTree struct {
	loaderdef.Loader
	composition.Reader
	rows    int
	cost    time.Duration
	entered chan struct{}
}

func (s *slowTree) read(trips int) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	time.Sleep(time.Duration(trips) * s.cost)
}

func (s *slowTree) Locate(string) (loaderdef.Entry, bool) { s.read(1); return loaderdef.Entry{}, false }

func (s *slowTree) Committed(composition.Scope) (composition.Generation, bool) {
	s.read(2 * s.rows)
	return composition.Generation{}, false
}

// The row unloads within the drain and dispose deadlines of the test distribution in
// process, 200 ms, whatever a read of the tree costs (s2b-report §5, the stop of
// test-state past its deadlines under load in the runs of lane G of group 2). Here a
// row's read takes 20 ms, and a write of 20 rows reads 1.2 s. The unload starts once a
// write of the poll has begun to read: the poll ends within the read that it is in, and
// the last write, made as the row is disposed, reads no row, so no deadline passes, and
// it says closing.
func TestUnloadsWithinItsDeadlinesWhateverAReadCosts(t *testing.T) {
	// Measure delays of the scripted reads, not a wall-clock pause
	// during a filesystem operation or while a goroutine waits for a CPU.
	// This still writes the file and uses the kernel's two 200 ms limits.
	synctest.Test(t, unloadDuringRead)
}

func unloadDuringRead(t *testing.T) {
	root := kerneltest.New(t, kerneltest.WithDeadlines(10*time.Second, 200*time.Millisecond, 200*time.Millisecond))
	clock, clockPlugin := clockfake.New()
	launcher, launchPlugin := launchfake.New()
	var rows []launch.Row
	for i := range 20 {
		rows = append(rows, launch.Row{ID: fmt.Sprintf("row-%d", i)})
	}
	launcher.ComposeFn = func(context.Context) (launch.Composition, error) { return launch.Composition{Rows: rows}, nil }
	_, reloadPlugin := reloadfake.New()
	slow := &slowTree{rows: len(rows), cost: 20 * time.Millisecond, entered: make(chan struct{}, 1)}
	tree := kernel.Define(kernel.Plugin{ID: "test/slow-tree", Provides: []kernel.AnyKey{loaderdef.Key, composition.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(loaderdef.Key.Provide(c, struct{ loaderdef.Loader }{slow}), composition.Key.Provide(c, struct{ composition.Reader }{slow}))
		}})
	kerneltest.Mount(root, clockPlugin, launchPlugin, reloadPlugin, tree)
	dir := t.TempDir()
	f := root.Plugin(New(), map[string]any{"dir": dir})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The first write ends and the poll waits for its timer; the timer fires, and the
	// unload starts once the next write has begun to read.
	for end := time.Now().Add(20 * time.Second); clock.Pending() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the poll started no timer in 20 s")
		}
	}
	select {
	case <-slow.entered:
	default:
	}
	clock.Advance(time.Second)
	<-slow.entered
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if st, _ := f.State(t.Context()); st == kernel.Disposed {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the row is not DISPOSED in 20 s")
		}
	}
	events, err := root.Events(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Fiber == f.ID() && e.Kind == "deadline" {
			t.Errorf("the row passed its %s deadline", e.Label)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, File)); err != nil || !strings.Contains(string(b), `"closing": true`) {
		t.Errorf("the last write: %s (%v), want closing", b, err)
	}
}
