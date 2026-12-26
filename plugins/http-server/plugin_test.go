// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var listeners = []httpdef.Listener{httpdef.Public, httpdef.Internal, httpdef.Edge}

func on(l httpdef.Listener, pattern string) httpdef.Route {
	return httpdef.Route{Listener: l, Pattern: pattern, Permission: tenants.IncidentsView, Handler: nethttp.NotFoundHandler()}
}

// user mounts a row that needs http and also, and registers the routes. It has no entry in
// the table of the site, so the table answers for it as for the plugin of the row.
func (s *site) user(also []kernel.Dep, routes ...httpdef.Route) *kernel.Fiber {
	return s.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/user", Inject: append(also, kernel.Need(httpdef.Key)),
		Apply: func(c *kernel.Context, _ any) error {
			for _, r := range routes {
				if err := httpdef.Key.Of(c).Handle(c, r); err != nil {
					return err
				}
			}
			return nil
		}}), nil)
}

// status asks for path and fails unless the answer is want.
func (s *site) status(l httpdef.Listener, path string, want int) {
	s.t.Helper()
	res := s.do(l, httptest.NewRequest("GET", path, nil))
	res.Body.Close()
	if res.StatusCode != want {
		s.t.Errorf("GET %s on %s = %d; want %d", path, l, res.StatusCode, want)
	}
}

func (s *site) dispose(f *kernel.Fiber) {
	s.t.Helper()
	if err := f.Dispose(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	_ = f.Await(s.t.Context()) // of a fiber whose Apply failed it is that error
	_ = s.root.Settle(s.t.Context())
}

func TestRoleOpensItsListeners(t *testing.T) {
	for role, want := range map[string][]httpdef.Listener{
		"": listeners, "all": listeners, "api": {httpdef.Public, httpdef.Internal}, "edge": {httpdef.Edge}, "worker": nil, // which has the internal one for its health alone
	} {
		t.Run("role "+role, func(t *testing.T) {
			s := newSite(t, role)
			s.active(httpserver.New())
			for _, l := range listeners {
				f := s.user(nil, on(l, "GET /x"))
				err := f.Await(t.Context())
				if !slices.Contains(want, l) {
					if probe := role == "worker" && l == httpdef.Internal; !errors.Is(err, httpdef.ErrListener) || (s.addr(l) != "") != probe {
						t.Errorf("Handle on %s = %v at %q; want ErrListener and no listener", l, err, s.addr(l))
					}
					continue
				}
				if err != nil {
					t.Errorf("Handle on %s = %v", l, err)
				}
				s.status(l, "/x", nethttp.StatusUnauthorized)
			}
		})
	}
}

func TestTakenAddressFailsApply(t *testing.T) {
	taken, err := net.Listen("tcp", anyPort)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	s := newSite(t, "")
	p := httpserver.New()
	f := s.root.Plugin(p, listen(anyPort, taken.Addr().String(), anyPort))
	if err := f.Await(t.Context()); err == nil || !strings.Contains(err.Error(), "the internal listener") || !strings.Contains(err.Error(), taken.Addr().String()) {
		t.Fatalf("Apply on a taken address = %v; want it to name the listener and the address", err)
	}
	s.dispose(f)
	// The listener that opened first is closed again, and the row mounts once the address is free.
	free := taken.Addr().String()
	taken.Close()
	if err := s.root.Plugin(p, listen(anyPort, free, anyPort)).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.addr(httpdef.Internal); got != free {
		t.Errorf("the internal listener is at %q; want %q", got, free)
	}
}

func TestConfigNamesThreeAddresses(t *testing.T) {
	for _, bad := range []string{"", "127.0.0.1", "127.0.0.1:http", "127.0.0.1:70000"} {
		s := newSite(t, "edge")
		if err := s.root.Plugin(httpserver.New(), listen(anyPort, bad, anyPort)).Await(t.Context()); err == nil || !strings.Contains(err.Error(), "listen.internal") {
			t.Errorf("listen.internal %q = %v; want it refused by name", bad, err)
		}
	}
}

// pair is a certificate for the loopback address and its key, as the two references of a row
// hold them, with the authority that a client checks it against.
func pair(t *testing.T) (cert, key string, roots *x509.CertPool) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	cert, roots = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(cert))
	return cert, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})), roots
}

