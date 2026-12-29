// SPDX-License-Identifier: Apache-2.0

// Package approvalsurfaceapi is the row approval-surface-api of aiops-base, on the api role:
// /v1/approvals on the public listener, the surface of the approvals that every profile has
// (03-c3-kernel.md sections 6 and 8.8; ADR-066, the addition on P09).
//
//	GET  /v1/approvals?state={state}  approvals.read    {"approvals": [...]}, the newest first and 1000 at most
//	GET  /v1/approvals/{id}           approvals.read    the ticket, with who decided what
//	POST /v1/approvals/{id}:decide    approvals.decide  the body is {"vote": "approve" or "deny", "digest": ...}
//
// It turns a request into a call of approval and authorises nothing: approval.Decide checks the
// voter and counts the quorum. Who votes is the caller that identities verified for the request, and
// the tenant is the one of that caller. No path, query or body names a person or a tenant.
package approvalsurfaceapi

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"slices"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/approval-surface-api"

const (
	source  = "approval-surface-api" // of a decision that came through here
	maxBody = 4 << 10                // of a decision, in bytes
)

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(approval.Key), kernel.Need(httpdef.Key), kernel.Need(kernel.LoggerKey)},
	Apply: func(c *kernel.Context, _ *Config) error {
		a := &api{floor: approval.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
		for _, r := range []struct {
			pattern    string
			permission tenants.Permission
			do         func(*nethttp.Request) (answer any, err error)
		}{
			{"GET /v1/approvals", tenants.ApprovalsRead, a.list},
			{"GET /v1/approvals/{id}", tenants.ApprovalsRead, a.get},
			{"POST /v1/approvals/{decision}", tenants.ApprovalsDecide, a.decide}, // "{id}:decide", as a wildcard is a whole segment
		} {
			if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: r.pattern, Permission: r.permission, Handler: a.handler(r.do)}); err != nil {
				return err
			}
		}
		return nil
	},
})

type api struct {
	floor approval.Approval
	log   *slog.Logger
}

// ticket is an approval.Ticket as an answer holds it. The list has no decisions.
type ticket struct {
	ID          string          `json:"id"`
	Digest      string          `json:"digest"` // in hex
	ActionClass string          `json:"actionClass"`
	Targets     []entity.Ref    `json:"targets"`
	Requester   string          `json:"requester"`
	Asked       int             `json:"asked"`
	Tier        int             `json:"tier"`
	Quorum      int             `json:"quorum"`
	State       approval.State  `json:"state"`
	Reason      string          `json:"reason,omitempty"`
	Warning     string          `json:"warning,omitempty"`
	For         approval.Matter `json:"for,omitzero"`   // what it stands for
	Roles       []string        `json:"roles,omitzero"` // that each approver holds beside approvals.decide: of one ticket alone, and absent where the tier table does not hold
	Decisions   []decision      `json:"decisions,omitzero"`
	Created     time.Time       `json:"created"`
	Expires     time.Time       `json:"expires"`
}

type decision struct {
	Subject string        `json:"subject"`
	Vote    approval.Vote `json:"vote"`
	Source  string        `json:"source"`
	Void    bool          `json:"void"`
	At      time.Time     `json:"at"`
}

func shown(t approval.Ticket) ticket {
	return ticket{ID: t.ID, Digest: hex.EncodeToString(t.Digest[:]), ActionClass: t.ActionClass, Targets: t.Targets, Requester: t.Requester,
		Asked: t.Asked, Tier: t.Tier, Quorum: t.Quorum, State: t.State, Reason: t.Reason, Warning: t.Warning, For: t.For, Created: t.Created, Expires: t.Expires}
}

func whole(t approval.Ticket) ticket {
	out := shown(t)
	out.Decisions = make([]decision, 0, len(t.Decisions))
	for _, d := range t.Decisions {
		out.Decisions = append(out.Decisions, decision(d))
	}
	return out
}

func (a *api) list(r *nethttp.Request) (any, error) {
	state := approval.State(r.URL.Query().Get("state"))
	if !slices.Contains([]approval.State{"", approval.Open, approval.Approved, approval.Denied, approval.Expired}, state) {
		return nil, bad("a state is open, approved, denied or expired")
	}
	held, err := a.floor.List(r.Context(), state)
	if err != nil {
		return nil, err
	}
	out := make([]ticket, 0, len(held))
	for _, t := range held {
		out = append(out, shown(t))
	}
	return map[string]any{"approvals": out}, nil
}

