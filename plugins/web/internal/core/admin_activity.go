// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"crypto/rand"
	"errors"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const activityPath = "/ui/admin/activity"

type adminActSummary struct {
	Title, By, Path, Word, When string
	At                          time.Time
	Bad                         bool
}

type adminActsView struct {
	List        []adminActSummary
	Note, Older string
}

//kernelcheck:allow-var a table, which nothing writes
var actVerbs = map[string][4]string{
	pluginmanager.Install:   {"Installing ", " installed", " was not installed", "It was added with its rows switched off."},
	pluginmanager.Enable:    {"Switching on ", " switched on", " was not switched on", "The requested rows were switched on."},
	pluginmanager.Disable:   {"Switching off ", " switched off", " was not switched off", "The requested rows were switched off."},
	pluginmanager.Remove:    {"Removing ", " removed", " was not removed", "Its rows were removed. Its secrets and stored data were kept."},
	pluginmanager.Configure: {"Saving settings for ", ": settings saved", ": settings not saved", "The settings were saved."},
}

//kernelcheck:allow-var a table, which nothing writes
var actEnd = map[string]mark{
	"":                           {"In progress", ""},
	pluginmanager.EndPassed:      {"Done", "ok"},
	pluginmanager.EndRefused:     {"Refused before anything changed", "error"},
	pluginmanager.EndUndone:      {"Stopped and undone", "error"},
	pluginmanager.EndGit:         {"Git decides", "warn"},
	pluginmanager.EndUnknown:     {"Nobody can tell how it ended", "error"},
	pluginmanager.EndInterrupted: {"Interrupted", "warn"},
}

func summarizeAct(x pluginmanager.Act, now time.Time) adminActSummary {
	name := cmp.Or(x.Title, x.Target, strings.Join(x.Rows, ", "), "Plugin change")
	verb, title := actVerbs[x.Do], name
	switch x.End {
	case "":
		title = verb[0] + name
	case pluginmanager.EndPassed:
		title = name + verb[1]
	case pluginmanager.EndRefused, pluginmanager.EndUndone, pluginmanager.EndGit:
		title = name + verb[2]
	default:
		title = verb[0] + name + ": " + cmp.Or(actEnd[x.End].Word, "end not known")
	}
	p := adminActSummary{Title: title, By: x.By, At: x.At, When: x.At.UTC().Format("02 Jan"), Bad: x.End != "" && x.End != pluginmanager.EndPassed}
	if x.At.UTC().Truncate(24 * time.Hour).Equal(now.UTC().Truncate(24 * time.Hour)) {
		p.When = x.At.UTC().Format("15:04")
	}
	if validActID(x.ID) {
		p.Path = activityPath + "/" + x.ID
	}
	p.Word = cmp.Or(actEnd[x.End].Word, "End not known") + "."
	return p
}

func (a *asker) adminActs(next string, limit int) (adminActsView, int) {
	if no := a.refused(tenants.ManagePlugins); no != "" {
		return adminActsView{Note: no}, nethttp.StatusForbidden
	}
	d, ok := a.r.manager.get()
	if !ok {
		return adminActsView{Note: a.failed("activity", nil)}, nethttp.StatusServiceUnavailable
	}
	page, err := d.Acts(a.ctx, next)
	if err != nil {
		return adminActsView{Note: a.failed("activity", err)}, nethttp.StatusServiceUnavailable
	}
	p := adminActsView{Older: page.Next}
	for _, x := range page.Acts[:min(limit, len(page.Acts))] {
		p.List = append(p.List, summarizeAct(x, a.r.clk.Now()))
	}
	return p, nethttp.StatusOK
}

func (r *row) activityPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	p, code := a.adminActs(q.URL.Query().Get("next"), rows)
	r.render(w, code, "admin-activity", "page", a.frame("Activity", "Admin", p))
}

type actStep struct {
	Word    string
	At      time.Time
	Written bool
}

type actField struct{ Row, Path, Says string }

