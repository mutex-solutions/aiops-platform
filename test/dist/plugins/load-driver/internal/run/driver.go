// SPDX-License-Identifier: Apache-2.0

// Package run drives the load of the restart suite (ADR-064 decision 40). It keeps the
// schedule and the ledger of the operations, holds work in flight, asks the loader for the
// restart, and accounts for each cycle in the form that restartgate judges.
//
// A pool that opens a connection when it needs one has another count of them at each reading,
// and no reading tells such a one from a leaked one. The site of a run therefore gives its
// runtime DSN pool_min_conns and pool_max_conns of one value, so that each pool holds that
// many from its first use on, and a pool_health_check_period of a second, after which a pool
// has another connection in place of one that ended with a restart.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// Control and Report are the files of the driver in the runtime directory of the home. A
// harness replaces the first one whole, and reads the second one line by line.
const (
	Control = "load.json"
	Report  = "load.jsonl"
)

// Command is the content of Control. A command whose Seq is another one than that of the
// command before it starts a run, which begins Report anew.
type Command struct {
	Seq int `json:"seq"`
	restartgate.Config
	// Peers names servers of the process by their port, beside the database, which the driver
	// learns by itself: the object store, whose address is in a file of the site.
	Peers map[int]string `json:"peers,omitempty"`
	// Settle is how long the process has, once the load has stopped, to come back to what it
	// owned at the baseline. The default, two minutes, is longer than a client of HTTP keeps
	// a connection at rest.
	Settle time.Duration `json:"settle,omitempty"`
	// Fault plants a fault that a bound has to catch: one of the Fault constants.
	Fault string `json:"fault,omitempty"`
}

// The faults. DropAck acknowledges an operation of each cycle that never ran, LeakConn keeps
// a connection for each cycle, SlowDispose holds the work in flight past the drain deadline,
// and StopLater has the provider answer no operation from half of the time after its restart on.
const (
	DropAck     = "drop-ack"
	LeakConn    = "leak-conn"
	SlowDispose = "slow-dispose"
	StopLater   = "stop-later"
)

func (c Command) validate() error {
	switch {
	case c.Provider == "":
		return errors.New("a provider is required")
	case c.Cycles < 1 || c.Rate < 1 || c.RecoveryIDs < 1:
		return errors.New("cycles, rate and recoveryIDs must be positive")
	case c.Hold <= 0 || c.Before < max(c.Hold, c.Interval()) || c.After <= 0 || c.OpTimeout <= 0 || c.Recovery <= 0 || c.Complete <= 0:
		return errors.New("every duration must be positive, and before no shorter than hold and than the time between two operations")
	}
	switch c.Fault {
	case "", DropAck, LeakConn, SlowDispose, StopLater:
		return nil
	}
	return fmt.Errorf("no such fault: %q", c.Fault)
}

// Line is one line of Report: first the baseline, then each cycle, and at the end Done, with
// the error of a run that did not get there.
type Line struct {
	Seq       int                    `json:"seq"`
	Baseline  *restartgate.Resources `json:"baseline,omitempty"`
	Cycle     *restartgate.Cycle     `json:"cycle,omitempty"`
	LeaseCost *Cost                  `json:"leaseCost,omitempty"` // with a cycle
	Deferred  int64                  `json:"deferred,omitempty"`  // attempts that found every slot of the load taken, with a cycle
	Notes     []string               `json:"notes,omitempty"`     // why a part of the cycle is not there
	Done      bool                   `json:"done,omitempty"`
	Error     string                 `json:"error,omitempty"`
}

// Cost is what a bare Enter and leave of the kernel cost under the load, taken at every 50th
// operation, for the review of the lease cost (ADR-064 decision 3).
type Cost struct {
	Samples int           `json:"samples"`
	P50     time.Duration `json:"p50"`
	P99     time.Duration `json:"p99"`
	Max     time.Duration `json:"max"`
}

// Driver is one activation of the row.
type Driver struct {
	C     *kernel.Context
	Dir   string // the runtime directory of the home
	Log   *slog.Logger
	Load  loader.Loader
	Rows  composition.Reader
	Ready launch.Ready

	mu        sync.Mutex
	unloads   map[string]int // of each plugin, since this activation began
	work      load.Work      // nil while the load row is away
	recording bool
	events    []restartgate.Event // of this recording
	lost      bool                // the kernel dropped events of it
}

// SetWork gives the driver the work of an activation of the load row, nil when it left.
func (d *Driver) SetWork(w load.Work) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.work = w
}

var errAway = errors.New("the load row is away")

func (d *Driver) current() (load.Work, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.work == nil {
		return nil, errAway
	}
	return d.work, nil
}

// Observe takes one event of internal/status.
func (d *Driver) Observe(e kernel.LedgerEvent) {
	at := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.Kind == "state" && e.State == kernel.Unloading {
		if d.unloads == nil {
			d.unloads = map[string]int{}
		}
		d.unloads[e.Plugin]++
	}
	if d.recording {
		d.lost = d.lost || e.Kind == "overflow"
		d.events = append(d.events, restartgate.Received(e, at))
	}
}

// generation is that of the row of a plugin that runs now: one more at each unload.
func (d *Driver) generation(plugin string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return 1 + d.unloads[plugin]
}

// record begins a recording of the events, or ends it and forgets them.
func (d *Driver) record(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.recording, d.events, d.lost = on, nil, false
}

// fibers reads the events of a restart.
func (d *Driver) fibers(requested time.Time) (fibers []restartgate.Fiber, loading time.Time, lost bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.events { // the load row begins to come back
		if e.Plugin == loadRow && e.Kind == "state" && e.State == kernel.Loading && e.At.After(requested) {
			loading = e.At
		}
	}
	return restartgate.Fibers(d.events, requested), loading, d.lost
}

// loadRow is the plugin id of the load row, which its fiber has too.
const loadRow = "aiops-test/load"

// Watch runs the commands that appear in Control until ctx ends.
func (d *Driver) Watch(ctx context.Context) error {
	last := 0
	for tick := time.NewTicker(50 * time.Millisecond); ; {
		select {
		case <-ctx.Done():
			tick.Stop()
			return nil
		case <-tick.C:
		}
		data, err := os.ReadFile(filepath.Join(d.Dir, Control))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var cmd Command
		if err = errors.Join(err, json.Unmarshal(data, &cmd)); err != nil {
			return fmt.Errorf("load-driver: %s: %w", Control, err)
		}
		if cmd.Seq == last {
			continue
		}
		last = cmd.Seq
		if err := d.run(ctx, cmd); err != nil {
			return fmt.Errorf("load-driver: %s: %w", Report, err)
		}
	}
}

// run runs one command into a new Report. It returns the errors of the file alone: those of
// the run are in the file.
func (d *Driver) run(ctx context.Context, cmd Command) error {
	f, err := os.Create(filepath.Join(d.Dir, Report))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f) // each line is one write
	write := func(l Line) error { l.Seq = cmd.Seq; return enc.Encode(l) }
	end := Line{Done: true}
	if err := cmd.validate(); err != nil {
		end.Error = err.Error()
	} else if err := d.cycles(ctx, cmd, write); err != nil {
		end.Error = err.Error()
	}
	if end.Error != "" {
		d.Log.Warn("a run of the load did not end", "error", end.Error)
	}
	return errors.Join(write(end), f.Close())
}
