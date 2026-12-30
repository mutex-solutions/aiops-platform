// SPDX-License-Identifier: Apache-2.0

// Package commandincident is the row command-incident of aiopsctl: the commands by which a person sees
// the incidents of a site and acts on one (09-c3-estate-and-troubleshooting.md section 9.3; ADR-061
// decision 30): incident list, show, timeline, investigate, which also investigates again, ack,
// resolve, merge and rate. Each calls a route of /v1/incidents (casefile, and paging for ack) as the caller that its token names, so
// whatever a thread of a chat offers is there without one.
//
// This file holds the row and its commands, and internal/site the call.
package commandincident

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/mutex-solutions/aiops-platform/plugins/command-incident/internal/site"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-incident"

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
			return errors.New("command-incident: tokenFile is no absolute path")
		}
		if cfg.URL == "" {
			return nil
		}
		if _, err := signin.Address(cfg.URL); err != nil {
			return fmt.Errorf("command-incident: url: %w", err)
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

func specs() []entry {
	text := func(name, value, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Usage: usage}
	}
	one := func(verb, summary string, flags ...commands.Flag) commands.Spec {
		return commands.Spec{Path: []string{"incident", verb}, Summary: summary, Args: []string{"<incident>"}, Min: 1, Max: 1, Flags: flags}
	}
	into := text("into", "<incident>", "the open incident that gets the alerts")
	into.Required = true
	rate := one("rate", "Say whether the last answer on an incident helped, what fixed it, or both.", text("fix", "<text>", "what fixed the incident"))
	rate.Args, rate.Max = []string{"<incident>", "[helpful|wrong]"}, 2
	return []entry{
		{commands.Spec{Path: []string{"incident", "list"}, Summary: "List the open incidents, the newest first.", Flags: []commands.Flag{
			{Name: "all", Kind: commands.Bool, Usage: "list those that have ended too"},
			text("state", "<state>", "list those in this state alone, such as escalated or resolved"),
			{Name: "limit", Kind: commands.String, Value: "<n>", Default: "100", Usage: "how many at the most"},
		}}, list},
		{one("show", "Show an incident with its alerts and its last answer."), show},
		{one("timeline", "Print the timeline of an incident."), timeline},
		{one("investigate", "Have an incident investigated, or investigated again."), investigate},
		{one("ack", "Acknowledge the page of an incident, so that nobody more is asked."), ack},
		{one("resolve", "Resolve an incident.", text("fix", "<text>", "what fixed it, which is kept as feedback")), resolve},
		{one("merge", "End an incident and give its alerts to another one.", into), merge},
		{rate, rates},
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

// at is the path of an incident, whose id a person typed.
func at(inv commands.Invocation) string { return "/" + url.PathEscape(inv.Args[0]) }

func list(ctx context.Context, c site.Client, inv commands.Invocation) error {
	limit, err := strconv.Atoi(inv.Value("limit"))
	if err != nil || limit < 1 {
		return usage("--limit %q is no number from 1", inv.Value("limit"))
	}
	state := incidents.State(inv.Value("state"))
	if state != "" && !slices.Contains(incidents.States(), state) {
		return usage("--state %q is none of %v", state, incidents.States())
	}
	w := tabwriter.NewWriter(inv.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPRIORITY\tSTATE\tFIRING\tOPENED\tTITLE")
	for after := ""; limit > 0; {
		var page struct{ Incidents []incidents.Record }
		size := min(limit, 500)
		q := url.Values{"limit": {strconv.Itoa(size)}, "after": {after}, "state": {string(state)}}
		if !inv.Bool("all") && state == "" {
			q.Set("open", "true")
		}
		if err := c.Call(ctx, inv, "GET", "", q, nil, &page); err != nil {
			return err
		}
		for _, r := range page.Incidents {
			fmt.Fprintf(w, "%s\t%s\t%s\t%d of %d\t%s\t%s\n", plain(r.ID), plain(r.Priority), plain(string(r.State)), r.Firing, r.Total, when(r.Opened), plain(r.Title))
			after = r.ID
		}
		if limit -= len(page.Incidents); len(page.Incidents) < size {
			break
		}
	}
	return w.Flush()
}

func when(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// shown is how many alerts of an incident a person sees.
const shown = 20

func show(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var r incidents.Record
	if err := c.Call(ctx, inv, "GET", at(inv), nil, nil, &r); err != nil {
		return err
	}
	var b strings.Builder
	say := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	say("%s: %s", r.Priority, r.Title)
	if r.Summary != "" {
		say("%s", r.Summary)
	}
	say("")
	say("incident  %s", r.ID)
	say("key       %s", r.Key)
	say("state     %s", r.State)
	say("priority  %s, %s", r.Priority, r.Basis)
	say("opened    %s", when(r.Opened))
	if !r.Closed.IsZero() {
		say("ended     %s", when(r.Closed))
	}
	if r.Into != "" {
		say("merged    into %s", r.Into)
	}
	if r.Change != "" {
		say("change    %s", r.Change)
	}
	say("\nalerts, %d of %d fire", r.Firing, r.Total)
	for i, a := range r.Members {
		if i == shown {
			say("  and %d more", r.Total-shown)
			break
		}
		state := "over  "
		if a.Firing {
			state = "firing"
		}
		say("  %s  %s  %s", state, when(a.Joined), a.Name)
	}
	if len(r.Runs) > 0 {
		answer(say, r.Runs[0], func(id string) {
			suspectChange(ctx, c, inv, say, id)
		})
	}
	_, err := fmt.Fprint(inv.Out, plain(b.String()))
	return err
}

// answer says how the last investigation went, with what it does not know.
func answer(say func(string, ...any), run incidents.Run, suspect func(string)) {
	by := ""
	if run.By != "" {
		by = ", asked for by " + run.By
	}
	say("\ninvestigation %s is %s%s", run.ID, run.State, by)
	if run.Waits != "" {
		say("it waits: %s", run.Waits)
	}
	if len(run.Flags) > 0 {
		say("marked %s", strings.Join(run.Flags, ", "))
	}
	if !analysis(say, run, suspect) {
		if text := cmp.Or(run.Text, run.Digest, run.Failure); text != "" {
			say("\n%s", text)
		}
	}
	if line := run.Uncovered(); line != "" {
		say("\n%s\nTo investigate again: aiopsctl incident investigate <incident>", line)
	}
}

// analysis says what an answer in the form of the contract holds, and whether it is one: the text of such an
// answer is a JSON object, which is for programs.
func analysis(say func(string, ...any), run incidents.Run, suspect func(string)) bool {
	var a incidents.RCA
	if run.Contract != incidents.RCAv1 || slices.Contains(run.Flags, incidents.Degraded) || json.Unmarshal(run.RCA, &a) != nil || a.Summary+a.Cause == "" {
		return false
	}
	say("\n%s\n\ncause\n%s", a.Summary, cmp.Or(a.Cause, "not said"))
	on := a.Reference.String()
	if on == "" { // what the model wrote, where code found nothing by it
		on = a.RootCause.Kind
		for _, n := range a.RootCause.Names {
			on += " " + n.Label + "=" + n.Value
		}
	}
	say("\nroot cause  %s", cmp.Or(on, "unknown"))
	if a.SuspectListed {
		say("suspect     %s", a.SuspectChangeID)
		suspect(a.SuspectChangeID)
	}
	if a.Confidence != nil {
		say("confidence  %.2f, by the word of the model", *a.Confidence)
	}
	say("\nevidence, %d", len(a.Evidence))
	for _, e := range a.Evidence {
		from := "the run has no such result"
		if e.Found {
			from = e.Tool + ": " + cmp.Or(e.Query, e.Operation)
		}
		say("  [%s] %s\n      %s", e.Result, e.Shows, from)
	}
	if len(a.FollowUps) > 0 {
		say("\nnext\n  - %s", strings.Join(a.FollowUps, "\n  - "))
	}
	return true
}

func suspectChange(ctx context.Context, c site.Client, inv commands.Invocation, say func(string, ...any), id string) {
	if !strings.HasPrefix(id, "ext-") {
		return
	}
	var x struct {
		ID, Source, Outcome, App, Revision string
		Targets                            []entity.Ref
		At                                 time.Time
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Change(ctx, inv, id, &x); err != nil || x.ID != id {
		return
	}
	line := func(label, value string) {
		if value != "" {
			say("  %-9s %s", label, value)
		}
	}
	line("source", x.Source)
	line("outcome", x.Outcome)
	line("app", x.App)
	line("revision", x.Revision)
	if !x.At.IsZero() {
		line("at", when(x.At))
	}
	for _, r := range x.Targets {
		line("target", r.String())
	}
}

func timeline(ctx context.Context, c site.Client, inv commands.Invocation) error {
	for after := 0; ; {
		var page struct{ Entries []incidents.Entry }
		if err := c.Call(ctx, inv, "GET", at(inv)+"/timeline", url.Values{"after": {strconv.Itoa(after)}}, nil, &page); err != nil {
			return err
		}
		for _, e := range page.Entries {
			line := when(e.At) + "  " + e.Text
			if e.Rule != "" {
				line += " [" + e.Rule + "]"
			}
			if e.Actor != "" {
				line += " (" + e.Actor + ")"
			}
			if _, err := fmt.Fprintln(inv.Out, plain(line)); err != nil {
				return err
			}
		}
		if len(page.Entries) == 0 || page.Entries[len(page.Entries)-1].Seq <= after {
			return nil
		}
		after = page.Entries[len(page.Entries)-1].Seq
	}
}

func investigate(ctx context.Context, c site.Client, inv commands.Invocation) error {
	var run incidents.Run
	if err := c.Call(ctx, inv, "POST", at(inv)+":investigate", nil, nil, &run); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(inv.Out, plain(run.ID)); err != nil {
		return err
	}
	_, err := fmt.Fprintln(inv.Err, "the investigation waits for its turn; aiopsctl incident show has its answer")
	return err
}

// does makes a request that answers nothing, and says what was done.
func does(ctx context.Context, c site.Client, inv commands.Invocation, act string, in any, said string) error {
	if err := c.Call(ctx, inv, "POST", at(inv)+":"+act, nil, in, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintln(inv.Err, plain(said))
	return err
}

func ack(ctx context.Context, c site.Client, inv commands.Invocation) error {
	if err := c.Call(ctx, inv, "POST", at(inv)+"/ack", nil, nil, nil); err != nil {
		return err
	}
	_, err := fmt.Fprintln(inv.Err, plain("the page of the incident "+inv.Args[0]+" is acknowledged"))
	return err
}

func resolve(ctx context.Context, c site.Client, inv commands.Invocation) error {
	return does(ctx, c, inv, "resolve", map[string]string{"fix": inv.Value("fix")}, "the incident "+inv.Args[0]+" is resolved")
}

func merge(ctx context.Context, c site.Client, inv commands.Invocation) error {
	return does(ctx, c, inv, "merge", map[string]string{"into": inv.Value("into")}, "the incident "+inv.Args[0]+" is merged into "+inv.Value("into"))
}

func rates(ctx context.Context, c site.Client, inv commands.Invocation) error {
	f := incidents.Feedback{Fix: inv.Value("fix")}
	if len(inv.Args) > 1 {
		f.Rating = incidents.Rating(inv.Args[1])
	}
	if err := f.Check(); err != nil {
		return usage("%v", err)
	}
	return does(ctx, c, inv, "feedback", map[string]string{"rating": string(f.Rating), "fix": f.Fix}, "the feedback is on the timeline of "+inv.Args[0])
}

// plain is s for a terminal: a sender or a model wrote parts of it.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '\uFFFD'
	}, s)
}
