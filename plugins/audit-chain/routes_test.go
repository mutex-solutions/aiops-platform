// SPDX-License-Identifier: Apache-2.0

package auditchain_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// served is the row with http beside it. The header As of a request is the tenant of its caller.
type served struct {
	*testing.T
	*site
	http  *httpfake.Fake
	view  audit.Audit
	asked []tenants.Permission
}

func serve(t *testing.T) *served {
	s := &served{T: t, site: mount(t)}
	fake, plugin := httpfake.New()
	s.http = fake
	fake.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant := r.Header.Get("As")
		return tenantsfake.As(r.Context(), tenant), tenant != ""
	})
	fake.Permit(func(_ context.Context, p tenants.Permission) bool { s.asked = append(s.asked, p); return true })
	kerneltest.Mount(s.Root, plugin)
	s.Caller(t, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.view = audit.Key.Of(c); return nil }}))
	if err := s.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *served) append(tenant string, objects ...string) {
	s.Helper()
	for _, o := range objects {
		if err := s.view.Append(tenantsfake.As(s.Context(), tenant), audit.Record{Actor: "i#ann", Action: "entry.changed", Object: o, Detail: map[string]string{"why": "é<&> " + o}}); err != nil {
			s.Fatal(err)
		}
	}
}

func (s *served) seal() {
	s.Helper()
	s.jobs.Advance(2 * time.Minute)
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// asks makes the request GET /v1/audit with the query for a caller of the tenant.
func (s *served) asks(tenant, query string) (int, string) {
	s.Helper()
	r := httptest.NewRequestWithContext(s.Context(), "GET", "/v1/audit"+query, nil)
	r.Header.Set("As", tenant)
	resp := s.http.Do(httpdef.Public, r)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	if resp.StatusCode == 200 && (resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/json") {
		s.Errorf("the answer has the header %v", resp.Header)
	}
	return resp.StatusCode, string(b)
}

// hash is one of an answer.
type hash [32]byte

func (h *hash) UnmarshalText(b []byte) error {
	n, err := hex.Decode(h[:], b)
	if err == nil && n != 32 {
		err = errors.New("no hash of 32 bytes")
	}
	return err
}

// read is the page that an answer holds, as a third party reads it by the names of its fields.
func read(text string) (p audit.Page, err error) {
	type seal struct {
		Seq  int64 `json:"seq"`
		Hash hash  `json:"hash"`
	}
	var a struct {
		Tenant string `json:"tenant"`
		After  int64  `json:"after"`
		Prev   hash   `json:"prev"`
		Events []struct {
			Seq    int64             `json:"seq"`
			At     time.Time         `json:"at"`
			Plugin string            `json:"plugin"`
			Row    string            `json:"row"`
			Actor  string            `json:"actor"`
			Action string            `json:"action"`
			Object string            `json:"object"`
			Detail map[string]string `json:"detail"`
			Digest hash              `json:"digest"`
		} `json:"events"`
		Checkpoints []seal `json:"checkpoints"`
		Head        seal   `json:"head"`
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return p, fmt.Errorf("%w: %s", err, text)
	}
	if a.Events == nil || a.Checkpoints == nil {
		return p, fmt.Errorf("a list is null: %s", text)
	}
	p = audit.Page{Tenant: a.Tenant, After: a.After, Prev: a.Prev, Head: audit.Checkpoint{Seq: a.Head.Seq, Hash: a.Head.Hash}}
	for _, e := range a.Events {
		p.Events = append(p.Events, audit.Event{Seq: e.Seq, At: e.At, Plugin: e.Plugin, Row: e.Row, Digest: e.Digest,
			Record: audit.Record{Actor: e.Actor, Action: e.Action, Object: e.Object, Detail: e.Detail}})
	}
	for _, c := range a.Checkpoints {
		p.Checkpoints = append(p.Checkpoints, audit.Checkpoint{Seq: c.Seq, Hash: c.Hash})
	}
	return p, nil
}

func (s *served) page(tenant, query string) audit.Page {
	s.Helper()
	code, text := s.asks(tenant, query)
	p, err := read(text)
	if code != 200 || err != nil {
		s.Fatalf("GET /v1/audit%s = %d, %v", query, code, err)
	}
	return p
}

func objects(pages ...audit.Page) (out []string) {
	for _, p := range pages {
		for _, e := range p.Events {
			if e.Action != audit.Sealed {
				out = append(out, e.Object)
			}
		}
	}
	return out
}

// A third party computes the chain again from the answers alone, whole and in pages, and finds a
// change of what is in one. The chain is that of the caller's tenant, whatever the query names, and
// the route asks for audit.read.
func TestTheRouteExportsTheChainOfTheCaller(t *testing.T) {
	s := serve(t)
	s.append("acme", "one", "two")
	s.append("globex", "theirs")
	s.seal()
	s.append("acme", "three", "four", "five")
	s.seal()

	whole := s.page("acme", "")
	if want := []string{"one", "two", "three", "four", "five"}; whole.Tenant != "acme" || !slices.Equal(objects(whole), want) || whole.Head.Seq != 6 || len(whole.Checkpoints) != 2 {
		t.Errorf("the page is %+v, want the objects %q sealed up to 6 by two seals", whole, want)
	}
	if e := whole.Events[0]; e.Plugin != "test/caller" || e.Row != "row of test/caller" || e.Actor != "i#ann" || e.Detail["why"] != "é<&> one" {
		t.Errorf("the first event is %+v", e)
	}
	if err := audit.Verify(whole); err != nil {
		t.Error(err)
	}
	forged := whole
	forged.Events = slices.Clone(whole.Events)
	forged.Events[1].Object = "other"
	if err := audit.Verify(forged); !errors.Is(err, audit.ErrBroken) {
		t.Errorf("a page with another object verifies: %v", err)
	}

	var pages []audit.Page
	for after := int64(0); ; {
		p := s.page("acme", fmt.Sprintf("?after=%d&limit=3", after))
		pages = append(pages, p)
		if len(p.Events) < 3 {
			break
		}
		after = p.Events[2].Seq
	}
	if err := audit.Verify(pages[0], pages[1:]...); err != nil || len(pages) != 3 || !slices.Equal(objects(pages...), objects(whole)) {
		t.Errorf("%d pages hold %q, %v", len(pages), objects(pages...), err)
	}

	for _, query := range []string{"", "?tenant=acme"} {
		if p := s.page("globex", query); p.Tenant != "globex" || !slices.Equal(objects(p), []string{"theirs"}) || audit.Verify(p) != nil {
			t.Errorf("the chain of globex reads %+v", p)
		}
	}
	if p := s.page("initech", ""); p.Tenant != "initech" || len(p.Events) != 0 || p.Head != (audit.Checkpoint{}) {
		t.Errorf("a tenant with no event has the page %+v", p)
	}
	if code, _ := s.asks("", ""); code != 401 {
		t.Errorf("nobody has the answer %d", code)
	}
	if s.asked = slices.Compact(s.asked); !slices.Equal(s.asked, []tenants.Permission{tenants.AuditRead}) {
		t.Errorf("the route asks for %q", s.asked)
	}
}

// The chain of the platform has a route of its own, on the internal listener and behind
// platform.audit, whatever tenant the caller is of.
func TestTheInternalRouteExportsTheChainOfThePlatform(t *testing.T) {
	s := serve(t)
	s.append("acme", "of acme")
	s.append(audit.Platform, "one", "two")
	s.seal()
	asks := func(query string) (int, string) {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/admin/audit"+query, nil)
		r.Header.Set("As", "acme")
		resp := s.http.Do(httpdef.Internal, r)
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, text := asks("")
	p, err := read(text)
	if code != 200 || err != nil || p.Tenant != audit.Platform || !slices.Equal(objects(p), []string{"one", "two"}) || p.Head.Seq != 2 || audit.Verify(p) != nil {
		t.Errorf("the route answers %d %s, %v", code, text, err)
	}
	if code, _ := asks("?after=9"); code != 400 {
		t.Errorf("a page behind the last event is %d", code)
	}
	if !slices.Equal(slices.Compact(s.asked), []tenants.Permission{tenants.ReadPlatformAudit}) {
		t.Errorf("the route asks for %q", s.asked)
	}
}

func TestARequestOfNoPageIsRefused(t *testing.T) {
	s := serve(t)
	s.append("acme", "one")
	for _, query := range []string{"?after=x", "?limit=x", "?limit=1.5", "?after=99999999999999999999", "?after=-1", "?limit=0", "?limit=1001", "?after=2"} {
		if code, text := s.asks("acme", query); code != 400 || text == "" {
			t.Errorf("%s = %d %q, want 400", query, code, text)
		}
	}
	if p := s.page("acme", "?after=1&limit=1000"); p.After != 1 || len(p.Events) != 0 {
		t.Errorf("the page behind the last event is %+v", p)
	}
	s.fail = errors.New("the database is away, and this is its address")
	if code, text := s.asks("acme", ""); code != 500 || text != "the chain cannot be read now\n" {
		t.Errorf("an export that fails is %d %q", code, text)
	}
	s.fail = fmt.Errorf("%w: the event 2 is gone", audit.ErrBroken)
	if code, text := s.asks("acme", ""); code != 500 || text != audit.ErrBroken.Error()+"\n" {
		t.Errorf("a chain that lacks an event is %d %q", code, text)
	}
}

// noListener is http in a role with no public listener.
type noListener struct{}

func (noListener) Handle(*kernel.Context, httpdef.Route) error { return httpdef.ErrListener }

// Every stateful row rests on audit, so the row runs and appends with no http, through a restart of
// it, and in a role without the listener. The route is there while http is.
func TestTheRowRunsWithoutHTTP(t *testing.T) {
	s := &served{T: t, site: mount(t)}
	s.Caller(t, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.view = audit.Key.Of(c); return nil }}))
	if err := s.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := s.view
	runs := func(when string) {
		t.Helper()
		if err := s.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st, err := s.Provider.State(t.Context()); st != kernel.Active || err != nil || s.view != first {
			t.Errorf("%s the row is %s, %v, and its consumer was mounted again: %v", when, st, err, s.view != first)
		}
		s.append("acme", when)
	}
	runs("with no http")
	fake, plugin := httpfake.New()
	for _, when := range []string{"beside http", "beside http again"} {
		f := s.Root.Plugin(plugin, nil)
		runs(when)
		if got := fake.Inventory(); !slices.Equal(got, []string{"http:internal GET /v1/admin/audit", "http:public GET /v1/audit"}) {
			t.Errorf("%s the routes are %q", when, got)
		}
		if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
			t.Fatal(err)
		}
		runs(when + ", after its end")
		if got := fake.Inventory(); len(got) != 0 {
			t.Errorf("the routes after http are %q", got)
		}
	}
	kerneltest.Mount(s.Root, kernel.Define(kernel.Plugin{ID: "aiops-test/http", Provides: []kernel.AnyKey{httpdef.Key},
		Apply: func(c *kernel.Context, _ any) error { return httpdef.Key.Provide(c, noListener{}) }}))
	runs("in a role with no public listener")
}
