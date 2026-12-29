// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// What a person does to an incident (ADR-072, step 4): each is a form of a page of this site, whose route asks for
// the permission of the API route of the same write and makes the same call of the definition. The definition alone
// decides whether the incident admits it: a page only leaves out what would be refused.

// maxAct bounds a form. The field counts characters, of three bytes at most each, and a form writes a byte as three:
// so what a person can type is refused by the definition, whose refusal gives it back, and not by this.
const maxAct = 10 * incidents.MaxNote

// errAway is a definition that is not there, so that nothing was asked of it.
var errAway = errors.New("web: the service is not there")

// acts is what a person may do to an incident as it stands, and what people said of its answer.
type acts struct {
	No                              string // who may, where this person may not
	Says                            string // why something is not offered
	Ack, Investigate, Again         bool
	Merge, Resolve, Waiting, Firing bool // Waiting: a change waits for an approval
	Said                            part[said]
}

type said struct {
	By, Word, Fix string
	At            time.Time
}

func (a *asker) acts(rec incidents.Record, pages []paged) acts {
	out := acts{No: a.refused(tenants.IncidentsAct), Again: len(rec.Runs) > 0, Waiting: rec.State == incidents.AwaitingApproval, Firing: rec.Firing > 0}
	var list []said
	for _, f := range rec.Feedback {
		word := map[incidents.Rating]string{incidents.Helpful: "it helped", incidents.Wrong: "it was wrong"}[f.Rating]
		list = append(list, said{f.By, word, f.Fix, f.At})
	}
	if out.Said = cut(list); out.No != "" {
		return out
	}
	out.Ack = slices.ContainsFunc(pages, func(p paged) bool { return p.Ack })
	out.Merge = rec.State.To(incidents.Merged)
	out.Resolve = rec.State.To(incidents.Resolved) && rec.State != incidents.Verifying
	goes := slices.ContainsFunc(rec.Runs, func(x incidents.Run) bool { return !x.Over() })
	storm := rec.Key.Kind() == entity.Storm
	out.Investigate = rec.State == incidents.Open && !storm && !goes
	switch {
	case rec.State.Ended():
		out.Says = "The incident has ended. Nothing is left to do to it."
	case !out.Resolve:
		out.Says = "A change is under way. The incident can be resolved and merged once it is written and checked."
	case storm:
		out.Says = "Nobody investigates a storm."
	case !out.Investigate && !goes:
		out.Says = "An investigation can be asked for only while the incident is open, no change waits or is under way, and it is not handed to a person."
	}
	return out
}

// one reads an incident for a page about it.
func (a *asker) one(id string) (incidents.Record, error) {
	d, ok := a.r.incidents.get()
	if !ok {
		return incidents.Record{}, errAway
	}
	if !incidentID.MatchString(id) {
		return incidents.Record{}, incidents.ErrNotFound
	}
	return d.Get(a.ctx, id)
}

type mergePage struct {
	From, Into summary // Into with no ID: not chosen yet
	No         string  // why it cannot be merged
	Wrong      bool    // the one that was chosen is no open incident
	Change     *change // that waits for an approval on From
	Others     part[summary]
}

// merge is the page before a merge. It names the other incident and says what happens, and changes nothing.
func (r *row) merge(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, into := r.asks(q), q.URL.Query().Get("into")
	if _, ok := theOne(a, w, tenants.IncidentsView, &r.incidents, "incidents"); !ok {
		return
	}
	rec, err := a.one(q.PathValue("id"))
	var to incidents.Record
	if err == nil && into != "" {
		if to, err = a.one(into); errors.Is(err, incidents.ErrNotFound) {
			to, err = incidents.Record{}, nil // the page says that it is none
		}
	}
	if err != nil {
		r.none(w, a, err, incidents.ErrNotFound, "There is no such incident.", "incidents")
		return
	}
	p := mergePage{From: summed([]incidents.Record{rec})[0], No: a.refused(tenants.IncidentsAct)}
	switch {
	case p.No != "":
	case !rec.State.To(incidents.Merged):
		p.No = "An incident that has ended, or on which a change is under way, cannot be merged."
	case to.ID != "" && to.ID != rec.ID && !to.State.Ended():
		p.Into = summed([]incidents.Record{to})[0]
		if rec.State == incidents.AwaitingApproval {
			p.Change = a.change(rec.Change)
		}
	default:
		p.Wrong, p.Others = into != "", a.list(incidents.Filter{Open: true})
		p.Others.List = slices.DeleteFunc(p.Others.List, func(x summary) bool { return x.ID == rec.ID })
	}
	r.render(w, nethttp.StatusOK, "merge", "page", a.frame("Merge "+rec.Title, "Incidents", p))
}

// The writes. Each returns the path of the page that shows what it did.

