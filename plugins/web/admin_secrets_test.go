// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	secretScope  = "acme/till-watch"
	secretPage   = adminRoot + "secrets/" + secretScope
	secretName   = "till-token"
	secretDigest = "destination-reviewed"
	secretMarker = "synthetic-secret-marker-never-for-a-page"
	secretAddr   = "https://tills.shop.example"
)

type secretManager struct {
	adminSource
	wants    map[string][]operations.Want
	ids      []string
	returned error
}

func (d *secretManager) Wants(ctx context.Context, id string) ([]operations.Want, error) {
	by, _ := identities.FromContext(ctx)
	if by.Subject() == "" || by.Tenant() != "acme" {
		return nil, pluginmanager.ErrCaller
	}
	d.ids = append(d.ids, id)
	return d.wants[id], d.returned
}

func (d *secretManager) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/secret-destinations", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
}

type secretWrite struct{ by, scope, name, value string }

type adminVault struct {
	held      map[string]map[string]string
	names     []string
	puts      []secretWrite
	deletes   []secretWrite
	putError  error
	whenNames func()
}

func (v *adminVault) Names(_ context.Context, scope string) (out []string, _ error) {
	v.names = append(v.names, scope)
	if v.whenNames != nil {
		hook := v.whenNames
		v.whenNames = nil
		hook()
	}
	for name := range v.held[scope] {
		out = append(out, name)
	}
	return out, nil
}

func (v *adminVault) Put(ctx context.Context, scope, name string, value []byte) error {
	by, _ := identities.FromContext(ctx)
	v.puts = append(v.puts, secretWrite{by.Subject(), scope, name, string(value)})
	if v.putError != nil {
		return v.putError
	}
	if v.held[scope] == nil {
		v.held[scope] = map[string]string{}
	}
	v.held[scope][name] = string(value)
	return nil
}

func (v *adminVault) Delete(ctx context.Context, scope, name string) error {
	by, _ := identities.FromContext(ctx)
	v.deletes = append(v.deletes, secretWrite{by.Subject(), scope, name, ""})
	delete(v.held[scope], name)
	return nil
}

func (v *adminVault) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/admin-vault", Provides: []kernel.AnyKey{secrets.AdminKey},
		Apply: func(c *kernel.Context, _ any) error { return secrets.AdminKey.Provide(c, secrets.Admin(v)) }})
}

func withAdminSecrets(t *testing.T, fresh bool, log slog.Handler) (*site, *secretManager, *adminVault) {
	t.Helper()
	d := &secretManager{wants: map[string][]operations.Want{
		secretScope: {{Scope: secretScope, Name: secretName, Rows: []string{"till-watch:probe", "till-watch:git"}, To: []string{secretAddr}, Digest: secretDigest}},
	}}
	d.answer.Added = []operations.Added{{ID: secretScope, Rows: []operations.AddedRow{
		{ID: "till-watch:probe", Enabled: true}, {ID: "till-watch:git", Enabled: true, EnabledBy: operations.SiteLayer{Layer: operations.LayerPatch, File: "git.yml"}},
		{ID: "till-watch:other", Enabled: true},
	}}}
	v := &adminVault{held: map[string]map[string]string{secretScope: {"former-token": secretMarker}}}
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true, "freshSignIn": fresh}, log: log}, nil, d.plugin(), v.plugin())
	s.bind("tenant", tenants.TenantAdmin)
	s.bind("both", tenants.TenantAdmin)
	s.platformAdmin("both")
	return s, d, v
}

func secretValues(action, value string) url.Values {
	f := url.Values{"do": {action}, "scope": {secretScope}, "name": {secretName}, "digest": {secretDigest}}
	if action != "remove" {
		f.Set("value", value)
	}
	return f
}

func secretOutput(t *testing.T, what string, out got, want int) {
	t.Helper()
	if out.code != want {
		t.Errorf("%s = %d, want %d", what, out.code, want)
	}
	has(t, what, out.body, false, secretMarker)
	for _, values := range out.header {
		for _, value := range values {
			has(t, what+" response header", value, false, secretMarker)
		}
	}
}

