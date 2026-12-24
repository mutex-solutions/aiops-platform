// SPDX-License-Identifier: Apache-2.0

// Package telemetryprobe is the test-distribution consumer of metrics and tracer. It uses
// both as a plugin does, through For, so it runs with no provider of them and through a
// restart of one. A test reads what it wrote and what the provider gave back in the file
// <home>/run/telemetry-probe.json, and has it restart the provider in place with the file
// <home>/run/telemetry-probe.restart, whose content is the id of the row. With the file
// <home>/run/telemetry-probe.watch it also reads the series and the spans of every plugin
// whose names have the prefix that is its content.
package telemetryprobe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, File the state file, Restart and Watch the control files and Writes the
// counter that the probe adds one to at each round.
const (
	ID      = "aiops-test/telemetry-probe"
	File    = "telemetry-probe.json"
	Restart = "telemetry-probe.restart"
	Watch   = "telemetry-probe.watch"
	Writes  = "aiops_test_probe_writes_total"
)

// Config is the row config.
type Config struct {
	Every time.Duration `json:"every" default:"20ms"`
}

// State is the state file.
type State struct {
	Applied int64            `json:"applied"` // how often the row was applied in this process
	Bound   int64            `json:"bound"`   // how often a provider was ACTIVE to it
	Writes  int              `json:"writes"`  // the observations it made
	Series  []metrics.Series `json:"series"`  // of Writes, as the provider gathers them
	Spans   int              `json:"spans"`   // the spans of the probe that the provider kept
	Spanned string           `json:"spanned"` // the plugin that the last of them names
	Error   string           `json:"error"`   // of the reads and of the restart

	Watch   string            `json:"watch,omitempty"`   // the prefix that Watch holds
	Watched []metrics.Series  `json:"watched,omitempty"` // the series of every plugin whose names have it
	Traced  []tracer.SpanData `json:"traced,omitempty"`  // and the spans
}

var applied atomic.Int64 // of the process, which links one value of the plugin

// reader is a provider that is ACTIVE.
type reader struct {
	m metrics.Metrics
	t tracer.Tracer
}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Want(metrics.Key), kernel.Want(tracer.Key), kernel.Need(loader.Key), kernel.Need(launch.CmdlineKey)},
	Validate: func(cfg *Config) error {
		if cfg.Every <= 0 {
			return errors.New("telemetry-probe: every must be positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		home, ok := launch.CmdlineKey.Of(c).Flag("home")
		if !ok {
			return errors.New("telemetry-probe: no --home")
		}
		dir, ld := runfile.Dir(home), loader.Key.Of(c)
		var bound atomic.Int64
		var cur atomic.Pointer[reader]
		n, spans := metrics.For(c).Counter(Writes, "The rounds of the probe."), tracer.For(c)
		c.When([]kernel.Dep{kernel.Need(metrics.Key), kernel.Need(tracer.Key)}, func(w *kernel.Context) error {
			w.Defer("reader", func(context.Context) error { cur.Store(nil); return nil })
			bound.Add(1)
			cur.Store(&reader{metrics.Key.Of(w), tracer.Key.Of(w)})
			return nil
		})
		s := State{Applied: applied.Add(1)}
		c.Go("telemetry-probe", func(ctx context.Context) error {
			for tick := time.NewTicker(cfg.Every); ; {
				select {
				case <-ctx.Done():
					tick.Stop()
					return nil
				case <-tick.C:
				}
				_, span := spans.Start(ctx, "round")
				n.Record(ctx, 1)
				span.End(nil)
				s.Writes++
				s.Bound, s.Series, s.Spans, s.Spanned = bound.Load(), nil, 0, ""
				watch, _ := os.ReadFile(filepath.Join(dir, Watch)) // absent until a test writes it
				s.Watch, s.Watched, s.Traced = string(watch), nil, nil
				if r := cur.Load(); r != nil {
					s.read(ctx, r)
				}
				at := filepath.Join(dir, Restart)
				if row, err := os.ReadFile(at); err == nil {
					_, err := ld.Apply(ctx, []loader.Op{{Kind: loader.OpRestart, Entry: loader.EntrySpec{ID: string(row)}}})
					if err = errors.Join(err, os.Remove(at)); err != nil {
						s.Error = err.Error()
					}
				}
				body, err := json.Marshal(s)
				if err == nil {
					err = runfile.Write(dir, File, body)
				}
				if err != nil {
					return fmt.Errorf("telemetry-probe: %w", err)
				}
			}
		})
		return nil
	},
})

// read reads what the provider holds of the probe. A provider that left meanwhile holds
// nothing.
func (s *State) read(ctx context.Context, r *reader) {
	series, err := r.m.Gather(ctx)
	done, terr := r.t.Finished(ctx)
	if err := errors.Join(err, terr); err != nil && ctx.Err() == nil && !errors.Is(err, kernel.ErrInactive) {
		s.Error = err.Error()
	}
	for _, one := range series {
		if one.Name == Writes {
			s.Series = append(s.Series, one)
		}
		if s.Watch != "" && strings.HasPrefix(one.Name, s.Watch) {
			s.Watched = append(s.Watched, one)
		}
	}
	for _, one := range done {
		if one.Name == "round" {
			s.Spans, s.Spanned = s.Spans+1, one.Plugin
		}
		if s.Watch != "" && strings.HasPrefix(one.Name, s.Watch) {
			s.Traced = append(s.Traced, one)
		}
	}
}
