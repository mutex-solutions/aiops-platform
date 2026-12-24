// SPDX-License-Identifier: Apache-2.0

// Package logexport is the row log-export of aiops-core, the provider of logs
// (03-c3-kernel.md:69; ADR-064 decision 18, its note on the exporter). It keeps the most
// recent records of the kernel's logger in the memory of the process, for the exporter,
// which is a row outside aiops-core. It writes nothing out and imports no upstream. While the
// kill switch telemetry-disabled is on it keeps nothing and stays ACTIVE.
package logexport

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/log-export"

// Config is the row config, which has none.
type Config struct{}

const (
	// kept is how many records the row keeps.
	kept = 4096
	// maxText is how many bytes of text a record keeps, its message first.
	maxText = 8 << 10
)

// New returns the row. The records and their numbers outlive an activation, so an exporter
// goes on where it was when the row restarts in place.
func New() kernel.Plugin {
	r := &ring{}
	return plugin.Define(plugin.Spec[Config]{
		ID:       ID,
		Inject:   []kernel.Dep{kernel.Need(launch.KillSwitchesKey), kernel.Need(launch.LogTapKey)},
		Provides: []kernel.AnyKey{logs.Key},
		Apply: func(c *kernel.Context, _ *Config) error {
			if !launch.KillSwitchesKey.Of(c).On(launch.TelemetryDisabled) {
				if err := launch.LogTapKey.Of(c).Attach(c, handler{r: r}); err != nil {
					return err
				}
			}
			return logs.Key.Provide(c, view{c, r})
		},
	})
}

// ring holds the last kept records. A call that logs takes its lock for one append and
// waits for nothing else.
type ring struct {
	mu   sync.Mutex
	last uint64 // the number of the last record
	recs []logs.Record
}

func (r *ring) add(rec logs.Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last++
	rec.Seq = r.last
	if len(r.recs) == kept {
		r.recs[0] = logs.Record{} // its texts go now, and its place once append moves the rest
		r.recs = r.recs[1:]
	}
	r.recs = append(r.recs, rec)
}

type view struct {
	act *kernel.Context
	r   *ring
}

func (v view) Since(ctx context.Context, seq uint64) ([]logs.Record, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("log-export after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.r.mu.Lock()
	n := uint64(len(v.r.recs))
	out := slices.Clone(v.r.recs[n-min(n, v.r.last-min(seq, v.r.last)):])
	v.r.mu.Unlock()
	for i := range out {
		out[i].Attrs = slices.Clone(out[i].Attrs)
	}
	return out, nil
}

// handler is the slog.Handler that the row attaches to logTap.
type handler struct {
	r     *ring
	attrs []logs.Attr
	group string // the open groups, each with a dot
}

func (handler) Enabled(context.Context, slog.Level) bool { return true }

func (h handler) WithAttrs(as []slog.Attr) slog.Handler {
	h.attrs = slices.Clip(h.attrs)
	for _, a := range as {
		h.attrs = flat(h.attrs, h.group, a)
	}
	return h
}

func (h handler) WithGroup(name string) slog.Handler {
	if name != "" {
		h.group += name + "."
	}
	return h
}

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	tenant, _ := tenants.FromContext(ctx)
	attrs := slices.Clip(h.attrs)
	r.Attrs(func(a slog.Attr) bool { attrs = flat(attrs, h.group, a); return true })
	rec := logs.Record{Time: r.Time, Level: r.Level, Tenant: tenant.Tenant()}
	left := maxText
	rec.Message = cut(r.Message, &left)
	for _, a := range attrs {
		if left == 0 {
			break
		}
		rec.Attrs = append(rec.Attrs, logs.Attr{Key: cut(a.Key, &left), Value: cut(a.Value, &left)})
	}
	if left == 0 {
		rec.Attrs = append(rec.Attrs, logs.Attr{Key: "truncated", Value: "true"})
	}
	h.r.add(rec)
	return nil
}

// cut returns s as valid UTF-8 in at most *left bytes, which it takes off *left. A text that
// does not fit leaves nothing for the next one.
func cut(s string, left *int) string {
	if len(s) >= *left {
		n := *left
		for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
			n--
		}
		s, *left = strings.Clone(s[:n]), 0
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	*left -= len(s)
	return strings.ToValidUTF8(s, "\uFFFD")
}

// flat adds a to attrs, and a group as one attribute for each of its own.
func flat(attrs []logs.Attr, group string, a slog.Attr) []logs.Attr {
	v := a.Value.Resolve()
	switch {
	case v.Kind() == slog.KindGroup:
		if a.Key != "" {
			group += a.Key + "."
		}
		for _, g := range v.Group() {
			attrs = flat(attrs, group, g)
		}
		return attrs
	case a.Equal(slog.Attr{}): // which a handler ignores
		return attrs
	case v.Kind() == slog.KindTime:
		return append(attrs, logs.Attr{Key: group + a.Key, Value: v.Time().Format(time.RFC3339Nano)})
	}
	return append(attrs, logs.Attr{Key: group + a.Key, Value: v.String()})
}
