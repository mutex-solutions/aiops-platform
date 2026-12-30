// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	nethttp "net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Each section of a page asks for the permission that the public route of the same data names, then the
// definition in this process, and copies the fields that the route shows into a struct of the page: a
// template sees nothing else (ADR-072 decision 12). What is here reads; the writes are in act.go, ask.go and
// tickets.go.

const (
	rows  = 50   // of a list; a longer one says that it is cut
	lines = 1000 // of a timeline, as incidents.Incidents.Timeline returns at most
	watch = 15   // seconds after which a page that is seen asks for itself again
)

// pages are the templates, one set for each page of the frame and one for the door.
type pages map[string]*template.Template

//kernelcheck:allow-var a table, which nothing writes
var funcs = template.FuncMap{
	"iso":       func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
	"when":      func(t time.Time) string { return t.UTC().Format("2 Jan, 15:04") + " UTC" },
	"short":     func(t time.Time) string { return t.UTC().Format("2 Jan 15:04") },
	"clock":     func(t time.Time) string { return t.UTC().Format(time.TimeOnly) },
	"addedPath": addedPath,
}

func parse(files fs.FS, issuer string) (pages, error) {
	out := pages{}
	// name is a person as the issuer of the site calls them. Every other subject stands whole: two issuers may
	// give one name to two people.
	name := template.FuncMap{"name": func(subject string) string { return strings.TrimPrefix(subject, issuer+"#") }}
	for _, page := range []string{"door", "now", "incidents", "incident", "message", "merge", "refused", "ask", "question", "changes", "change", "change-reported", "tickets", "ticket", "findings", "finding", "control", "fleet", "agent", "site", "admin-plugins", "admin-plugin", "trust", "admin-add", "admin-review", "admin-activity", "admin-act", "admin-remove", "again", "admin-settings", "admin-secrets"} {
		set := []string{"templates/layout.html", "templates/plan.html", "templates/steps.html", "templates/" + page + ".html"}
		if slices.Contains([]string{"admin-plugins", "admin-plugin", "admin-act", "admin-remove", "admin-secrets"}, page) {
			set = append(set, "templates/admin-switch.html", "templates/blocked.html")
		}
		if page == "admin-plugins" || page == "site" {
			set = append(set, "templates/inventory.html")
		}
		if page == "admin-plugin" || page == "admin-review" || page == "trust" {
			set = append(set, "templates/key.html")
		}
		if slices.Contains([]string{"admin-plugin", "admin-review", "admin-remove", "admin-secrets", "admin-settings"}, page) {
			set = append(set, "templates/admin-publisher.html")
		}
		if page == "admin-plugins" || page == "admin-activity" {
			set = append(set, "templates/admin-act-list.html")
		}
		if page == "admin-plugin" || page == "admin-settings" {
			set = append(set, "templates/admin-settings-form.html")
		}
		t, err := template.New(page).Funcs(funcs).Funcs(name).ParseFS(files, set...)
		if err != nil {
			return nil, err
		}
		out[page] = t
	}
	return out, nil
}

// straight replaces the controls that turn the direction of a text (U+202A to U+202E, U+2066 to U+2069):
// what a sender or a model wrote would show the words after it, those of the platform too, in another order.
func straight(c rune) rune {
	if c >= 0x202a && c <= 0x202e || c >= 0x2066 && c <= 0x2069 {
		return 0xfffd
	}
	return c
}

// clip returns the first most bytes of a text at most, with no character torn, and whether that is less than all.
func clip(s string, most int) (string, bool) {
	if len(s) <= most {
		return s, false
	}
	return strings.ToValidUTF8(s[:most], ""), true
}

