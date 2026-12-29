// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// one is a listener that has one connection.
type one struct {
	net.Listener
	conns chan net.Conn
}

func (l one) Accept() (net.Conn, error) {
	if c, ok := <-l.conns; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}

func (one) Close() error { return nil }

// A client that keeps its connection and sends nothing more loses it after idleWait.
func TestAnIdleConnectionEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, conn := net.Pipe()
		defer client.Close()
		l := one{conns: make(chan net.Conn, 1)}
		l.conns <- conn
		close(l.conns)
		_ = server(nethttp.NotFound, slog.New(slog.DiscardHandler)).Serve(l)
		answered := false
		begun, b := time.Now(), make([]byte, 1024)
		go func() { _, _ = client.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")) }()
		_ = client.SetReadDeadline(begun.Add(time.Hour))
		for {
			n, err := client.Read(b)
			if answered = answered || n > 0; err != nil {
				break
			}
		}
		if took := time.Since(begun); !answered || took != idleWait {
			t.Errorf("the connection answered: %t, and ended after %s; want %s", answered, took, idleWait)
		}
	})
}

// gone is a directory whose provider was released: it says false of every row.
type gone struct{ tenants.Tenants }

func (gone) Enabled(context.Context, string) bool { return false }

// A row is off when the directory says so, and not when the directory left: the gate would
// expect one listener less, and answer more loosely.
func TestARowIsOffOnTheWordOfALiveDirectory(t *testing.T) {
	root := kerneltest.New(t)
	var c *kernel.Context
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/desk", Apply: func(cc *kernel.Context, _ any) error { c = cc; return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := &active{}
	if !a.Enabled(t.Context(), "row") {
		t.Error("with no directory a row is off")
	}
	a.desk.Store(&desk{c: c, tenants: gone{}})
	if a.Enabled(t.Context(), "row") {
		t.Error("a row that the directory turned off is on")
	}
	if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	if !a.Enabled(t.Context(), "row") {
		t.Error("the word of a directory that was released turns a row off")
	}
}

// A route is forgotten once its row has left the composition. The rows of an installed artifact that did
// not compose have not: once it is repaired and a row waits for a key, its path answers 503.
func TestTheRoutesOfAnArtifactThatDidNotComposeAreKept(t *testing.T) {
	rows, _ := compositionfake.New()
	a := &active{rows: rows}
	for origin, want := range map[string]bool{"acme/pack": true, "acme/other": false, "": false} {
		rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Uncomposed: []string{"acme/pack"}})
		if declared, up, known := a.declared(owner{plugin: "aiops/echo", origin: origin}); declared || up || known != want {
			t.Errorf("a row of %q: declared %t, up %t, known %t; want it known %t alone", origin, declared, up, known, want)
		}
	}
}

// A route for everybody is of a row of the release alone: an artifact could send who signs in to an issuer
// of its own (ADR-071 decision 13).
func TestARowOfAnArtifactServesNotEverybody(t *testing.T) {
	root := kerneltest.New(t)
	var c *kernel.Context
	if err := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/row", Apply: func(cc *kernel.Context, _ any) error { c = cc; return nil }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := &active{act: c, open: map[httpdef.Listener]*routes{httpdef.Public: newRoutes(), httpdef.Edge: newRoutes()}}
	for l, pattern := range map[httpdef.Listener]string{httpdef.Edge: httpdef.KeySet, httpdef.Public: httpdef.SignIn} {
		r := httpdef.Route{Listener: l, Pattern: pattern, Handler: nethttp.NotFoundHandler()}
		for _, row := range []struct {
			origin string
			want   error
		}{{"acme/pack", httpdef.ErrRoute}, {"", nil}} {
			if err := (view{a, owner{plugin: "test/row", origin: row.origin}, true}).Handle(c, r); !errors.Is(err, row.want) {
				t.Errorf("Handle of %s for a row under %q = %v; want %v", pattern, row.origin, err, row.want)
			}
		}
	}
}

// bounded is a writer that keeps the deadlines of its connection.
type bounded struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (b *bounded) SetReadDeadline(t time.Time) error  { b.read = t; return nil }
func (b *bounded) SetWriteDeadline(t time.Time) error { b.write = t; return nil }

// A handler has callWait to read the request and to answer it, and may clear both; a client
// that sends nothing or reads nothing holds it no longer.
func TestACallIsBounded(t *testing.T) {
	root := kerneltest.New(t)
	var c *kernel.Context
	if err := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/owner", Apply: func(cc *kernel.Context, _ any) error { c = cc; return nil }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, clears := range map[string]bool{"a call": false, "a live view": true} {
		var handler nethttp.HandlerFunc = func(w nethttp.ResponseWriter, _ *nethttp.Request) {
			if rc := nethttp.NewResponseController(w); clears {
				if err := errors.Join(rc.SetReadDeadline(time.Time{}), rc.SetWriteDeadline(time.Time{})); err != nil {
					t.Error(err)
				}
			}
			w.WriteHeader(nethttp.StatusEarlyHints)
			w.WriteHeader(nethttp.StatusAccepted)
			w.(nethttp.Flusher).Flush()
		}
		rt := &route{Route: httpdef.Route{Listener: httpdef.Public, Pattern: "/", Permission: tenants.IncidentsView, Handler: handler}, c: c, calls: map[*context.CancelFunc]bool{}}
		s, err := see(map[slot]*route{{"", "/"}: rt}, "")
		if err != nil {
			t.Fatal(err)
		}
		w, begun := &bounded{ResponseRecorder: httptest.NewRecorder()}, time.Now()
		code := (&active{}).call(t.Context(), s, rt, httpdef.Public, w, httptest.NewRequest("GET", "/", nil))
		if code != nethttp.StatusAccepted || !w.Flushed {
			t.Errorf("%s = %d, flushed %t; want 202", name, code, w.Flushed)
		}
		for what, at := range map[string]time.Time{"read": w.read, "write": w.write} {
			if d := at.Sub(begun); clears != at.IsZero() || !clears && (d < callWait || d > callWait+10*time.Second) {
				t.Errorf("%s: the %s deadline is %s after its begin", name, what, d)
			}
		}
	}
}
