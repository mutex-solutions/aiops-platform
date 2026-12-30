// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const maxBody = 64 << 10 // of a request for a change, in bytes

// api is the surface of the ledger on the public listener (03-c3-kernel.md section 8.8; ADR-066, the
// addition on the routes of change-hub).
//
//	POST /v1/changes       incidents.act   the body is {"executor", "action", "target", "params"}; 201 with the change
//	GET  /v1/changes       incidents.view  ?state=&rollbackOf=&after=&limit= as changes.Filter; {"changes": [...]}
//	GET  /v1/changes/{id}  incidents.view  the change, including one reported by a sender
//
// A request is the one that a row of the process makes and no more: the dispatcher of executors plans
// the action, and Propose takes the plan for the caller of the request, whom identities verified.
type api struct {
	view
	plans atomic.Pointer[executors.Registry] // nil while no dispatcher runs here
}

// serve takes http, executors and pii in sub-fibers. A restart of http-server would else void every open
// token with this activation, and so would one of the scrub; and remediation, which provides executors, needs
// the ledger itself.
func (r *row) serve(c *kernel.Context) {
	a := &api{view: view{r}}
	c.When([]kernel.Dep{kernel.Need(executors.Key)}, func(w *kernel.Context) error {
		x := executors.Key.Of(w)
		a.plans.Store(&x)
		w.Defer("change-hub plans", func(context.Context) error { a.plans.CompareAndSwap(&x, nil); return nil })
		return nil
	})
	c.When([]kernel.Dep{kernel.Need(pii.Key)}, func(w *kernel.Context) error {
		p := pii.Key.Of(w)
		r.pii.Store(&p)
		w.Defer("change-hub scrub", func(context.Context) error { r.pii.CompareAndSwap(&p, nil); return nil })
		return nil
	})
	c.When([]kernel.Dep{kernel.Need(httpdef.Key)}, func(w *kernel.Context) error {
		for _, x := range []httpdef.Route{{Pattern: "POST /v1/changes", Permission: tenants.IncidentsAct, Handler: a.handler(nethttp.StatusCreated, a.request)},
			{Pattern: "GET /v1/changes", Permission: tenants.IncidentsView, Handler: a.handler(nethttp.StatusOK, a.list)},
			{Pattern: "GET /v1/changes/{id}", Permission: tenants.IncidentsView, Handler: a.handler(nethttp.StatusOK, a.one)}} {
			x.Listener = httpdef.Public
			if err := httpdef.Key.Of(w).Handle(w, x); err != nil && !errors.Is(err, httpdef.ErrListener) {
				return err
			}
		}
		return nil
	})
}

// entry is a changes.Change as an answer holds it. The plan is in its own JSON, from which anybody
// can compute the digest that the approval binds to.
type entry struct {
	ID        string          `json:"id"`
	State     changes.State   `json:"state"`
	Reason    string          `json:"reason,omitempty"`
	Verdict   changes.Verdict `json:"verdict,omitempty"`
	Requester string          `json:"requester"`
	Tier      int             `json:"tier"`
	Digest    string          `json:"digest"` // in hex
	Plan      changes.Plan    `json:"plan"`
	Warning   string          `json:"warning,omitempty"` // of the plan
	Receipt   *receipt        `json:"receipt,omitempty"`
	Created   time.Time       `json:"created"`
	Updated   time.Time       `json:"updated"`
}

type receipt struct {
	Ref    string `json:"ref"`
	Detail string `json:"detail,omitempty"`
}

func shown(c changes.Change) entry {
	digest := c.Plan.Digest()
	return entry{c.ID, c.State, c.Reason, c.Verdict, c.Requester, c.Tier, hex.EncodeToString(digest[:]), c.Plan, c.Plan.Warning(), (*receipt)(c.Receipt), c.Created, c.Updated}
}