func (r *row) render(w nethttp.ResponseWriter, code int, name, block string, data any) {
	var b bytes.Buffer
	if err := r.pages[name].ExecuteTemplate(&b, block, data); err != nil {
		r.log.Error("a page cannot be written", "page", name, "error", err)
		nethttp.Error(w, "the page cannot be written", nethttp.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(bytes.Map(straight, b.Bytes())) // or the person has left
}

// door is a page outside the frame: the way in, and what a sign-in ends with.
type door struct {
	Says    string
	SignIn  string // the address of the sign-in, "" for no link
	Issuer  string
	Subject string // of who is signed in, whom an administrator binds a role to
	Share   string // the address of the refused page, without its query
}

func (r *row) door(w nethttp.ResponseWriter, code int, d door) {
	if d.SignIn == "" && d.Subject == "" {
		d.SignIn = signIn
	}
	if u, err := url.Parse(r.cfg.Issuer); err == nil {
		d.Issuer = u.Host
	}
	r.render(w, code, "door", "door", d)
}

// landing is the way in, and where a refused request of a page goes, with the code of the refusal.
func (r *row) landing(w nethttp.ResponseWriter, q *nethttp.Request) {
	code, to := q.URL.Query().Get("code"), below(q.URL.Query().Get("to"))
	claim, err := r.claim(q.Context(), q)
	if err != nil && !errors.Is(err, errNoSession) {
		r.log.WarnContext(q.Context(), "a session cannot be read", "error", err)
		r.door(w, nethttp.StatusServiceUnavailable, door{Says: "The store of the sessions does not answer. Try again in a moment."})
		return
	}
	link := signIn
	if to != "" {
		link += "?" + url.Values{"to": {to}}.Encode()
	}
	switch {
	case to == "" && (code == "401" || code == "403" && err == nil): // it was no GET, but a button of a page
		d := door{Says: "You are not signed in, or your session has ended. If you pressed a button, nothing was done: sign in and press it again.", SignIn: link}
		if code == "403" {
			d = door{Says: "You have no right to do this, and nothing was done. Ask whoever runs this site for a role.", Subject: claim.PlatformSubject()}
		}
		r.door(w, map[string]int{"401": nethttp.StatusUnauthorized, "403": nethttp.StatusForbidden}[code], d)
	case code == "403" && err == nil:
		r.deniedPage(w, q, to, claim.PlatformSubject())
	case code == "403":
		r.door(w, nethttp.StatusForbidden, door{Says: "You have no right to see this page. Sign in with an account that has one.", SignIn: link})
	case code == "401":
		says := "Sign in to see this page. You come back to it after that."
		if _, none := q.Cookie(sessionCookie); none == nil && err != nil {
			says = "Your session has ended. After you sign in you come back to the page that you had open."
		}
		r.door(w, nethttp.StatusUnauthorized, door{Says: says, SignIn: link})
	case err == nil:
		r.home(w, q)
	default:
		r.door(w, nethttp.StatusOK, door{SignIn: link})
	}
}

func (r *row) deniedPage(w nethttp.ResponseWriter, q *nethttp.Request, to, subject string) {
	u, _ := url.Parse(to)
	page := q.Clone(q.Context())
	page.Method, page.URL, page.RequestURI = nethttp.MethodGet, u, u.RequestURI()
	_, pattern := r.paths.Handler(page)
	d := door{Says: "You have no right to see this page. Ask whoever runs this site for a role.", Subject: subject}
	if p := r.perms[pattern]; p != "" {
		d.Says = "You have no right to see this page. " + rolesFor(p)
		d.Share = r.origin + u.EscapedPath()
	}
	r.door(w, nethttp.StatusForbidden, d)
}

// home does not send a signed-in person to a page they cannot open. It asks as the route of that page does, with
// the caller of the session: a group gives its role to no other.
func (r *row) home(w nethttp.ResponseWriter, q *nethttp.Request) {
	d := door{Says: "Ask whoever runs this site for a role."}
	who, err := r.ids.Verify(q.Context(), q)
	var h tenants.Handle
	if err == nil {
		d.Subject = who.Subject()
		h, err = r.mint.Mint(who.Tenant())
	}
	if err == nil {
		ctx, stop := context.WithTimeout(identities.With(tenants.With(q.Context(), h), who), storeTime)
		defer stop()
		switch err = r.authz.Check(ctx, d.Subject, tenants.FleetView); {
		case err == nil:
			nethttp.Redirect(w, q, nowPath, nethttp.StatusSeeOther)
			return
		case errors.Is(err, tenants.ErrDenied):
			switch err = r.authz.Check(ctx, d.Subject, tenants.ManagePlugins); {
			case err == nil && r.cfg.Administration:
				nethttp.Redirect(w, q, adminPluginsPath, nethttp.StatusSeeOther)
				return
			case err == nil:
				d.Says = "You can manage plugins on the internal listener. The administration is switched off in these pages. Ask for a tenant role to open other pages."
			}
		}
	}
	if err != nil && !errors.Is(err, tenants.ErrDenied) {
		r.log.WarnContext(q.Context(), "a permission cannot be checked", "error", err)
		d.Says = "The right to see a page cannot be checked now. Try again in a moment."
		r.door(w, nethttp.StatusServiceUnavailable, d)
		return
	}
	r.door(w, nethttp.StatusForbidden, d)
}

// frame is what every page inside the frame has.
type frame struct {
	Title, At, Who, Tenant string // At is the entry of the menu.
	Part                   string // the entry of the administration strip
	Now                    time.Time
	Watch                  int
	Menu, Parts            []entry
	HasNow                 bool
	Body                   any
}

type entry struct{ Name, Path string }

// asker answers for one request: it asks for a permission once, however many sections want it.
type asker struct {
	r      *row
	ctx    context.Context
	notes  map[tenants.Permission]string
	retype []string
}

func (r *row) asks(q *nethttp.Request) *asker {
	return &asker{r: r, ctx: q.Context(), notes: map[tenants.Permission]string{}}
}

// refused returns "" where the person holds p, and else the sentence that stands in place of a section.
func (a *asker) refused(p tenants.Permission) string {
	if note, ok := a.notes[p]; ok {
		return note
	}
	who, _ := identities.FromContext(a.ctx)
	note := ""
	switch err := a.r.authz.Check(a.ctx, who.Subject(), p); {
	case errors.Is(err, tenants.ErrDenied):
		note = rolesFor(p)
	case err != nil:
		a.r.log.WarnContext(a.ctx, "a permission cannot be checked", "permission", p, "error", err)
		note = "The right to see this cannot be checked now."
	}
	a.notes[p] = note
	return note
}

func rolesFor(p tenants.Permission) string {
	var may []string
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, tenants.PlatformAdmin} {
		if role.Allows(p) {
			may = append(may, string(role))
		}
	}
	if len(may) == 1 {
		return "This is for the role " + may[0] + "."
	}
	return "This is for the roles " + strings.Join(may, ", ") + "."
}

// failed logs why a definition gave nothing and returns the sentence of the section.
func (a *asker) failed(what string, err error) string {
	if err != nil {
		a.r.log.WarnContext(a.ctx, "a section of a page cannot be read", "section", what, "error", err)
	}
	return "The service that keeps " + what + " does not answer."
}

func (a *asker) frame(title, at string, body any) frame {
	who, _ := identities.FromContext(a.ctx)
	f := frame{Title: title, At: at, Now: a.r.clk.Now(), Watch: watch, Who: who.Subject(), Tenant: who.Tenant(), Body: body, HasNow: a.refused(tenants.FleetView) == ""}
	if f.HasNow {
		f.Menu = append(f.Menu, entry{"Now", nowPath})
	}
	if _, ok := a.r.incidents.get(); ok && a.refused(tenants.IncidentsView) == "" {
		f.Menu = append(f.Menu, entry{"Incidents", listPath})
	}
	if _, ok := a.r.runs.get(); ok && a.refused(tenants.ChatAsk) == "" {
		f.Menu = append(f.Menu, entry{"Ask", askPath})
	}
	// A tenant-admin reads tickets and no change.
	if _, ok := a.r.changes.get(); ok && a.refused(tenants.IncidentsView) == "" {
		f.Menu = append(f.Menu, entry{"Changes", changesPath})
	} else if _, ok := a.r.approval.get(); ok && a.refused(tenants.ApprovalsRead) == "" {
		f.Menu = append(f.Menu, entry{"Changes", ticketsPath})
	}
	if _, ok := a.r.compliance.get(); ok && a.refused(tenants.ReportView) == "" {
		f.Menu = append(f.Menu, entry{"Findings", findingsPath})
	}
	if f.HasNow {
		if _, ok := a.r.fleet.get(); ok {
			f.Menu = append(f.Menu, entry{"Fleet", fleetPath})
		}
		f.Menu = append(f.Menu, entry{"Site", sitePath})
	}
	if a.r.cfg.Administration {
		switch {
		case a.refused(tenants.ManagePlugins) == "":
			f.Menu = append(f.Menu, entry{"Admin", adminPluginsPath})
			if at == "Admin" {
				f.Parts = []entry{{"Plugins", adminPluginsPath}, {"Trust", trustPath}, {"Activity", activityPath}}
			}
		case a.refused(tenants.SecretsWrite) == "":
			f.Menu = append(f.Menu, entry{"Admin", adminSecretsPath})
		}
	}
	if at == "Admin" {
		f.Watch = 0
		f.Part = title
	}
	return f
}

// part is a list of a page. Note stands in place of it.
type part[T any] struct {
	Note   string
	Capped bool
	List   []T
}

func cut[T any](list []T) part[T] {
	if len(list) > rows {
		return part[T]{List: list[:rows], Capped: true}
	}
	return part[T]{List: list}
}

// mark is a word for a state, with the class of its square. A state is never a colour alone.
type mark struct{ Word, Tone string }

//kernelcheck:allow-var a table, which nothing writes
var states = map[incidents.State]mark{
	incidents.Open: {"Open", ""}, incidents.Investigating: {"The agent investigates", ""},
	incidents.AwaitingApproval: {"A change waits for an approval", "warn"}, incidents.Remediating: {"An approved change is being written", "warn"},
	incidents.Verifying: {"The change is written, and the checks run", ""}, incidents.Escalated: {"Needs a person", "error"},
	incidents.Resolved: {"Resolved", "ok"}, incidents.Merged: {"Merged into another incident", ""},
}

func stateOf(s incidents.State) mark {
	if m, ok := states[s]; ok {
		return m
	}
	return mark{string(s), ""}
}

// summary is an incident in a list.
type summary struct {
	ID, Title, Priority string
	State               mark
	Opened              time.Time
	Ended               bool
	Firing, Total       int
}

func summed(list []incidents.Record) (out []summary) {
	for _, i := range list {
		out = append(out, summary{i.ID, i.Title, i.Priority, stateOf(i.State), i.Opened, i.State.Ended(), i.Firing, i.Total})
	}
	return out
}

func (a *asker) list(f incidents.Filter) part[summary] {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return part[summary]{Note: no}
	}
	d, ok := a.r.incidents.get()
	if !ok {
		return part[summary]{Note: a.failed("incidents", nil)}
	}
	f.Limit = rows + 1
	list, err := d.List(a.ctx, f)
	if err != nil {
		return part[summary]{Note: a.failed("incidents", err)}
	}
	return cut(summed(list))
}

