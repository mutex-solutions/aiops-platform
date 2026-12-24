// SPDX-License-Identifier: Apache-2.0

package loaddriver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	loadfake "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0/fake"
	loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// store is the key of a provider under test, which the load of these tests needs.
var store = kernel.NewKey[struct{}]("test.store", 0)

// tree is a loader of one provider that restarts its fiber.
type tree struct {
	loader.Loader
	address string
	fiber   atomic.Pointer[kernel.Fiber]
}

func (l *tree) Locate(id string) (loader.Entry, bool) {
	return loader.Entry{Spec: loader.EntrySpec{ID: id, Config: map[string]any{"listen": map[string]any{"public": l.address}}}},
		id == "store" || id == restartgate.HTTPServer
}

func (l *tree) Apply(ctx context.Context, ops []loader.Op) ([]loader.Result, error) {
	if len(ops) != 1 || ops[0].Kind != loader.OpRestart || ops[0].Entry.ID != "store" {
		return nil, errors.New("only a restart of store")
	}
	return []loader.Result{{ID: "store", Outcome: loader.Restarted}}, l.fiber.Load().Update(ctx, nil)
}

// drive runs one command against the fake of the load, whose provider is away for a while at
// each restart and which reads a row in read, and returns the report. status is what the route
// answers to a request after so many mounts of the provider, 401 where it is nil.
func drive(t testing.TB, away, read time.Duration, cmd loaddriver.Command, status func(mounts int32) int) (baseline restartgate.Resources, cycles []restartgate.Cycle) {
	t.Helper()
	var mounts atomic.Int32
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		code := nethttp.StatusUnauthorized
		if status != nil {
			code = status(mounts.Load())
		}
		w.WriteHeader(code)
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	// The fake has one session, which over a Unix socket is one of the sockets that no port names.
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = errors.Join(syscall.Close(pair[0]), syscall.Close(pair[1])) }()
	l := &tree{address: "127.0.0.1:" + port}
	dir := t.TempDir()
	lf, launcher := launchfake.New()
	lf.Flags = map[string]string{"home": dir}
	rows, comp := compositionfake.New()
	rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "store", Plugin: "test/store", Fiber: 1, State: kernel.Active}}})

	root := kerneltest.New(t)
	kerneltest.Mount(root, launcher, comp, kernel.Define(kernel.Plugin{ID: "test/tree", Provides: []kernel.AnyKey{loader.Key},
		Apply: func(c *kernel.Context, _ any) error { return loader.Key.Provide(c, loader.Loader(l)) }}),
		kernel.Define(kernel.Plugin{ID: "test/latch", Inject: []kernel.Dep{kernel.Need(launch.ReadyKey)},
			Apply: func(c *kernel.Context, _ any) error { launch.ReadyKey.Of(c).Set(); return nil }}))
	provider := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/store", Provides: []kernel.AnyKey{store}, Apply: func(c *kernel.Context, _ any) error {
		if mounts.Add(1) > 1 {
			time.Sleep(away)
		}
		return store.Provide(c, struct{}{})
	}}), nil)
	if err := provider.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.fiber.Store(provider)
	work, load := loadfake.New()
	work.Read = read
	load.Inject = append(load.Inject, kernel.Need(store))
	kerneltest.Mount(root, load, loaddriver.Plugin)

	body, err := json.Marshal(cmd)
	if err == nil {
		err = runfile.Write(runfile.Dir(dir), loaddriver.Control, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(runfile.Dir(dir), loaddriver.Report))
		if !strings.Contains(string(data), `"done":true`) {
			continue
		}
		for text := range bytes.Lines(data) {
			var line loaddriver.Line
			if err := json.Unmarshal(text, &line); err != nil || line.Seq != cmd.Seq || line.Error != "" || len(line.Notes) > 0 {
				t.Fatalf("%s: %v", text, err)
			}
			if line.Baseline != nil {
				baseline = *line.Baseline
			}
			if line.Cycle != nil {
				if line.LeaseCost == nil || line.LeaseCost.Samples == 0 {
					t.Errorf("cycle %d has no cost of a lease", line.Cycle.N)
				}
				cycles = append(cycles, *line.Cycle)
			}
		}
		return baseline, cycles
	}
	t.Fatal("the driver did not end its run")
	return baseline, nil
}

func command() loaddriver.Command {
	return loaddriver.Command{Seq: 7, Settle: 5 * time.Second, Config: restartgate.Config{Provider: "store", Cycles: 2, Rate: 100, RecoveryIDs: 50,
		Before: 300 * time.Millisecond, After: 2500 * time.Millisecond, Hold: 100 * time.Millisecond, OpTimeout: 3 * time.Second,
		Recovery: 2 * time.Second, Complete: 5 * time.Second, Drain: 2 * time.Second}}
}

