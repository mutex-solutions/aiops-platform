// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the logs definition: the records are numbered with no
// gap, a reader gets each of them once and learns of the ones that it lost, and what it gets
// is its own (ADR-064 decision 18, its note on the exporter; 07-c4-plugin-sdk.md §8.2). Each
// case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount makes a root for the provider under test, with what that provider needs.
type Mount func(t *testing.T) *Env

// Env is one root.
type Env struct {
	Root *kernel.Root
	// Provide mounts the provider, which is ACTIVE when it returns. A case mounts it once
	// more after it disposed it.
	Provide func(t *testing.T) *kernel.Fiber
	// Log logs one record where the provider takes them from.
	Log func(ctx context.Context, level slog.Level, msg string, attrs ...logs.Attr)
	// Kept is how many records the provider holds.
	Kept int
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "logs", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"logs.O1 a record holds what was logged", holds},
			{"logs.O2 a reader gets each record once, in order", once},
			{"logs.O3 the oldest records give way, and the numbers show it", overflow},
			{"logs.O4 the numbers go on when the provider restarts", restart},
			{"logs.O5 a reader gets a copy", copies},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "logs.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			env := mount(t)
			provider := env.Provide(t)
			_, c, l := deftest.Consume(t, env.Root, logs.Key)
			deftest.Dispose(t, env.Root, provider)
			if err := deftest.ReadError(func() { logs.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("the key = %v, want ErrInactive", err)
			}
			if got, err := l.Since(t.Context(), 0); !errors.Is(err, kernel.ErrInactive) || got != nil {
				t.Errorf("Since = %v, %v; want ErrInactive", got, err)
			}
		})
		rec.Run(t, "logs.G2 no side door", func(t *testing.T) {
			env := mount(t)
			env.Provide(t)
			_, _, l := deftest.Consume(t, env.Root, logs.Key)
			if doors := deftest.SideDoors[logs.Logs](l); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// since returns the records after seq, whose messages are want.
func since(t *testing.T, l logs.Logs, seq uint64, want ...string) []logs.Record {
	t.Helper()
	got, err := l.Since(t.Context(), seq)
	var texts []string
	for _, r := range got {
		texts = append(texts, r.Message)
	}
	if err != nil || !slices.Equal(texts, want) {
		t.Fatalf("Since(%d) = %q, %v; want %q", seq, texts, err, want)
	}
	return got
}

func (env *Env) reader(t *testing.T) logs.Logs {
	t.Helper()
	_, _, l := deftest.Consume(t, env.Root, logs.Key)
	return l
}

func holds(t *testing.T, env *Env) {
	env.Provide(t)
	l, before := env.reader(t), time.Now().Round(0)
	env.Log(tenantsfake.As(t.Context(), "tenant-a"), slog.LevelWarn, "first", logs.Attr{Key: "k", Value: "v"}, logs.Attr{Key: "g.k", Value: "w"})
	env.Log(t.Context(), slog.LevelInfo, "second")
	got := since(t, l, 0, "first", "second")
	first, second := got[0], got[1]
	if first.Level != slog.LevelWarn || first.Tenant != "tenant-a" || first.Time.Before(before) || first.Time.After(time.Now()) {
		t.Errorf("the record is %+v", first)
	}
	for _, a := range []logs.Attr{{Key: "k", Value: "v"}, {Key: "g.k", Value: "w"}} {
		if !slices.Contains(first.Attrs, a) {
			t.Errorf("the attributes are %v; want %v among them", first.Attrs, a)
		}
	}
	if second.Level != slog.LevelInfo || second.Tenant != "" {
		t.Errorf("the record is %+v", second)
	}
}

func once(t *testing.T, env *Env) {
	env.Provide(t)
	l := env.reader(t)
	since(t, l, 0)
	env.Log(t.Context(), slog.LevelInfo, "a")
	env.Log(t.Context(), slog.LevelInfo, "b")
	got := since(t, l, 0, "a", "b")
	if got[0].Seq != 1 || got[1].Seq != 2 {
		t.Errorf("the numbers are %d and %d; want 1 and 2", got[0].Seq, got[1].Seq)
	}
	since(t, l, 1, "b")
	since(t, l, 2)
	env.Log(t.Context(), slog.LevelInfo, "c")
	since(t, l, 2, "c")
	since(t, l, 99)
}

func overflow(t *testing.T, env *Env) {
	env.Provide(t)
	l := env.reader(t)
	var want []string
	for i := range env.Kept + 3 {
		env.Log(t.Context(), slog.LevelInfo, fmt.Sprint(i+1))
		if i >= 3 {
			want = append(want, fmt.Sprint(i+1))
		}
	}
	got := since(t, l, 1, want...)
	for i, r := range got {
		if r.Seq != uint64(i+4) { // so two of those after the first are lost
			t.Fatalf("record %d has the number %d; want %d", i, r.Seq, i+4)
		}
	}
}

func restart(t *testing.T, env *Env) {
	provider := env.Provide(t)
	env.Log(t.Context(), slog.LevelInfo, "a")
	last := since(t, env.reader(t), 0, "a")[0].Seq
	deftest.Dispose(t, env.Root, provider)
	env.Provide(t)
	env.Log(t.Context(), slog.LevelInfo, "b")
	if got := since(t, env.reader(t), last, "b"); got[0].Seq != last+1 {
		t.Errorf("the first record after the restart has the number %d; want %d", got[0].Seq, last+1)
	}
}

func copies(t *testing.T, env *Env) {
	env.Provide(t)
	l := env.reader(t)
	env.Log(t.Context(), slog.LevelInfo, "a", logs.Attr{Key: "k", Value: "v"})
	got := since(t, l, 0, "a")
	i := slices.Index(got[0].Attrs, logs.Attr{Key: "k", Value: "v"})
	if i < 0 {
		t.Fatalf("the attributes are %v", got[0].Attrs)
	}
	got[0].Attrs[i].Value, got[0].Message = "changed", "changed"
	if again := since(t, l, 0, "a"); again[0].Attrs[i].Value != "v" {
		t.Error("Since gave its own attributes away")
	}
}
