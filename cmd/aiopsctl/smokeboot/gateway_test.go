// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	gatewayrenderer "github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// gatewaySite is gateway-renderer beside the real rows of platformSql, jobs, events and durable,
// which makes the namespaces of its job and its subscription, and of dialer, over which it reads
// two replicas on the loopback address.
type gatewaySite struct {
	*testing.T
	*oneTx
	dir      string
	config   map[string]any
	replicas []*gatewayReplica
}

// gatewayReplica answers /ready over TLS on an address that stays the same while it is down.
type gatewayReplica struct {
	addr string
	pair tls.Certificate
	srv  *httptest.Server
}

func (r *gatewayReplica) serve(t *testing.T, version string) {
	t.Helper()
	r.down()
	l, err := net.Listen("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	r.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, version) }))
	r.srv.Listener.Close()
	r.srv.Listener, r.srv.TLS = l, &tls.Config{Certificates: []tls.Certificate{r.pair}}
	r.srv.StartTLS()
}

func (r *gatewayReplica) down() {
	if r.srv != nil {
		r.srv.Close()
		r.srv = nil
	}
}

// newGatewayReplicas is a site with its two replicas and the config of the row, and no row yet.
func newGatewayReplicas(t *testing.T) *gatewaySite {
	t.Helper()
	needDSN(t)
	s := &gatewaySite{T: t, dir: t.TempDir()}
	authority, addrs := conformance.NewAuthority(t), []any{}
	for range 2 {
		// An address of its own: no test beside this one takes the port while the replica is down.
		l, err := net.Listen("tcp", "127.0.0.2:0")
		if err != nil {
			t.Fatal(err)
		}
		r := &gatewayReplica{addr: l.Addr().String(), pair: authority.Issue(t, "127.0.0.2", time.Hour)}
		l.Close()
		t.Cleanup(r.down)
		s.replicas, addrs = append(s.replicas, r), append(addrs, r.addr)
	}
	s.config = map[string]any{"dir": s.dir, "replicas": addrs, "ca": string(authority.PEM())}
	return s
}

func newGatewaySite(t *testing.T, behind ...kernel.Plugin) *gatewaySite {
	t.Helper()
	s := newGatewayReplicas(t)
	// The site mounts each row with no config, with which this one has no key and writes nothing.
	s.oneTx = newOneTxWith(t, []string{never}, []string{"4"}, append(behind, dialerguarded.Plugin, gatewayrenderer.Plugin)...)
	s.settle(1) // the row asks for a render at its start
	s.restart()
	s.settle(2)
	return s
}

// restart mounts the row again with the config of the site.
func (s *gatewaySite) restart() {
	s.T.Helper()
	last := len(s.providers) - 1
	s.unload(s.providers[last])
	s.providers[last] = s.mount(gatewayrenderer.Plugin, s.config, moduleOf(s.T, gatewayrenderer.Plugin))
}

// settle waits until n jobs were asked for and none is left, nor comes for a while: a Render whose job
// ended before it was told to run once more asks for another one, 20 ms later.
func (s *gatewaySite) settle(n int) {
	s.T.Helper()
	const jobs = "jobs_queue.river_job WHERE scope = 'aiops/gateway-renderer'"
	before := -1
	eventually(s.T, 30*time.Second, "the render is made", func() bool {
		all := s.count(jobs)
		if all < n || s.count(jobs+" AND finalized_at IS NULL") != 0 {
			before = -1
			return false
		}
		if all == before {
			return true
		}
		before = all
		time.Sleep(200 * time.Millisecond)
		return false
	})
}

func (s *gatewaySite) serve(versions ...string) {
	s.T.Helper()
	for i, r := range s.replicas {
		if r.down(); i < len(versions) {
			r.serve(s.T, versions[i])
		}
	}
}

func (s *gatewaySite) holds(text string) bool {
	b, _ := os.ReadFile(filepath.Join(s.dir, "lds.json"))
	return strings.Contains(string(b), text)
}

// keysByName is a token service whose keys have the ids that the suite names.
type keysByName struct {
	tokens.Tokens
	mu    sync.Mutex
	made  map[string]*conformance.Signer
	kids  []string
	admin *conformance.Signer
}

func (*keysByName) Issuers() (edge, admin string) { return "edge.example", "admin.example" }

func (k *keysByName) JWKS(context.Context) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.kids) == 0 {
		return []byte(`{"keys":[]}`), nil
	}
	var all []*conformance.Signer
	for _, kid := range k.kids {
		all = append(all, k.made[kid])
	}
	return conformance.JWKS(all...), nil
}

func (k *keysByName) AdminJWKS(context.Context) ([]byte, error) {
	return conformance.JWKS(k.admin), nil
}