func TestAdminSecretsRoles(t *testing.T) {
	s, d, v := withAdminSecrets(t, false, nil)
	pages := map[string]got{}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver} {
		s.bind(string(role), role)
	}
	for _, who := range []string{"root", "viewer", "operator", "approver", "nobody"} {
		b := signedIn(s, who)
		get := b.do("GET", secretPage)
		post := b.posts(secretPage, secretValues("give", secretMarker).Encode(), ours...)
		secretOutput(t, who+" GET", get, http.StatusSeeOther)
		secretOutput(t, who+" POST", post, http.StatusSeeOther)
		if !strings.HasPrefix(get.header.Get("Location"), "/ui/?code=403&") || post.header.Get("Location") != "/ui/?code=403" {
			t.Errorf("%s was not refused", who)
		}
		refused := b.do("GET", get.header.Get("Location"))
		secretOutput(t, who+" refusal", refused, http.StatusForbidden)
		has(t, who+" refusal", refused.body, true, "This is for the role tenant-admin.", `href="`+siteURL+secretPage+`"`)
		has(t, who+" refusal", refused.body, false, secretName, secretAddr, `type="password"`)
		if who == "root" {
			refused.code = http.StatusOK // The refusal status was checked above; goldenAdmin compares HTML.
			pages["admin-secrets-refused"] = refused
		}
	}
	if len(d.ids) != 0 || len(v.names) != 0 || len(v.puts) != 0 {
		t.Fatal("a refused request reached a secrets dependency")
	}
	for _, who := range []string{"tenant", "both"} {
		out := signedIn(s, who).do("GET", secretPage)
		secretOutput(t, who, out, http.StatusOK)
		pages["admin-secrets-"+who] = out
		has(t, who, out.body, true, `<h1>Secrets of acme/till-watch</h1>`, `What it asks for <span>2</span>`,
			`<code>former-token</code>`, `<span class="mark ok">There</span>`, `<code>till-token</code>`, `<span class="mark warn">Missing</span>`,
			"Where it goes now", secretAddr, `type="password"`, `>Give it</button>`, `>Take it away</button>`, `aria-labelledby="secret-why"`)
		has(t, who, out.body, who == "both", `href="`+gitPage+`"`, `class="parts"`)
		has(t, who, out.body, false, `href="`+secretAddr, `name="value" value=`, `>Replace it</button>`)
	}
	if len(d.callers) != 0 || !slices.Equal(d.ids, []string{secretScope, secretScope}) {
		t.Error("opening a secrets page should read Wants without Site")
	}
	for _, h := range [][]string{nil, {"Origin", "https://outside.example"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}} {
		out := signedIn(s, "tenant").posts(secretPage, secretValues("give", secretMarker).Encode(), h...)
		secretOutput(t, "foreign POST", out, http.StatusForbidden)
	}
	if len(v.puts) != 0 {
		t.Error("a foreign request wrote a secret")
	}
	goldenAdmin(s, pages)
}