// The edge listener takes TLS alone once the row has a certificate, and no request of a plain
// connection reaches the table; the other two stay as they are (ADR-068 decision 18).
func TestTheEdgeListenerSpeaksTLS(t *testing.T) {
	cert, key, roots := pair(t)
	s := newSite(t, "")
	config := listen(anyPort, anyPort, anyPort)
	config["tls"] = map[string]any{"cert": cert, "key": key}
	if err := s.root.Plugin(httpserver.New(), config).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.user(nil, on(httpdef.Edge, "GET /x"), on(httpdef.Public, "GET /x")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	get := func(url string, roots *x509.CertPool) (int, error) {
		tr := &nethttp.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}}
		res, err := (&nethttp.Client{Transport: tr, Timeout: 10 * time.Second}).Get(url)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		return res.StatusCode, nil
	}
	edge := s.addr(httpdef.Edge)
	if code, err := get("https://"+edge+"/x", roots); code != nethttp.StatusUnauthorized {
		t.Errorf("a route of the edge over TLS = %d, %v; want 401", code, err)
	}
	if code, err := get("http://"+edge+"/x", nil); err == nil && code != nethttp.StatusBadRequest {
		t.Errorf("a route of the edge over a plain connection = %d; want it refused before the table", code)
	}
	if _, err := get("https://"+edge+"/x", x509.NewCertPool()); err == nil {
		t.Error("a client of another authority takes the certificate")
	}
	if code, err := get("http://"+s.addr(httpdef.Public)+"/x", nil); code != nethttp.StatusUnauthorized {
		t.Errorf("a route of the public listener = %d, %v; want 401", code, err)
	}
}

// A pair that is none is refused by name and with no part of the key, and so is a plain edge
// listener that another host can reach.
func TestTheEdgeNeedsItsCertificate(t *testing.T) {
	cert, key, _ := pair(t)
	_, other, _ := pair(t)
	for name, c := range map[string]struct {
		edge string
		tls  map[string]any
		want string
	}{
		"no key":                 {anyPort, map[string]any{"cert": cert}, "tls.cert and tls.key"},
		"no certificate":         {anyPort, map[string]any{"key": key}, "tls.cert and tls.key"},
		"the key of another":     {anyPort, map[string]any{"cert": cert, "key": other}, "tls.cert and tls.key"},
		"no PEM":                 {anyPort, map[string]any{"cert": "cert.pem", "key": "key.pem"}, "tls.cert and tls.key"},
		"plain on every address": {"0.0.0.0:0", nil, "listen.edge is no loopback address"},
		"plain on no host":       {":0", nil, "listen.edge is no loopback address"},
		"plain on a name":        {"kernel:0", nil, "listen.edge is no loopback address"},
		"plain on localhost":     {"localhost:0", nil, ""},
		"plain on ::1":           {"[::1]:0", nil, ""},
		"TLS on every address":   {"0.0.0.0:0", map[string]any{"cert": cert, "key": key}, ""},
	} {
		config := listen(anyPort, anyPort, c.edge)
		if c.tls != nil {
			config["tls"] = c.tls
		}
		_, err := httpserver.New().Decode(config)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "BEGIN") || strings.Contains(err.Error(), key[95:120])) {
			t.Errorf("%s: the error holds a part of the pair", name)
		}
	}
}

func descriptors(t *testing.T) int {
	t.Helper()
	es, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc/self/fd on this system")
	}
	return len(es)
}

func TestUnloadClosesListeners(t *testing.T) {
	s := newSite(t, "")
	p := httpserver.New()
	s.dispose(s.active(p)) // what the first use of the network opens for good
	goroutines, before := runtime.NumGoroutine(), descriptors(t)
	for range 3 {
		f := s.active(p)
		var conns []net.Conn
		for _, l := range listeners { // each holds a connection that stays open
			c, err := net.Dial("tcp", s.addr(l))
			if err != nil {
				t.Fatal(err)
			}
			conns = append(conns, c)
			fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
			if _, err := c.Read(make([]byte, 512)); err != nil {
				t.Fatal(err)
			}
		}
		start := time.Now()
		s.dispose(f)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("the unload took %s beside idle connections", d)
		}
		for i, l := range listeners {
			if c, err := net.Dial("tcp", s.addr(l)); err == nil {
				c.Close()
				t.Errorf("the %s listener is still open after the unload", l)
			}
			_ = conns[i].SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.Copy(io.Discard, conns[i]); err != nil {
				t.Errorf("a connection of %s was not closed: %v", l, err)
			}
			conns[i].Close()
		}
	}
	for end := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > goroutines || descriptors(t) > before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d goroutines and %d descriptors after three rounds; want %d and %d", runtime.NumGoroutine(), descriptors(t), goroutines, before)
		}
	}
}