type adminActView struct {
	adminActSummary
	End, Cause, Do, Target, Version, Why, Says, Command, Result string
	Plugin, PluginName, Retry, Once, ID, SiteNote               string
	Rows, Restarted, Secrets, Fields                            []string
	Steps                                                       []actStep
	Wait, Ended                                                 time.Time
	State                                                       mark
	Blocked                                                     blockers
	Git                                                         []switchedOff
	Current                                                     []addedRowView
	Switch                                                      *switchForm
	Remote, Cluster                                             bool
	FieldErrors                                                 []actField
}

//kernelcheck:allow-var a table, which nothing writes
var actCauses = map[string]string{
	operations.StopUntrusted: "No key this site trusts for the plugin signed it. Ask the operator to name the publisher's key.",
	operations.StopGate:      "The plugin does not fit this site.",
	operations.StopRebuild:   "This plugin needs Go code that is not in the server's distribution. Ask the operator to build or use a distribution that has it.",
	operations.StopTaken:     "A catalogue of this site took this digest down. The site does not install it.",
	operations.StopInstalled: "A version of this plugin is already installed.",
	operations.StopKey:       "This plugin came by a different key. Ask the operator of the site about the change of key.",
	wire.CauseDenied:         "The site refuses a row, and with it the change.",
	wire.CauseVerdict:        "Something that ran did not come back in time.",
	wire.CauseRollback:       "The way back failed.",
	wire.CauseNotAdded:       "This site did not add the row, so no page switches it.",
	wire.CauseBusy:           "Another change was under way. Try again in a moment.",
	wire.CauseQueueFull:      "Other changes were under way. Try again in a moment.",
	wire.CauseUnreachable:    "The registry did not give the plugin to this site. " + namedRegistry,
	"config":                 "These settings did not pass the server's checks.",
}

func actSteps(x pluginmanager.Act) (steps []actStep, wait time.Time) {
	fetched := "Fetched the artifact"
	if u, err := url.Parse(x.Spec); err == nil && u.Scheme == "oci" && u.User == nil && u.Hostname() != "" {
		fetched = "Fetched from " + u.Host
	}
	words := map[string]string{pluginmanager.StageAsked: "The server recorded the request", operations.StageFetched: fetched,
		operations.StageVerified: "A key this site trusts signed it", operations.StageFits: "It fits this site", operations.StageWritten: "The files of the site changed",
		operations.StageSubmitted: "The server took the change", operations.StageRestored: "Everything was put back"}
	for _, s := range x.Stages {
		if s.Name == operations.StageSubmitted {
			wait = s.At
		}
		steps = append(steps, actStep{cmp.Or(words[s.Name], "The server recorded another step"), s.At, s.Name == operations.StageWritten})
	}
	return steps, wait
}

func (r *row) actPage(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id := r.asks(q), q.PathValue("id")
	if no := a.refused(tenants.ManagePlugins); no != "" {
		r.adminMessage(w, a, nethttp.StatusForbidden, "Activity", no)
		return
	}
	d, ok := r.manager.get()
	if !ok {
		r.adminMessage(w, a, nethttp.StatusServiceUnavailable, "Activity", a.failed("activity", nil))
		return
	}
	x, err := pluginmanager.Act{}, pluginmanager.ErrNoAct
	if validActID(id) {
		x, err = d.Act(a.ctx, id)
	}
	switch {
	case errors.Is(err, pluginmanager.ErrNoAct):
		r.adminMessage(w, a, nethttp.StatusNotFound, "Activity", "There is no such act.")
	case err != nil:
		r.adminMessage(w, a, nethttp.StatusServiceUnavailable, "Activity", a.failed("activity", err))
	default:
		site, _, note := a.adminSite()
		who, _ := identities.FromContext(a.ctx)
		p := r.actDetail(x, site)
		if who.Subject() == x.By && x.By != "" {
			p.By = "you"
		}
		p.ID, p.SiteNote = id, note
		f := a.frame(p.Title, "Admin", p)
		f.Part = "Activity"
		if x.End == "" {
			f.Watch = 2
		}
		r.render(w, nethttp.StatusOK, "admin-act", "page", f)
	}
}