func TestAdminSecretsWritesOnlyTheReviewedScope(t *testing.T) {
	logs := make(logLines, 256)
	s, d, v := withAdminSecrets(t, false, slog.NewTextHandler(logs, nil))
	b := signedIn(s, "both")
	post := func(form url.Values) got { return b.posts(secretPage, form.Encode(), ours...) }

	// The current destination changes even between reading Wants and reading the stored names.
	v.whenNames = func() {
		d.wants[secretScope][0].To = []string{"https://new-destination.example"}
		d.wants[secretScope][0].Digest = "new-destination"
	}
	out := post(secretValues("give", secretMarker))
	secretOutput(t, "stale destination", out, http.StatusConflict)
	has(t, "stale destination", out.body, true, "https://new-destination.example", "Nothing was done.", `value="new-destination"`)
	has(t, "stale destination", out.body, false, secretAddr, `name="value" value=`)
	d.wants[secretScope][0].To, d.wants[secretScope][0].Digest = []string{secretAddr}, secretDigest
	bad := secretValues("give", secretMarker)
	bad.Set("scope", "elsewhere/till-watch")
	secretOutput(t, "mixed scope", post(bad), http.StatusConflict)
	secretOutput(t, "query has the secret", b.posts(secretPage+"?"+secretValues("give", secretMarker).Encode(), "", ours...), http.StatusBadRequest)
	secretOutput(t, "empty", post(secretValues("give", "\r\n")), http.StatusBadRequest)
	secretOutput(t, "large", post(secretValues("give", strings.Repeat("!", (64<<10)+1))), http.StatusRequestEntityTooLarge)
	if len(v.puts) != 0 || len(v.deletes) != 0 {
		t.Fatal("a refused form wrote to the vault")
	}

	v.putError = errors.New(secretMarker) // a provider failure must not leak even if its error holds the value
	secretOutput(t, "provider error", post(secretValues("give", secretMarker)), http.StatusServiceUnavailable)
	v.putError = nil
	value := " " + secretMarker + "\r\n keep both spaces "
	out = post(secretValues("give", value+"\r\n"))
	secretOutput(t, "give it", out, http.StatusSeeOther)
	if last := v.puts[len(v.puts)-1]; last != (secretWrite{s.idp.server.URL + "#both", secretScope, secretName, value}) {
		t.Fatal("Put did not get the exact new value, reviewed scope, name and caller")
	}
	page := b.do("GET", out.header.Get("Location"))
	secretOutput(t, "after giving", page, http.StatusOK)
	has(t, "after giving", page.body, true, "The secret is there. No row was restarted.", "new value when its row starts",
		`action="`+switchAct+`"`, `name="row" value="till-watch:probe"`, "git.yml", "cannot be replaced here")
	has(t, "after giving", page.body, false, `name="row" value="till-watch:git"`, `name="row" value="till-watch:other"`)
	for _, action := range []string{"give", "replace"} {
		secretOutput(t, "replacement without fresh sign-in", post(secretValues(action, secretMarker)), http.StatusForbidden)
	}
	if len(v.puts) != 2 {
		t.Fatal("replacement passed with no fresh sign-in")
	}
	out = post(secretValues("remove", ""))
	secretOutput(t, "take it away", out, http.StatusSeeOther)
	if !slices.Equal(v.deletes, []secretWrite{{s.idp.server.URL + "#both", secretScope, secretName, ""}}) {
		t.Fatal("Delete did not get the reviewed scope and caller")
	}
	page = b.do("GET", out.header.Get("Location"))
	secretOutput(t, "after deleting", page, http.StatusOK)
	has(t, "after deleting", page.body, true, "The secret was taken away. No row was restarted.")
	has(t, "after deleting", page.body, false, `action="`+switchAct+`"`)
	boundary := strings.Repeat("!", 64<<10)
	secretOutput(t, "exact percent-encoded limit", post(secretValues("give", boundary)), http.StatusSeeOther)
	if v.held[secretScope][secretName] != boundary {
		t.Error("the 64 KiB value was not stored as sent")
	}
	for range len(logs) {
		has(t, "web log", <-logs, false, secretMarker)
	}
}

