// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"errors"
	"fmt"
	nethttp "net/http"
	"slices"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The pages of the findings, each with report.view and the fields of GET /v1/findings and the routes below it.
// They read: a decision on a risk is asked for by the API.

const (
	findingsPath = "/ui/findings"
	controlsPath = "/ui/findings/controls"

	trendDays = 14
	calm      = 60 // seconds, in place of watch, of a page whose data changes slowly
)

// theOne returns the definition that a whole page is about. Where the person may not see it, or it is away, the
// page says so and ok is false.
func theOne[T any](a *asker, w nethttp.ResponseWriter, p tenants.Permission, l *late[T], what string) (d T, ok bool) {
	if no := a.refused(p); no != "" {
		a.r.message(w, a, nethttp.StatusForbidden, "No right", no)
		return d, false
	}
	if d, ok = l.get(); !ok {
		a.r.message(w, a, nethttp.StatusServiceUnavailable, "Not available", a.failed(what, nil))
	}
	return d, ok
}

func (r *row) calmly(w nethttp.ResponseWriter, name string, f frame) {
	f.Watch = calm
	r.render(w, nethttp.StatusOK, name, "page", f)
}

type scoreSource struct {
	Cluster, Scanner string
	Listed           time.Time
	Stale            bool
}

type scoreView struct {
	Note, Name        string
	At                time.Time
	Passed, Evaluated int
	Unknown           []string // what the score does not know, a sentence each
	Sources           []scoreSource
}

// scored is the score with what it does not know. controls has a Note where nobody can say how many of them
// nothing gave evidence for.
func scored(s compliance.Score, controls part[controlRow]) scoreView {
	out := scoreView{Name: s.Name, At: s.At, Passed: s.Passed, Evaluated: s.Evaluated}
	says := func(format string, a ...any) { out.Unknown = append(out.Unknown, fmt.Sprintf(format, a...)) }
	n := 0
	for _, c := range controls.List {
		if c.Unknown {
			n++
		}
	}
	switch {
	case controls.Note != "":
		says("How many controls it leaves out cannot be read now.")
	case n > 0:
		says("Controls that it leaves out: %d of %d. Nothing gives evidence for them, or somebody excepted in the scanner what had failed.", n, len(controls.List))
	}
	if s.Accepted > 0 {
		says("Findings that it leaves out, since somebody accepted their risk: %d.", s.Accepted)
	}
	switch {
	case len(s.Sources) == 0:
		says("No scanner has sent a listing yet.")
	case s.Stale:
		says("A scanner below has listed nothing for too long, so a part of the score may be old.")
	}
	for _, x := range s.Sources {
		out.Sources = append(out.Sources, scoreSource{x.Cluster, x.Scanner, x.Listed, x.Stale})
	}
	return out
}

type trendRow struct {
	Day                        string
	Passed, Evaluated, Version int
	Accepted                   int
}

type controlRow struct {
	ID, Title      string
	State          mark
	Unknown        bool // nothing gave evidence for it
	Open, Accepted int
	Since          time.Time
}

//kernelcheck:allow-var a table, which nothing writes
var results = map[compliance.State]mark{compliance.Failed: {"Fails", "error"}, compliance.NotEvaluated: {"Not evaluated", "warn"}, compliance.Passed: {"Passes", "ok"}}

func controlOf(c compliance.Result) controlRow {
	state, ok := results[c.State]
	if !ok {
		state = mark{string(c.State), ""}
	}
	return controlRow{c.ID, c.Title, state, c.State == compliance.NotEvaluated, c.Open, c.Accepted, c.Since}
}

type findingView struct {
	ID, Title, Text, Resource, Cluster, Scanner, Rule, Control string
	Severity, State                                            mark
	Accepted                                                   bool
	Opened, Seen, Closed                                       time.Time
}

//kernelcheck:allow-var a table, which nothing writes
var closed = map[compliance.Reason]string{compliance.Fixed: "Closed: the resource passes now", compliance.Gone: "Closed: the resource is gone",
	compliance.Skipped: "Closed: the scanner holds the rule against it no more, which is no fix"}

func findingOf(f compliance.Finding) findingView {
	state := mark{"Open", "warn"}
	if !f.Open {
		state = mark{cmp.Or(closed[f.Reason], "Closed: "+string(f.Reason)), ""}
	}
	tone := map[string]string{"critical": "error", "high": "error", "medium": "warn"}[f.Severity]
	return findingView{f.ID, f.Title, f.Text, f.Resource, f.Cluster, f.Scanner, f.Rule, f.Control, mark{f.Severity, tone}, state, f.Accepted, f.Opened, f.Seen, f.Closed}
}

type decisionView struct {
	Finding, Risk, Reason, Requester string
	State                            mark
	SignedBy                         []string
	Asked, Expires                   time.Time
	Over                             bool // its end has passed
}

//kernelcheck:allow-var a table, which nothing writes
var risks = map[compliance.Risk]string{compliance.Accept: "Accept the risk", compliance.Avoid: "Avoid the risk", compliance.Mitigate: "Make the risk smaller"}

