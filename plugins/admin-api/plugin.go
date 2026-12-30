// SPDX-License-Identifier: Apache-2.0

// Package adminapi is the row admin-api of aiops-base, on the api role: /v1/admin on the
// internal listener, which no public load balancer routes to (03-c3-kernel.md sections 3 and
// 8.8; ADR-065 decision 14). An operator has the role bindings of the own tenant, the
// platform users, the secrets that the plugins of the tenant read, and from S6a the plugin
// operations of the site (internal/plugins):
//
//	GET    /v1/admin/bindings                    bindings.write   {"bindings": [{"subject", "role"}]}
//	PUT    /v1/admin/bindings/{subject}/{role}   bindings.write
//	DELETE /v1/admin/bindings/{subject}/{role}   bindings.write
//	GET    /v1/admin/platform-users              platform.users   {"platformUsers": [{"subject", "role"}]}
//	PUT    /v1/admin/platform-users              platform.users   the body is {"subject", "role"}
//	DELETE /v1/admin/platform-users/{subject}/{role}   platform.users
//	GET    /v1/admin/secrets/{scope}             secrets.write    {"names": [...]}
//	PUT    /v1/admin/secrets/{scope}/{name}      secrets.write    the body is the value, byte for byte
//	DELETE /v1/admin/secrets/{scope}/{name}      secrets.write
//	GET    /v1/admin/plugins/settings?row=...   platform.plugins  {"settings": ...}
//	GET    /v1/admin/plugins/wants?id=...       secrets.write     {"wants": [...]}
//
// A write answers 204. Each part of a path is one segment, so a slash in it is written %2F, as
// that of a scope and those of an issuer are, and a "#" is %23.
//
// http-server has checked who asks and the permission before a handler runs, and the tenant is
// the one of that caller: no request names another. The providers write the audit record of each
// change in its own commit. No answer and no log line holds the value of a secret.
package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/plugins/admin-api/internal/plugins"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/admin-api"

const (
	maxBody    = 64 << 10 // of a request, in bytes
	maxSubject = 512      // bytes
)

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(tenants.Key), kernel.Need(secrets.AdminKey), kernel.Need(limiter.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(pluginmanager.Key)},
	Apply: func(c *kernel.Context, _ *Config) error {
		a := &api{c: c, tenants: tenants.Key.Of(c), secrets: secrets.AdminKey.Of(c), leases: limiter.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
		for _, r := range []struct {
			pattern    string
			permission tenants.Permission
			do         func(*nethttp.Request) (answer any, err error)
		}{
			{"GET /v1/admin/bindings", tenants.BindingsWrite, a.bindings},
			{"PUT /v1/admin/bindings/{subject}/{role}", tenants.BindingsWrite, a.putBinding},
			{"DELETE /v1/admin/bindings/{subject}/{role}", tenants.BindingsWrite, a.deleteBinding},
			{"GET /v1/admin/platform-users", tenants.ManagePlatform, a.platformUsers},
			{"PUT /v1/admin/platform-users", tenants.ManagePlatform, a.putPlatformUser},
			{"DELETE /v1/admin/platform-users/{subject}/{role}", tenants.ManagePlatform, a.deletePlatformUser},
			{"GET /v1/admin/secrets/{scope}", tenants.SecretsWrite, a.secretNames},
			{"PUT /v1/admin/secrets/{scope}/{name}", tenants.SecretsWrite, a.putSecret},
			{"DELETE /v1/admin/secrets/{scope}/{name}", tenants.SecretsWrite, a.deleteSecret},
		} {
			if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: r.pattern, Permission: r.permission, Handler: a.handler(r.do)}); err != nil {
				return err
			}
		}
		return plugins.Mount(c, a.log)
	},
})

type api struct {
	c       *kernel.Context
	tenants tenants.Tenants
	secrets secrets.Admin
	leases  limiter.Limiter
	log     *slog.Logger
}

// fault is a refusal whose text the caller gets.
type fault struct {
	code int
	says string
}

func (f fault) Error() string { return f.says }

func bad(says string) error { return fault{nethttp.StatusBadRequest, says} }

func (a *api) handler(do func(*nethttp.Request) (any, error)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		w.Header().Set("Cache-Control", "no-store")
		r.Body = nethttp.MaxBytesReader(w, r.Body, maxBody)
		answer, err := do(r)
		switch {
		case err != nil:
			a.refuse(w, r, err)
		case answer == nil:
			w.WriteHeader(nethttp.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(answer) // or the caller has left
		}
	}
}

// refuse says to the caller what the caller can cure, and the rest to the log. No error of a
// provider holds the value of a secret.
func (a *api) refuse(w nethttp.ResponseWriter, r *nethttp.Request, err error) {
	no := fault{nethttp.StatusInternalServerError, "the request failed"}
	var long *nethttp.MaxBytesError
	switch {
	case errors.As(err, &no):
	case errors.As(err, &long):
		no = fault{nethttp.StatusRequestEntityTooLarge, fmt.Sprintf("the body is over %d bytes", long.Limit)}
	case errors.Is(err, tenants.ErrDenied):
		no = fault{nethttp.StatusForbidden, "forbidden"}
	case errors.Is(err, tenants.ErrBinding), errors.Is(err, secrets.ErrScopeRequired), errors.Is(err, secrets.ErrNameRequired):
		no = fault{nethttp.StatusBadRequest, err.Error()}
	case errors.Is(err, tenants.ErrLast):
		no = fault{nethttp.StatusConflict, err.Error()}
	case errors.Is(err, tenants.ErrNotFound):
		no = fault{nethttp.StatusNotFound, "the site does not hold the tenant"}
	case errors.Is(err, kernel.ErrInactive):
		no = fault{nethttp.StatusServiceUnavailable, "a provider restarts: try again"}
	default:
		a.log.WarnContext(r.Context(), "a request of an operator failed", "route", r.Pattern, "error", err)
	}
	if no.code == nethttp.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	nethttp.Error(w, no.says, no.code)
}

