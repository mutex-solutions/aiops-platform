// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
)

// files returns every file of home but the lock file.
func files(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "write.lock" {
			b, _ := os.ReadFile(p)
			out = append(out, strings.TrimPrefix(p, home)+" "+string(b))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Purge asks once, never a second time, and tells a refusal, after which nothing is
// purged, from an outcome that it does not know, after which the purge can be run again. It
// writes nothing (ADR-061 decision 86; ADR-062 decision 29).
func TestPurgeAsksTheManagerOnce(t *testing.T) {
	t.Parallel()
	l := ops.Library{LockWait: 50 * time.Millisecond}
	request := def.PurgeRequest{Profile: "dev", Scope: "acme/ledger", Confirm: true, ConnectWait: 300 * time.Millisecond, Wait: 10 * time.Second}
	purge := func(ctx context.Context, home string) (def.Purged, error) {
		q := request
		q.Home = home
		return l.Purge(ctx, q)
	}
	wants := func(t *testing.T, err, want error, text string) {
		t.Helper()
		if !errors.Is(err, want) || !strings.Contains(err.Error(), text) {
			t.Errorf("Purge = %v; want %v with %q", err, want, text)
		}
		if want == def.ErrNotPurged && (errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "run the purge again")) {
			t.Errorf("Purge = %v; want that the purge can be run again, and no refusal", err)
		}
	}
	purged := func(scope string, ns ...wire.Namespace) pluginmanager.Answer {
		return pluginmanager.Answer{Purged: &wire.Purged{Scope: scope, Namespaces: append([]wire.Namespace{}, ns...)}}
	}
	fails := func(err error) pluginmanager.Answer { return pluginmanager.Answer{Error: pluginmanager.Failure(err)} }
	kv := wire.Namespace{Kind: "kv", Name: "acme/ledger"}
	for _, c := range []struct {
		name   string
		answer http.HandlerFunc
		want   error
		text   string
	}{
		{"purged", managertest.Says(purged("acme/ledger", kv)), nil, ""},
		{"nothing on record", managertest.Says(purged("acme/ledger")), def.ErrRefused, "nothing is recorded for acme/ledger"},
		{"refused by the library", managertest.Says(fails(fmt.Errorf("%w: nothing was purged of acme/ledger: in-use", def.ErrRefused))), def.ErrRefused, "nothing was purged of acme/ledger: in-use"},
		{"not approved", managertest.Says(fails(fmt.Errorf("%w: it waits as the approval a1", pluginmanager.ErrApproval))), def.ErrRefused, "it waits as the approval a1"},
		{"locked", managertest.Says(fails(fmt.Errorf("%w: by process 7", def.ErrLocked))), def.ErrLocked, "by process 7"},
		{"unavailable", managertest.Says(refusal(wire.CauseUnavailable)), def.ErrRefused, "refused: unavailable"},
		{"not identified", managertest.Refuses(http.StatusUnauthorized, "no"), def.ErrRefused, "aiops/identity-site-operator"},
		{"a purge of a part", managertest.Says(fails(def.NotPurged("acme/ledger", "the store is away"))), def.ErrNotPurged, "the store is away"},
		{"an error with no cause", managertest.Says(pluginmanager.Answer{Error: wire.NewError("the operation failed")}), def.ErrNotPurged, "the operation failed"},
		{"the end before the answer", managertest.Cut(), def.ErrNotPurged, "verdict-unknown"},
		{"no list", managertest.Says(pluginmanager.Answer{Purged: &wire.Purged{Scope: "acme/ledger"}}), def.ErrNotPurged, "another form"},
		{"another scope", managertest.Says(purged("acme/books", kv)), def.ErrNotPurged, "another form"},
		{"a result", managertest.Says(is(3, reload.Passed)), def.ErrNotPurged, "another form"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t)
			if err := os.WriteFile(filepath.Join(s.home, wire.OperatorDir, wire.SiteKeyFile), s.key, 0o600); err != nil {
				t.Fatal(err)
			}
			p := managertest.Serve(t, s.home, c.answer)
			before := files(t, s.home)
			got, err := purge(t.Context(), s.home)
			if c.want != nil {
				wants(t, err, c.want, c.text)
			} else if err != nil || got.Scope != "acme/ledger" || !slices.Equal(got.Namespaces, []wire.Namespace{kv}) {
				t.Errorf("Purge = %+v, %v; want %v", got, err, kv)
			}
			time.Sleep(150 * time.Millisecond) // a second request would come 100 ms later
			if q := p.Asked(); len(q) != 1 || q[0].Route != "POST /purge" || !reflect.DeepEqual(q[0].Body, wire.Request{ID: "acme/ledger"}) {
				t.Errorf("the process was asked for %+v; want one purge", q)
			}
			if after := files(t, s.home); !slices.Equal(after, before) {
				t.Errorf("the purge changed the home from %q to %q", before, after)
			}
		})
	}

	t.Run("wait elapsed", func(t *testing.T) {
		s := newSite(t)
		managertest.Serve(t, s.home, managertest.Holds(func() {}))
		q := request
		q.Home, q.Wait = s.home, 300*time.Millisecond
		_, err := l.Purge(t.Context(), q)
		wants(t, err, def.ErrNotPurged, "verdict-unknown")
	})
	t.Run("interrupted", func(t *testing.T) {
		s := newSite(t)
		ctx, cancel := context.WithCancel(t.Context())
		managertest.Serve(t, s.home, managertest.Holds(cancel))
		_, err := purge(ctx, s.home)
		wants(t, err, def.ErrNotPurged, "verdict-unknown")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Purge = %v; want the end of the context as well", err)
		}
	})
	t.Run("no process", func(t *testing.T) {
		home := newSite(t).home
		managertest.Status(t, home, "running", "dev")
		_, err := purge(t.Context(), home)
		wants(t, err, def.ErrRefused, "took no request")
		for name, st := range map[string][2]string{"stopped": {"stopped", "dev"}, "another profile": {"running", "ops"}} {
			managertest.Status(t, home, st[0], st[1])
			if _, err := purge(t.Context(), home); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "no process runs dev") {
				t.Errorf("%s: %v; want ErrRefused that no process runs dev", name, err)
			}
		}
		managertest.Status(t, home, "running", "dev")
		if err := os.WriteFile(filepath.Join(home, "run", "process.lock"), nil, 0o600); err != nil { // a killed process
			t.Fatal(err)
		}
		_, err = purge(t.Context(), home)
		wants(t, err, def.ErrRefused, "no process runs dev")
		missing := filepath.Join(t.TempDir(), "home")
		_, err = purge(t.Context(), missing)
		wants(t, err, def.ErrRefused, "no process runs dev")
		if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a purge on a home that does not exist: %v; want that it made none", err)
		}
	})
	// In the process itself the purge holds the write lock of the home, so that no other command
	// changes the profile meanwhile.
	t.Run("the lock", func(t *testing.T) {
		home := newSite(t).home
		q := request
		q.Home = home
		q.Purger = func(ctx context.Context, scope string, _ []string) (*wire.Purged, *wire.Error) {
			second := q
			second.Scope, second.Purger = "acme/books", func(context.Context, string, []string) (*wire.Purged, *wire.Error) {
				t.Error("a second purge went beside the first")
				return nil, nil
			}
			if _, err := l.Purge(ctx, second); !errors.Is(err, def.ErrLocked) || !strings.Contains(err.Error(), "plugin purge acme/ledger") {
				t.Errorf("a purge beside a purge: %v; want ErrLocked naming the first", err)
			}
			return purged(scope, kv).Purged, nil
		}
		if _, err := l.Purge(t.Context(), q); err != nil {
			t.Error(err)
		}
	})
}

// The process asks every store for a scope with nothing on record too (ADR-042 decision 4), so
// the answer must not say that nothing was there.
func TestPurgeWithoutARecordSaysWhatItDeleted(t *testing.T) {
	_, err := def.PurgeAnswer("acme/ledger", &wire.Purged{Scope: "acme/ledger", Namespaces: []wire.Namespace{}}, nil)
	if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "nothing is recorded for acme/ledger") ||
		!strings.Contains(err.Error(), "what a store still held under that id without a record is deleted") {
		t.Errorf("the answer to a purge with nothing on record is %v", err)
	}
}
