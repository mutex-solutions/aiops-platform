// SPDX-License-Identifier: Apache-2.0

// Package commandchange is the row command-change of aiopsctl: the commands by which a person asks for a
// change and decides on one without a chat (09-c3-estate-and-troubleshooting.md section 9.3; ADR-066, the
// addition on the commands): change request, list and show over /v1/changes, and approvals list, show,
// approve and deny over /v1/approvals. Each calls the site as the caller that its token names. It checks no
// rule of the floor: the site knows who may ask and who may vote.
//
// This file holds the row and its commands, and internal/site the call.
package commandchange

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/plugins/command-change/internal/site"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-change"

// Config is where the site is and who asks, for a profile whose operator does not say it in the
// environment (AIOPS_API_URL, AIOPS_API_TOKEN), which goes first.
type Config struct {
	// URL is the base address of the public listener of the site: https, or http on this host.
	URL string `json:"url"`
	// TokenFile is the absolute path of the file that holds the token of the person, read at each call.
	TokenFile string `json:"tokenFile" title:"API token file" description:"Absolute path of the file containing the caller's API token, read for each call." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if cfg.TokenFile != "" && !filepath.IsAbs(cfg.TokenFile) {
			return errors.New("command-change: tokenFile is no absolute path")
		}
		if cfg.URL == "" {
			return nil
		}
		if _, err := signin.Address(cfg.URL); err != nil {
			return fmt.Errorf("command-change: url: %w", err)
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := commands.Key.Of(c)
		for _, x := range specs() {
			if err := r.Register(c, x.spec, command{site.Client{Site: signin.Site{Dial: dialer.Key.Of(c), URL: cfg.URL, TokenFile: cfg.TokenFile}}, x.run}); err != nil {
				return err
			}
		}
		return nil
	},
})

type entry struct {
	spec commands.Spec
	run  func(context.Context, site.Client, commands.Invocation) error
}

// planChars is how much of the digest of a plan a person copies: 48 bits, against a slip and not against
// somebody who makes plans, since the vote carries the whole of it.
const planChars = 12

func specs() []entry {
	text := func(name, value, preset, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Default: preset, Usage: usage}
	}
	one := func(group, verb, arg, summary string, flags ...commands.Flag) commands.Spec {
		return commands.Spec{Path: []string{group, verb}, Summary: summary, Args: []string{"<" + arg + ">"}, Min: 1, Max: 1, Flags: flags}
	}
	target := text("target", "<entity>", "", "what to change, such as workload:prod/shop/Deployment/web")
	plan := text("plan", "<digest>", "", fmt.Sprintf("the first %d characters or more of the digest that approvals show prints, so that the vote is on the plan that you read", planChars))
	target.Required, plan.Required = true, true
	return []entry{
		{one("change", "request", "action", "Ask for an action on a target. Somebody else has to approve it before anything is written.", target,
			text("params", "<json>", "{}", `the parameters of the action, such as {"replicas": 3}`),
			text("executor", "<name>", "kubernetes", "the executor whose action it is")), request},
		{commands.Spec{Path: []string{"change", "list"}, Summary: "List the changes, the newest first.", Flags: []commands.Flag{
			text("state", "<state>", "", "list those in this state alone, such as pending_approval or failed"),
			text("limit", "<n>", "100", "how many at the most"),
		}}, list},
		{one("change", "show", "change", "Show a change with its plan and what became of it."), show},
		{commands.Spec{Path: []string{"approvals", "list"}, Summary: "List the approvals that wait for a vote, the newest first.", Flags: []commands.Flag{
			{Name: "all", Kind: commands.Bool, Usage: "list those that have ended too"},
		}}, waiting},
		{one("approvals", "show", "approval", "Show what an approval is for: its plan, its warning and the votes."), ticketOf},
		{one("approvals", "approve", "approval", "Approve a plan. Who asked for it has no vote.", plan), approve},
		{one("approvals", "deny", "approval", "Deny a plan, which ends its approval."), deny},
	}
}

type command struct {
	client site.Client
	run    func(context.Context, site.Client, commands.Invocation) error
}

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.run(ctx, x.client, inv)
}

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{commands.ErrUsage}, a...)...)
}

// change is an entry of /v1/changes.
type change struct {
	ID, Reason, Requester, Digest, Warning string
	State                                  changes.State
	Verdict                                changes.Verdict
	Tier                                   int
	Plan                                   changes.Plan
	Receipt                                *struct{ Ref, Detail string }
	Created, Updated                       time.Time
	Source, App, Revision, Outcome         string
	Actor, Summary                         string
	Targets                                []entity.Ref
	At                                     time.Time
}

// ticket is one of /v1/approvals.
type ticket struct {
	ID, Digest, ActionClass, Requester, Reason, Warning string
	Targets                                             []entity.Ref
	Tier, Quorum                                        int
	State                                               approval.State
	Decisions                                           []struct {
		Subject, Source string
		Vote            approval.Vote
		Void            bool
		At              time.Time
	}
	Expires time.Time
}

func request(ctx context.Context, c site.Client, inv commands.Invocation) error {
	target, err := entity.Parse(inv.Value("target"))
	if err != nil {
		return usage("--target %q is no entity: %v", inv.Value("target"), err)
	}
	var params map[string]any
	if json.Unmarshal([]byte(inv.Value("params")), &params) != nil || params == nil {
		return usage("--params is no JSON object")
	}
	var made change
	if err := c.Call(ctx, inv, http.MethodPost, "/changes", nil, map[string]any{"executor": inv.Value("executor"), "action": inv.Args[0], "target": target, "params": json.RawMessage(inv.Value("params"))}, &made); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(inv.Out, plain(made.ID)); err != nil {
		return err
	}
	says := "the change is asked for and waits for its approval: aiopsctl approvals list"
	if !slices.Contains([]changes.State{changes.Planned, changes.PendingApproval}, made.State) {
		says = "the change is " + words(string(made.State)) + ": " + made.Reason
	}
	if made.Warning != "" {
		says += "\nwarning: " + made.Warning
	}
	_, err = fmt.Fprintln(inv.Err, plain(says))
	return err
}

func list(ctx context.Context, c site.Client, inv commands.Invocation) error {
	limit, err := strconv.Atoi(inv.Value("limit"))
	if err != nil || limit < 1 {
		return usage("--limit %q is no number from 1", inv.Value("limit"))
	}
	state := changes.State(inv.Value("state"))
	if state != "" && !slices.Contains(changes.States(), state) {
		return usage("--state %q is none of %v", state, changes.States())
	}
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATE\tTIER\tCREATED\tACTION\tTARGET")
	var states []changes.State
	if state != "" {
		states = []changes.State{state}
	}
	if err := each(ctx, c, inv, states, limit, func(x change) bool {
		fmt.Fprintf(w, "%s\t%s\tL%d\t%s\t%s\t%s\n", plain(x.ID), plain(string(x.State)), x.Tier, when(x.Created), plain(x.Plan.Name()), plain(x.Plan.Target.String()))
		return true
	}); err != nil {
		return err
	}
	return w.Flush()
}

// page is how many changes the site gives at a time.
const page = 100

// each reads limit changes in the state at most, the newest first, until do returns false.
func each(ctx context.Context, c site.Client, inv commands.Invocation, states []changes.State, limit int, do func(change) bool) error {
	for after := ""; limit > 0; {
		size := min(limit, page)
		q := url.Values{"limit": {strconv.Itoa(size)}}
		if after != "" {
			q.Set("after", after)
		}
		for _, state := range states {
			q.Add("state", string(state))
		}
		var got struct{ Changes []change }
		if err := c.Call(ctx, inv, http.MethodGet, "/changes", q, nil, &got); err != nil {
			return err
		}
		for _, x := range got.Changes {
			if after = x.ID; !do(x) {
				return nil
			}
		}
		if limit -= len(got.Changes); len(got.Changes) < size {
			break
		}
	}
	return nil
}

// sheet is lines of a name and a value, without those that have none.
type sheet struct{ strings.Builder }

func (s *sheet) line(name, value string) {
	if value != "" {
		fmt.Fprintf(s, "%-11s %s\n", name, value)
	}
}

// plan writes what p does, which is what a vote is on.
func (s *sheet) plan(p changes.Plan) {
	for _, x := range p.Says() {
		s.line(x[0], x[1])
	}
	s.line("executor", p.Executor)
	s.line("found", string(p.Resolved))
}

func (s *sheet) print(inv commands.Invocation) error {
	_, err := fmt.Fprint(inv.Out, plain(s.String()))
	return err
}

func show(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var x change
	if err := c.Call(ctx, inv, http.MethodGet, "/changes/"+url.PathEscape(inv.Args[0]), nil, nil, &x); err != nil {
		return err
	}
	s := &sheet{}
	if strings.HasPrefix(x.ID, "ext-") {
		s.line("change", x.ID)
		s.line("source", x.Source)
		s.line("outcome", x.Outcome)
		s.line("app", x.App)
		s.line("revision", x.Revision)
		if !x.At.IsZero() {
			s.line("at", when(x.At))
		}
		for _, r := range x.Targets {
			s.line("target", r.String())
		}
		s.line("actor", x.Actor)
		s.line("summary", x.Summary)
		return s.print(inv)
	}
	fmt.Fprintf(s, "%s on %s\n\n", x.Plan.Name(), x.Plan.Target)
	s.line("change", x.ID)
	s.line("state", words(string(x.State))+", since "+when(x.Updated))
	s.line("verdict", words(string(x.Verdict)))
	s.line("reason", x.Reason)
	if x.Receipt != nil {
		s.line("written", strings.TrimSpace(x.Receipt.Ref+" "+x.Receipt.Detail))
	}
	s.line("tier", fmt.Sprintf("L%d", x.Tier))
	s.line("asked by", x.Requester)
	s.line("asked", when(x.Created))
	s.line("warning", x.Warning)
	s.plan(x.Plan)
	for _, r := range x.Plan.Blast {
		s.line("touches", r.String())
	}
	s.line("plan", x.Digest)
	return s.print(inv)
}

func waiting(ctx context.Context, c site.Client, inv commands.Invocation) error {
	q := url.Values{"state": {string(approval.Open)}}
	if inv.Bool("all") {
		q = nil
	}
	var got struct{ Approvals []ticket }
	if err := c.Call(ctx, inv, http.MethodGet, "/approvals", q, nil, &got); err != nil {
		return err
	}
	// A ticket has the action of its plan alone, and that of a rollback is the one that it undoes.
	name := map[string]string{}
	if slices.ContainsFunc(got.Approvals, func(t ticket) bool { return t.State == approval.Open }) {
		if err := each(ctx, c, inv, []changes.State{changes.Planned, changes.PendingApproval, changes.Approved}, 1000, func(x change) bool {
			d := x.Plan.Digest()
			name[hex.EncodeToString(d[:])] = x.Plan.Name()
			return true
		}); err != nil {
			fmt.Fprintln(inv.Err, plain("which of them undo a change is not known, since the changes cannot be read: "+err.Error()))
		}
	}
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tACTION\tTARGET\tTIER\tSTATE\tUNTIL\tASKED BY")
	for _, t := range got.Approvals {
		target := ""
		if len(t.Targets) > 0 {
			target = t.Targets[0].String()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\tL%d\t%s\t%s\t%s\n", plain(t.ID), plain(cmp.Or(name[t.Digest], t.ActionClass)), plain(target), t.Tier, plain(string(t.State)), when(t.Expires), plain(t.Requester))
	}
	return w.Flush()
}

// at is the path of an approval, whose id a person typed.
func at(inv commands.Invocation) string { return "/approvals/" + url.PathEscape(inv.Args[0]) }

func ticketOf(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var t ticket
	if err := c.Call(ctx, inv, http.MethodGet, at(inv), nil, nil, &t); err != nil {
		return err
	}
	s, name := &sheet{}, t.ActionClass
	for i, r := range t.Targets {
		if i > 0 {
			s.line("touches", r.String())
		}
	}
	s.line("approval", t.ID)
	s.line("state", string(t.State))
	s.line("reason", t.Reason)
	s.line("warning", t.Warning)
	s.line("asked by", t.Requester)
	yes := 0
	for _, d := range t.Decisions {
		said := string(d.Vote) + " by " + d.Subject + ", " + when(d.At)
		if d.Void {
			said += ", which does not count any more"
		} else if d.Vote == approval.VoteApprove {
			yes++
		}
		s.line("vote", said)
	}
	s.line("tier", fmt.Sprintf("L%d, with %d of %d approvals", t.Tier, yes, t.Quorum))
	// The ticket binds to the plan and does not hold it. The change that waits on it does.
	var states []changes.State
	most := page
	if t.State == approval.Open {
		states, most = []changes.State{changes.Planned, changes.PendingApproval, changes.Approved}, 1000
	}
	found := false
	err := each(ctx, c, inv, states, most, func(x change) bool {
		if digest := x.Plan.Digest(); hex.EncodeToString(digest[:]) != t.Digest { // computed here, and not taken from the answer
			return true
		}
		found, name = true, x.Plan.Name()
		s.line("change", x.ID)
		s.plan(x.Plan)
		return false
	})
	switch {
	case err != nil:
		s.line("plan", "not shown, since the changes cannot be read: "+err.Error())
	case !found:
		s.line("plan", "of no change that waits now")
	}
	s.line("digest", t.Digest)
	if t.State == approval.Open {
		s.line("until", when(t.Expires))
		if len(t.Digest) >= planChars {
			fmt.Fprintf(s, "\nTo decide:\n  aiopsctl approvals approve %s --plan %s\n  aiopsctl approvals deny %s\n", t.ID, t.Digest[:planChars], t.ID)
		}
	}
	if len(t.Targets) > 0 { // the plan says what the action is
		name += " on " + t.Targets[0].String() + "\n\n" + s.String()
		s = &sheet{}
		s.WriteString(name)
	}
	return s.print(inv)
}

func approve(ctx context.Context, c site.Client, inv commands.Invocation) error {
	read := strings.ToLower(inv.Value("plan"))
	if len(read) < planChars || strings.Trim(read, "0123456789abcdef") != "" {
		return usage("--plan %q is no digest of a plan: aiopsctl approvals show %s prints it", read, inv.Args[0])
	}
	return decide(ctx, c, inv, approval.VoteApprove, read)
}

func deny(ctx context.Context, c site.Client, inv commands.Invocation) error {
	return decide(ctx, c, inv, approval.VoteDeny, "")
}

// decide votes on the plan whose digest begins with read. The vote names the whole digest, so a plan that
// changes behind this check is refused by the site.
func decide(ctx context.Context, c site.Client, inv commands.Invocation, v approval.Vote, read string) error {
	var t ticket
	if err := c.Call(ctx, inv, http.MethodGet, at(inv), nil, nil, &t); err != nil {
		return err
	}
	if !strings.HasPrefix(t.Digest, read) {
		return fmt.Errorf("the approval %s is on another plan than %s: read it with aiopsctl approvals show %s", t.ID, read, t.ID)
	}
	if err := c.Call(ctx, inv, http.MethodPost, at(inv)+":decide", nil, map[string]string{"vote": string(v), "digest": t.Digest}, &t); err != nil {
		return err
	}
	says := "the approval " + t.ID + " is " + string(t.State)
	if t.State == approval.Open {
		says = fmt.Sprintf("your vote on %s counts, and more approvals are needed: %d in all", t.ID, t.Quorum)
	}
	if t.Reason != "" {
		says += ": " + t.Reason
	}
	_, err := fmt.Fprintln(inv.Err, plain(says))
	return err
}

func when(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

// plain is s for a terminal: a person, an executor or an object of a cluster gave parts of it.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '\uFFFD'
	}, s)
}
