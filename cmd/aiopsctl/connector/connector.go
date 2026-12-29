// SPDX-License-Identifier: Apache-2.0

// Package connector is the connector scenario (00-decisions.md section 6.2; 07-c4-plugin-sdk.md section
// 8.4; ADR-047 decision 84): one script, the same for every vendor, that proves a connector pack by
// replay on the profile aiops-only. A recorded alert becomes one incident on the entity that the pack
// expects, the first message of the investigation lists the signals that are bound, the default harness
// makes one successful call on each tool that the pack offers, and the recorded resolve clears it all.
//
// It runs in aiopsctl, as step 8 of plugin check, with no container runtime: the module table of aiopsctl
// is that of the server, so the scenario boots the shipped profile in this process, on a throwaway home
// and database, with the pack as install keeps it. What the pack would reach is replayed from its
// fixtures, and the dialer of the site refuses every address but those of this host.
//
// This file has the script, site.go the throwaway site, fixture.go what is read of the pack and what
// replays it, and record.go the recorder.
package connector

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/serve"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The scenario as an attestation names it. It has one half (00-decisions.md section 6.2). A change of
// what the script asks for raises the version.
const (
	Name    = "connector"
	Version = "1"
	Half    = "kernel"
)

// Profile is the shipped profile that the scenario runs on.
const Profile = "aiops-only"

// bound is how long the site may take for one step of the script, the first boot included.
const bound = 2 * time.Minute

// patience is bound, or what the request says for the steps of the script.
func (q Request) patience() time.Duration { return cmp.Or(q.Patience, bound) }

// Request is what one run of the scenario takes.
type Request struct {
	// Dir is the directory of a pack. One with fixtures/ and no plugin.yaml is a recording for the
	// default pack, whose rows the profile has already.
	Dir string
	// DSN is the PostgreSQL server on which the site gets a throwaway database, "" for the embedded
	// engine of sqlfake.
	DSN string
	// Site is the server that this binary is: its module table, manifest and shipped files.
	Site serve.Distribution
	// Patience is how long one step of the script may take, 0 for two minutes. The boot has those always.
	Patience time.Duration
	// Progress gets the output of the server where a step fails.
	Progress io.Writer
}

// Run runs the script and reports each thing that is not as it has to be, one line each, the first of
// which ends the script where the rest would only repeat it. The error is for a run that cannot be made.
func Run(ctx context.Context, q Request) (launch.ScenarioReport, error) {
	r := launch.ScenarioReport{Name: Name, Version: Version, Halves: []string{Half}}
	p, faults := read(q.Dir)
	if len(faults) > 0 {
		r.Failures = faults
		return r, nil
	}
	s, err := start(ctx, q, p)
	if err != nil {
		return r, err
	}
	fails := play(ctx, s, p, q.patience())
	fails = append(fails, s.far.missed()...)
	if err := ctx.Err(); err != nil {
		return r, errors.Join(err, s.end())
	}
	if len(fails) > 0 && q.Progress != nil {
		fmt.Fprintf(q.Progress, "connector scenario: the output of the server:\n%s", s.out)
	}
	if err := s.end(); err != nil {
		fails = append(fails, err.Error())
	}
	if len(fails) == 0 && q.Progress != nil && s.published {
		fmt.Fprintf(q.Progress, "connector scenario: replay passed for %s\n", p.id)
	}
	r.Failures = fails
	return r, nil
}

