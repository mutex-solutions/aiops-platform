// SPDX-License-Identifier: Apache-2.0

package adminapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	adminapi "github.com/mutex-solutions/aiops-platform/plugins/admin-api"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// scope is a scope whose secrets the cases write and read back.
const scope = "acme/pack"

// lines is a log that a test reads while the row writes it.
type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// site is the row with fakes around it. A request names its caller in the header As,
// "<tenant> <subject>", and the listener asks the directory for the permission of the route, as
// http-server does.
type site struct {
	*testing.T
	root    *kernel.Root
	http    *httpfake.Fake
	tenants *tenantsfake.Fake
	log     *lines
	dir     tenants.Tenants
	row     secrets.Secrets // of a row in scope
}

// newSite mounts the row. over wraps what the directory provides to it, nil for the fake as it
// is, and store takes the place of the fake of secrets.
func newSite(t *testing.T, over func(tenants.Tenants) tenants.Tenants, store ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, log: &lines{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(s.log, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	var routes, directory kernel.Plugin
	s.http, routes = httpfake.New()
	s.tenants, directory = tenantsfake.New()
	held, keys := secretsfake.New()
	held.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{Scope: scope}, true })
	_, leases := limiterfake.New()
	if len(store) > 0 {
		keys = store[0]
	}
	var authz tenants.Authz
	inner := kerneltest.New(t)
	kerneltest.Mount(inner, directory, kernel.Define(kernel.Plugin{ID: "aiops-test/directory", Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.dir, authz = tenants.Key.Of(c), tenants.AuthzKey.Of(c)
			return nil
		}}))
	served := s.dir
	if over != nil {
		served = over(s.dir)
	}
	kerneltest.Mount(s.root, routes, keys, leases, kernel.Define(kernel.Plugin{ID: "aiops-test/tenants", Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(tenants.Key.Provide(c, served), tenants.AuthzKey.Provide(c, authz))
		}}), adminapi.Plugin)
	if len(store) == 0 {
		kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(secrets.Key)},
			Apply: func(c *kernel.Context, _ any) error { s.row = secrets.Key.Of(c); return nil }}))
	}
	s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant, subject, ok := strings.Cut(r.Header.Get("As"), " ")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.Caller(tenant, subject, true)), ok
	})
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		who, _ := identities.FromContext(ctx)
		return authz.Check(ctx, who.Subject(), p) == nil
	})
	return s
}

// bind gives the caller "<tenant> <subject>" the role.
func (s *site) bind(as string, role tenants.Role) {
	s.Helper()
	tenant, subject, _ := strings.Cut(as, " ")
	if role == tenants.PlatformAdmin {
		if err := s.dir.PutPlatformUser(s.Context(), tenants.PlatformUser{Subject: "fake#" + subject, Role: role}); err != nil {
			s.Fatal(err)
		}
		return
	}
	s.tenants.Bind(tenant, "fake#"+subject, role)
}

// asks makes the request "METHOD /path" of the caller and returns the status and the body.
func (s *site) asks(as, route, body string) (int, string) {
	s.Helper()
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequestWithContext(s.Context(), method, path, strings.NewReader(body))
	if as != "" {
		r.Header.Set("As", as)
	}
	resp := s.http.Do(httpdef.Internal, r)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	if resp.StatusCode < 300 && resp.Header.Get("Cache-Control") != "no-store" {
		s.Errorf("%s may be kept by a cache", route)
	}
	return resp.StatusCode, string(b)
}

func (s *site) wants(as, route, body string, code int, answer string) {
	s.Helper()
	if got, text := s.asks(as, route, body); got != code || text != answer {
		s.Errorf("%s as %q = %d %q, want %d %q", route, as, got, text, code, answer)
	}
}

func (s *site) bindings(tenant string) (out []string) {
	s.Helper()
	held, err := s.dir.Bindings(tenantsfake.As(s.Context(), tenant))
	if err != nil {
		s.Fatal(err)
	}
	for _, b := range held {
		out = append(out, b.Subject+" "+string(b.Role))
	}
	return out
}

func (s *site) reads(tenant, name, want string) {
	s.Helper()
	got, err := s.row.Get(tenantsfake.As(s.Context(), tenant), name)
	if want == "" && !errors.Is(err, secrets.ErrNotFound) || want != "" && (err != nil || string(got) != want) {
		s.Errorf("the row reads %d bytes under %s for %s, %v", len(got), name, tenant, err)
	}
}

// part is one segment of a path.
func part(s string) string { return url.PathEscape(s) }