func (r *row) actDetail(x pluginmanager.Act, site pluginmanager.Site) adminActView {
	p := adminActView{adminActSummary: summarizeAct(x, r.clk.Now()), End: x.End, Cause: x.Cause, Do: x.Do, Target: x.Target, Version: x.Version,
		Rows: x.Rows, Restarted: x.Restarted, Fields: x.Fields, Says: x.Says, Ended: x.Ended, State: actEnd[x.End], Cluster: r.cluster,
		Why: actCauses[x.Cause], Result: actVerbs[x.Do][3]}
	if x.Cause == "config" {
		p.FieldErrors, p.Says = actFieldErrors(x.Says), ""
	} else if x.Do == pluginmanager.Configure {
		p.Says = ""
	}
	if x.Do == pluginmanager.Configure && x.On {
		p.Result = "The settings were saved and the requested rows were switched on."
	}
	p.Steps, p.Wait = actSteps(x)
	if !r.cluster && x.Do != pluginmanager.Configure {
		p.Command = x.Command
	}
	if x.Undo != "" && x.End == pluginmanager.EndPassed {
		p.Once = rand.Text()
	}
	s := addedOf(site)
	p.Blocked = s.notices(x.Target, r.cluster)
	y, ok := s.added[x.Target]
	if !ok && x.Cause == "config" && len(x.Rows) != 0 {
		for _, added := range site.Added {
			if slices.ContainsFunc(added.Rows, func(row operations.AddedRow) bool { return row.ID == x.Rows[0] }) {
				y, ok = added, true
				break
			}
		}
	}
	if ok {
		m := publisherOf(y)
		p.Plugin, p.PluginName = addedPath(y.ID, y.Bundle), m.Title
		p.Remote, p.Secrets = m.Remote && !m.Started, m.Secrets
		for _, row := range y.Rows {
			state, _, _ := s.status(row, nil)
			p.Current = append(p.Current, addedRowView{ID: row.ID, State: state})
			layer := row.EnabledBy
			if x.Do == pluginmanager.Configure {
				layer = row.ConfigBy
			}
			if x.End == pluginmanager.EndGit && layer.Above() && (len(x.Rows) == 0 || slices.Contains(x.Rows, row.ID)) {
				where, file := layerPlace(layer)
				p.Git = append(p.Git, switchedOff{Row: row.ID, Where: where, File: file})
			}
		}
	}
	switch {
	case x.Do == pluginmanager.Install && x.Undoes == "" && validSpec(x.Spec) &&
		(x.End == pluginmanager.EndUndone || x.End == pluginmanager.EndRefused && (x.Cause == operations.StopGate || x.Cause == wire.CauseUnreachable)):
		p.Retry = addPath + "?" + url.Values{"spec": {x.Spec}}.Encode()
	case p.Plugin != "" && x.Do == pluginmanager.Configure && x.Undoes == "" && validActID(x.ID) && (x.End == pluginmanager.EndUndone || x.End == pluginmanager.EndRefused):
		p.Retry = settingsPath + "/" + y.ID + "?retry=" + x.ID
	case p.Plugin != "" && (x.Cause == "config" || x.Do == pluginmanager.Configure && x.End == pluginmanager.EndGit):
		p.Retry = p.Plugin + "#settings"
	case x.End != pluginmanager.EndUndone || x.Undoes != "" || p.Plugin == "":
	case x.Do == pluginmanager.Remove:
		p.Retry = removePath + "/" + x.Target
	case x.Do == pluginmanager.Enable || x.Do == pluginmanager.Disable:
		p.Switch = switchOf(x.Rows, x.Do == pluginmanager.Enable)
	}
	return p
}

func actFieldErrors(s string) (out []actField) {
	// Act keeps the text of FieldError rather than its map. This sentence contains no config values.
	before, rest, ok := strings.Cut(s, "the settings of ")
	if !ok || !strings.HasPrefix(before, "operations: usage:") {
		return nil
	}
	row, rest, ok := strings.Cut(rest, " do not hold: ")
	if !ok || row == "" {
		return nil
	}
	for line := range strings.SplitSeq(rest, "; ") {
		path, says, ok := strings.Cut(line, ": ")
		if !ok {
			out = append(out, actField{row, "", line})
		} else {
			out = append(out, actField{row, path, says})
		}
	}
	return out
}
