// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// serve opens the routes, on the public listener of the api role. The tenant and the person are those of
// the caller. Each works with no provider too, and says that there is none.
//
//	GET    /v1/incidents/{id}/pages     incidents.view  {"pages": [...]}
//	POST   /v1/incidents/{id}/pages     incidents.act   202: page it now, whatever its priority
//	POST   /v1/incidents/{id}/ack       incidents.act   204: acknowledge its open pages
//	GET    /v1/oncall                   incidents.view  {"providers": [...], "onCall": [...], "watch": {...}}
//	GET    /v1/oncall/bindings          incidents.view  {"bindings": [...]}
//	PUT    /v1/oncall/bindings          bindings.write  one binding, in place of the one of its match
//	DELETE /v1/oncall/bindings?match=   bindings.write
func (r *row) serve(c *kernel.Context, routes httpdef.Routes) error {
	v := view{r}
	by := func(q *http.Request) identities.Caller { who, _ := identities.FromContext(q.Context()); return who }
	for _, x := range []struct {
		pattern    string
		permission tenants.Permission
		do         func(*http.Request) (code int, out any, err error)
	}{
		{"GET /v1/incidents/{id}/pages", tenants.IncidentsView, func(q *http.Request) (int, any, error) {
			list, err := v.Pages(q.Context(), q.PathValue("id"))
			return http.StatusOK, map[string]any{"pages": append([]oncallproviders.Page{}, list...)}, err
		}},
		{"POST /v1/incidents/{id}/pages", tenants.IncidentsAct, func(q *http.Request) (int, any, error) {
			return http.StatusAccepted, nil, v.Page(q.Context(), by(q), q.PathValue("id"))
		}},
		{"POST /v1/incidents/{id}/ack", tenants.IncidentsAct, func(q *http.Request) (int, any, error) {
			return http.StatusNoContent, nil, v.Ack(q.Context(), by(q), oncallproviders.ViaAPI, q.PathValue("id"))
		}},
		{"GET /v1/oncall", tenants.IncidentsView, func(q *http.Request) (int, any, error) {
			names, err := v.Providers(q.Context())
			who, err2 := v.WhoIsOnCall(q.Context())
			watch, err3 := v.Watch(q.Context())
			watch.Target = "" // whoever knows it can keep the monitor quiet, and stack-provisioning reads it by the key
			return http.StatusOK, map[string]any{"providers": append([]string{}, names...), "onCall": append([]oncallproviders.Duty{}, who...), "watch": watch}, errors.Join(err, err2, err3)
		}},
		{"GET /v1/oncall/bindings", tenants.IncidentsView, func(q *http.Request) (int, any, error) {
			list, err := v.Bindings(q.Context())
			return http.StatusOK, map[string]any{"bindings": append([]oncallproviders.Binding{}, list...)}, err
		}},
		{"PUT /v1/oncall/bindings", tenants.BindingsWrite, func(q *http.Request) (int, any, error) {
			var b oncallproviders.Binding
			d := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 16<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&b); err != nil {
				return 0, nil, errBody
			}
			if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
				return 0, nil, errBody
			}
			return http.StatusNoContent, nil, v.Bind(q.Context(), by(q), b)
		}},
		{"DELETE /v1/oncall/bindings", tenants.BindingsWrite, func(q *http.Request) (int, any, error) {
			match := q.URL.Query().Get("match")
			if match == "" {
				return 0, nil, errMatch
			}
			return http.StatusNoContent, nil, v.Unbind(q.Context(), by(q), match)
		}},
	} {
		if err := routes.Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: x.pattern, Permission: x.permission, Handler: r.answer(x.do)}); err != nil && !errors.Is(err, httpdef.ErrListener) {
			return err
		}
	}
	return nil
}

var (
	errBody  = errors.New("the body is no binding")
	errMatch = errors.New("match names the binding")
)

func (r *row) answer(do func(*http.Request) (int, any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		code, out, err := do(q)
		if err != nil {
			is := func(list ...error) bool {
				for _, x := range list {
					if errors.Is(err, x) {
						return true
					}
				}
				return false
			}
			says := err.Error()
			switch {
			case is(errBody, errMatch, oncallproviders.ErrBinding):
				code = http.StatusBadRequest
			case is(oncallproviders.ErrCaller):
				code = http.StatusForbidden
			case is(incidents.ErrNotFound, oncallproviders.ErrNoPage):
				code = http.StatusNotFound
			case is(incidents.ErrState, oncallproviders.ErrNoProvider, oncallproviders.ErrNoPolicy, tenants.ErrUnknown, tenants.ErrDisabled):
				code = http.StatusConflict
			default:
				r.log.WarnContext(q.Context(), "a request for the pages failed", "route", q.Pattern, "error", err)
				code, says = http.StatusServiceUnavailable, "the store does not answer now"
				w.Header().Set("Retry-After", "5")
			}
			out = map[string]string{"error": says}
		}
		w.Header().Set("Cache-Control", "no-store")
		if out == nil {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
	})
}