const (
	root = "acme root" // a platform user
	ann  = "acme ann"  // an administrator of acme
	idp  = "https://idp.example.com/realms/a#bob"
)

// Each route needs its permission: with the role that has it, it does what it is for, in the
// tenant of its caller alone, and nothing for any other role, for nobody, or for one who has the
// role in another tenant.
func TestEachRouteAsksForItsPermission(t *testing.T) {
	roles := []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, tenants.Harness, tenants.PlatformAdmin}
	secretPath := "/v1/admin/secrets/" + part(scope)
	for _, c := range []struct {
		route, body string
		role        tenants.Role
		code        int
		answer      string
		before      func(*site)
		after       func(*site)
	}{
		{"GET /v1/admin/bindings", "", tenants.TenantAdmin, 200, `{"bindings":[{"subject":"fake#who","role":"tenant-admin"},{"subject":"` + idp + `","role":"viewer"}]}` + "\n",
			func(s *site) {
				s.must(s.dir.PutBinding(tenantsfake.As(s.Context(), "acme"), tenants.Binding{Subject: idp, Role: tenants.Viewer}))
				s.tenants.Bind("globex", "fake#other", tenants.Viewer)
			}, nil},
		{"PUT /v1/admin/bindings/" + part(idp) + "/approver", "", tenants.TenantAdmin, 204, "", nil, func(s *site) {
			if got, other := s.bindings("acme"), s.bindings("globex"); !slices.Equal(got, []string{"fake#who tenant-admin", idp + " approver"}) || slices.Contains(other, idp+" approver") {
				s.Errorf("the bindings are %q and those of another tenant %q", got, other)
			}
		}},
		{"DELETE /v1/admin/bindings/" + part(idp) + "/viewer", "", tenants.TenantAdmin, 204, "", func(s *site) {
			for _, tenant := range []string{"acme", "globex"} {
				s.must(s.dir.PutBinding(tenantsfake.As(s.Context(), tenant), tenants.Binding{Subject: idp, Role: tenants.Viewer}))
			}
		}, func(s *site) {
			if got, other := s.bindings("acme"), s.bindings("globex"); !slices.Equal(got, []string{"fake#who tenant-admin"}) || !slices.Contains(other, idp+" viewer") {
				s.Errorf("the bindings are %q and those of another tenant %q", got, other)
			}
		}},
		{"GET /v1/admin/platform-users", "", tenants.PlatformAdmin, 200, `{"platformUsers":[{"subject":"fake#who","role":"platform-admin"}]}` + "\n", nil, nil},
		{"PUT /v1/admin/platform-users", `{"subject": "` + idp + `", "role": "platform-admin"}`, tenants.PlatformAdmin, 204, "", nil, func(s *site) {
			held, err := s.dir.PlatformUsers(s.Context())
			if s.must(err); !slices.Contains(held, tenants.PlatformUser{Subject: idp, Role: tenants.PlatformAdmin}) {
				s.Errorf("the platform users are %+v", held)
			}
		}},
		{"DELETE /v1/admin/platform-users/" + part(idp) + "/platform-admin", "", tenants.PlatformAdmin, 204, "", func(s *site) {
			s.must(s.dir.PutPlatformUser(s.Context(), tenants.PlatformUser{Subject: idp, Role: tenants.PlatformAdmin}))
		}, func(s *site) {
			if held, err := s.dir.PlatformUsers(s.Context()); err != nil || len(held) != 1 {
				s.Errorf("the platform users are %+v, %v", held, err)
			}
		}},
		{"GET " + secretPath, "", tenants.TenantAdmin, 200, `{"names":["a","of the row"]}` + "\n", func(s *site) {
			for name, tenant := range map[string]string{"of the row": "acme", "a": "acme", "of another": "globex"} {
				s.must(s.row.Put(tenantsfake.As(s.Context(), tenant), name, []byte("v")))
			}
		}, nil},
		{"PUT " + secretPath + "/" + part("a/b c"), "v\x00\xff\n", tenants.TenantAdmin, 204, "", nil, func(s *site) {
			s.reads("acme", "a/b c", "v\x00\xff\n")
			s.reads("globex", "a/b c", "")
		}},
		{"DELETE " + secretPath + "/k", "", tenants.TenantAdmin, 204, "", func(s *site) {
			for _, tenant := range []string{"acme", "globex"} {
				s.must(s.row.Put(tenantsfake.As(s.Context(), tenant), "k", []byte("v")))
			}
		}, func(s *site) { s.reads("acme", "k", ""); s.reads("globex", "k", "v") }},
	} {
		t.Run(strings.ReplaceAll(c.route, "/", "|"), func(t *testing.T) {
			s := newSite(t, nil)
			state := func() string {
				users, err := s.dir.PlatformUsers(t.Context())
				s.must(err)
				held := []string{}
				for _, tenant := range []string{"acme", "globex"} {
					for _, name := range []string{"k", "a/b c"} {
						v, _ := s.row.Get(tenantsfake.As(t.Context(), tenant), name)
						held = append(held, string(v))
					}
				}
				return strings.Join(slices.Concat(s.bindings("acme"), s.bindings("globex"), held), "|") + "|" + listed(users)
			}
			for _, role := range roles {
				s.bind("acme is-"+string(role), role)
			}
			s.bind("globex who", tenants.TenantAdmin)
			before := state()
			s.wants("", c.route, c.body, 401, "unauthorized\n")
			for _, role := range roles {
				if role != c.role {
					s.wants("acme is-"+string(role), c.route, c.body, 403, "forbidden\n")
				}
			}
			s.wants("acme nobody", c.route, c.body, 403, "forbidden\n")
			if c.role != tenants.PlatformAdmin {
				s.wants("acme who", c.route, c.body, 403, "forbidden\n") // who has the role in globex
			}
			if after := state(); after != before {
				t.Errorf("a refused request changed %q to %q", before, after)
			}

			s = newSite(t, nil)
			s.bind("acme who", c.role)
			if c.before != nil {
				c.before(s)
			}
			s.wants("acme who", c.route, c.body, c.code, c.answer)
			if c.after != nil {
				c.after(s)
			}
		})
	}
	// Nine routes beside those of the plugins, and no other: a request of any other method is of none.
	s := newSite(t, nil)
	if got := slices.DeleteFunc(s.http.Inventory(), func(l string) bool { return strings.Contains(l, " /v1/admin/plugins") }); len(got) != 9 || slices.ContainsFunc(got, func(l string) bool {
		return !strings.HasPrefix(l, "http:internal ") || !strings.Contains(l, " /v1/admin/")
	}) {
		t.Errorf("the row has the routes %q", got)
	}
}

