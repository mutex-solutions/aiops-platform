// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	nethttp "net/http"
	"testing"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// point mounts a row that needs tenantMint and registers the route with it, or in the tree of
// tenant where that is not "".
func (s *site) point(tenant string, r httpdef.Route) *kernel.Fiber {
	s.t.Helper()
	p := kernel.Define(kernel.Plugin{ID: "aiops-test/point", Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			r.Mint = tenants.MintKey.Of(c)
			return httpdef.Key.Of(c).Handle(c, r)
		}})
	if tenant == "" {
		return s.root.Plugin(p, nil)
	}
	c, err := s.roots.Tree(handle(s.t.Context(), tenant))
	if err != nil {
		s.t.Fatal(err)
	}
	return c.Plugin(p, nil)
}

func says(l httpdef.Listener, pattern string) httpdef.Route {
	return httpdef.Route{Listener: l, Pattern: pattern, Handler: nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		_, _ = io.WriteString(w, r.Proto+" "+tenantOf(r.Context()))
	})}
}

// A mint point answers while nobody can say who a request is from: with no directory, whose
// outage must not make an agent deaf (04-c3-agent-fleet-gateway.md section 3.1), and with a
// verifier that cannot tell. The gate and the directory are not asked. Its row leaves as any
// other does, also when http-server restarts meanwhile.
func TestAMintPointWaitsForNoDirectory(t *testing.T) {
	s := newSite(t, "")
	p := httpserver.New()
	f := s.active(p)
	var st steps
	s.listener("gate", func(context.Context, httpdef.Admission) (httpdef.Verdict, error) {
		st.add("the gate")
		return httpdef.Deny, nil
	})
	if err := s.point("", says(httpdef.Public, "GET /x")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.tenants.Break()
	for _, r := range []*nethttp.Request{get("/x"), as(get("/x"), "acme", "carol")} {
		if code, got := s.ask(r); code != 200 || got != "HTTP/1.1 " {
			t.Errorf("a mint point with the directory away = %d %q; want its handler, under no tenant", code, got)
		}
	}
	if got := st.take(); len(got) != 0 {
		t.Errorf("a mint point asked %q", got)
	}
	s.keep(httpserver.ID, "", true) // the owner of every route of this site
	s.dispose(f)
	s.active(p)
	if err := s.root.Settle(t.Context()); err != nil { // the row of the point is back too
		t.Fatal(err)
	}
	if code, _ := s.ask(get("/x")); code != 200 {
		t.Errorf("a mint point behind a restart of http-server = %d; want 200", code)
	}
}

// The credential of a mint point names the tenant, so its route serves every tenant and is of the
// process.
func TestATreeHasNoMintPoint(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	if err := s.point("acme", says(httpdef.Public, "GET /x")).Await(t.Context()); !errors.Is(err, httpdef.ErrRoute) {
		t.Errorf("a mint point in the tree of a tenant: %v; want ErrRoute", err)
	}
}

// Whoever asks for the public keys, or how to sign in, names no tenant, so no tree answers.
func TestATreeServesNotEverybody(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	c, err := s.roots.Tree(handle(t.Context(), "acme"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []httpdef.Route{says(httpdef.Edge, httpdef.KeySet), says(httpdef.Public, httpdef.SignIn)} {
		p := kernel.Define(kernel.Plugin{ID: "aiops-test/open", Inject: []kernel.Dep{kernel.Need(httpdef.Key)}, Apply: func(c *kernel.Context, _ any) error {
			return httpdef.Key.Of(c).Handle(c, r)
		}})
		if err := c.Plugin(p, nil).Await(t.Context()); !errors.Is(err, httpdef.ErrRoute) {
			t.Errorf("%s in the tree of a tenant: %v; want ErrRoute", r.Pattern, err)
		}
	}
}

// A Connect or gRPC service is a route as any other, so the listeners speak HTTP/1.1 and HTTP/2,
// with TLS and without (03-c3-kernel.md section 8.8; 04-c3-agent-fleet-gateway.md section 3.1).
func TestTheListenersSpeakHTTP2(t *testing.T) {
	cert, key, roots := pair(t)
	s := newSite(t, "")
	config := listen(anyPort, anyPort, anyPort)
	config["tls"] = map[string]any{"cert": cert, "key": key}
	if err := s.root.Plugin(httpserver.New(), config).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, l := range []httpdef.Listener{httpdef.Public, httpdef.Edge} {
		if err := s.point("", says(l, "GET /x")).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		url        string
		one, h2, c bool
		want       string
	}{
		{"http://" + s.addr(httpdef.Public) + "/x", true, false, false, "HTTP/1.1 "},
		{"http://" + s.addr(httpdef.Public) + "/x", false, false, true, "HTTP/2.0 "},
		{"https://" + s.addr(httpdef.Edge) + "/x", true, false, false, "HTTP/1.1 "},
		{"https://" + s.addr(httpdef.Edge) + "/x", false, true, false, "HTTP/2.0 "},
	} {
		tr := &nethttp.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, Protocols: new(nethttp.Protocols)}
		tr.Protocols.SetHTTP1(c.one)
		tr.Protocols.SetHTTP2(c.h2)
		tr.Protocols.SetUnencryptedHTTP2(c.c)
		res, err := (&nethttp.Client{Transport: tr}).Get(c.url)
		if err != nil {
			t.Errorf("%s: %v; want %q", c.url, err, c.want)
			continue
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		tr.CloseIdleConnections()
		if string(b) != c.want {
			t.Errorf("%s = %d %q, want %q", c.url, res.StatusCode, b, c.want)
		}
	}
}
