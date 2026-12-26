// SPDX-License-Identifier: Apache-2.0

// Package dashboards holds the content of the bundle aiops-dashboards to what it stands on: each file to
// the rules of a provisioned dashboard, each panel on what the kernel knows to the views that the shipped
// plugins show, on a real PostgreSQL and by the login that the dashboards have, and all of it, with the row
// annotator, to the pinned dashboard server itself (05-c3-pillars.md sections 5.8 and 7; 00-decisions.md
// section 2.1 row 8). The gateway queries of the panels on the signals are held to the closed list of
// ADR-053 by the exit of S7, which starts the four stores.
package dashboards

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const root = "../.."

type source struct{ Type, UID string }

type panel struct {
	ID          int
	Title       string
	Description string
	Type        string
	Datasource  source
	GridPos     struct{ X, Y, W, H int }
	Targets     []struct {
		RefID, Format string
		Datasource    source
		RawSQL        string `json:"rawSql"`
		Expr          string
	}
}

type board struct {
	file        string
	text        string
	UID, Title  string
	Description string
	Editable    bool
	Tags        []string
	Panels      []panel
	Templating  struct {
		List []struct {
			Name, Type string
			Datasource source
			Query      any
		}
	}
	Annotations struct {
		List []struct {
			Name       string
			Datasource source
			Target     struct {
				Type string
				Tags []string
			}
		}
	}
}

// boards reads the dashboards of the bundle, by uid.
func boards(t *testing.T) map[string]board {
	t.Helper()
	files, _ := filepath.Glob(root + "/dist/bundles/aiops-dashboards/dashboards/*.json")
	out := map[string]board{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d := board{file: filepath.Base(f), text: string(b)}
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("%s: %v", d.file, err)
		}
		if out[d.UID].file != "" {
			t.Errorf("%s and %s have one uid", d.file, out[d.UID].file)
		}
		out[d.UID] = d
	}
	return out
}

// There is a dashboard for the incidents, one incident, the changes, the findings and the fleet
// (00-decisions.md section 2.1 row 8). None is edited in the server, none has a panel over another one, a
// panel says what it shows, and a link leads to a dashboard and a variable that are there. A panel on the
// kernel names views alone.
func TestEachDashboardIsWhole(t *testing.T) {
	all := boards(t)
	for _, uid := range []string{"aiops-incidents", "aiops-incident", "aiops-changes", "aiops-findings", "aiops-fleet"} {
		if all[uid].file == "" {
			t.Errorf("there is no dashboard %s", uid)
		}
	}
	link := regexp.MustCompile(`/d/([a-z0-9-]+)(?:\?var-([a-z]+)=)?`)
	from := regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_."]+)`)
	view := regexp.MustCompile(`^(casefile|change_hub|compliance|fleet)\.[a-z_]+_view$`)
	leads := func(what, text string) {
		for _, m := range link.FindAllStringSubmatch(text, -1) {
			if to := all[m[1]]; to.file == "" || m[2] != "" && !strings.Contains(to.text, `"name": "`+m[2]+`"`) {
				t.Errorf("%s has a link to %s, which is not there", what, m[0])
			}
		}
	}
	manifest, err := os.ReadFile(root + "/plugins/annotator/plugin.yaml")
	if err != nil || len(link.FindAllString(string(manifest), -1)) != 2 {
		t.Fatalf("the links of the annotator: %v", err)
	}
	leads("the annotator", string(manifest))
	for _, d := range all {
		if d.Title == "" || d.Description == "" || d.Editable || !slices.Contains(d.Tags, "aiops") || len(d.Panels) == 0 {
			t.Errorf("%s lacks a title, a description, the tag or a panel, or may be edited", d.file)
		}
		if marks := len(d.Annotations.List); slices.ContainsFunc(d.Panels, func(p panel) bool { return p.Type == "timeseries" }) != (marks > 0) {
			t.Errorf("%s has %d kinds of annotations: its graphs show the incidents and the changes, and a dashboard with none has nowhere to", d.file, marks)
		}
		for _, a := range d.Annotations.List {
			if a.Datasource.UID != "-- Grafana --" || a.Target.Type != "tags" || !slices.Contains(a.Target.Tags, "aiops") {
				t.Errorf("%s: the annotations %s are not those of the annotator: %+v", d.file, a.Name, a)
			}
		}
		leads(d.file, d.text)
		// No text of a framework that may not ship is in a dashboard (08-profiles-roadmap-adrs.md L17).
		if m := regexp.MustCompile(`(?i)\b(cis|soc ?2|iso.?27001|pci)\b`).FindString(d.text); m != "" {
			t.Errorf("%s names %s", d.file, m)
		}
		for i, p := range d.Panels {
			if p.Title == "" || p.Description == "" || p.GridPos.X+p.GridPos.W > 24 || len(p.Targets) != 1 {
				t.Errorf("%s: the panel %d %q has no title, no description or no one query, or leaves the grid", d.file, p.ID, p.Title)
			}
			for _, o := range d.Panels[:i] {
				a, b := p.GridPos, o.GridPos
				if o.ID == p.ID || a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H {
					t.Errorf("%s: %q and %q have one id or one place", d.file, o.Title, p.Title)
				}
			}
		}
		for what, q := range d.queries() {
			names := from.FindAllStringSubmatch(regexp.MustCompile(`(?i)extract\([a-z]+ from`).ReplaceAllString(q, ""), -1)
			for _, m := range names {
				if !view.MatchString(m[1]) {
					t.Errorf("%s: %q reads %s, which is no view of a plugin", d.file, what, m[1])
				}
			}
			// The server cuts the arguments of a macro at each comma, inside a call too.
			if m := regexp.MustCompile(`\$__timeFilter\([^)]*,|\$__timeGroupAlias\([^(,]*\(`).FindString(q); m != "" {
				t.Errorf("%s: %q has the macro %s, which the server does not read as it is meant", d.file, what, m)
			}
			if len(names) == 0 {
				t.Errorf("%s: %q reads nothing", d.file, what)
			}
		}
	}
}

// queries are the queries of the dashboard on the kernel, by the panel or the variable.
func (d board) queries() map[string]string {
	out := map[string]string{}
	for _, p := range d.Panels {
		if p.Datasource.UID == "kernel" {
			out[p.Title] = p.Targets[0].RawSQL
		}
	}
	for _, v := range d.Templating.List {
		if v.Datasource.UID == "kernel" {
			out["$"+v.Name], _ = v.Query.(string)
		}
	}
	return out
}