func listed(users []tenants.PlatformUser) (out string) {
	for _, u := range users {
		out += u.Subject + " " + string(u.Role) + "|"
	}
	return out
}

func (s *site) must(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

// broken is a store that fails.
type broken struct{}

var errBroken = errors.New("the store does not answer")

func (broken) Put(context.Context, string, string, []byte) error { return errBroken }
func (broken) Delete(context.Context, string, string) error      { return errBroken }
func (broken) Names(context.Context, string) ([]string, error)   { return nil, errBroken }

// No answer and no line of the log holds a secret, whether its write is taken, refused or fails.
func TestASecretIsNeverReturnedOrLogged(t *testing.T) {
	const value = "the-value-that-nobody-sees"
	path := "/v1/admin/secrets/" + part(scope)
	for name, store := range map[string][]kernel.Plugin{"a store that works": nil, "a store that fails": {kernel.Define(kernel.Plugin{ID: "aiops-test/broken",
		Provides: []kernel.AnyKey{secrets.AdminKey}, Apply: func(c *kernel.Context, _ any) error { return secrets.AdminKey.Provide(c, broken{}) }})}} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, nil, store...)
			s.bind(ann, tenants.TenantAdmin)
			s.bind(root, tenants.PlatformAdmin)
			for _, c := range []struct {
				as, route, body string
				code            int // with the store that works
			}{
				{ann, "PUT " + path + "/k", value, 204},
				{ann, "PUT " + path + "/k", value + value, 204},
				{ann, "GET " + path, "", 200},
				{ann, "GET " + path + "/k", "", 404}, // there is no such route
				{ann, "PUT " + path + "/" + part("a\nname"), value, 400},
				{ann, "PUT /v1/admin/secrets/none/k", value, 400},
				{ann, "PUT " + path + "/k", strings.Repeat(value, 1<<12), 413},
				{"", "PUT " + path + "/k", value, 401},
				{root, "PUT " + path + "/k", value, 403},
				{root, "PUT /v1/admin/platform-users", value, 400},
				{ann, "DELETE " + path + "/k", value, 204},
			} {
				code, answer := s.asks(c.as, c.route, c.body)
				if store == nil && code != c.code {
					t.Errorf("%s = %d %q, want %d", c.route, code, answer, c.code)
				}
				if strings.Contains(answer, value) {
					t.Errorf("the answer to %s holds the value", c.route)
				}
			}
			log := s.log.String()
			if strings.Contains(log, value) {
				t.Error("the log holds the value")
			}
			if store != nil && (!strings.Contains(log, errBroken.Error()) || !strings.Contains(log, "PUT /v1/admin/secrets/{scope}/{name}")) {
				t.Errorf("the log does not say which route failed and why:\n%s", log)
			}
		})
	}
}

