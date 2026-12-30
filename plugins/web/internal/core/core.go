// SPDX-License-Identifier: Apache-2.0

// Package core is what the row web does: its routes, the sign-in, the sessions and the pages.
package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	nethttp "net/http"
	"net/url"
	"path"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The paths, all but the first below /ui/.
const (
	root     = "/ui/"
	signIn   = "/ui/sign-in"
	backPath = "/ui/sign-in/back"
	signOut  = "/ui/sign-out"
	nowPath  = "/ui/now"
	listPath = "/ui/incidents"
)

// callTime bounds one call to the issuer.
const callTime = 10 * time.Second

// storeTime bounds one call to the store of the sessions: the landing and the sign-out are outside the guard of
// identities.
const storeTime = 3 * time.Second

// maxSession is the most that the config may give a session.
const maxSession = 24 * time.Hour

// Config is the row config.
type Config struct {
	// PublicURL is the https address at which the browser of a person reaches the public listener of the
	// site, with no path: http on this host is taken too.
	PublicURL string `json:"publicURL" title:"Address of the site" description:"The https address at which a browser reaches the public listener, with no path."`
	// Issuer is that of the row identity-oidc, byte for byte. ClientID and ClientSecret are those of a
	// client there whose redirect URLs have <publicURL>/ui/sign-in/back. The secret is required: the state of
	// a sign-in under way is sealed under it.
	Issuer       string `json:"issuer" title:"Issuer" description:"Address of the sign-in service, byte for byte as in the row identity-oidc."`
	ClientID     string `json:"clientID" title:"Client ID" description:"ID of the client that the issuer has for this site."`
	ClientSecret string `json:"clientSecret" title:"Client secret" description:"Secret of that client. It is required: nobody can sign in without it." aiops:"secret"`
	// Scopes are asked for beside openid.
	Scopes []string `json:"scopes" title:"Scopes" description:"Scopes to ask the issuer for beside openid."`
	// Token says which token the site takes: id_token, whose audience is the client, or access_token, for
	// an API that has an audience of its own.
	Token string `json:"token" default:"id_token" title:"Kind of token" description:"id_token, or access_token for an API that has an audience of its own."`
	// Session is how long a session lasts from the sign-in, 24h at most. Use does not make it longer.
	Session time.Duration `json:"session" default:"8h" title:"Length of a session" description:"How long a sign-in lasts, 24h at most. Use does not make it longer."`
	// Pillar is the one whose agent gets a question of the page Ask, as in the row ask-api.
	Pillar string `json:"pillar" default:"incident" title:"Pillar of Ask" description:"The pillar whose agent answers a question of the page Ask."`
	// Administration opens the administration pages on the public listener. It is off unless set here or by the installer.
	Administration bool `json:"administration" title:"Administration" description:"Open the administration pages on the public listener."`
	// FreshSignIn asks for a recent sign-in before a form of the administration is taken.
	FreshSignIn bool `json:"freshSignIn" default:"true" title:"Fresh sign-in" description:"Ask for a recent sign-in before a form of the administration is taken."`
}

// Validate names a field and never its value: one may be a secret.
func Validate(cfg *Config) error {
	site, ok := address(cfg.PublicURL)
	_, ok2 := address(cfg.Issuer)
	switch {
	case !ok || strings.TrimRight(site.Path, "/") != "":
		return errors.New("publicURL must be an https address with a host and no path, or an http one on this host")
	case !ok2:
		return errors.New("issuer must be an https address, or an http one on this host")
	case cfg.ClientID == "" || cfg.ClientSecret == "":
		return errors.New("clientID and clientSecret must be those of a client of the issuer")
	case cfg.Token != "id_token" && cfg.Token != "access_token":
		return errors.New("token is id_token or access_token")
	case cfg.Session < time.Minute || cfg.Session > maxSession:
		return fmt.Errorf("session must be from 1m to %s", maxSession)
	case cfg.Pillar == "":
		return errors.New("pillar is empty")
	}
	return nil
}