func TestAdminSecretsFreshSignInKeepsNothing(t *testing.T) {
	s, _, v := withAdminSecrets(t, true, nil)
	b := signedIn(s, "tenant")
	out := b.do("GET", secretPage)
	secretOutput(t, "old sign-in page", out, http.StatusOK)
	has(t, "old sign-in page", out.body, true, "Sign in again", "Open it again")
	has(t, "old sign-in page", out.body, false, `type="password"`)

	s.idp.who = "tenant"
	s.idp.lies = func(claims map[string]any) { claims["auth_time"] = s.clock.Now().Unix() }
	out = b.posts(secretPage, secretValues("give", secretMarker).Encode(), ours...)
	secretOutput(t, "old sign-in POST", out, http.StatusSeeOther)
	if s.kvs.Rows("acme") != 1 || len(v.puts) != 0 {
		t.Fatal("an old sign-in kept a form or wrote a secret")
	}
	u, err := url.Parse(out.header.Get("Location"))
	if err != nil || u.Query().Get("prompt") != "login" || u.Query().Get("max_age") != "600" {
		t.Fatal("the POST did not request a recent authentication")
	}
	for _, c := range (&http.Response{Header: out.header}).Cookies() {
		if c.Name == pending {
			b.cookies[c.Name] = c.Value
		}
	}
	back := s.idp.authorize(t, out.header.Get("Location"))
	out = b.sends(t.Context(), "GET", "/ui/sign-in/back?"+back.Encode(), "")
	secretOutput(t, "fresh callback", out, http.StatusSeeOther)
	if out.header.Get("Location") != secretPage || s.kvs.Rows("acme") != 1 || len(v.puts) != 0 {
		t.Fatal("fresh sign-in should return to the clean page without a kept form or a write")
	}
	for _, c := range (&http.Response{Header: out.header}).Cookies() {
		if c.Name == session || c.Name == "__Secure-aiops-admin" {
			b.cookies[c.Name] = c.Value
		}
		if c.Name == "__Secure-aiops-admin" && (c.Path != adminRoot || c.SameSite != http.SameSiteStrictMode || !c.HttpOnly || !c.Secure) {
			t.Error("the fresh proof cookie is not limited to administration")
		}
	}
	delete(b.cookies, pending)
	out = b.do("GET", secretPage)
	secretOutput(t, "fresh page", out, http.StatusOK)
	has(t, "fresh page", out.body, true, `type="password"`)
	has(t, "fresh page", out.body, false, `name="value" value=`, `>Sign in again</button>`)
	out = b.posts(secretPage, secretValues("give", secretMarker).Encode(), ours...)
	secretOutput(t, "reentered secret", out, http.StatusSeeOther)
	out = b.do("GET", out.header.Get("Location"))
	secretOutput(t, "fresh tenant after giving", out, http.StatusOK)
	has(t, "fresh tenant after giving", out.body, true, `href="`+siteURL+gitPage+`"`, `>Replace it</button>`)
	has(t, "fresh tenant after giving", out.body, false, `action="`+switchAct+`"`)
	if v.held[secretScope][secretName] != secretMarker {
		t.Fatal("the re-entered value was not given")
	}
	out = b.posts(secretPage, secretValues("replace", secretMarker+"\n\n").Encode(), ours...)
	secretOutput(t, "replace with a fresh sign-in", out, http.StatusSeeOther)
	if v.held[secretScope][secretName] != secretMarker+"\n" {
		t.Fatal("replacement did not remove just one trailing newline")
	}
	s.clock.Advance(11 * time.Minute)
	out = b.posts(secretPage, secretValues("remove", "").Encode(), ours...)
	secretOutput(t, "aged proof", out, http.StatusSeeOther)
	if len(v.deletes) != 0 || !strings.HasPrefix(out.header.Get("Location"), s.idp.server.URL) {
		t.Error("the aged proof took a secret away")
	}
}

func TestAdminSecretsBundleUsesOnlyItsWantedScopes(t *testing.T) {
	const bundle = "aiops-chatops-slack"
	const scope = "aiops/chatops-slack"
	const path = adminRoot + "secrets/" + bundle
	s, d, v := withAdminSecrets(t, false, nil)
	d.wants[bundle] = []operations.Want{{Scope: scope, Name: secretName, Rows: []string{"chatops-slack:chat"},
		To: []string{"https://chat.example/<script>"}, Digest: secretDigest}}
	b := signedIn(s, "tenant")
	out := b.do("GET", path)
	secretOutput(t, "bundle", out, http.StatusOK)
	has(t, "bundle", out.body, true, `<code>`+scope+`</code>`, "chatops-slack:chat", "https://chat.example/&lt;script&gt;")
	has(t, "bundle", out.body, false, "former-token", "https://chat.example/<script>")
	secretOutput(t, "another scope through a bundle", b.posts(path, secretValues("give", secretMarker).Encode(), ours...), http.StatusConflict)
	if !slices.Equal(v.names, []string{scope, scope}) || len(v.puts) != 0 {
		t.Fatal("a bundle read or wrote outside its wanted scopes")
	}
	form := secretValues("give", secretMarker)
	form.Set("scope", scope)
	secretOutput(t, "bundle write", b.posts(path, form.Encode(), ours...), http.StatusSeeOther)
	if len(v.puts) != 1 || v.puts[0].scope != scope {
		t.Fatal("the bundle did not write to its declared plugin scope")
	}
	for _, path := range []string{adminRoot + "secrets/acme%2Ftill-watch", adminRoot + "secrets/acme/till%2Fwatch"} {
		secretOutput(t, "non-canonical scope path", b.posts(path, form.Encode(), ours...), http.StatusNotFound)
	}
	d.returned = errors.New(secretMarker)
	secretOutput(t, "Wants unavailable", b.do("GET", path), http.StatusServiceUnavailable)
	d.returned = operations.ErrNotAdded
	secretOutput(t, "unknown bundle", b.do("GET", path), http.StatusNotFound)
}