// slow answers a read of the bindings late, so that two requests have read before either writes.
type slow struct{ tenants.Tenants }

func (s slow) Bindings(ctx context.Context) ([]tenants.Binding, error) {
	held, err := s.Tenants.Bindings(ctx)
	time.Sleep(50 * time.Millisecond)
	return held, err
}

// The last administrator of a tenant stays, since only an administrator can bind another. One who
// has another role as well, who is of another tenant or who is no administrator does not count, and
// of two who remove each other at once one stays.
func TestTheLastAdminStays(t *testing.T) {
	remove := func(subject string) string {
		return "DELETE /v1/admin/bindings/" + part("fake#"+subject) + "/tenant-admin"
	}
	const last = "the binding is the last of the role tenant-admin in the tenant: bind another subject first\n"
	s := newSite(t, nil)
	s.bind(ann, tenants.TenantAdmin)
	s.bind(ann, tenants.Approver)
	s.bind("acme bob", tenants.Approver)
	s.bind("globex eve", tenants.TenantAdmin)
	s.wants(ann, remove("ann"), "", 409, last)
	s.wants(ann, remove("eve"), "", 204, "") // who is none here, and still one there
	s.wants(ann, "DELETE /v1/admin/bindings/"+part("fake#ann")+"/approver", "", 204, "")
	s.wants(ann, "PUT /v1/admin/bindings/"+part("fake#bob")+"/tenant-admin", "", 204, "")
	s.wants(ann, remove("ann"), "", 204, "")
	s.wants("acme bob", remove("bob"), "", 409, last)
	if got := s.bindings("acme"); !slices.Equal(got, []string{"fake#bob approver", "fake#bob tenant-admin"}) {
		t.Errorf("the bindings are %q", got)
	}
	if got := s.bindings("globex"); !slices.Equal(got, []string{"fake#eve tenant-admin"}) {
		t.Errorf("the bindings of the other tenant are %q", got)
	}

	s = newSite(t, func(d tenants.Tenants) tenants.Tenants { return slow{d} })
	s.bind(ann, tenants.TenantAdmin)
	s.bind("acme bob", tenants.TenantAdmin)
	var both sync.WaitGroup
	codes := make([]int, 2)
	for i, subject := range []string{"ann", "bob"} {
		both.Go(func() { codes[i], _ = s.asks("acme "+subject, remove(subject), "") })
	}
	both.Wait()
	if got := s.bindings("acme"); len(got) != 1 {
		t.Errorf("two administrators who leave at once are answered %d and leave %q", codes, got)
	}
	if slices.Sort(codes); codes[0] != 204 || codes[1] != 409 && codes[1] != 503 && codes[1] != 403 {
		t.Errorf("the two are answered %d", codes)
	}
}

// A platform user can be removed, also by another one, and has nothing from the next request on. The
// last one stays, since only a platform user can name another, also of two of two tenants who remove
// each other at once.
func TestAPlatformUserIsRemoved(t *testing.T) {
	remove := func(subject string) string {
		return "DELETE /v1/admin/platform-users/" + part("fake#"+subject) + "/platform-admin"
	}
	const last = "tenants: the last platform user stays: name another first\n"
	users := func(s *site) string {
		held, err := s.dir.PlatformUsers(t.Context())
		s.must(err)
		return listed(held)
	}
	s := newSite(t, nil)
	s.bind(root, tenants.PlatformAdmin)
	s.wants(root, remove("root"), "", 409, last)
	s.bind("globex eve", tenants.PlatformAdmin)
	s.wants(root, remove("nobody"), "", 204, "")
	s.wants("globex eve", remove("root"), "", 204, "")
	s.wants(root, "GET /v1/admin/platform-users", "", 403, "forbidden\n")
	s.wants("globex eve", remove("eve"), "", 409, last)
	if got := users(s); got != "fake#eve platform-admin|" {
		t.Errorf("the platform users are %q", got)
	}
	for range 20 {
		s.bind(root, tenants.PlatformAdmin)
		s.bind("globex eve", tenants.PlatformAdmin)
		var both sync.WaitGroup
		both.Go(func() { s.asks(root, remove("eve"), "") })
		both.Go(func() { s.asks("globex eve", remove("root"), "") })
		both.Wait()
		if got := users(s); strings.Count(got, "|") != 1 {
			t.Fatalf("two platform users who leave at once leave %q", got)
		}
	}
}

