// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

const changesPath = "/ui/changes"

// changeID is the form of an id in either ledger, and ticketID that of approval.Ticket.ID.
//
//kernelcheck:allow-var compiled patterns, which nothing writes
var (
	changeID = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	ticketID = regexp.MustCompile(`^[a-z0-9]{1,40}$`)
)

// plan is what a change writes, for the page of the change and for that of its ticket.
type plan struct {
	Action, Where, Target, Executor, Found, Undo, Window string
	Says                                                 [][2]string
	Touches                                              []string
	Back                                                 bool // it is a rollback, whose plan is never made again
	Cut                                                  bool // a part of it is not shown, so nobody votes on it here
}

// longest bounds one text of a plan or of a ticket, in bytes. It holds approval.MaxSays, laid out.
const longest = 16 << 10

// deepest bounds the braces and brackets of a text that is laid out: each level indents every line below it, so
// a few KB of brackets would become many MB. A text with more stands as it was written.
const deepest = 500

// whole returns a text of a plan as a person can check it: an object of JSON on lines of its own, and a
// character that shows nothing, as one of no width, replaced. It reports whether the text was cut.
func whole(s string) (string, bool) {
	var b bytes.Buffer
	if strings.HasPrefix(s, "{") && strings.Count(s, "{")+strings.Count(s, "[") <= deepest && json.Indent(&b, []byte(s), "", "  ") == nil {
		s = b.String()
	}
	s = strings.Map(func(c rune) rune {
		if c == '\n' || c == '\t' || unicode.IsGraphic(c) {
			return c
		}
		return 0xfffd
	}, s)
	return clip(s, longest)
}

// where says a target in words. The page has the reference itself beside it.
func where(r entity.Ref) string {
	switch p := r.Parts(); r.Kind() {
	case entity.Cluster:
		return "Cluster " + p[0]
	case entity.Namespace:
		return "Cluster " + p[0] + ", namespace " + p[1]
	case entity.Workload:
		return "Cluster " + p[0] + ", namespace " + p[1] + ", " + strings.ToLower(p[2]) + " " + p[3]
	}
	return r.String()
}

func planOf(p changes.Plan) *plan {
	out := &plan{Action: p.Name(), Where: where(p.Target), Target: p.Target.String(), Executor: p.Executor, Back: p.RollbackOf != ""}
	show := func(s string) string {
		s, cut := whole(s)
		out.Cut = out.Cut || cut
		return s
	}
	for _, x := range p.Says() {
		if x[0] != "undo" && x[1] != "" {
			out.Says = append(out.Says, [2]string{x[0], show(x[1])})
		}
	}
	switch {
	case p.RollbackOf != "":
		out.Undo = "This change undoes another one. Its plan names nothing that would undo it in turn."
	case p.Rollback == changes.Noop:
		out.Undo = "Nothing undoes it."
	default:
		out.Undo = show(p.Rollback)
	}
	if found := string(p.Resolved); found != "" && found != "{}" && found != "null" {
		out.Found = show(found)
	}
	for _, r := range p.Blast {
		out.Touches = append(out.Touches, r.String())
	}
	if touched := cut(out.Touches); touched.Capped {
		out.Touches, out.Cut = touched.List, true
	}
	if p.Window > 0 {
		out.Window = fmt.Sprintf("%g min", p.Window.Minutes())
	}
	return out
}

//kernelcheck:allow-var a table, which nothing writes
var changeStates = map[changes.State]mark{
	changes.Planned: {"Planned, and nobody is asked yet", "warn"}, changes.PendingApproval: {"Waits for an approval", "warn"},
	changes.Approved: {"Approved, and not written yet", ""}, changes.Applying: {"Is being written now", "warn"},
	changes.Applied: {"Written, and not checked yet", "warn"}, changes.Verifying: {"Written, and the checks run", "warn"},
	changes.Completed: {"Written, and the checks said nothing", "warn"},
	changes.Denied:    {"Denied, and not written", ""}, changes.Expired: {"Not approved in time, and not written", ""},
	changes.Uncertain: {"Uncertain: a person has to look", "error"}, changes.Failed: {"Failed", "error"},
	changes.RollingBack: {"Failed, and its rollback is approved", "error"}, changes.RolledBack: {"Undone by its rollback", "ok"},
}

// changeState is a word for where a change stands. One that is written is not a problem that is solved: the
// verdict of the checks says which of the two it is.
func changeState(c changes.Change) mark {
	switch {
	case c.State == changes.Completed && c.Verdict == changes.VerdictCleared:
		return mark{"Written, and the problem is gone", "ok"}
	case c.State == changes.Completed && c.Verdict == changes.VerdictStillPresent:
		return mark{"Written, and the problem is still there", "error"}
	}
	if m, ok := changeStates[c.State]; ok {
		return m
	}
	return mark{string(c.State), ""}
}