// isTicket reports whether id has the form of the id of a ticket. What has another one is no ticket,
// and may be no text for a store.
func isTicket(id string) bool {
	return id != "" && len(id) <= 40 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789") == ""
}

func (a *api) get(r *nethttp.Request) (any, error) {
	id := r.PathValue("id")
	if !isTicket(id) {
		return nil, approval.ErrUnknown
	}
	t, err := a.floor.Get(r.Context(), id)
	if err != nil {
		return nil, err
	}
	out := whole(t)
	if rule, err := a.floor.Rule(r.Context(), t); err != nil {
		a.log.WarnContext(r.Context(), "the rule of a ticket cannot be read", "error", err)
	} else {
		out.Roles = append([]string{}, rule.Roles...)
	}
	return out, nil
}

// decide hands the vote of the caller on. The body has two fields: one that names a voter, a tenant
// or a surface is refused, or who sent it would take the vote for that of another person.
func (a *api) decide(r *nethttp.Request) (any, error) {
	id, ok := strings.CutSuffix(r.PathValue("decision"), ":decide")
	if !ok {
		return nil, fault{nethttp.StatusNotFound, "404 page not found"}
	}
	if !isTicket(id) {
		return nil, approval.ErrUnknown
	}
	var body struct {
		Vote   approval.Vote `json:"vote"`
		Digest string        `json:"digest"`
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(&body)
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.Join(more, errors.New("more than one value"))
		}
	}
	if long := (*nethttp.MaxBytesError)(nil); errors.As(err, &long) {
		return nil, err
	}
	digest, wrong := hex.DecodeString(body.Digest)
	if err != nil || wrong != nil || len(digest) != 32 {
		return nil, bad(`the body is no JSON object {"vote": "approve" or "deny", "digest": the digest of the ticket}: the voter is the caller of the request`)
	}
	by, _ := identities.FromContext(r.Context()) // approval refuses nobody's vote
	t, err := a.floor.Decide(r.Context(), id, by, body.Vote, [32]byte(digest), source, "")
	if err != nil {
		return nil, err
	}
	return whole(t), nil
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
		var out []byte
		if err == nil {
			out, err = json.Marshal(answer)
		}
		if err != nil {
			a.refuse(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(append(out, '\n')) // or the caller has left
	}
}

// refuse says to the caller what the caller can cure, and the rest to the log. Of a refusal of approval
// the caller gets the text alone, and never what a provider adds to it: that may quote a listener or
// the table of the tenant.
func (a *api) refuse(w nethttp.ResponseWriter, r *nethttp.Request, err error) {
	no := fault{nethttp.StatusInternalServerError, "the request failed"}
	var long *nethttp.MaxBytesError
	switch {
	case errors.As(err, &no):
	case errors.As(err, &long):
		no = fault{nethttp.StatusRequestEntityTooLarge, fmt.Sprintf("the body is over %d bytes", long.Limit)}
	case errors.Is(err, kernel.ErrInactive):
		no = fault{nethttp.StatusServiceUnavailable, "a provider restarts: try again"}
	default:
		for _, x := range []struct {
			err  error
			code int
		}{
			{approval.ErrUnknown, nethttp.StatusNotFound},
			{approval.ErrVote, nethttp.StatusBadRequest},
			{approval.ErrCaller, nethttp.StatusForbidden},
			{approval.ErrRequester, nethttp.StatusForbidden},
			{tenants.ErrDenied, nethttp.StatusForbidden},
			{approval.ErrVoted, nethttp.StatusConflict},
			{approval.ErrDigest, nethttp.StatusConflict},
			{approval.ErrClosed, nethttp.StatusConflict},
			{approval.ErrPolicy, nethttp.StatusServiceUnavailable},
			{approval.ErrGate, nethttp.StatusServiceUnavailable},
		} {
			if errors.Is(err, x.err) {
				no = fault{x.code, x.err.Error()}
				break
			}
		}
	}
	if no.code >= nethttp.StatusInternalServerError && !errors.Is(err, kernel.ErrInactive) && r.Context().Err() == nil {
		a.log.WarnContext(r.Context(), "a request for the approvals failed", "route", r.Pattern, "error", err)
	}
	if no.code == nethttp.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	nethttp.Error(w, no.says, no.code)
}