//kernelcheck:allow-var a table, which nothing writes
var pageWords = map[oncallproviders.Status]mark{
	oncallproviders.Pending:        {"The provider has not accepted the page yet", "warn"},
	oncallproviders.Sent:           {"Sent, and not acknowledged", "warn"},
	oncallproviders.Acked:          {"Acknowledged", "ok"},
	oncallproviders.Unacknowledged: {"Nobody answered, and nobody is asked any more", "error"},
	oncallproviders.Resolved:       {"The page is closed", ""},
	oncallproviders.Failed:         {"The page has failed: the provider did not confirm it, so call somebody", "error"},
}

type paged struct {
	Incident, Title, Priority, By string
	State                         mark
	Asked                         time.Time
	Ack                           bool // it waits, and the person may acknowledge it
}

// pagesOf returns the pages of one incident.
func (a *asker) pagesOf(id, title, priority string) ([]paged, string) {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return nil, no
	}
	d, ok := a.r.oncall.get()
	if !ok {
		return nil, a.failed("the pages", nil)
	}
	list, err := d.Pages(a.ctx, id)
	if err != nil {
		return nil, a.failed("the pages", err)
	}
	var out []paged
	for _, p := range list {
		state, ok := pageWords[p.Status]
		if !ok {
			state = mark{string(p.Status), ""}
		}
		waits := slices.Contains([]oncallproviders.Status{oncallproviders.Pending, oncallproviders.Sent, oncallproviders.Unacknowledged}, p.Status)
		out = append(out, paged{id, title, priority, p.AckedBy, state, p.Asked, waits && a.refused(tenants.IncidentsAct) == ""})
	}
	return out, ""
}