// late is how many operations of a cycle a busy machine may start late. A schedule that
// waited for the load row would start the 40 of the outage late.
const late = 25

// judge evaluates a report but for the operations that the machine started late.
func judge(t *testing.T, cfg restartgate.Config, cycles []restartgate.Cycle, baseline restartgate.Resources) []restartgate.Bound {
	t.Helper()
	for i, c := range cycles {
		if c.Ops.Late > late {
			t.Errorf("cycle %d: %d operations started late", c.N, c.Ops.Late)
		}
		cycles[i].Ops.Late, cycles[i].After.Late = 0, 0
	}
	return restartgate.Evaluate(cfg, cycles, baseline)
}

// The schedule goes on while the provider and the load row that needs it are away: the
// operations of the outage start on time and are tried again under their own ids until the
// row is back, and none is lost. The report passes every bound.
func TestDriverKeepsTheScheduleWhileLoadIsAway(t *testing.T) {
	cmd := command()
	baseline, cycles := drive(t, 300*time.Millisecond, 0, cmd, nil)
	for _, b := range judge(t, cmd.Config, cycles, baseline) {
		if !b.Pass {
			t.Errorf("bound %d, %s: %s; want %s", b.ID, b.Name, b.Observed, b.Limit)
		}
	}
	for _, c := range cycles {
		if o := c.Ops; o.Scheduled != 280 || o.Acked != 280 || o.Retries < 20 || o.Failures["away"] < 20 {
			t.Errorf("cycle %d: %+v; want 280 operations, and those of 300 ms tried again", c.N, o)
		}
		if c.Settled < 300*time.Millisecond || len(c.Fibers) != 3 {
			t.Errorf("cycle %d settled in %s with %+v; want the provider, the load and the child of the driver", c.N, c.Settled, c.Fibers)
		}
	}
}

// The rows of a cycle take a second for each hundred here, so their reading lasts past the
// restart of the next cycle, at which the load row is away. The limit of the account is for
// the wait until that row is back, and not for the reading.
func TestAccountReadsPastTheNextRestart(t *testing.T) {
	cmd := command()
	cmd.Before, cmd.After, cmd.OpTimeout, cmd.Recovery = 2400*time.Millisecond, 1600*time.Millisecond, time.Second, time.Second
	if _, cycles := drive(t, 300*time.Millisecond, 10*time.Millisecond, cmd, nil); len(cycles) != cmd.Cycles {
		t.Errorf("the run has %d cycles, want %d", len(cycles), cmd.Cycles)
	}
}

// Each fault that the command plants fails its bound, and no other one.
func TestAPlantedFaultFailsItsBound(t *testing.T) {
	for fault, bound := range map[string]int{loaddriver.DropAck: 3, loaddriver.StopLater: 3, loaddriver.LeakConn: 6, loaddriver.SlowDispose: 5} {
		t.Run(fault, func(t *testing.T) {
			cmd := command()
			cmd.Cycles, cmd.Fault = 1, fault
			if fault == loaddriver.SlowDispose { // the unload takes 2.2 s
				cmd.Drain, cmd.After, cmd.OpTimeout, cmd.Recovery = 200*time.Millisecond, 5*time.Second, 5*time.Second, 4*time.Second
			}
			baseline, cycles := drive(t, 0, 0, cmd, nil)
			for _, b := range judge(t, cmd.Config, cycles, baseline) {
				if b.Pass == (b.ID == bound) {
					t.Errorf("bound %d, %s: pass %t: %s", b.ID, b.Name, b.Pass, b.Observed)
				}
			}
		})
	}
}

// A route that answers 503 for good once its server has restarted is not back: that answer
// completes a request only while the owner of the route is away.
func TestA503OfAnOwnerThatIsThereCompletesNothing(t *testing.T) {
	cmd := command()
	cmd.Cycles = 1
	baseline, cycles := drive(t, 0, 0, cmd, func(mounts int32) int {
		if mounts > 1 {
			return nethttp.StatusServiceUnavailable
		}
		return nethttp.StatusUnauthorized
	})
	cycles[0].Ops.Late, cycles[0].After.Late = 0, 0
	if b := restartgate.Evaluate(cmd.Config, cycles, baseline)[4]; b.Pass || cycles[0].Ops.Failures["503"] == 0 {
		t.Errorf("bound %d, %s: pass %t: %s; the failures are %v", b.ID, b.Name, b.Pass, b.Observed, cycles[0].Ops.Failures)
	}
}