// address parses an https address, or an http one on this host, with no user, query or fragment.
func address(s string) (*url.URL, bool) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery+u.Fragment != "" {
		return nil, false
	}
	local := slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
	return u, u.Scheme == "https" || u.Scheme == "http" && local
}

// origin is the Origin that a browser sends from a page of the address: with no default port.
func origin(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if def := map[string]string{"https": ":443", "http": ":80"}[u.Scheme]; def != "" {
		host = strings.TrimSuffix(host, def)
	}
	return u.Scheme + "://" + host
}

// late holds a definition that the row runs without, while it is there.
type late[T any] struct{ p atomic.Pointer[T] }

// hold keeps a definition for the life of the When that found it.
func (l *late[T]) hold(key kernel.Key[T]) func(*kernel.Context) error {
	return func(w *kernel.Context) error {
		v := key.Of(w)
		l.p.Store(&v)
		w.Defer("web "+key.Name(), func(context.Context) error { l.p.CompareAndSwap(&v, nil); return nil })
		return nil
	}
}

func (l *late[T]) get() (v T, ok bool) {
	p := l.p.Load()
	if p == nil {
		return v, false
	}
	return *p, true
}

type row struct {
	act    *kernel.Context
	cfg    Config
	origin string
	ids    identities.Registry
	authz  tenants.Authz
	mint   tenants.Mint
	kv     kv.KV
	clk    clock.Clock
	log    *slog.Logger
	seal   seal
	way    issuer
	pages  pages
	files  fs.FS
	paths  *nethttp.ServeMux
	perms  map[string]tenants.Permission

	incidents late[incidents.Incidents]
	approval  late[approval.Approval]
	changes   late[changes.Changes]
	oncall    late[oncallproviders.Registry]
	runs      late[harnesses.Registry]
	seats     seats

	// Of the pages Findings, Fleet, Site and Admin.
	compliance late[compliance.Compliance]
	fleet      late[fleet.Fleet]
	audit      late[audit.Audit]
	signals    late[signals.Registry]
	inventory  late[plugininventory.Inventory]
	manager    late[pluginmanager.Manager]
	secrets    late[secrets.Admin]
	directory  tenants.Tenants
	cluster    bool
	release    string
}

// Apply registers the verifier of the sessions and the routes of the pages. files holds assets/ and
// templates/.
func Apply(c *kernel.Context, cfg *Config, files fs.FS) error {
	site, _ := address(cfg.PublicURL)
	client := dialer.Client(dialer.Key.Of(c), callTime)
	c.Defer("connections to the issuer", func(context.Context) error { client.CloseIdleConnections(); return nil })
	r := &row{act: c, cfg: *cfg, origin: origin(site), ids: identities.Key.Of(c), authz: tenants.AuthzKey.Of(c), mint: tenants.MintKey.Of(c), kv: kv.Key.Of(c),
		clk: clock.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), files: files, way: issuer{http: client},
		directory: tenants.Key.Of(c)}
	cmdline := launch.CmdlineKey.Of(c)
	admin, _ := cmdline.Env("AIOPS_REF_ADMINISTRATION")
	r.cfg.Administration = cfg.Administration || admin == "on"
	method, _ := cmdline.Flag("install-method")
	r.cluster = method == "helm"
	if r.cfg.Administration {
		info, _ := debug.ReadBuildInfo()
		r.release = releaseVersion(info)
	}
	var err error
	if r.seal, err = newSeal(cfg.ClientSecret); err != nil {
		return err
	}
	if r.pages, err = parse(files, cfg.Issuer); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(incidents.Key)}, r.incidents.hold(incidents.Key))
	c.When([]kernel.Dep{kernel.Need(approval.Key)}, r.approval.hold(approval.Key))
	c.When([]kernel.Dep{kernel.Need(changes.Key)}, r.changes.hold(changes.Key))
	c.When([]kernel.Dep{kernel.Need(oncallproviders.Key)}, r.oncall.hold(oncallproviders.Key))
	c.When([]kernel.Dep{kernel.Need(compliance.Key)}, r.compliance.hold(compliance.Key))
	c.When([]kernel.Dep{kernel.Need(fleet.Key)}, r.fleet.hold(fleet.Key))
	c.When([]kernel.Dep{kernel.Need(audit.Key)}, r.audit.hold(audit.Key))
	c.When([]kernel.Dep{kernel.Need(signals.Key)}, r.signals.hold(signals.Key))
	c.When([]kernel.Dep{kernel.Need(plugininventory.Key)}, r.inventory.hold(plugininventory.Key))
	c.When([]kernel.Dep{kernel.Need(harnesses.Key)}, r.runs.hold(harnesses.Key))
	c.When([]kernel.Dep{kernel.Need(pluginmanager.Key)}, r.manager.hold(pluginmanager.Key))
	c.When([]kernel.Dep{kernel.Need(secrets.AdminKey)}, r.secrets.hold(secrets.AdminKey))
	if err := r.serve(c, httpdef.Key.Of(c)); err != nil {
		return err
	}
	return r.ids.Register(c, "web-session", verifier{r})
}

