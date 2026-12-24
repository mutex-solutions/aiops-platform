// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ops "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/operations"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// silent runs a process on the socket of home that reads one request, calls then and
// answers nothing until its client goes.
func silent(t *testing.T, home string, then func()) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(home, "run", "reload.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { _ = ln.Close(); <-done })
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = bufio.NewReader(conn).ReadBytes('\n')
		then()
		_, _ = conn.Read(make([]byte, 1))
	}()
}

// files returns every file of home but the lock file and the socket.
func files(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "write.lock" && d.Type()&fs.ModeSocket == 0 {
			b, _ := os.ReadFile(p)
			out = append(out, strings.TrimPrefix(p, home)+" "+string(b))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Purge sends one request, never a second, and tells a refusal, after which nothing is
// purged, from an outcome that it does not know, after which the purge can be run again. It
// holds the write lock meanwhile and writes nothing (ADR-061 decision 86; ADR-062 decision
// 29).
func TestPurgeTransport(t *testing.T) {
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
	const done = `{"v":1,"purged":{"scope":"acme/ledger","namespaces":[{"kind":"kv","name":"acme/ledger"}]}}` + "\n"
	for _, c := range []struct {
		name, line string
		want       error
		text       string
	}{
		{"purged", done, nil, ""},
		{"nothing on record", `{"v":1,"purged":{"scope":"acme/ledger","namespaces":[]}}` + "\n", def.ErrRefused, "nothing is recorded for acme/ledger"},
		{"in-use", refusal(reload.CauseInUse), def.ErrRefused, "refused: in-use"},
		{"no-reconciler", refusal(reload.CauseNoReconciler), def.ErrRefused, "refused: no-reconciler"},
		{"unavailable", refusal(reload.CauseUnavailable), def.ErrRefused, "refused: unavailable"},
		{"busy", refusal(reload.CauseBusy), def.ErrRefused, "refused: busy"},
		{"peer", refusal(reload.CausePeer), def.ErrRefused, "refused: peer"},
		{"an earlier release", refusal(reload.CauseRequest), def.ErrRefused, "refused: request"},
		{"an error with no cause", `{"v":1,"error":{"text":"the store is away","causes":[]}}` + "\n", def.ErrNotPurged, "the store is away"},
		{"the end before the answer", "", def.ErrNotPurged, "verdict-unknown"},
		{"half a line", done[:40], def.ErrNotPurged, "verdict-unknown"},
		{"not JSON", "purged\n", def.ErrNotPurged, "another form"},
		{"no list", `{"v":1,"purged":{"scope":"acme/ledger"}}` + "\n", def.ErrNotPurged, "another form"},
		{"another scope", strings.Replace(done, "acme/ledger", "acme/books", 1), def.ErrNotPurged, "another form"},
		{"a result", result(3, reload.Passed), def.ErrNotPurged, "another form"},
		{"version 2", strings.Replace(done, `"v":1`, `"v":2`, 1), def.ErrNotPurged, "another version"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := newHome(t)
			before := files(t, home)
			lines := []string{c.line}
			s := serve(t, home, turn{lines: lines}, turn{lines: lines})
			got, err := purge(t.Context(), home)
			if c.want != nil {
				wants(t, err, c.want, c.text)
			} else if want := []reload.WireNamespace{{Kind: "kv", Name: "acme/ledger"}}; err != nil || got.Scope != "acme/ledger" || !slices.Equal(got.Namespaces, want) {
				t.Errorf("Purge = %+v, %v; want %v", got, err, want)
			}
			time.Sleep(150 * time.Millisecond) // a second request would come 100 ms later
			if n := len(s.requests); n != 1 {
				t.Fatalf("%d requests, want one", n)
			}
			if q := <-s.requests; q != (reload.Request{V: 1, Op: reload.OpPurge, Scope: "acme/ledger"}) {
				t.Errorf("request %+v", q)
			}
			if after := files(t, home); !slices.Equal(after, before) {
				t.Errorf("the purge changed the home from %q to %q", before, after)
			}
		})
	}

	t.Run("wait elapsed", func(t *testing.T) {
		home := newHome(t)
		silent(t, home, func() {})
		q := request
		q.Home, q.Wait = home, 300*time.Millisecond
		_, err := l.Purge(t.Context(), q)
		wants(t, err, def.ErrNotPurged, "verdict-unknown")
	})
	t.Run("interrupted", func(t *testing.T) {
		home := newHome(t)
		ctx, cancel := context.WithCancel(t.Context())
		silent(t, home, cancel)
		_, err := purge(ctx, home)
		wants(t, err, def.ErrNotPurged, "verdict-unknown")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Purge = %v; want the end of the context as well", err)
		}
	})
	t.Run("the lock", func(t *testing.T) {
		home := newHome(t)
		silent(t, home, func() {
			_, err := l.Purge(t.Context(), def.PurgeRequest{Home: home, Profile: "dev", Scope: "acme/books", Confirm: true})
			if !errors.Is(err, def.ErrLocked) || !strings.Contains(err.Error(), "plugin purge acme/ledger") {
				t.Errorf("a purge beside a purge: %v; want ErrLocked naming the first", err)
			}
		})
		q := request
		q.Home, q.Wait = home, 500*time.Millisecond
		_, err := l.Purge(t.Context(), q)
		wants(t, err, def.ErrNotPurged, "verdict-unknown")
	})
	t.Run("no process", func(t *testing.T) {
		home := newHome(t) // whose status says that dev runs
		_, err := purge(t.Context(), home)
		wants(t, err, def.ErrRefused, "did not answer within 300ms")
		for name, st := range map[string]string{"stopped": `{"phase":"stopped","profile":"dev"}`, "another profile": `{"phase":"running","profile":"ops"}`} {
			status(t, home, st)
			if _, err := purge(t.Context(), home); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "no process runs dev") {
				t.Errorf("%s: %v; want ErrRefused that no process runs dev", name, err)
			}
		}
		status(t, home, `{"phase":"running","profile":"dev"}`)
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
	t.Run("a socket path over the limit", func(t *testing.T) {
		long := filepath.Join(t.TempDir(), strings.Repeat("h", 120))
		if err := os.MkdirAll(filepath.Join(long, "run"), 0o700); err != nil {
			t.Fatal(err)
		}
		status(t, long, `{"phase":"running","profile":"dev"}`)
		if _, err := purge(t.Context(), long); err == nil || !strings.Contains(err.Error(), "Linux holds at most 107") {
			t.Errorf("Purge = %v", err)
		}
	})
}

// The process asks every store for a scope with nothing on record too (ADR-042 decision 4), so
// the answer must not say that nothing was there.
func TestPurgeWithoutARecordSaysWhatItDeleted(t *testing.T) {
	_, err := def.PurgeAnswer("acme/ledger", reload.Reply{V: reload.WireVersion, Purged: &reload.WirePurged{Scope: "acme/ledger"}})
	if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "nothing is recorded for acme/ledger") ||
		!strings.Contains(err.Error(), "what a store still held under that id without a record is deleted") {
		t.Errorf("the answer to a purge with nothing on record is %v", err)
	}
}