// reported is what a sender told the ledger; it has no requested plan or approval.
type reported struct {
	ID       string          `json:"id"`
	Source   string          `json:"source"`
	App      string          `json:"app"`
	Revision string          `json:"revision"`
	Outcome  string          `json:"outcome"`
	Actor    string          `json:"actor"`
	Summary  string          `json:"summary,omitempty"`
	Targets  json.RawMessage `json:"targets"`
	At       time.Time       `json:"at"`
}

// fault is a refusal whose text the caller gets.
type fault struct {
	code int
	says string
}

func (f fault) Error() string { return f.says }

func bad(says string) fault { return fault{nethttp.StatusBadRequest, says} }

// errPlan is a failure to plan that is none of the request.
var errPlan = errors.New("the action cannot be planned now: try again")

func (a *api) request(q *nethttp.Request) (any, error) {
	var body struct {
		Executor string          `json:"executor"`
		Action   string          `json:"action"`
		Target   entity.Ref      `json:"target"`
		Params   json.RawMessage `json:"params"`
	}
	raw, err := io.ReadAll(q.Body)
	if long := (*nethttp.MaxBytesError)(nil); errors.As(err, &long) {
		return nil, fault{nethttp.StatusRequestEntityTooLarge, fmt.Sprintf("the body is over %d bytes", long.Limit)}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()                                     // a field that is passed over would be taken for one that counts
	if err != nil || !json.Valid(raw) || d.Decode(&body) != nil { // Valid, since Decode stops behind the first value
		return nil, bad(`the body is no JSON object {"executor", "action", "target", "params"}: the dispatcher of executors plans the rest, and the caller of the request is who asks`)
	}
	// The breaker of an executor counts the plans that fail, so what can make none does not reach it.
	if err := (changes.Plan{Executor: body.Executor, Action: body.Action, Target: body.Target, Params: body.Params, Rollback: changes.Noop}).Check(); err != nil {
		return nil, bad(err.Error())
	}
	x := a.plans.Load()
	if x == nil {
		return nil, fault{nethttp.StatusServiceUnavailable, "no dispatcher of executors runs in this process"}
	}
	ask := &executors.PlanRequest{Executor: body.Executor, Action: body.Action, Target: body.Target, Params: body.Params}
	by, _ := identities.FromContext(q.Context()) // Propose refuses nobody
	p, err := (*x).Plan(q.Context(), ask)
	switch {
	case errors.Is(err, executors.ErrTarget):
		return nil, a.refused(q.Context(), *x, ask, by, executors.ErrTarget, err)
	case errors.Is(err, executors.ErrParams):
		return nil, a.refused(q.Context(), nil, ask, by, executors.ErrParams, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errPlan, err)
	}
	c, err := a.Propose(q.Context(), by, p)
	return shown(c), err
}

// refused is the answer to a request that the executor refuses: the text of the definition with the reason
// behind it. With x, a target that the action takes by its kind and that the executor does not write to leaves
// a change as well, which is denied for that reason, so the timeline of an incident on the target has it.
// Parameters that do not fit are for the caller to cure, and leave none.
func (a *api) refused(ctx context.Context, x executors.Registry, ask *executors.PlanRequest, by identities.Caller, is, err error) error {
	_, why, _ := strings.Cut(err.Error(), is.Error()+": ")
	why = a.r.words(ctx, cmp.Or(why, "the executor does not say why"))
	out := fault{nethttp.StatusBadRequest, is.Error() + ": " + why}
	if x == nil {
		return out
	}
	all, _ := x.Catalogue(ctx) // the other executors may fail
	i := slices.IndexFunc(all, func(s executors.ActionSpec) bool {
		return s.Executor == ask.Executor && s.Name == ask.Action && s.Takes(ask.Target) == nil
	})
	if i < 0 {
		return out
	}
	p, err := all[i].Plan(ask, &executors.Plan{}) // with nothing found
	id := ""
	if err == nil {
		id, err = a.r.denied(ctx, by, p, why)
	}
	if err != nil {
		a.r.log.WarnContext(ctx, "a change that an executor refuses is not on record", "error", err)
		return out
	}
	out.says += " (on record as the change " + id + ")"
	return out
}

// isChange reports whether id has the form of changes.Change.ID. What has another one is no change,
// and may be no text for a store.
func isChange(id string) bool {
	return id != "" && len(id) <= 40 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func (a *api) one(q *nethttp.Request) (any, error) {
	id := q.PathValue("id")
	if !isChange(id) {
		return nil, changes.ErrUnknown
	}
	if strings.HasPrefix(id, "ext-") {
		x, err := a.external(q.Context(), id)
		if err != nil {
			return nil, err
		}
		return reported{x.ID, x.Source, x.App, x.Revision, x.Outcome, x.Actor, x.Summary, json.RawMessage(x.Targets), x.At.UTC()}, nil
	}
	c, err := a.Get(q.Context(), id)
	return shown(c), err
}

func (a *api) list(q *nethttp.Request) (any, error) {
	v := q.URL.Query()
	f := changes.Filter{RollbackOf: v.Get("rollbackOf"), After: v.Get("after"), Limit: page}
	for _, id := range []string{f.RollbackOf, f.After} {
		if id != "" && !isChange(id) {
			return nil, changes.ErrUnknown
		}
	}
	for _, s := range v["state"] {
		if !slices.Contains(changes.States(), changes.State(s)) {
			return nil, bad(fmt.Sprintf("a state is one of %s", changes.States()))
		}
		f.States = append(f.States, changes.State(s))
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > page {
			return nil, bad(fmt.Sprintf("limit is a number from 1 to %d", page))
		}
		f.Limit = n
	}
	all, err := a.List(q.Context(), f)
	out := make([]entry, 0, len(all))
	for _, c := range all {
		out = append(out, shown(c))
	}
	return map[string]any{"changes": out}, err
}

func (a *api) handler(code int, do func(*nethttp.Request) (any, error)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q.Body = nethttp.MaxBytesReader(w, q.Body, maxBody)
		answer, err := do(q)
		out, wrong := json.Marshal(answer)
		if err := cmp.Or(err, wrong); err != nil {
			a.refuse(w, q, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(append(out, '\n')) // or the caller has left
	}
}

// refuse says to the caller what the caller can cure, in the text of the definition, and the rest to
// the log: what a store adds may quote what nobody outside is told. The words of an executor that refuses come
// through refused.
func (a *api) refuse(w nethttp.ResponseWriter, q *nethttp.Request, err error) {
	no := fault{nethttp.StatusInternalServerError, "the request failed"}
	says := func(code int, one ...error) bool { // no takes the first of them that err is
		i := slices.IndexFunc(one, func(x error) bool { return errors.Is(err, x) })
		if i >= 0 {
			no = fault{code, one[i].Error()}
		}
		return i >= 0
	}
	switch {
	case errors.As(err, &no):
	case errors.Is(err, kernel.ErrInactive):
		no = fault{nethttp.StatusServiceUnavailable, "a provider restarts: try again"}
	case errors.Is(err, tenants.ErrUnknown), errors.Is(err, tenants.ErrDisabled):
		no = bad("the tenant has no such executor")
	case says(nethttp.StatusBadRequest, executors.ErrAction):
	case says(nethttp.StatusServiceUnavailable, errPlan): // before ErrPlan, which a plan of an executor may be too
	case says(nethttp.StatusBadRequest, changes.ErrPlan), says(nethttp.StatusForbidden, changes.ErrCaller), says(nethttp.StatusNotFound, changes.ErrUnknown):
	}
	if no.code >= nethttp.StatusInternalServerError && !errors.Is(err, kernel.ErrInactive) && q.Context().Err() == nil {
		a.r.log.WarnContext(q.Context(), "a request for the changes failed", "route", q.Pattern, "error", err)
	}
	if no.code == nethttp.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	nethttp.Error(w, no.says, no.code)
}
