// SPDX-License-Identifier: Apache-2.0

// Package plugins is the routes of admin-api for the plugin operations of the site (ADR-067
// decision 10), each for platform.plugins. An answer is JSON, and an operation answers in lines
// (pluginmanager.Answer): its result as it stands once it has an id, and the last one. A refusal
// before that has the status of its cause, and the causes in its body. A request that ends before its
// operation, as one does whose row restarts, has no last line, and the connection is cut.
//
//	GET  /v1/admin/plugins                    the rows of the inventory
//	GET  /v1/admin/plugins/site               {"site": ...}, local additions and trust (ADR-073 decision 23)
//	POST /v1/admin/plugins/inspect            {"spec", "index"}
//	POST /v1/admin/plugins/search             {"query"}
//	POST /v1/admin/plugins/install            {"spec", "digest", "index", "acceptLoss"}; the digest is under incoming/
//	POST /v1/admin/plugins/enable, disable    {"row", "acceptLoss"}
//	POST /v1/admin/plugins/remove             {"id", "acceptLoss"}
//	POST /v1/admin/plugins/purge              {"id", "externalCleared"}
//	GET  /v1/admin/plugins/operations/{id}    that operation, once it is final
//	GET  /v1/admin/plugins/drained            what the durable-class providers say
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	root        = pluginmanager.Root
	maxPluginOp = wire.MaxRequest // of a body, in bytes
	pluginOps   = 8               // requests at once; the next one is busy
)

// manage is the plugin manager as the routes reach it. It is on the worker role, so a process of
// the api role alone has the routes and no manager.
type manage struct {
	log   *slog.Logger
	on    *kernel.Fiber // ACTIVE while there is a manager
	to    atomic.Pointer[pluginmanager.Manager]
	turns chan struct{}
}

// Mount registers the routes on c, which injects http and wants pluginManager.
func Mount(c *kernel.Context, log *slog.Logger) error {
	m := &manage{log: log, turns: make(chan struct{}, pluginOps)}
	m.on = c.When([]kernel.Dep{kernel.Need(pluginmanager.Key)}, func(w *kernel.Context) error {
		p := pluginmanager.Key.Of(w)
		m.to.Store(&p)
		w.Defer("admin-api plugins", func(context.Context) error { m.to.CompareAndSwap(&p, nil); return nil })
		return nil
	})
	for pattern, do := range map[string]func(call) (any, error){
		"GET " + root: func(q call) (any, error) {
			rows, err := q.List(q.Context())
			return map[string]any{"plugins": rows}, err
		},
		"GET " + root + "/site": func(q call) (any, error) {
			site, err := q.Site(q.Context())
			return map[string]any{"site": site}, err
		},
		"POST " + root + "/inspect": func(q call) (any, error) { return q.Inspect(q.Context(), q.body.Spec, q.body.Index) },
		"POST " + root + "/search": func(q call) (any, error) {
			found, err := q.Search(q.Context(), q.body.Query)
			answer := map[string]any{"found": append([]operations.Found{}, found...)}
			if err != nil {
				no := pluginmanager.Failure(err)
				if len(found) == 0 && len(no.Causes) > 0 { // a request that is refused
					return nil, err
				}
				m.log.WarnContext(q.Context(), "a search did not hear every index", "error", err)
				answer["error"] = no
			}
			return answer, nil
		},
		"POST " + root + "/install": func(q call) (any, error) {
			ch, err := q.Install(q.Context(), pluginmanager.InstallRequest{Spec: q.body.Spec, Index: q.body.Index, Incoming: q.body.Digest, AcceptLoss: q.body.AcceptLoss}, q.told)
			return pluginmanager.Changes(ch, err), err
		},
		"POST " + root + "/enable": func(q call) (any, error) {
			ch, err := q.Enable(q.Context(), q.body.Row, q.told, q.body.AcceptLoss...)
			return pluginmanager.Changes(ch, err), err
		},
		"POST " + root + "/disable": func(q call) (any, error) {
			ch, err := q.Disable(q.Context(), q.body.Row, q.told, q.body.AcceptLoss...)
			return pluginmanager.Changes(ch, err), err
		},
		"POST " + root + "/remove": func(q call) (any, error) {
			ch, err := q.Remove(q.Context(), q.body.ID, q.told, q.body.AcceptLoss...)
			return pluginmanager.Changes(ch, err), err
		},
		"POST " + root + "/purge": func(q call) (any, error) {
			p, err := q.Purge(q.Context(), pluginmanager.PurgeRequest{Scope: q.body.ID, ExternalCleared: q.body.ExternalCleared})
			return pluginmanager.Answer{Purged: &wire.Purged{Scope: p.Scope, Namespaces: p.Namespaces}}, err
		},
		"GET " + root + "/operations/{id}": func(q call) (any, error) {
			id, err := strconv.ParseUint(q.PathValue("id"), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: an operation has a number", operations.ErrUsage)
			}
			r, err := q.Operation(q.Context(), reload.ID(id))
			return pluginmanager.Answer{Result: &r}, err
		},
		"GET " + root + "/drained": func(q call) (any, error) {
			as, err := q.Drained(q.Context())
			return pluginmanager.Answer{Drained: append([]wire.Drained{}, as...)}, err
		},
	} {
		if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: pattern, Permission: tenants.ManagePlugins, Handler: m.handler(do)}); err != nil {
			return err
		}
	}
	return nil
}