// A client that connected and sends nothing, or never ends its request, holds no unload
// past its bound.
func TestUnloadCutsAClientThatHangs(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	f := s.active(httpserver.New())
	var conns []net.Conn
	for _, request := range []string{"", "GET / HTTP/1.1\r\n", "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n12"} {
		c, err := net.Dial("tcp", s.addr(httpdef.Public))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := io.WriteString(c, request); err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	time.Sleep(100 * time.Millisecond) // the server has read them
	start := time.Now()
	s.dispose(f)
	if d := time.Since(start); d > 4500*time.Millisecond {
		t.Errorf("the unload took %s; want less than the 5 s of a restart", d)
	}
	for i, c := range conns {
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := io.Copy(io.Discard, c); err != nil {
			t.Errorf("connection %d is still open after the unload: %v", i, err)
		}
	}
}

// What a client can hold with no identity has a bound: the size of a header, the time that it
// takes to come and the time that an answer takes to be read.
func TestClientsAreBounded(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	s.active(httpserver.New())
	dial := func(t *testing.T) net.Conn {
		c, err := net.Dial("tcp", s.addr(httpdef.Public))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		return c
	}
	t.Run("a long header", func(t *testing.T) {
		t.Parallel()
		c := dial(t)
		go func() { fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nX: %s\r\n\r\n", strings.Repeat("x", 80<<10)) }()
		b := make([]byte, 13)
		if _, err := io.ReadFull(c, b); err != nil || string(b) != "HTTP/1.1 431 " {
			t.Errorf("a header of 80 KiB = %q, %v; want 431", b, err)
		}
	})
	t.Run("a header that never ends", func(t *testing.T) {
		t.Parallel()
		c := dial(t)
		fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\n")
		if _, err := io.Copy(io.Discard, c); err != nil {
			t.Errorf("the connection = %v; want its end", err)
		}
	})
	t.Run("answers that are not read", func(t *testing.T) {
		t.Parallel()
		c := dial(t)
		for {
			if _, err := io.WriteString(c, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n"); errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("the server holds a connection whose client reads nothing for 20 s")
			} else if err != nil {
				return
			}
		}
	})
}

// A request that is refused is answered while its body is still on its way.
func TestSlowBodyIsAnswered(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	s.active(httpserver.New())
	if err := s.user(nil, on(httpdef.Public, "POST /x")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.addr(httpdef.Public))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\n12")
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	b, err := io.ReadAll(c)
	if err != nil || !strings.HasPrefix(string(b), "HTTP/1.1 401 ") {
		t.Errorf("a request whose body never ends = %q, %v; want 401 and the end of the connection", b, err)
	}
}

// A declared route answers 503 over a restart of http-server too, while its owner waits for
// another key.
func TestRestartKeepsTheDeclaredRoutes(t *testing.T) {
	s := newSite(t, "")
	p := httpserver.New()
	f := s.active(p)
	key := kernel.NewKey[int]("test.key", 0)
	provider := kernel.Define(kernel.Plugin{ID: "aiops-test/key", Provides: []kernel.AnyKey{key},
		Apply: func(c *kernel.Context, _ any) error { return key.Provide(c, 1) }})
	k := s.root.Plugin(provider, nil)
	s.keep(httpserver.ID, "", true)
	u := s.user([]kernel.Dep{kernel.Need(key)}, on(httpdef.Public, "GET /x"))
	if err := errors.Join(k.Await(t.Context()), u.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.status(httpdef.Public, "/x", nethttp.StatusUnauthorized)
	s.dispose(k)
	s.status(httpdef.Public, "/x", nethttp.StatusServiceUnavailable)
	s.dispose(f)
	s.active(p)
	s.status(httpdef.Public, "/x", nethttp.StatusServiceUnavailable)
	if err := s.root.Plugin(provider, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.status(httpdef.Public, "/x", nethttp.StatusUnauthorized)
}

// A disabled row declares no route, and declares it again once it is enabled, even while it
// waits for a key.
func TestDisabledOwnerDeclaresNothing(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	s.keep(httpserver.ID, "", true)
	u := s.user(nil, on(httpdef.Public, "GET /x"))
	if err := u.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.dispose(u)
	s.status(httpdef.Public, "/x", nethttp.StatusServiceUnavailable)
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "u", Plugin: httpserver.ID}}})
	s.status(httpdef.Public, "/x", nethttp.StatusNotFound)
	s.keep(httpserver.ID, "", true)
	s.status(httpdef.Public, "/x", nethttp.StatusServiceUnavailable)
	s.keep(httpserver.ID, "", false)
	s.status(httpdef.Public, "/x", nethttp.StatusNotFound)
	s.keep(httpserver.ID, "", true)
	s.status(httpdef.Public, "/x", nethttp.StatusNotFound) // removed, and its next row is another one
}

