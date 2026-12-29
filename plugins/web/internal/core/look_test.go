// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"testing"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Now and Site have sections of several permissions, so their route names the one that every role of people
// holds (ADR-072 decision 17).
func TestEveryRoleOfPeopleOpensTheSite(t *testing.T) {
	for _, r := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin} {
		if !r.Allows(tenants.FleetView) {
			t.Errorf("the role %s does not hold %s", r, tenants.FleetView)
		}
	}
}

func TestWhereADecisionStands(t *testing.T) {
	now := time.Date(2026, 12, 29, 3, 12, 4, 0, time.UTC)
	for name, c := range map[string]struct {
		standing compliance.Standing
		risk     compliance.Risk
		ends     time.Duration
		says     string
		over     bool
	}{
		"asked for":              {compliance.Requested, compliance.Accept, time.Hour, "Waits for a signature", false},
		"refused":                {compliance.Refused, compliance.Accept, time.Hour, "Refused", false},
		"never signed":           {compliance.Lapsed, compliance.Accept, time.Hour, "Nobody signed it in time", false},
		"accepted":               {compliance.Signed, compliance.Accept, time.Hour, "Signed: its finding is out of the score", false},
		"avoided":                {compliance.Signed, compliance.Avoid, time.Hour, "Signed: it changes nothing in the score", false},
		"accepted, at its end":   {compliance.Signed, compliance.Accept, 0, "Was signed, and holds no more", true},
		"accepted, and long ago": {compliance.Signed, compliance.Accept, -time.Hour, "Was signed, and holds no more", true},
	} {
		got := decided(compliance.Decision{Standing: c.standing, RiskRequest: compliance.RiskRequest{Risk: c.risk, Expires: now.Add(c.ends)}}, now)
		if got.State.Word != c.says || got.Over != c.over {
			t.Errorf("%s: %q, over %v; want %q, %v", name, got.State.Word, got.Over, c.says, c.over)
		}
	}
}

func TestWhatAScoreDoesNotKnow(t *testing.T) {
	controls := part[controlRow]{List: []controlRow{{Unknown: true}, {}, {}}}
	fresh := []compliance.Source{{Cluster: "prod"}}
	for name, c := range map[string]struct {
		score    compliance.Score
		controls part[controlRow]
		want     []string
	}{
		"nothing to say":     {compliance.Score{Sources: fresh}, part[controlRow]{List: []controlRow{{}}}, nil},
		"no scanner":         {compliance.Score{}, controls, []string{"1 of 3", "No scanner"}},
		"old, with accepted": {compliance.Score{Sources: fresh, Stale: true, Accepted: 2}, controls, []string{"1 of 3", "accepted their risk: 2", "may be old"}},
		"controls away":      {compliance.Score{Sources: fresh}, part[controlRow]{Note: "x"}, []string{"cannot be read now"}},
	} {
		got := scored(c.score, c.controls).Unknown
		if len(got) != len(c.want) {
			t.Errorf("%s: %q; want %q", name, got, c.want)
			continue
		}
		for i := range got {
			if !strings.Contains(got[i], c.want[i]) {
				t.Errorf("%s: %q; want %q", name, got[i], c.want[i])
			}
		}
	}
}

func TestHowAPluginIs(t *testing.T) {
	for name, c := range map[string]struct {
		row  plugininventory.Row
		says string
		well bool
	}{
		"on":              {plugininventory.Row{State: kernel.Active}, "On", true},
		"on and well":     {plugininventory.Row{State: kernel.Active, Health: health.OK}, "On", true},
		"on and degraded": {plugininventory.Row{State: kernel.Active, Health: health.Degraded}, "On, with less than it should have", false},
		"on and failed":   {plugininventory.Row{State: kernel.Active, Health: health.Failed}, "On, and does not do its work", false},
		"failed":          {plugininventory.Row{State: kernel.Failed, WaitsFor: []string{"sql"}}, "Failed", false},
		"waits":           {plugininventory.Row{State: kernel.Pending, WaitsFor: []string{"kv", "sql"}}, "Waits for kv, sql", false},
		"loads":           {plugininventory.Row{State: kernel.Loading}, "Not on: loading", false},
	} {
		if got, well := ran(c.row); got.Word != c.says || well != c.well {
			t.Errorf("%s: %q, %v; want %q, %v", name, got.Word, well, c.says, c.well)
		}
	}
}