// play is the script.
func play(ctx context.Context, s *site, p *pack, patience time.Duration) (fails []string) {
	fail := func(step, format string, a ...any) []string {
		fails = append(fails, step+": "+fmt.Sprintf(format, a...))
		return fails
	}
	if err := s.ready(ctx, p); err != nil {
		return fail("site", "%v", err)
	}
	s.patience = patience
	token, err := s.sender(ctx)
	if err != nil {
		return fail("site", "%v", err)
	}

	// The alert opens one incident, on the entity that the pack expects, and nobody is paged.
	if err := s.post(ctx, p.path, token, p.firing); err != nil {
		return fail("alert", "%v", err)
	}
	var in incidents.Record
	if err := s.until(ctx, func() error {
		all, err := s.incidents(ctx)
		if err == nil && len(all) == 0 {
			err = errors.New("the recorded alert opens no incident")
		}
		if err == nil {
			in = all[0]
		}
		return err
	}); err != nil {
		return fail("alert", "%v; %s", err, s.refused(ctx))
	}
	if in.Key.String() != p.script.Entity {
		return fail("alert", "the incident is on %s, and scenario.yaml expects %s", in.Key, p.script.Entity)
	}
	if err := s.until(ctx, func() error {
		lines, err := s.timeline(ctx, in.ID)
		if err == nil && in.Priority <= oncallproviders.DefaultPriority && !slices.ContainsFunc(lines, func(e incidents.Entry) bool { return e.Text == oncallproviders.SaysNoProvider }) {
			err = fmt.Errorf("the timeline does not say %q", oncallproviders.SaysNoProvider)
		}
		return err
	}); err != nil {
		fail("alert", "%v", err)
	}

	// The default harness investigates it, with the turns of the cassette.
	if in.Policy != "automatic" { // a person asks, as one would for such an alert
		if err := s.ask(ctx, "POST /v1/incidents/"+in.ID+":investigate", nil, http.StatusAccepted, nil); err != nil {
			return fail("tools", "%v", err)
		}
	}
	var run incidents.Run
	if err := s.until(ctx, func() error {
		err := s.ask(ctx, "GET /v1/incidents/"+in.ID, nil, http.StatusOK, &in)
		switch {
		case err != nil:
		case len(in.Runs) == 0:
			err = errors.New("no investigation of the incident starts")
		case !in.Runs[0].Over():
			err = fmt.Errorf("the investigation is %s %s", in.Runs[0].State, in.Runs[0].Waits)
		default:
			run = in.Runs[0]
		}
		return err
	}); err != nil {
		return fail("tools", "%v", err)
	}
	first, steps, err := s.transcript(ctx)
	if err != nil {
		return fail("tools", "%v", err)
	}
	said := map[string]bool{}
	for _, m := range footer.FindAllStringSubmatch(first, -1) {
		said[m[1]] = true
	}
	if got, want := slices.Sorted(maps.Keys(said)), slices.Sorted(slices.Values(p.script.Signals)); !slices.Equal(got, want) {
		fail("first message", "it lists the signals %q as bound, and scenario.yaml expects %q", got, want)
	}
	for _, r := range p.rows { // the runbook with the queries for change evidence, by the name that a tool reads it by
		if name := p.runbook(r); name != "" && in.Key.Kind() == entity.Host && r.Config["signal"] == string(tools.Logs) && !strings.Contains(first, "host runbook: "+p.id+"/"+name) {
			fail("first message", "the first message names no host runbook %s/%s, which the row %s has", p.id, name, r.ID)
		}
	}
	asked, called, bad := map[string]string{}, map[string]bool{}, map[string]string{}
	for _, w := range steps {
		if w.ToolCall != nil {
			asked[w.ToolCall.ID] = w.ToolCall.Name
		}
		if t := w.ToolResult; t != nil && t.Status == tools.OK {
			called[t.Tool] = true
		} else if t != nil {
			bad[asked[t.CallID]] = fmt.Sprintf(": it is %s: %s", cmp.Or(string(t.Status), "refused"), cmp.Or(t.Body, t.Seen))
		}
	}
	for _, name := range p.offered() {
		if !called[name] {
			fail("tools", "the harness made no successful call of %s%s", name, bad[name])
		}
		delete(bad, name)
	}
	for _, name := range slices.Sorted(maps.Keys(bad)) { // the turns of the model name a tool that nobody offers
		fail("tools", "the harness calls %s, which the pack does not offer%s", name, bad[name])
	}
	most := harnesses.BudgetOf(tenants.Limits{}, "incident", harnesses.Investigate)
	if run.State != incidents.RunComplete || run.Harness != "harness-native" {
		why := run.Failure
		switch harnesses.StoppedBy(run.StoppedBy) {
		case harnesses.ContextTokens:
			why = "the answers of one turn are more than the model takes at once: ask for less in scenario.yaml, or for fewer in one turn of " + CassetteFile
		case harnesses.ToolCalls, harnesses.Steps:
			why = fmt.Sprintf("a run makes %d calls and %d turns at the most: offer fewer tools, or ask each once", most.ToolCalls, most.Steps)
		}
		fail("tools", "the investigation by %q ends as %s, stopped by %q: %s", run.Harness, run.State, run.StoppedBy, why)
	}

	// The resolve clears the alerts, and with them the incident.
	if err := s.post(ctx, p.path, token, p.resolved); err != nil {
		return fail("resolve", "%v", err)
	}
	if err := s.until(ctx, func() error {
		err := s.ask(ctx, "GET /v1/incidents/"+in.ID, nil, http.StatusOK, &in)
		if err == nil && (in.Firing > 0 || in.State != incidents.Resolved) {
			var on []string
			for _, a := range in.Members {
				if a.Firing {
					on = append(on, a.SourceID)
				}
			}
			err = fmt.Errorf("the recorded resolve leaves the incident %s, with the alerts %q still firing", in.State, on)
		}
		return err
	}); err != nil {
		return fail("resolve", "%v; %s", err, s.refused(ctx))
	}
	lines, err := s.timeline(ctx, in.ID)
	if err == nil && !slices.ContainsFunc(lines, func(e incidents.Entry) bool {
		return e.Kind == incidents.KindAlerts && strings.HasSuffix(e.Text, "cleared")
	}) {
		err = errors.New("the timeline does not say that the alerts cleared")
	}
	if err != nil {
		fail("resolve", "%v", err)
	}
	if all, err := s.incidents(ctx); err != nil || len(all) != 1 {
		fail("alert", "the two payloads make %d incidents, want one; %v", len(all), err)
	}
	return fails
}

// footer matches the lines of a first message that name a bound signal (ADR-030 decision 7).
var footer = regexp.MustCompile(`(?m)^signal ([a-z]+): `)

// transcript is the first message of the one investigation and its steps, from the tables of agent-runs:
// no route shows the first message, which is what a model was told.
func (s *site) transcript(ctx context.Context) (first string, steps []harnesses.Step, err error) {
	texts, err := s.column(ctx, "SELECT first_message FROM agent_runs.run")
	if err == nil && len(texts) != 1 {
		err = fmt.Errorf("the site made %d runs, want one", len(texts))
	}
	var rows []string
	if err == nil {
		rows, err = s.column(ctx, "SELECT step FROM agent_runs.run_step ORDER BY seq")
	}
	if err != nil {
		return "", nil, err
	}
	var blocks []harnesses.Block
	err = json.Unmarshal([]byte(texts[0]), &blocks)
	for _, b := range blocks {
		first += b.Text + "\n"
	}
	for _, row := range rows {
		var w harnesses.Step
		err = errors.Join(err, json.Unmarshal([]byte(row), &w))
		steps = append(steps, w)
	}
	return first, steps, err
}