//kernelcheck:allow-var a table, which nothing writes
var reasons = map[string]string{
	changes.Unreadable:   "The checks could not read the target.",
	changes.ExecutorLost: "Nobody knows whether it was written: the call ended before its executor could say so.",
	changes.NoData:       "Nothing says whether the problem remains.",
	changes.Superseded:   "A later change wrote to the same target, which shows that one.",
}

// checked says what is known after the write.
func checked(c changes.Change) string {
	switch {
	case c.State == changes.Denied || c.State == changes.Expired:
		return "Nothing was written, so there is nothing to check."
	case !c.State.Wrote():
		return "Nothing is written yet, so nothing is checked."
	case c.State == changes.Applying:
		return "The write is under way."
	case c.State == changes.Applied || c.State == changes.Verifying:
		return "The checks look whether the problem is gone. Until they end, nobody knows."
	case c.Verdict == changes.VerdictCleared:
		return "The checks found that the problem is gone."
	case c.Verdict == changes.VerdictStillPresent:
		return "The write is there, and the problem that it was for is still there too."
	case c.Verdict == changes.VerdictFailed:
		return "The target does not show the write."
	case c.Verdict == changes.VerdictUncertain && c.Reason == changes.ExecutorLost: // no check ran
		return "Nothing was checked. A person has to look whether the write is on the target. Nothing is rolled back, and the write is not made again."
	case c.Verdict == changes.VerdictUncertain:
		return "The checks cannot tell what became of the write, so a person has to look at the target."
	}
	return "No check gave a verdict. A part of the write may be on the target, so look at it."
}

type changeRow struct {
	ID, Action, Where string
	State             mark
	Tier              int
	Created           time.Time
}

func changeRows(list []changes.Change) (out []changeRow) {
	for _, c := range list {
		out = append(out, changeRow{c.ID, c.Plan.Name(), where(c.Plan.Target), changeState(c), c.Tier, c.Created})
	}
	return out
}

type changesPage struct {
	Changes part[changeRow]
	Tickets bool // the person may read them
	After   string
	Older   string
}

// listed returns the changes that f names.
func (a *asker) listed(f changes.Filter) part[changeRow] {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return part[changeRow]{Note: no}
	}
	d, ok := a.r.changes.get()
	if !ok {
		return part[changeRow]{Note: a.failed("changes", nil)}
	}
	f.Limit = rows + 1
	list, err := d.List(a.ctx, f)
	switch {
	case errors.Is(err, changes.ErrUnknown):
		return part[changeRow]{Note: "The change at which this list would begin is not there."}
	case err != nil:
		return part[changeRow]{Note: a.failed("changes", err)}
	}
	return cut(changeRows(list))
}

func (r *row) changeList(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, after := r.asks(q), q.URL.Query().Get("after")
	if !changeID.MatchString(after) {
		after = ""
	}
	p := changesPage{Changes: a.listed(changes.Filter{After: after}), After: after, Tickets: a.refused(tenants.ApprovalsRead) == ""}
	if p.Changes.Capped {
		p.Older = p.Changes.List[len(p.Changes.List)-1].ID
	}
	r.render(w, nethttp.StatusOK, "changes", "page", a.frame("Changes", "Changes", p))
}

type changeTarget struct{ Where, Ref string }

type reportedChange struct {
	ID, Summary, Source, Outcome, Who string
	At                                time.Time
	Targets                           part[changeTarget]
}

// changeText keeps a sender's text on one line, with room for the application, revision and summary.
func changeText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Map(func(c rune) rune {
		if !unicode.IsGraphic(c) {
			return '\ufffd'
		}
		return c
	}, s)
	const most, ellipsis = 2 << 10, "…"
	if len(s) > most {
		s, _ = clip(s, most-len(ellipsis))
		s += ellipsis
	}
	return s
}

func reportedOf(c changes.Candidate) *reportedChange {
	out := &reportedChange{ID: changeText(c.ID), Summary: cmp.Or(changeText(c.Summary), "Reported change"),
		Source: cmp.Or(changeText(c.Source), "Not known"), Outcome: cmp.Or(changeText(c.Outcome), "Not known"), Who: "Not known", At: c.Start}
	if c.Actor == changes.Automation {
		out.Who = "A controller or pipeline of the site"
	}
	targets := cut(c.Targets)
	out.Targets.Capped = targets.Capped
	for _, ref := range targets.List {
		out.Targets.List = append(out.Targets.List, changeTarget{changeText(where(ref)), changeText(ref.String())})
	}
	return out
}

