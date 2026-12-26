// SPDX-License-Identifier: Apache-2.0

package loaddriver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/pprof"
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

// tried counts the operations that failed and wait for their next attempt.
func tried() (n int) {
	var stacks bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
	for g := range strings.SplitSeq(stacks.String(), "\n\n") {
		if strings.Contains(g, "run.(*suite).operate(") && strings.Contains(g, "run.sleep(") {
			n++
		}
	}
	return n
}

// drive runs one command against the fake of the load, which slow makes slower, and returns the
// report. At each restart the provider is away for that time, and until 30 operations have failed
// for it: a load of 100 a second has them by then, unless the machine stood still. status is what
// the route answers to a request after so many mounts of the provider, 401 where it is nil.
func drive(t testing.TB, away time.Duration, slow func(*loadfake.Fake), cmd loaddriver.Command, status func(mounts int32) int) (baseline restartgate.Resources, cycles []restartgate.Cycle) {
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
			for end := time.Now().Add(10 * time.Second); away > 0 && tried() < 30 && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
		}
		return store.Provide(c, struct{}{})
	}}), nil)
	if err := provider.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.fiber.Store(provider)
	work, load := loadfake.New()
	if slow != nil {
		slow(work)
	}
	load.Inject = append(load.Inject, kernel.Need(store))
	kerneltest.Mount(root, load, loaddriver.Plugin)

	body, err := json.Marshal(cmd)
	if err == nil {
		err = runfile.Write(runfile.Dir(dir), loaddriver.Control, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	report, size := filepath.Join(runfile.Dir(dir), loaddriver.Report), int64(0)
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		// The driver counts the open files of this process, so none is opened to find nothing new.
		if st, err := os.Stat(report); err != nil || st.Size() == size {
			continue
		} else {
			size = st.Size()
		}
		data, _ := os.ReadFile(report)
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
		Before: 300 * time.Millisecond, After: 4 * time.Second, Hold: 100 * time.Millisecond, OpTimeout: 3 * time.Second,
		Recovery: 10 * time.Second, Complete: 5 * time.Second, Drain: 10 * time.Second}}
}

// judge evaluates a report but for the operations that started late: a machine that stood still
// for a moment starts as many as a schedule that waits.
func judge(cfg restartgate.Config, cycles []restartgate.Cycle, baseline restartgate.Resources) []restartgate.Bound {
	for i := range cycles {
		cycles[i].Ops.Late, cycles[i].After.Late = 0, 0
	}
	return restartgate.Evaluate(cfg, cycles, baseline)
}

// The schedule goes on while the provider and the load row that needs it are away: the
// operations of the outage start in it and are tried again under their own ids until the
// row is back, and none is lost. The report passes every bound.
func TestDriverKeepsTheScheduleWhileLoadIsAway(t *testing.T) {
	cmd := command()
	baseline, cycles := drive(t, 300*time.Millisecond, nil, cmd, nil)
	for _, b := range judge(cmd.Config, cycles, baseline) {
		if !b.Pass {
			t.Errorf("bound %d, %s: %s; want %s", b.ID, b.Name, b.Observed, b.Limit)
		}
	}
	for _, c := range cycles {
		// A schedule that waited for the load row would have none that failed for it.
		if o, want := c.Ops, cmd.Arrivals(); o.Scheduled != want || o.Acked != want || o.Retries < 30 || o.Failures["away"] < 30 {
			t.Errorf("cycle %d: %+v; want %d operations, and the 30 of the outage tried again", c.N, o, want)
		}
		if c.Settled < 300*time.Millisecond || len(c.Fibers) != 3 {
			t.Errorf("cycle %d settled in %s with %+v; want the provider, the load and the child of the driver", c.N, c.Settled, c.Fibers)
		}
	}
}

// Between the opening of the work in flight and the request the driver reads the sessions, which
// takes longer here than the work was to be open. It is open at the request all the same.
func TestTheWorkInFlightWaitsForTheRequest(t *testing.T) {
	cmd := command()
	baseline, cycles := drive(t, 0, func(f *loadfake.Fake) { f.Look = 3 * cmd.Hold }, cmd, nil)
	for _, b := range judge(cmd.Config, cycles, baseline) {
		if !b.Pass {
			t.Errorf("bound %d, %s: %s; want %s", b.ID, b.Name, b.Observed, b.Limit)
		}
	}
}

// The rows of a cycle take a second for each hundred here, so their reading lasts past the
// restart of the next cycle, at which the load row is away. The limit of the account is for
// the wait until that row is back, and not for the reading.
func TestAccountReadsPastTheNextRestart(t *testing.T) {
	cmd := command()
	cmd.Before, cmd.After, cmd.OpTimeout, cmd.Recovery = 2400*time.Millisecond, 1600*time.Millisecond, time.Second, time.Second
	if _, cycles := drive(t, 300*time.Millisecond, func(f *loadfake.Fake) { f.Read = 10 * time.Millisecond }, cmd, nil); len(cycles) != cmd.Cycles {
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
			baseline, cycles := drive(t, 0, nil, cmd, nil)
			for _, b := range judge(cmd.Config, cycles, baseline) {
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
	baseline, cycles := drive(t, 0, nil, cmd, func(mounts int32) int {
		if mounts > 1 {
			return nethttp.StatusServiceUnavailable
		}
		return nethttp.StatusUnauthorized
	})
	cycles[0].Ops.Late, cycles[0].After.Late = 0, 0
	if b := restartgate.Evaluate(cmd.Config, cycles, baseline)[4]; b.Pass || cycles[0].Ops.Failures["503"] == 0 {
		t.Errorf("bound %d, %s: pass %t: %s; the failures are %v", b.ID, b.Name, b.Pass, b.Observed, cycles[0].Ops.Failures)
	}
	if got := cycles[0].After.Retried; len(got) != 5 || len(got[0].Failures) < 2 || got[0].Failures[1].Part != "request" || got[0].Failures[1].Class != "503" {
		t.Errorf("the requests that got no answer: %+v", got)
	}
}

func TestDriverKeepsThePartOfLoadThatFailed(t *testing.T) {
	cmd := command()
	cmd.Cycles = 1
	_, cycles := drive(t, 0, func(f *loadfake.Fake) {
		f.Take = func(id string, attempt int) error {
			if attempt == 1 && strings.Contains(id, "-op-") {
				return fmt.Errorf("load: blob: read tcp 127.0.0.1:4567: %w", io.ErrUnexpectedEOF)
			}
			return nil
		}
	}, cmd, nil)
	c := cycles[0]
	if c.After.Completed != cmd.RecoveryIDs || len(c.After.Retried) != 5 {
		t.Fatalf("the new operations: %+v", c.After)
	}
	for _, op := range c.After.Retried {
		if len(op.Failures) != 1 {
			t.Fatalf("want one failed attempt: %+v", op)
		}
		f := op.Failures[0]
		if f.At.Before(c.Recovered().Add(op.ScheduledAfter)) || f.Part != "do" || f.Class != "eof" || f.Error != "load: blob: read tcp <address>: unexpected EOF" {
			t.Errorf("the failed attempt: %+v", op)
		}
	}
}