// call is one request for the manager, with what its body holds. No field names a tenant, and an
// unknown one is refused.
type call struct {
	*nethttp.Request
	pluginmanager.Manager
	body wire.Request
	told pluginmanager.Told
}

func (m *manage) handler(do func(call) (any, error)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		out, rc, begun := json.NewEncoder(w), nethttp.NewResponseController(w), false
		refuse := func(a pluginmanager.Answer) {
			code := status(a)
			switch code {
			case nethttp.StatusTooManyRequests, nethttp.StatusServiceUnavailable:
				w.Header().Set("Retry-After", "1")
			case nethttp.StatusInternalServerError:
				m.log.WarnContext(r.Context(), "a plugin operation failed", "route", r.Pattern, "error", a.Error.Text)
				if len(a.Error.Causes) == 0 { // nothing that the caller can cure
					a.Error.Text = "the operation failed, and the log of the process says why"
				}
			}
			if !begun {
				w.WriteHeader(code)
			}
			_ = out.Encode(a) // or the caller has left
		}
		select {
		case m.turns <- struct{}{}:
			defer func() { <-m.turns }()
		default:
			refuse(pluginmanager.Answer{Error: wire.NewError(fmt.Sprintf("%d requests are open; try again", pluginOps), wire.CauseBusy)})
			return
		}
		_ = m.on.Await(r.Context()) // the manager may just have been mounted
		to := m.to.Load()
		if to == nil {
			refuse(pluginmanager.Answer{Error: wire.NewError("no plugin manager serves this process", wire.CauseClosed)})
			return
		}
		q := call{Request: r, Manager: *to, told: func(res pluginmanager.Result) {
			begun = true
			_ = errors.Join(out.Encode(pluginmanager.Answer{Result: &res}), rc.Flush())
		}}
		if r.Method == nethttp.MethodPost {
			if err := Decode(nethttp.MaxBytesReader(w, r.Body, maxPluginOp), &q.body); err != nil {
				refuse(pluginmanager.Answer{Error: wire.NewError(fmt.Sprintf("the body is no JSON object of at most %d bytes with the fields of the route", maxPluginOp), wire.CauseRequest)})
				return
			}
		}
		_ = errors.Join(rc.SetReadDeadline(time.Time{}), rc.SetWriteDeadline(time.Time{})) // a generation may outlast the route's deadline
		answer, err := do(q)
		if err == nil {
			_ = out.Encode(answer)
			return
		}
		if errors.Is(err, r.Context().Err()) {
			// The client left, or a row that the route rests on restarts, in the generation of this very
			// operation as it may be. That goes on, or was never submitted, so nothing is said of it: the end of
			// the connection has the client ask for it by its id (ADR-062 decision 10).
			panic(nethttp.ErrAbortHandler)
		}
		if errors.Is(err, tenanttrees.ErrNoTree) {
			if !begun {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(nethttp.StatusServiceUnavailable)
			}
			e := pluginmanager.Failure(err)
			e.Text = "the rows of the tenant start: try again"
			_ = out.Encode(pluginmanager.Answer{Error: e})
			return
		}
		a, _ := answer.(pluginmanager.Answer)
		if a.Error == nil {
			a = pluginmanager.Answer{Error: pluginmanager.Failure(err)}
		}
		refuse(a)
	}
}

// status is that of an answer with an error. An operation that has an id was accepted, and one that
// left a unit running was done: the answer says how it ended.
func status(a pluginmanager.Answer) int {
	if c := a.Change; c != nil && (len(c.IDs) > 0 || a.Result != nil || a.Error.Has(wire.CauseNotStopped)) {
		return nethttp.StatusOK
	}
	for _, x := range []struct {
		code   int
		causes []string
	}{
		{nethttp.StatusBadRequest, []string{wire.CauseRequest}},
		{nethttp.StatusForbidden, []string{wire.CausePeer}},
		{nethttp.StatusNotFound, []string{wire.CauseUnknown}},
		{nethttp.StatusTooManyRequests, []string{wire.CauseBusy, wire.CauseQueueFull}},
		{nethttp.StatusServiceUnavailable, []string{wire.CauseClosed, wire.CauseNotCommitter, wire.CauseStateUnknown}},
		{nethttp.StatusConflict, []string{wire.CauseRefused, wire.CauseRebuild, wire.CauseApproval, wire.CauseSubmission, wire.CauseGit}},
	} {
		if slices.ContainsFunc(x.causes, a.Error.Has) {
			return x.code
		}
	}
	return nethttp.StatusInternalServerError
}

// Decode reads the one JSON object of a body, with no field that v does not know.
func Decode(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	err := d.Decode(v)
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.Join(more, errors.New("more than one value"))
		}
	}
	return err
}