// decided says where a decision stands at now. One that is signed holds until its end, and Accept alone changes the
// score.
func decided(d compliance.Decision, now time.Time) decisionView {
	out := decisionView{d.Finding, cmp.Or(risks[d.Risk], string(d.Risk)), d.Reason, d.Requester, mark{string(d.Standing), ""}, d.SignedBy, d.Asked, d.Expires, !now.Before(d.Expires)}
	switch {
	case d.Standing == compliance.Requested:
		out.State = mark{"Waits for a signature", "warn"}
	case d.Standing == compliance.Refused:
		out.State.Word = "Refused"
	case d.Standing == compliance.Lapsed:
		out.State.Word = "Nobody signed it in time"
	case d.Standing == compliance.Signed && out.Over:
		out.State = mark{"Was signed, and holds no more", "warn"}
	case d.Holds(now):
		out.State = mark{"Signed: its finding is out of the score", "ok"}
	case d.Standing == compliance.Signed:
		out.State = mark{"Signed: it changes nothing in the score", "ok"}
	}
	return out
}

// findingList is a list of open findings, a page of it.
type findingList struct {
	part[findingView]
	Base, After, Older string // the path of the page, the id that the list follows and the one that the next follows
}

func (a *asker) open(d compliance.Compliance, base, control, after string) findingList {
	if !incidentID.MatchString(after) {
		after = ""
	}
	out := findingList{Base: base, After: after}
	list, err := d.Findings(a.ctx, compliance.Filter{Control: control, Open: true, After: after, Limit: rows + 1})
	if err != nil {
		out.Note = a.failed("findings", err)
		return out
	}
	for _, f := range list {
		out.List = append(out.List, findingOf(f))
	}
	if out.part = cut(out.List); out.Capped {
		out.Older = out.List[rows-1].ID
	}
	return out
}

func (a *asker) decisions(d compliance.Compliance, finding string) part[decisionView] {
	list, err := d.Decisions(a.ctx, finding)
	if err != nil {
		return part[decisionView]{Note: a.failed("decisions", err)}
	}
	var out []decisionView
	for _, x := range list {
		out = append(out, decided(x, a.r.clk.Now()))
	}
	return cut(out)
}

type findingsView struct {
	Score     scoreView
	Trend     part[trendRow]
	Controls  part[controlRow]
	Open      findingList
	Decisions part[decisionView]
}

func (r *row) findingsPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	d, ok := theOne(a, w, tenants.ReportView, &r.compliance, "findings")
	if !ok {
		return
	}
	var p findingsView
	if list, err := d.Controls(a.ctx); err != nil {
		p.Controls.Note = a.failed("the controls", err)
	} else {
		// The whole catalogue, which this project wrote: it is short, and a control is never left out in silence.
		for _, c := range list {
			p.Controls.List = append(p.Controls.List, controlOf(c))
		}
		order := []mark{results[compliance.Failed], results[compliance.NotEvaluated], results[compliance.Passed]}
		slices.SortStableFunc(p.Controls.List, func(x, y controlRow) int {
			return slices.Index(order, x.State) - slices.Index(order, y.State)
		})
	}
	if s, err := d.Score(a.ctx); err != nil {
		p.Score.Note = a.failed("the score", err)
	} else {
		p.Score = scored(s, p.Controls)
	}
	if list, err := d.Trend(a.ctx, trendDays); err != nil {
		p.Trend.Note = a.failed("the score", err)
	} else {
		for _, s := range list {
			p.Trend.List = append(p.Trend.List, trendRow{s.Day, s.Passed, s.Evaluated, s.Version, s.Accepted})
		}
	}
	p.Open = a.open(d, findingsPath, "", q.URL.Query().Get("after"))
	p.Decisions = a.decisions(d, "")
	r.calmly(w, "findings", a.frame("Findings", "Findings", p))
}

// none answers for an id that the tenant does not have, or for a definition that failed.
func (r *row) none(w nethttp.ResponseWriter, a *asker, err, unknown error, says, what string) {
	if errors.Is(err, unknown) {
		r.message(w, a, nethttp.StatusNotFound, "Not found", says)
		return
	}
	r.message(w, a, nethttp.StatusServiceUnavailable, "Not available", a.failed(what, err))
}

type findingPage struct {
	findingView
	Decisions part[decisionView]
}

func (r *row) findingPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	d, ok := theOne(a, w, tenants.ReportView, &r.compliance, "findings")
	if !ok {
		return
	}
	var f compliance.Finding
	err := compliance.ErrUnknown
	if incidentID.MatchString(id) {
		f, err = d.Finding(a.ctx, id)
	}
	if err != nil {
		r.none(w, a, err, compliance.ErrUnknown, "There is no such finding.", "findings")
		return
	}
	r.calmly(w, "finding", a.frame(f.Title, "Findings", findingPage{findingOf(f), a.decisions(d, id)}))
}

type controlPage struct {
	controlRow
	Statement, Why, Fix, Notice string
	Sources                     []string
	Retired                     int
	Findings                    findingList
}

func (r *row) controlPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	d, ok := theOne(a, w, tenants.ReportView, &r.compliance, "findings")
	if !ok {
		return
	}
	var c compliance.Result
	err := compliance.ErrUnknown
	if compliance.ValidID(id) {
		c, err = d.Control(a.ctx, id)
	}
	if err != nil {
		r.none(w, a, err, compliance.ErrUnknown, "There is no such control.", "findings")
		return
	}
	r.calmly(w, "control", a.frame(c.Title, "Findings", controlPage{controlOf(c), c.Statement, c.Why, c.Fix, c.Notice, c.Sources, c.Retired,
		a.open(d, controlsPath+"/"+c.ID, c.ID, q.URL.Query().Get("after"))}))
}