// waiting returns the pages of the open incidents that nobody acknowledged.
//
// ponytail: one question for each open incident of the list, rows at most; a read of the open pages at once
// joins oncallproviders when a tenant has so many.
func (a *asker) waiting(open part[summary]) part[paged] {
	if open.Note != "" {
		return part[paged]{Note: open.Note}
	}
	out := part[paged]{Capped: open.Capped}
	for _, i := range open.List {
		list, note := a.pagesOf(i.ID, i.Title, i.Priority)
		if note != "" {
			return part[paged]{Note: note}
		}
		for _, p := range list {
			if p.State != pageWords[oncallproviders.Acked] && p.State != pageWords[oncallproviders.Resolved] {
				out.List = append(out.List, p)
			}
		}
	}
	return out
}

// unpaged says why nobody is paged for an incident of the tenant, "" where a provider and a policy are bound.
func (a *asker) unpaged() string {
	if a.refused(tenants.IncidentsView) != "" {
		return "" // the section says so
	}
	d, ok := a.r.oncall.get()
	if !ok {
		return "Nobody can be paged now: the service that pages is not there."
	}
	names, err := d.Providers(a.ctx)
	bound, err2 := d.Bindings(a.ctx)
	switch err = errors.Join(err, err2); {
	case err != nil:
		return a.failed("the on-call providers", err)
	case len(names) == 0:
		return oncallproviders.SaysNoProvider + "."
	case len(bound) == 0:
		return oncallproviders.SaysNoPolicy + "."
	}
	return ""
}