// readChange looks in the ledger of reported changes only when the first ledger does not know the id.
func readChange(ctx context.Context, d changes.Changes, id string) (changes.Change, *reportedChange, error) {
	if !changeID.MatchString(id) {
		return changes.Change{}, nil, changes.ErrUnknown
	}
	c, err := d.Get(ctx, id)
	if !errors.Is(err, changes.ErrUnknown) {
		return c, nil, err
	}
	x, err := d.Told(ctx, id)
	if err != nil {
		return changes.Change{}, nil, err
	}
	return changes.Change{}, reportedOf(x), nil
}

// because is the open incident that a change is for, with what the agent found.
type because struct {
	Note, ID, Title, Summary string
	Sure                     int // percent by the word of the agent, -1 for none
}

// because looks for the change among the newest open incidents.
func (a *asker) because(change string) *because {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return &because{Note: no}
	}
	d, ok := a.r.incidents.get()
	if !ok {
		return &because{Note: a.failed("incidents", nil)}
	}
	list, err := d.List(a.ctx, incidents.Filter{Open: true, Limit: rows})
	if err != nil {
		return &because{Note: a.failed("incidents", err)}
	}
	i := slices.IndexFunc(list, func(x incidents.Record) bool { return x.Change == change })
	switch {
	case i < 0 && len(list) >= rows:
		return &because{Note: fmt.Sprintf("None of the newest %d open incidents names this change. There may be more.", rows)}
	case i < 0:
		return &because{Note: "No open incident names this change."}
	}
	out := &because{ID: list[i].ID, Title: list[i].Title, Sure: -1}
	rec, err := d.Get(a.ctx, out.ID)
	if err != nil {
		out.Note = a.failed("incidents", err)
		return out
	}
	var ended []incidents.Run
	for _, x := range rec.Runs {
		if x.Over() {
			ended = append(ended, x)
		}
	}
	if got, _ := found(ended); got != nil && got.Summary != "" {
		out.Summary, out.Sure = got.Summary, got.Sure
	}
	return out
}

type changePage struct {
	ID, Title, Requester, Warning, Reason, Checked string
	State                                          mark
	Tier                                           int
	Created, Updated                               time.Time
	Plan                                           *plan
	Ref, Detail                                    string // of the receipt
	Receipt                                        bool
	Undoes                                         string // the id of the change that this one is the rollback of
	Undone                                         part[changeRow]
	Ticket, NoTicket                               string // the open one that it waits on, or why none is named
	Waits                                          bool
	For                                            *because
}

func (r *row) change(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	d, ok := theOne(a, w, tenants.IncidentsView, &r.changes, "changes")
	if !ok {
		return
	}
	c, reported, err := readChange(a.ctx, d, id)
	if err != nil {
		r.none(w, a, err, changes.ErrUnknown, "There is no such change.", "changes")
		return
	}
	if reported != nil {
		r.render(w, nethttp.StatusOK, "change-reported", "page", a.frame(reported.Summary, "Changes", reported))
		return
	}
	p := changePage{ID: c.ID, Requester: c.Requester, Warning: c.Plan.Warning(), Reason: cmp.Or(reasons[c.Reason], c.Reason), Checked: checked(c), State: changeState(c), Tier: c.Tier,
		Created: c.Created, Updated: c.Updated, Plan: planOf(c.Plan), Undoes: c.Plan.RollbackOf, For: a.because(c.ID)}
	p.Title = p.Plan.Action
	if c.Receipt != nil {
		p.Receipt, p.Ref, p.Detail = true, c.Receipt.Ref, c.Receipt.Detail
	}
	if p.Undoes == "" && c.State.Wrote() {
		p.Undone = a.listed(changes.Filter{RollbackOf: c.ID})
	}
	if p.Waits = c.State == changes.Planned || c.State == changes.PendingApproval; p.Waits {
		p.Ticket, p.NoTicket = a.ticketFor(c)
	}
	r.render(w, nethttp.StatusOK, "change", "page", a.frame(fmt.Sprintf("%s on %s", p.Title, p.Plan.Target), "Changes", p))
}

// waitsOn reports whether c is one that t stands for: it has the plan and the requester of the ticket.
func waitsOn(c changes.Change, t approval.Ticket) bool {
	return c.Plan.Digest() == t.Digest && c.Requester == t.Requester
}

// ticketFor returns the open ticket that c waits on, or why the page names none.
func (a *asker) ticketFor(c changes.Change) (id, note string) {
	if no := a.refused(tenants.ApprovalsRead); no != "" {
		return "", "Its ticket: " + no
	}
	d, ok := a.r.approval.get()
	if !ok {
		return "", a.failed("approvals", nil)
	}
	list, err := d.List(a.ctx, approval.Open)
	if err != nil {
		return "", a.failed("approvals", err)
	}
	if i := slices.IndexFunc(list, func(t approval.Ticket) bool { return waitsOn(c, t) }); i >= 0 {
		return list[i].ID, ""
	}
	return "", "It has no open ticket now: the platform is about to ask for one, or has not heard yet how the last one ended."
}