// routes are all the routes of the row. Those with no Permission are routes of a mint point, which ask for
// no identity (ADR-072 decision 9): a test holds that there are these six and no other.
func (r *row) routes() []httpdef.Route {
	open := func(pattern string, do nethttp.HandlerFunc) httpdef.Route {
		return httpdef.Route{Listener: httpdef.Public, Pattern: pattern, Mint: r.mint, Handler: r.answer(do)}
	}
	// A page that a person opens: refused, they land at the landing and not at a line of text.
	page := func(pattern string, p tenants.Permission, do nethttp.HandlerFunc) httpdef.Route {
		return httpdef.Route{Listener: httpdef.Public, Pattern: pattern, Permission: p, Landing: root, Handler: r.answer(do)}
	}
	all := []httpdef.Route{
		open("GET /{$}", func(w nethttp.ResponseWriter, q *nethttp.Request) {
			nethttp.Redirect(w, q, root, nethttp.StatusSeeOther)
		}),
		open("GET "+root+"{$}", r.landing),
		open("GET "+signIn, r.start),
		open("GET "+backPath, r.back),
		open("POST "+signOut, r.leave),
		open("GET /ui/assets/{file}", r.asset),
		// fleet.view is the one permission that all roles of people hold, and each section asks again.
		page("GET "+nowPath, tenants.FleetView, r.now),
		page("GET "+listPath, tenants.IncidentsView, r.list),
		page("GET "+listPath+"/{id}", tenants.IncidentsView, r.incident),
		page("GET "+listPath+"/{id}/merge", tenants.IncidentsView, r.merge),
		page("GET "+listPath+"/{id}/runs/{run}/steps", tenants.IncidentsView, r.incidentSteps),
		// The writes ask for what their API routes ask for.
		page("POST "+listPath+"/{id}/ack", tenants.IncidentsAct, r.writes(r.ack)),
		page("POST "+listPath+"/{id}/investigate", tenants.IncidentsAct, r.writes(r.ofIncidents(investigate))),
		page("POST "+listPath+"/{id}/resolve", tenants.IncidentsAct, r.writes(r.ofIncidents(resolve))),
		page("POST "+listPath+"/{id}/merge", tenants.IncidentsAct, r.writes(r.join)),
		page("POST "+listPath+"/{id}/feedback", tenants.IncidentsAct, r.writes(r.ofIncidents(rate))),
		page("GET "+askPath, tenants.ChatAsk, r.ask),
		page("POST "+askPath, tenants.ChatAsk, r.send),
		page("GET "+askPath+"/{run}", tenants.ChatAsk, r.question),
		page("GET "+askPath+"/{run}/steps", tenants.ChatAsk, r.questionSteps),
		page("GET "+changesPath, tenants.IncidentsView, r.changeList),
		page("GET "+changesPath+"/{id}", tenants.IncidentsView, r.change),
		page("GET "+ticketsPath, tenants.ApprovalsRead, r.ticketList),
		page("GET "+ticketsPath+"/{id}", tenants.ApprovalsRead, r.ticket),
		page("POST "+ticketsPath+"/{id}", tenants.ApprovalsDecide, r.decide),
		page("GET "+findingsPath, tenants.ReportView, r.findingsPage),
		page("GET "+findingsPath+"/{id}", tenants.ReportView, r.findingPage),
		page("GET "+controlsPath+"/{id}", tenants.ReportView, r.controlPage),
		page("GET "+fleetPath, tenants.FleetView, r.fleetPage),
		page("GET "+fleetPath+"/{id}", tenants.FleetView, r.agentPage),
		page("GET "+sitePath, tenants.FleetView, r.sitePage), // as Now
	}
	if r.cfg.Administration {
		all = append(all, page("GET /ui/admin/{$}", tenants.ManagePlugins, nethttp.RedirectHandler(adminPluginsPath, nethttp.StatusSeeOther).ServeHTTP),
			page("GET "+adminPluginsPath, tenants.ManagePlugins, r.adminPlugins),
			page("GET "+adminPluginsPath+"/{name}", tenants.ManagePlugins, r.adminPlugin),
			page("GET "+adminPluginsPath+"/{owner}/{name}", tenants.ManagePlugins, r.adminPlugin),
			page("GET "+adminPluginsPath+"/{rest...}", tenants.ManagePlugins, r.noAdminPlugin),
			page("GET "+settingsPath+"/{name}", tenants.ManagePlugins, r.adminSettings),
			page("GET "+settingsPath+"/{owner}/{name}", tenants.ManagePlugins, r.adminSettings),
			page("POST "+settingsPath+"/{name}", tenants.ManagePlugins, r.saveAdminSettings),
			page("POST "+settingsPath+"/{owner}/{name}", tenants.ManagePlugins, r.saveAdminSettings),
			page("GET "+adminSecretsPath, tenants.SecretsWrite, r.secretsLanding),
			page("GET "+adminSecretsPath+"/{name}", tenants.SecretsWrite, r.adminSecretsPage),
			page("GET "+adminSecretsPath+"/{owner}/{name}", tenants.SecretsWrite, r.adminSecretsPage),
			page("POST "+adminSecretsPath+"/{name}", tenants.SecretsWrite, r.adminSecretsPost),
			page("POST "+adminSecretsPath+"/{owner}/{name}", tenants.SecretsWrite, r.adminSecretsPost),
			page("GET "+trustPath, tenants.ManagePlugins, r.trustPage),
			page("GET "+addPath, tenants.ManagePlugins, r.addPage),
			page("POST "+addPath, tenants.ManagePlugins, r.sure("Read what it is", []field{{"spec", "Address of the plugin"}}, r.readPlugin)),
			page("POST "+installPath, tenants.ManagePlugins, r.startPlugin("Install a plugin", installPath, []field{{"spec", "Address of the plugin"}, {"index", "Catalogue"}, {"digest", "Digest"}, {"read", "I have read what it may do"}})),
			page("POST "+switchPath, tenants.ManagePlugins, r.startPlugin("Switch rows on or off", switchPath, []field{{"row", "Rows"}, {"on", "Switch on"}})),
			page("POST "+removePath, tenants.ManagePlugins, r.startPlugin("Remove a plugin", removePath, []field{{"id", "Plugin"}})),
			page("POST "+undoPath, tenants.ManagePlugins, r.startPlugin("Undo a change", undoPath, []field{{"act", "Change"}})),
			page("GET "+activityPath, tenants.ManagePlugins, r.activityPage),
			page("GET "+activityPath+"/{id}", tenants.ManagePlugins, r.actPage),
			page("GET "+removePath+"/{name}", tenants.ManagePlugins, r.adminPlugin),
			page("GET "+removePath+"/{owner}/{name}", tenants.ManagePlugins, r.adminPlugin),
			page("GET "+againPath+"{name}", tenants.ManagePlugins, r.again))
	}
	return all
}