type ticket struct {
	ID, Action, Targets, Requester, Warning string
	Tier, Quorum                            int
	Expires                                 time.Time
	State                                   mark
	Open                                    bool
}

// tickets are those in the state, or all for "".
func (a *asker) tickets(state approval.State) part[ticket] {
	if no := a.refused(tenants.ApprovalsRead); no != "" {
		return part[ticket]{Note: no}
	}
	d, ok := a.r.approval.get()
	if !ok {
		return part[ticket]{Note: a.failed("approvals", nil)}
	}
	list, err := d.List(a.ctx, state)
	if err != nil {
		return part[ticket]{Note: a.failed("approvals", err)}
	}
	var out []ticket
	names := map[[32]byte]string{}
	if len(list) > 0 {
		names = a.names()
	}
	for _, t := range list {
		targets := make([]string, len(t.Targets))
		for i, x := range t.Targets {
			targets[i] = x.String()
		}
		name := cmp.Or(names[t.Digest], t.ActionClass)
		if names[t.Digest] == "" && t.For.Kind == approval.ForChange { // the ticket does not tell the two apart
			name += ", or its rollback,"
		}
		out = append(out, ticket{t.ID, name, strings.Join(targets, ", "), t.Requester, t.Warning, t.Tier, t.Quorum, t.Expires, ticketState(t, a.r.clk.Now()), t.State == approval.Open && !t.Over(a.r.clk.Now())})
	}
	return cut(out)
}

type nowPage struct {
	Open    part[summary]
	Nobody  string // why nobody is paged, "" else
	Pages   part[paged]
	Tickets part[ticket]
	NoAck   string // who may acknowledge, where this person may not
}

func (r *row) now(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	open := a.list(incidents.Filter{Open: true})
	r.render(w, nethttp.StatusOK, "now", "page", a.frame("Now", "Now", nowPage{open, a.unpaged(), a.waiting(open), a.tickets(approval.Open), a.refused(tenants.IncidentsAct)}))
}

// incidentID is the form of the id of an incident. What has another one is no incident, and may be no text
// for a store.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var incidentID = regexp.MustCompile(`^[A-Za-z0-9-]{1,60}$`)

type listPage struct {
	Incidents part[summary]
	After     string // the id at which this list began, "" for the newest
	Older     string // the id after which the next one begins
}

func (r *row) list(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, after := r.asks(q), q.URL.Query().Get("after")
	if after != "" && !incidentID.MatchString(after) {
		after = ""
	}
	p := listPage{Incidents: a.list(incidents.Filter{After: after}), After: after}
	if p.Incidents.Capped {
		p.Older = p.Incidents.List[len(p.Incidents.List)-1].ID
	}
	r.render(w, nethttp.StatusOK, "incidents", "page", a.frame("Incidents", "Incidents", p))
}

type alert struct {
	Name, Severity string
	Firing         bool
	Joined, Seen   time.Time
}

type evidence struct {
	Result, Shows, Tool, Operation, Query string
	Link, Host                            string // "" where the tool gave no web address
	Found                                 bool
	From, To                              time.Time
}

// away returns a link that a tool gave, and its host for the person to read before they go there.
func away(link string) (to, host string) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return "", ""
	}
	return u.String(), u.Host
}

// answer is what an investigation gave. Its texts are those of a model: escaped text, never markup.
type answer struct {
	Run                             string // the id of the investigation
	Summary, Cause, Text, Uncovered string
	SuspectID                       string
	Marks                           []string // what code says of the answer
	Ended                           time.Time
	Sure                            int // percent by the word of the agent, -1 for none
	FollowUps                       []string
	Evidence                        []evidence
	CutFollowUps, CutEvidence       bool
}