// The owner of a route is the row that the view was made for, whatever context Handle gets:
// the route is an effect of that context, and says nothing of who asked (ADR-064 decision 3).
func TestOwnerIsTheRowOfTheView(t *testing.T) {
	s := newSite(t, "")
	ids := map[kernel.Entry]string{}
	own := s.launcher.TableFn
	s.launcher.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		if id := ids[e]; id != "" {
			return launch.ModuleInfo{ID: id, Scope: id}, true
		}
		return own(e, origin)
	}
	s.active(httpserver.New())
	var view httpdef.Routes
	row := func(id string, apply func(*kernel.Context) error) *kernel.Fiber {
		f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(httpdef.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				e, _ := kernel.EntryOf(c)
				ids[e] = id
				return apply(c)
			}}), nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		return f
	}
	row("aiops-test/asks", func(c *kernel.Context) error { view = httpdef.Key.Of(c); return nil })
	holds := row("aiops-test/holds", func(c *kernel.Context) error { return view.Handle(c, on(httpdef.Public, "GET /x")) })
	s.keep("aiops-test/asks", "", true)
	s.status(httpdef.Public, "/x", nethttp.StatusUnauthorized)
	s.dispose(holds)
	s.status(httpdef.Public, "/x", nethttp.StatusServiceUnavailable)
	s.keep("aiops-test/asks", "", false)
	s.status(httpdef.Public, "/x", nethttp.StatusNotFound)
}

// A caller that the module table does not know has no plugin to answer for its route.
func TestACallerOutsideTheTableHasNoRoute(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	s.launcher.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{}, false }
	if err := s.user(nil, on(httpdef.Public, "GET /x")).Await(t.Context()); err == nil || !strings.Contains(err.Error(), "no module-table entry") {
		t.Errorf("Handle by a caller outside the module table = %v; want a refusal", err)
	}
	s.status(httpdef.Public, "/x", nethttp.StatusNotFound)
}

// Requests never see a table in the middle of a change: the route that stays always answers
// 401, and the ones that come and go 401, 503 or 404.
func TestTableUnderConcurrentChange(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	if err := s.user(nil, on(httpdef.Public, "GET /stays")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	stop, asked := make(chan struct{}), sync.WaitGroup{}
	for range 4 {
		asked.Go(func() {
			client := &nethttp.Client{Timeout: 10 * time.Second}
			defer client.CloseIdleConnections()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				for path, want := range map[string][]int{"/stays": {401}, fmt.Sprintf("/comes/%d/x", i%8): {401, 404, 503}} {
					res, err := client.Get("http://" + s.addr(httpdef.Public) + path)
					if err != nil {
						t.Error(err)
						return
					}
					_, _ = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					if !slices.Contains(want, res.StatusCode) {
						t.Errorf("GET %s = %d; want one of %v", path, res.StatusCode, want)
					}
				}
			}
		})
	}
	changed := sync.WaitGroup{}
	for i := range 8 {
		changed.Go(func() {
			for n := range 20 {
				s.keep(httpserver.ID, "", n%2 == 0)
				f := s.user(nil, on(httpdef.Public, fmt.Sprintf("GET /comes/%d/{x}", i)))
				if err := errors.Join(f.Await(t.Context()), f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
					t.Error(err)
				}
			}
		})
	}
	changed.Wait()
	close(stop)
	asked.Wait()
}