func (r *row) serve(c *kernel.Context, routes httpdef.Routes) error {
	all := r.routes()
	// The landing reads the permission of the route without calling its handler.
	r.paths, r.perms = nethttp.NewServeMux(), map[string]tenants.Permission{}
	for _, rt := range all {
		if rt.Permission != "" {
			if err := rt.AddTo(r.paths); err != nil {
				return err
			}
			r.perms[rt.Pattern] = rt.Permission
		}
	}
	for _, rt := range all {
		if err := routes.Handle(c, rt); errors.Is(err, httpdef.ErrListener) {
			return nil // this role has no public listener
		} else if err != nil {
			return err
		}
	}
	return nil
}

// answer sets the headers of every answer of the row and holds the row while do runs.
func (r *row) answer(do nethttp.HandlerFunc) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, q *nethttp.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		// Not no-referrer: a browser then sends Origin: null with a form.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		leave, ok := r.act.Enter()
		if !ok {
			nethttp.Error(w, "the web interface restarts: try again", nethttp.StatusServiceUnavailable)
			return
		}
		defer leave()
		do(w, q)
	})
}

// ownWrite reports whether q is a write that a page of this site sent: its Origin is that of the site, and
// Sec-Fetch-Site, where there is one, says the same. A request with neither is refused.
func (r *row) ownWrite(q *nethttp.Request) bool {
	site := q.Header.Get("Sec-Fetch-Site")
	return q.Header.Get("Origin") == r.origin && (site == "" || site == "same-origin")
}