type run struct {
	State, Waits, Harness string
	Steps                 int
	Since                 time.Time
}

// marks says what each flag of an answer means.
func marks(x incidents.Run) (out []string) {
	for _, f := range x.Flags {
		switch {
		case f == incidents.Degraded:
			f = "This is no structured analysis: the answer does not have the form that was asked for, and stands here as it was given."
		case f == incidents.Incomplete && (x.StoppedBy == "" || x.StoppedBy == "done"):
			f = "The analysis is incomplete."
		case f == incidents.Incomplete:
			f = fmt.Sprintf("The analysis is incomplete: it was stopped by %s after %d steps.", x.StoppedBy, x.Steps)
		case f == incidents.Unresolved:
			f = "The cause is named as the model spelled it: no one entity goes by that name."
		default:
			f = "The answer is marked " + f + "."
		}
		out = append(out, f)
	}
	return out
}

//kernelcheck:allow-var a table, which nothing writes
var ends = map[incidents.RunState]string{incidents.RunFailed: "failed", incidents.RunDenied: "was denied", incidents.RunCancelled: "was cancelled"}

// found returns the newest answer of the runs that have ended, the newest first, and what there is to say of
// the last one, where that gave no answer: it takes the place of none. A digest stands where no run has an answer.
func found(ended []incidents.Run) (*answer, string) {
	if len(ended) == 0 {
		return nil, ""
	}
	at := slices.IndexFunc(ended, func(x incidents.Run) bool { return len(x.RCA) > 0 || x.Text != "" })
	if at < 0 {
		at = slices.IndexFunc(ended, func(x incidents.Run) bool { return x.Digest != "" })
	}
	says, last := "", ended[0]
	if at != 0 || last.State == incidents.RunFailed {
		says = "The last investigation " + cmp.Or(ends[last.State], "gave no answer")
		if last.Failure != "" {
			says += ": " + strings.TrimSuffix(last.Failure, ".")
		}
		says += "."
	}
	if at < 0 {
		return nil, says
	}
	if at > 0 {
		says += " What stands here is of an earlier one."
	}
	return answerOf(ended[at]), says
}

func answerOf(x incidents.Run) *answer {
	out := &answer{Run: x.ID, Uncovered: x.Uncovered(), Marks: marks(x), Ended: x.Ended, Sure: -1}
	var rca incidents.RCA
	err := json.Unmarshal(x.RCA, &rca)
	if err == nil && rca.SuspectListed {
		out.SuspectID = rca.SuspectChangeID
	}
	if err != nil || rca.Summary+rca.Cause == "" {
		out.Text = x.Answer()
		return out
	}
	out.Summary, out.Cause, out.FollowUps = rca.Summary, rca.Cause, rca.FollowUps
	out.CutFollowUps, out.CutEvidence = slices.Contains(rca.Cut, "followUps"), slices.Contains(rca.Cut, "evidence")
	if rca.Confidence != nil {
		out.Sure = int(*rca.Confidence*100 + 0.5)
	}
	for _, e := range rca.Evidence {
		to, host := away(e.Link)
		out.Evidence = append(out.Evidence, evidence{e.Result, e.Shows, e.Tool, e.Operation, e.Query, to, host, e.Found, e.From, e.To})
	}
	return out
}

type change struct {
	Note, ID                                                         string
	Action, Target, State, Requester, Reason, Verdict, Warning, Undo string
	Tier                                                             int
	Created, Updated                                                 time.Time
}

func (a *asker) change(id string) *change {
	if id == "" {
		return nil
	}
	if no := a.refused(tenants.IncidentsView); no != "" {
		return &change{ID: changeText(id), Note: no}
	}
	d, ok := a.r.changes.get()
	if !ok {
		return &change{ID: changeText(id), Note: a.failed("changes", nil)}
	}
	c, err := d.Get(a.ctx, id)
	switch {
	case errors.Is(err, changes.ErrUnknown):
		return &change{Note: "The ledger of changes has no entry " + changeText(id) + "."}
	case err != nil:
		return &change{ID: changeText(id), Note: a.failed("changes", err)}
	}
	undo := c.Plan.Rollback
	switch {
	case c.Plan.RollbackOf != "":
		undo = "" // that of the change which it undoes
	case undo == changes.Noop:
		undo = "Nothing undoes it"
	}
	return &change{ID: c.ID, Action: c.Plan.Name(), Target: c.Plan.Target.String(), State: strings.ReplaceAll(string(c.State), "_", " "), Requester: c.Requester,
		Reason: c.Reason, Verdict: string(c.Verdict), Warning: c.Plan.Warning(), Undo: undo, Tier: c.Tier, Created: c.Created, Updated: c.Updated}
}