// What a request may hold is checked before anything is written.
func TestWhatARequestHoldsIsChecked(t *testing.T) {
	s := newSite(t, nil)
	s.bind(ann, tenants.TenantAdmin)
	s.bind(root, tenants.PlatformAdmin)
	s.must(s.row.Put(tenantsfake.As(t.Context(), "acme"), "k", []byte("v")))
	before := s.bindings("acme")
	const (
		full    = 64 << 10
		path    = "/v1/admin/secrets/acme%2Fpack/"
		subject = "a subject is <issuer>#<subject>, at most 512 bytes of text on one line\n"
		object  = `the body is no JSON object {"subject": ..., "role": ...}` + "\n"
	)
	for what, c := range map[string]struct {
		as, route, body string
		code            int
		answer          string
	}{
		"a secret over the bound":            {ann, "PUT " + path + "k", strings.Repeat("x", full+1), 413, "the body is over 65536 bytes\n"},
		"a secret with no body":              {ann, "PUT " + path + "k", "", 400, "the body is empty: it is the value of the secret\n"},
		"a scope that is no id":              {ann, "PUT /v1/admin/secrets/pack/k", "v", 400, secrets.ErrScopeRequired.Error() + "\n"},
		"the names of a scope that is no id": {ann, "GET /v1/admin/secrets/pack", "", 400, secrets.ErrScopeRequired.Error() + "\n"},
		"a name with a line break":           {ann, "DELETE " + path + "a%0Ab", "", 400, secrets.ErrNameRequired.Error() + "\n"},
		"a subject with no issuer":           {ann, "PUT /v1/admin/bindings/bob/viewer", "", 400, subject},
		"a subject with no name":             {ann, "PUT /v1/admin/bindings/idp%23/viewer", "", 400, subject},
		"a subject with a line break":        {ann, "PUT /v1/admin/bindings/idp%23b%0Ab/viewer", "", 400, subject},
		"a subject that is no text":          {ann, "PUT /v1/admin/bindings/idp%23b%ff/viewer", "", 400, subject},
		"a long subject":                     {ann, "PUT /v1/admin/bindings/idp%23" + strings.Repeat("b", 509) + "/viewer", "", 400, subject},
		"an unknown role":                    {ann, "PUT /v1/admin/bindings/idp%23bob/root", "", 400, `tenants: invalid binding: subject "idp#bob", role "root"` + "\n"},
		"a role of the platform in a tenant": {ann, "PUT /v1/admin/bindings/idp%23bob/platform-admin", "", 400, `tenants: invalid binding: subject "idp#bob", role "platform-admin"` + "\n"},
		"a role of a tenant in the platform": {root, "PUT /v1/admin/platform-users", `{"subject":"idp#bob","role":"viewer"}`, 400, `tenants: invalid binding: subject "idp#bob", role "viewer"` + "\n"},
		"a platform user with no issuer":     {root, "PUT /v1/admin/platform-users", `{"subject":"bob","role":"platform-admin"}`, 400, subject},
		"an unknown field":                   {root, "PUT /v1/admin/platform-users", `{"subject":"idp#bob","role":"platform-admin","tenant":"globex"}`, 400, object},
		"two objects":                        {root, "PUT /v1/admin/platform-users", `{"subject":"idp#bob","role":"platform-admin"} {}`, 400, object},
		"no body":                            {root, "PUT /v1/admin/platform-users", "", 400, object},
		"a body over the bound":              {root, "PUT /v1/admin/platform-users", `{"subject":"` + strings.Repeat("x", full) + `"}`, 413, "the body is over 65536 bytes\n"},
	} {
		if code, answer := s.asks(c.as, c.route, c.body); code != c.code || answer != c.answer {
			t.Errorf("%s = %d %q, want %d %q", what, code, answer, c.code, c.answer)
		}
	}
	s.reads("acme", "k", "v")
	users, err := s.dir.PlatformUsers(t.Context())
	if s.must(err); !slices.Equal(s.bindings("acme"), before) || len(users) != 1 {
		t.Errorf("the refused requests changed the bindings to %q and the platform users to %+v", s.bindings("acme"), users)
	}
	s.wants(ann, "PUT "+path+"full", strings.Repeat("x", full), 204, "")
	s.reads("acme", "full", strings.Repeat("x", full))
	s.wants(ann, "PUT /v1/admin/bindings/idp%23"+strings.Repeat("b", 508)+"/viewer", "", 204, "")
	s.wants(ann, "GET /v1/admin/secrets/acme%2Fempty", "", 200, `{"names":[]}`+"\n")
}
