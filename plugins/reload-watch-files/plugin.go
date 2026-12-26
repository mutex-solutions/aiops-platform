// SPDX-License-Identifier: Apache-2.0

// Package reloadwatchfiles is the row reload-watch-files of aiops-dev, the follower of the layer files
// (00-decisions.md section 4.4; 03-c3-kernel.md sections 3 and 9): when the files of the profile say
// something else than what the process runs, it submits one generation to the reload queue. A server
// profile does not have it, since there aiopsctl submits (08-profiles-roadmap-adrs.md section 1.3).
//
// It composes the layers as reload does and compares the digest, in place of a watch on each file: the
// launcher alone knows which files are layers, one that is not there yet counts too, and a change that
// says the same is none. A look has to repeat what the one before saw, so a file that is being written
// is left to its writer.
package reloadwatchfiles

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Source what the submissions of the row are labelled with.
const (
	ID     = "aiops/reload-watch-files"
	Source = "reload-watch-files"
)

// Config is the row config.
type Config struct {
	// Interval is the time between two looks at the files. A change is submitted at the second look
	// that sees it.
	Interval time.Duration `json:"interval" default:"1s"`
}

// New returns the row. What it asked for last outlives an activation: a generation that restarts this row
// and is rolled back would otherwise be submitted again by each activation, without end.
func New() kernel.Plugin {
	last := &asked{}
	return plugin.Define(plugin.Spec[Config]{
		ID:     ID,
		Inject: []kernel.Dep{kernel.Need(launch.ProfileContextKey), kernel.Need(reload.Key), kernel.Need(kernel.LoggerKey)},
		Validate: func(cfg *Config) error {
			if cfg.Interval <= 0 {
				return errors.New("interval must be more than 0")
			}
			return nil
		},
		Apply: func(c *kernel.Context, cfg *Config) error {
			f := &follower{asked: last, profile: launch.ProfileContextKey.Of(c), queue: reload.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
			c.Go(Source, func(ctx context.Context) error { return f.run(ctx, cfg.Interval) })
			return nil
		},
	})
}

// asked is the last submission: what the files said, and its id. One activation at a time has it.
type asked struct {
	files string
	id    reload.ID
}

type follower struct {
	*asked
	profile launch.ProfileContext
	queue   reload.Reload
	log     *slog.Logger
	refused string // the last refusal of the queue, which is logged once
}

func (f *follower) run(ctx context.Context, every time.Duration) error {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for before := ""; ; {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		now := f.look(ctx)
		if now == before && ctx.Err() == nil {
			f.follow(ctx, now)
		}
		before = now
	}
}

// look says what the files say now: the digest of their composition, or why there is none.
func (f *follower) look(ctx context.Context) string {
	c, err := f.profile.Compose(ctx)
	if err != nil {
		return "no composition: " + err.Error()
	}
	return digest(c)
}

func digest(c launch.Composition) string { return hex.EncodeToString(c.Digest[:]) }

// follow submits one generation for files that say neither what the process runs nor what it was asked for
// last. A file that nobody can read is submitted too: the queue refuses it, and its refusal is where an
// operator looks for the outcome of a change.
func (f *follower) follow(ctx context.Context, files string) {
	if files == digest(f.profile.Committed()) {
		f.files = "" // what was asked for last may come again
		return
	}
	if files == f.files {
		if r, ok := f.queue.Result(f.id); !ok || r.Status != reload.Abandoned {
			return
		}
	}
	id, err := f.queue.Submit(ctx, reload.Op{Source: Source})
	if err != nil { // the queue is full, or the process does not commit yet: the next look asks again
		if f.refused != err.Error() && ctx.Err() == nil {
			f.log.Warn("the layer files changed and the change cannot be submitted yet", "error", err)
		}
		f.refused = err.Error()
		return
	}
	f.files, f.id, f.refused = files, id, ""
	switch r, err := f.queue.Await(ctx, id); {
	case err != nil: // the row unloads, or the result is gone
	case r.Status == reload.Passed:
		f.log.Info("the layer files changed and run", "operation", id, "generation", r.Generation)
	default:
		f.log.Warn("the layer files changed and do not run", "operation", id, "status", string(r.Status), "stage", string(r.Stage), "error", fmt.Sprint(r.Err))
	}
}