type suspectChange struct {
	ID, Note, Name string
	State          mark
	Reported       *reportedChange
}

func (a *asker) suspect(id string) *suspectChange {
	out := &suspectChange{ID: changeText(id)}
	if no := a.refused(tenants.IncidentsView); no != "" {
		out.Note = no
		return out
	}
	d, ok := a.r.changes.get()
	if !ok {
		out.Note = a.failed("changes", nil)
		return out
	}
	c, reported, err := readChange(a.ctx, d, id)
	switch {
	case errors.Is(err, changes.ErrUnknown):
		out.Note = "The ledger of changes has no entry of this id."
	case err != nil:
		out.Note = a.failed("changes", err)
	case reported != nil:
		out.Reported = reported
	default:
		out.Name, out.State = c.Plan.Name()+" on "+where(c.Plan.Target), changeState(c)
	}
	return out
}

type line struct {
	At          time.Time
	Text, Actor string
}

type incidentPage struct {
	summary
	agentRead
	Into    string
	Answer  *answer
	Last    string // of the last investigation, where the answer is not of it
	Runs    []run  // that have not ended
	Alerts  []alert
	Change  *change
	Pages   part[paged]
	Acts    acts
	History part[line]
	After   int // the seq after which this part of the history begins, 0 for all of it
	Next    int // the one after which it goes on, 0 for no more

	Suspect     *suspectChange
	SameSuspect bool
}

func (r *row) incident(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	// The permission of the route is that of the main section, and it is asked again as any other.
	d, ok := theOne(a, w, tenants.IncidentsView, &r.incidents, "incidents")
	if !ok {
		return
	}
	rec, err := a.one(id)
	if err != nil {
		r.none(w, a, err, incidents.ErrNotFound, "There is no such incident.", "incidents")
		return
	}
	p := incidentPage{summary: summed([]incidents.Record{rec})[0], Into: rec.Into}
	var ended []incidents.Run
	for _, x := range rec.Runs { // the newest first
		if x.Over() {
			ended = append(ended, x)
			continue
		}
		p.Runs = append(p.Runs, run{string(x.State), x.Waits, x.Harness, x.Steps, x.Asked})
	}
	switch p.Answer, p.Last = found(ended); {
	case len(ended) > 0:
	case len(p.Runs) > 0:
		p.Last = "No investigation has ended yet."
	default:
		p.Last = "Nobody has asked for an investigation."
	}
	for _, m := range rec.Members {
		p.Alerts = append(p.Alerts, alert{m.Name, m.Severity, m.Firing, m.Joined, m.Seen})
	}
	p.Change = a.change(rec.Change)
	if p.Answer != nil && p.Answer.SuspectID != "" {
		id := p.Answer.SuspectID
		if id == rec.Change {
			p.SameSuspect = true
		} else {
			p.Suspect = a.suspect(id)
		}
	}
	p.agentRead = a.agent(rec, p.Answer, p.Last)
	p.Pages.List, p.Pages.Note = a.pagesOf(rec.ID, rec.Title, rec.Priority)
	p.Acts = a.acts(rec, p.Pages.List)
	after, _ := strconv.Atoi(q.URL.Query().Get("after"))
	p.After = max(after, 0)
	entries, err := d.Timeline(q.Context(), id, p.After)
	if err != nil {
		p.History.Note = a.failed("the history", err)
	}
	for _, e := range entries {
		p.History.List = append(p.History.List, line{e.At, e.Text, e.Actor})
	}
	if len(entries) >= lines {
		p.History.Capped, p.Next = true, slices.MaxFunc(entries, func(x, y incidents.Entry) int { return x.Seq - y.Seq }).Seq
	}
	r.render(w, nethttp.StatusOK, "incident", "page", a.frame(rec.Title, "Incidents", p))
}

// message is a page that says one thing: not found, or a service that does not answer.
func (r *row) message(w nethttp.ResponseWriter, a *asker, code int, title, says string) {
	f := a.frame(title, "", says)
	f.Watch = 0
	r.render(w, code, "message", "page", f)
}
