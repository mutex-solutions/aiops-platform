// SPDX-License-Identifier: Apache-2.0

package logexport_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	logexport "github.com/mutex-solutions/aiops-platform/plugins/log-export"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, on the records of the kernel's own logger.
func TestConformance(t *testing.T) { conformance.Run(t, MountLogs) }

// MountLogs is the mount that step 5 of plugin check looks up by its name.
func MountLogs(t *testing.T) *conformance.Env {
	s := newSite(t, false)
	return &conformance.Env{Root: s.root, Provide: s.provide, Kept: logexport.Kept,
		Log: func(ctx context.Context, level slog.Level, msg string, attrs ...logs.Attr) {
			var as []slog.Attr
			for _, a := range attrs {
				as = append(as, slog.String(a.Key, a.Value))
			}
			s.log.LogAttrs(ctx, level, msg, as...)
		}}
}

// site is a root whose logger reaches the row through logTap, and a plugin that logs.
type site struct {
	root *kernel.Root
	row  kernel.Plugin
	log  *slog.Logger
	logs logs.Logs
}

func newSite(t *testing.T, off bool) *site {
	lf, lp := launchfake.New()
	lf.Switches = map[string]bool{launch.TelemetryDisabled: off}
	s := &site{root: kerneltest.New(t, kerneltest.WithConfig(func(cfg *kernel.Config) { cfg.LogHandler = lf.LogHandler() })), row: logexport.New()}
	kerneltest.Mount(s.root, lp, kernel.Define(kernel.Plugin{ID: "test/writer", Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey)},
		Apply: func(c *kernel.Context, _ any) error { s.log = kernel.LoggerKey.Of(c).For(c); return nil }}))
	return s
}

func (s *site) provide(t *testing.T) *kernel.Fiber {
	t.Helper()
	f := s.root.Plugin(s.row, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

// read mounts a reader once and returns every record that the row holds.
func (s *site) read(t *testing.T) []logs.Record {
	t.Helper()
	if s.logs == nil {
		if err := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(logs.Key)},
			Apply: func(c *kernel.Context, _ any) error { s.logs = logs.Key.Of(c); return nil }}), nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.logs.Since(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

type secret struct{}

func (secret) LogValue() slog.Value { return slog.StringValue("hidden") }

func TestTheAttributesOfTheLoggerStandInTheRecord(t *testing.T) {
	s := newSite(t, false)
	s.provide(t)
	log := s.log.With("a", 1).WithGroup("g").With("b", true)
	log.Info("work\xff", "c", secret{}, slog.Group("h", "d", errors.New("no route"), "e", 2*time.Second), slog.Group("", "f", 1.5),
		slog.Time("t", time.Unix(0, 0).UTC()), slog.Attr{}, slog.Any("n", nil), "u", "\xff")
	s.log.Info("plain")
	got := s.read(t)
	if len(got) != 2 {
		t.Fatalf("the row holds %+v", got)
	}
	want := []logs.Attr{{Key: "plugin", Value: "test/writer"}, {Key: "a", Value: "1"}, {Key: "g.b", Value: "true"}, {Key: "g.c", Value: "hidden"},
		{Key: "g.h.d", Value: "no route"}, {Key: "g.h.e", Value: "2s"}, {Key: "g.f", Value: "1.5"}, {Key: "g.t", Value: "1970-01-01T00:00:00Z"},
		{Key: "g.n", Value: "<nil>"}, {Key: "g.u", Value: "\uFFFD"}}
	if got[0].Message != "work\uFFFD" || !slices.Equal(got[0].Attrs, want) {
		t.Errorf("the record is %q with %v\nwant %v", got[0].Message, got[0].Attrs, want)
	}
	if len(got[1].Attrs) != 1 || got[1].Attrs[0] != want[0] {
		t.Errorf("the attributes of one logger reached another: %v", got[1].Attrs)
	}
}

func TestALongRecordIsCut(t *testing.T) {
	s := newSite(t, false)
	s.provide(t)
	long := strings.Repeat("\u00e9", logexport.MaxText) // two bytes each
	s.log.Info(long, "k", "v")
	s.log.Info("short", "k", long, "later", "v")
	got := s.read(t)
	for i, r := range got {
		size := len(r.Message)
		for _, a := range r.Attrs {
			size += len(a.Key) + len(a.Value)
		}
		if last := r.Attrs[len(r.Attrs)-1]; last != (logs.Attr{Key: "truncated", Value: "true"}) || size > logexport.MaxText+len("truncatedtrue") || size < logexport.MaxText-8 {
			t.Errorf("record %d has %d bytes of text and ends in %v; want the mark and about %d", i, size, last, logexport.MaxText)
		}
		if strings.ContainsRune(r.Message, '\uFFFD') {
			t.Errorf("record %d is cut inside a letter", i)
		}
	}
	if len(got) != 2 || got[1].Message != "short" || got[1].Attrs[0].Value != "test/writer" || got[1].Attrs[1].Key != "k" {
		t.Errorf("the second record lost what stands before the long text")
	}
}

func TestKillSwitchKeepsNothing(t *testing.T) {
	for off, want := range map[bool]int{false: 1, true: 0} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			s := newSite(t, off)
			f := s.provide(t)
			s.log.Error("work")
			if got := s.read(t); len(got) != want {
				t.Errorf("the row holds %+v; want %d records", got, want)
			}
			if st, err := f.State(t.Context()); st != kernel.Active || err != nil {
				t.Errorf("the row is %s, %v; want ACTIVE", st, err)
			}
		})
	}
}