func (*keysByName) Denylist(context.Context) ([]string, error) { return nil, nil }

// TestGatewayRendererOnDSN is the suite of gateway on the row, whose one job is of the platform
// on the real queue.
func TestGatewayRendererOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		keys := &keysByName{made: map[string]*conformance.Signer{}, admin: conformance.NewSigner(t, "admin-1")}
		s := newGatewaySite(t, kernel.Define(kernel.Plugin{ID: "aiops-test/keys", Provides: []kernel.AnyKey{tokens.Key},
			Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, keys) }}))
		return &conformance.Env{Root: s.root, Provider: s.providers[len(s.providers)-1], Settle: func() { s.settle(0) }, SetReplicas: s.serve,
			SetKeys: func(kids ...string) {
				keys.mu.Lock()
				defer keys.mu.Unlock()
				for _, kid := range kids {
					if keys.made[kid] == nil {
						keys.made[kid] = conformance.NewSigner(t, kid)
					}
				}
				keys.kids = slices.Clone(kids)
			}}
	})
}

// TestTheGatewayFollowsAuthOnDSN: with the real auth a key is rendered before it is published,
// a revoked token reaches the listener file through the outbox with no other call, and a row
// that starts again knows the version of a key from its first render.
func TestTheGatewayFollowsAuthOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	clocks, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks, decode := keklocalfile.Plugin, keklocalfile.Plugin.Decode
	keks.Decode = func(any) (any, error) { return decode(map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"}) }
	s := newGatewaySite(t, clockPlugin, tenantdirectory.Plugin, keks, auth.Plugin)
	if b, err := os.ReadDir(s.dir); err != nil || len(b) != 0 {
		t.Fatalf("with no signing key the directory holds %v, %v", b, err)
	}
	var auths tokens.Tokens
	var gw gateway.Gateway
	life, lives := lifecyclefake.New()
	reader := kernel.Define(kernel.Plugin{ID: "aiops-test/rotation", Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { auths, gw = tokens.Key.Of(c), gateway.Key.Of(c); return nil }})
	kerneltest.Mount(s.root, lives, reader)
	acme := tenantsfake.As(t.Context(), "acme")
	if err := life.Make(acme); err != nil {
		t.Fatal(err)
	}

	// The steps of the rotation (04-c3-agent-fleet-gateway.md section 3.2 keys).
	keys := auths.Keys()
	var kids []string
	for _, p := range []tokens.Purpose{tokens.Edge, tokens.Admins} {
		kid, err := keys.Next(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		kids = append(kids, kid)
	}
	if err := gw.Render(acme); err != nil {
		t.Fatal(err)
	}
	s.settle(3)
	version, ok, err := gw.Version(t.Context(), kids[0])
	if err != nil || !ok || !s.holds(version) {
		t.Fatalf("Version = %q, %t, %v", version, ok, err)
	}
	if admins, _, _ := gw.Version(t.Context(), kids[1]); admins != version {
		t.Errorf("the key of the administrators came with %q, want %q", admins, version)
	}
	s.serve(version, version)
	for _, kid := range kids {
		if err := keys.Rendered(t.Context(), kid); err != nil {
			t.Fatal(err)
		}
		if ok, err := gw.Published(t.Context(), version); err != nil || !ok {
			t.Fatalf("Published = %t, %v with both replicas on the render", ok, err)
		}
		if err := keys.Publish(t.Context(), kid, tokens.MinMargin); err != nil {
			t.Fatal(err)
		}
	}
	clocks.Advance(tokens.MinMargin)

	service, _, err := auths.MintService(acme, tokens.ServiceSpec{Name: "dashboards", Scopes: []string{"metrics:read"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := auths.RevokeService(acme, service.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the revoked token is in the listener file", func() bool { return s.holds(service.ID) })
	if n := s.count("jobs_queue.river_job WHERE scope = 'aiops/gateway-renderer' AND (tenant_id <> '' OR queue <> 'platform_reconcile')"); n != 0 {
		t.Errorf("%d jobs of the render are of a tenant or on another queue", n)
	}
	if ok, err := gw.Published(t.Context(), version); err != nil || !ok {
		t.Errorf("Published = %t, %v after a later render", ok, err)
	}

	s.restart()
	var again gateway.Gateway
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/rotation-again", Inject: []kernel.Dep{kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { again = gateway.Key.Of(c); return nil }}))
	eventually(t, 30*time.Second, "the row that starts again knows the key", func() bool {
		v, ok, err := again.Version(t.Context(), kids[0])
		return err == nil && ok && v != version && s.holds(v)
	})
}