// sent returns the form of a write, or the code and the sentence that refuse it: no page of this site sent it, its
// body is longer than most bytes, or it is no form. The caller adds what was not done.
func (r *row) sent(w nethttp.ResponseWriter, q *nethttp.Request, most int64) (form url.Values, code int, no string) {
	if !r.ownWrite(q) {
		return nil, nethttp.StatusForbidden, "This request did not come from a page of this site."
	}
	q.Body = nethttp.MaxBytesReader(w, q.Body, most)
	err, long := q.ParseForm(), (*nethttp.MaxBytesError)(nil)
	switch {
	case errors.As(err, &long):
		return nil, nethttp.StatusRequestEntityTooLarge, "The form is too long."
	case err != nil:
		return nil, nethttp.StatusBadRequest, "The form cannot be read."
	}
	return q.PostForm, 0, ""
}

// typed is what a person wrote into a field. A form ends its lines as no other text of the platform does.
func typed(form url.Values, field string) string {
	return strings.TrimSpace(strings.ReplaceAll(form.Get(field), "\r\n", "\n"))
}

func (r *row) asset(w nethttp.ResponseWriter, q *nethttp.Request) {
	name := q.PathValue("file")
	dir, kind := "assets/", map[string]string{".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".woff2": "font/woff2"}[path.Ext(name)]
	if kind == "font/woff2" {
		dir = "assets/fonts/" // beside their licences, which the route does not serve
	}
	raw, err := fs.ReadFile(r.files, dir+name)
	if kind == "" || err != nil {
		nethttp.NotFound(w, q)
		return
	}
	sum := sha256.Sum256(raw)
	h := w.Header()
	h.Set("Cache-Control", "no-cache") // kept, and asked for again with its ETag
	h.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	h.Set("Content-Type", kind)
	nethttp.ServeContent(w, q, name, time.Time{}, bytes.NewReader(raw))
}