// grant is a binding or a platform user as a request and an answer hold it.
type grant struct {
	Subject string       `json:"subject"`
	Role    tenants.Role `json:"role"`
}

// check refuses a subject that no caller can have (identities.Claim.PlatformSubject), which a
// binding would let nobody in with. The directory checks the role.
func (g grant) check() error {
	issuer, name, _ := strings.Cut(g.Subject, "#")
	if issuer == "" || name == "" || len(g.Subject) > maxSubject || !utf8.ValidString(g.Subject) || strings.ContainsFunc(g.Subject, unicode.IsControl) {
		return bad(fmt.Sprintf("a subject is <issuer>#<subject>, at most %d bytes of text on one line", maxSubject))
	}
	return nil
}

func ofPath(r *nethttp.Request) grant {
	return grant{r.PathValue("subject"), tenants.Role(r.PathValue("role"))}
}

func (a *api) bindings(r *nethttp.Request) (any, error) {
	held, err := a.tenants.Bindings(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]grant, 0, len(held))
	for _, b := range held {
		out = append(out, grant(b))
	}
	return map[string]any{"bindings": out}, nil
}

func (a *api) putBinding(r *nethttp.Request) (any, error) {
	g := ofPath(r)
	if err := g.check(); err != nil {
		return nil, err
	}
	return nil, a.tenants.PutBinding(r.Context(), tenants.Binding(g))
}

// deleteBinding keeps the last administrator of the tenant, without whom nobody could bind
// another. Two requests that each remove one of two would each see the other, on two replicas
// too, so an administrator is removed under a lease that one request has at a time. One by a group
// does not count, whoever asks: an issuer that drops the claim would leave nobody (ADR-071 decision 9).
func (a *api) deleteBinding(r *nethttp.Request) (any, error) {
	ctx, b := r.Context(), tenants.Binding(ofPath(r))
	if b.Role != tenants.TenantAdmin {
		return nil, a.tenants.DeleteBinding(ctx, b)
	}
	turn, err := a.leases.Acquire(a.c, ctx, limiter.Request{Name: "admin-api/tenant-admin", Amount: 1, Limit: 1})
	if errors.Is(err, limiter.ErrLimit) {
		return nil, fault{nethttp.StatusServiceUnavailable, "another request removes an administrator of the tenant: try again"}
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = turn.Release(context.WithoutCancel(ctx), 0) }() // which its provider goes on trying
	held, err := a.tenants.Bindings(ctx)
	if err != nil {
		return nil, err
	}
	others := func(o tenants.Binding) bool { return o.Role == tenants.TenantAdmin && o != b }
	if slices.Contains(held, b) && !slices.ContainsFunc(held, others) {
		return nil, fault{nethttp.StatusConflict, "the binding is the last of the role tenant-admin in the tenant: bind another subject first"}
	}
	return nil, a.tenants.DeleteBinding(ctx, b)
}

func (a *api) platformUsers(r *nethttp.Request) (any, error) {
	held, err := a.tenants.PlatformUsers(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]grant, 0, len(held))
	for _, u := range held {
		out = append(out, grant(u))
	}
	return map[string]any{"platformUsers": out}, nil
}

func (a *api) putPlatformUser(r *nethttp.Request) (any, error) {
	var g grant
	err := plugins.Decode(r.Body, &g)
	if long := (*nethttp.MaxBytesError)(nil); errors.As(err, &long) {
		return nil, err
	}
	if err != nil {
		return nil, bad(`the body is no JSON object {"subject": ..., "role": ...}`)
	}
	if err := g.check(); err != nil {
		return nil, err
	}
	return nil, a.tenants.PutPlatformUser(r.Context(), tenants.PlatformUser(g))
}

// deletePlatformUser leaves the last one to the directory, which keeps it: the lease of deleteBinding is
// one of a tenant, and the platform users are of several.
func (a *api) deletePlatformUser(r *nethttp.Request) (any, error) {
	return nil, a.tenants.DeletePlatformUser(r.Context(), tenants.PlatformUser(ofPath(r)))
}

func (a *api) secretNames(r *nethttp.Request) (any, error) {
	names, err := a.secrets.Names(r.Context(), r.PathValue("scope"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"names": append([]string{}, names...)}, nil
}

// putSecret refuses an empty body: it is far more often a client that sent none than a secret
// that is empty, and it would take the place of the one that is there.
func (a *api) putSecret(r *nethttp.Request) (any, error) {
	value, err := io.ReadAll(r.Body)
	defer clear(value)
	if err != nil {
		if long := (*nethttp.MaxBytesError)(nil); errors.As(err, &long) {
			return nil, err
		}
		return nil, bad("the body did not arrive")
	}
	if len(value) == 0 {
		return nil, bad("the body is empty: it is the value of the secret")
	}
	return nil, a.secrets.Put(r.Context(), r.PathValue("scope"), r.PathValue("name"), value)
}

func (a *api) deleteSecret(r *nethttp.Request) (any, error) {
	return nil, a.secrets.Delete(r.Context(), r.PathValue("scope"), r.PathValue("name"))
}