func (r *row) ack(a *asker, by identities.Caller, id string, form url.Values) (string, error) {
	d, ok := r.oncall.get()
	if !ok {
		return "", errAway
	}
	to := listPath + "/" + id
	if form.Get("from") == "now" {
		to = nowPath
	}
	return to, d.Ack(a.ctx, by, oncallproviders.ViaAPI, id)
}

// ofIncidents is a write of the definition incidents, after which the person sees the incident.
func (r *row) ofIncidents(do func(*asker, incidents.Incidents, identities.Caller, string, url.Values) error) write {
	return func(a *asker, by identities.Caller, id string, form url.Values) (string, error) {
		d, ok := r.incidents.get()
		if !ok {
			return "", errAway
		}
		return listPath + "/" + id, do(a, d, by, id, form)
	}
}

func investigate(a *asker, d incidents.Incidents, by identities.Caller, id string, _ url.Values) error {
	_, err := d.Investigate(a.ctx, by, id)
	return err
}

func resolve(a *asker, d incidents.Incidents, by identities.Caller, id string, form url.Values) error {
	return d.Close(a.ctx, by, id, typed(form, "fix"))
}

func rate(a *asker, d incidents.Incidents, by identities.Caller, id string, form url.Values) error {
	return d.Rate(a.ctx, by, id, incidents.Feedback{Rating: incidents.Rating(form.Get("rating")), Fix: typed(form, "fix")})
}

// join merges id into the one that the page before named. The alerts are there, so the person goes there too.
func (r *row) join(a *asker, by identities.Caller, id string, form url.Values) (string, error) {
	d, ok := r.incidents.get()
	if !ok {
		return "", errAway
	}
	into := form.Get("into")
	if !incidentID.MatchString(into) {
		return "", incidents.ErrNotFound
	}
	return listPath + "/" + into, d.Merge(a.ctx, by, id, into)
}

type write func(a *asker, by identities.Caller, id string, form url.Values) (to string, err error)

type refusedPage struct {
	Says, Back, Wrote string // Wrote: what the person typed, which a refusal does not lose
}

// writes is the handler of a write: the check of the origin (ADR-072 decision 13), a bounded body, the call, and
// a redirect, so that a page that is loaded again sends nothing again.
func (r *row) writes(do write) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) {
		a, id := r.asks(q), q.PathValue("id")
		known := incidentID.MatchString(id)
		refuse := func(code int, says, wrote string) {
			p := refusedPage{Says: says, Back: nowPath, Wrote: wrote}
			if known {
				p.Back = listPath + "/" + id
			}
			f := a.frame("Not done", "Incidents", p)
			f.Watch = 0
			r.render(w, code, "refused", "page", f)
		}
		form, code, no := r.sent(w, q, maxAct)
		if no != "" {
			refuse(code, no+" Nothing was done.", "")
			return
		}
		to, err := "", incidents.ErrNotFound
		if known {
			by, _ := identities.FromContext(q.Context())
			to, err = do(a, by, id, form)
		}
		if err == nil {
			nethttp.Redirect(w, q, to, nethttp.StatusSeeOther)
			return
		}
		code, says := outcome(err)
		if code == nethttp.StatusServiceUnavailable {
			r.log.WarnContext(q.Context(), "a write of a page failed", "route", q.Pattern, "error", err)
		}
		refuse(code, says, strings.ToValidUTF8(typed(form, "fix"), "\uFFFD"))
	}
}

// outcome is the code that the API gives for err, and what a person reads. No text of an error is in it.
func outcome(err error) (int, string) {
	switch {
	case errors.Is(err, incidents.ErrRequest):
		return nethttp.StatusBadRequest, "What was sent cannot be taken: say that it helped, that it was wrong or what fixed it, in 4096 bytes at most. Nothing was done."
	case errors.Is(err, incidents.ErrNotFound):
		return nethttp.StatusNotFound, "There is no such incident, or the one to merge into is not open. Nothing was done."
	case errors.Is(err, oncallproviders.ErrNoPage):
		return nethttp.StatusNotFound, "No page is open for this incident: there is none, or it is closed or has failed. Nothing was done."
	case errors.Is(err, incidents.ErrState):
		return nethttp.StatusConflict, "The incident is not in a state for this any more. Somebody else may have been faster, or a change is under way. Nothing was done."
	case errors.Is(err, incidents.ErrCaller) || errors.Is(err, oncallproviders.ErrCaller):
		return nethttp.StatusForbidden, "You cannot act on the incidents of this tenant. Nothing was done."
	case errors.Is(err, errAway) || errors.Is(err, kernel.ErrInactive):
		return nethttp.StatusServiceUnavailable, "The service that does this is not there now. Try again in a moment."
	}
	return nethttp.StatusServiceUnavailable, "The service that does this did not answer, so nobody knows whether it was done. Look at the incident before you try again."
}
