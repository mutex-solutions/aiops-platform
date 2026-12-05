// SPDX-License-Identifier: Apache-2.0

package teststate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/cycle"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// With no dir in the config and no --home, as in the generated cycle test, the row
// writes its state file into a directory of its own under the temporary directory
// and removes it when it unloads, so a run leaves no file behind, in the source tree
// or anywhere else, and two runs never share a file.
func TestNoDirLeavesNoFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	var fakes []cycle.Fake
	clock, clockPlugin := clockfake.New()
	composition, compositionPlugin := compositionfake.New()
	launch, launchPlugin := launchfake.New()
	loader, loaderPlugin := loaderfake.New()
	reload, reloadPlugin := reloadfake.New()
	fakes = append(fakes, cycle.Fake{Plugin: clockPlugin, Inventory: clock.Inventory},
		cycle.Fake{Plugin: compositionPlugin, Inventory: composition.Inventory},
		cycle.Fake{Plugin: launchPlugin, Inventory: launch.Inventory},
		cycle.Fake{Plugin: loaderPlugin, Inventory: loader.Inventory},
		cycle.Fake{Plugin: reloadPlugin, Inventory: reload.Inventory})
	cycle.Run(t, New(), nil, nil, fakes...)
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("the row left %v in the temporary directory (%v)", left, err)
	}
}

// RecordKernel writes the kernel's fibers beside the state file until its stop returns,
// and nothing after it, while the kernel still answers: serve.Run stops it once boot has
// returned, so that it writes nothing in a home that a test removes then.
func TestRecordKernelWritesNothingAfterItsStop(t *testing.T) {
	root, err := kernel.New(kernel.Config{LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, KernelFile)
	stop := RecordKernel(root, dir)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(file); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s before the stop", KernelFile)
		}
	}
	stop()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	p := kernel.Define(kernel.Plugin{ID: "t/p", Apply: func(*kernel.Context, any) error { return nil }})
	if err := root.Plugin(p, nil).Await(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A record that runs writes the new fiber within a tick. On a failure the kernel
	// stays open, so that the view does not change and the record writes no more.
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(file); err == nil {
			t.Fatalf("the record wrote %s after its stop returned", KernelFile)
		}
	}
	if err := root.Close(context.Background()); err != nil {
		t.Error(err)
	}
}

// TreeProblems holds the loader's mounted rows to the kernel's fibers, plugin by
// plugin, and leaves the launcher's own fibers out.
func TestTreeProblems(t *testing.T) {
	s := State{Rows: []Row{
		{ID: "a", Plugin: "t/p", Mount: "mounted", State: "ACTIVE"},
		{ID: "b", Plugin: "t/p", Mount: "mounted", State: "PENDING"},
		{ID: "off", Plugin: "t/q", Mount: "disabled"},
		{ID: "g", Plugin: "core:group", Mount: "mounted", State: "ACTIVE"},
	}}
	agree := []Fiber{{1, "aiops/loader", "ACTIVE"}, {2, "t/p", "PENDING"}, {3, "t/p", "ACTIVE"}, {4, "core:group", "ACTIVE"}}
	if bad := TreeProblems(s, agree); len(bad) != 0 {
		t.Fatalf("problems of an agreeing tree: %v", bad)
	}
	for name, tc := range map[string]struct {
		fibers []Fiber
		want   string
	}{
		"a second fiber of a row":   {append(agree, Fiber{5, "t/p", "ACTIVE"}), "plugin t/p"},
		"a row with no fiber":       {agree[1:3], "plugin core:group"},
		"another state":             {[]Fiber{{2, "t/p", "FAILED"}, {3, "t/p", "ACTIVE"}, {4, "core:group", "ACTIVE"}}, "plugin t/p"},
		"a group fiber, no row":     {append(agree, Fiber{6, "core:include", "PENDING"}), "plugin core:include"},
		"a fiber of a disabled row": {append(agree, Fiber{7, "t/q", "ACTIVE"}), "plugin t/q"},
		// A fiber left running for a row the loader removed or forgot, whose plugin no
		// listed row runs.
		"a fiber of a forgotten row": {append(agree, Fiber{8, "t/c", "ACTIVE"}), "plugin t/c"},
		"a fiber of a removed row":   {append(agree, Fiber{9, "aiops-test/panic-apply", "FAILED"}), "plugin aiops-test/panic-apply"},
	} {
		bad := TreeProblems(s, tc.fibers)
		if got := strings.Join(bad, "; "); tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q, want %q", name, got, tc.want)
		}
	}
}

// A child that the fiber of a row mounts runs no row, so TreeProblems leaves it out: the
// child of the proxy of a remote row that holds a registration of its instance, and a
// fiber of When, each named after the fiber of its row.
func TestTreeProblemsLeavesTheChildrenOfARowOut(t *testing.T) {
	expectfail.Run(t, "TreeProblems counts a child fiber of a row as a fiber of no row", func(t testing.TB) {
		s := State{Rows: []Row{{ID: "echo:e1", Plugin: "t/p", Mount: "mounted", State: "ACTIVE"}}}
		fibers := []Fiber{{1, "t/p", "ACTIVE"}, {2, `t/p echoers@0.2 "echo"`, "ACTIVE"}, {3, "t/p/when", "PENDING"}}
		if bad := TreeProblems(s, fibers); len(bad) != 0 {
			t.Errorf("problems of a tree with the children of a row: %v", bad)
		}
	})
}
