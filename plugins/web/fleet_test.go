// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// agents stands in for fleet, and answers for the tenant acme alone. It has no EffectiveConfigs: a page that asked
// for what an agent loaded would panic here.
type agents struct {
	fleet.Fleet
	list      []fleet.Agent
	revisions []fleet.Revision // of each pipeline, the newest first
	fail      error
	failPast  error // of the revisions alone
}

func (a *agents) Agents(ctx context.Context, q fleet.AgentQuery) (out []fleet.Agent, _ error) {
	for _, x := range a.list {
		if ofAcme(ctx) && (q.ID == "" || q.ID == x.ID) && x.ID > q.After && (q.Limit == 0 || len(out) < q.Limit) {
			out = append(out, x)
		}
	}
	return out, a.fail
}

func (a *agents) Pipelines(ctx context.Context) (out []fleet.Revision, _ error) {
	for _, r := range a.revisions {
		if ofAcme(ctx) && !slices.ContainsFunc(out, func(x fleet.Revision) bool { return x.Pipeline == r.Pipeline }) {
			out = append(out, r)
		}
	}
	return out, a.fail
}

func (a *agents) Revisions(_ context.Context, pipeline string, _, limit int) (out []fleet.Revision, _ error) {
	for _, r := range a.revisions {
		if r.Pipeline == pipeline && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, errors.Join(a.fail, a.failPast)
}

func seededFleet(l *look, text string) {
	kim := l.idp.server.URL + "#kim"
	l.agents.list = []fleet.Agent{
		{ID: "acme.a-1", Name: "web-1" + text, Version: "1.21.3", LastSeen: start.Add(-time.Minute), EnrolledAt: start.Add(-900 * time.Hour), Config: fleet.ConfigStatus{State: fleet.ConfigFailed, Error: "the address is in use" + text},
			Withheld: "two documents set one port" + text, ServedHash: "9f9f", LocalAttributes: map[string]string{"env": "prod"},
			Facts: fleet.EnrolFacts{Kind: fleet.Host, OS: "linux", Arch: "amd64", Kernel: "6.12", MachineID: "secret-machine", Address: "192.0.2.7", Token: "secret-token"}},
		{ID: "acme.a-2", Name: "web-2", Version: "1.21.3", LastSeen: start, EnrolledAt: start, Config: fleet.ConfigStatus{State: fleet.ConfigApplied}, Facts: fleet.EnrolFacts{Kind: fleet.Host}},
		{ID: "acme.a-3", LastSeen: start.Add(-70 * time.Hour), Inactive: true, EnrolledAt: start, Facts: fleet.EnrolFacts{Kind: fleet.Host}},
		{ID: "acme.a-4", Name: "lab", Inactive: true, EnrolledAt: start, Facts: fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "lab"}},
		{ID: "acme.a-5", Name: "old", Revoked: true, Inactive: true, LastSeen: start, EnrolledAt: start, Facts: fleet.EnrolFacts{Kind: fleet.Host}}}
	of := func(name string, n int, did string, matchers ...string) fleet.Revision {
		return fleet.Revision{Pipeline: name, Number: n, Operation: did, Author: kim + text, At: start.Add(time.Duration(n-10) * time.Hour), Document: fleettemplates.Document{Metadata: fleettemplates.Metadata{Name: name, Matchers: matchers}}}
	}
	l.agents.revisions = []fleet.Revision{of("base", 2, fleet.Updated), of("base", 1, fleet.Created), of("dev", 1, fleet.Created, "env=dev"), of("off", 1, fleet.Created), of("prod", 3, fleet.Restored, "env=prod")}
	l.agents.revisions[3].Disabled = true
}

func TestTheFleetSaysWhatIsKnown(t *testing.T) {
	l := looked(t)
	seededFleet(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	page := func(path string) string { return b.do("GET", path).body }

	out := page("/ui/fleet")
	has(t, "the fleet", out, true, "Refused its configuration", "It says: the address is in use", "Its new configuration is withheld: two documents set one port", "Took the configuration that it was served",
		">Silent</span>", ">Never heard</span>", ">Revoked</span>", `href="/ui/fleet/acme.a-3">acme.a-3</a>`, "Version not known", "No contact yet", "Switched off: it selects no agent")
	has(t, "the fleet", out, false, "secret-", "192.0.2.7")

	out = page("/ui/fleet/acme.a-1")
	has(t, "an agent", out, true, "the agent keeps what it runs", "two documents set one port", "linux, 6.12, amd64", "base, revision 2: changed", "base, revision 1: published", "prod, revision 3: restored", "The agent is enrolled")
	has(t, "an agent", out, false, "secret-", "192.0.2.7", "dev, revision", "off, revision", "The list is cut")
	if made, first := strings.Index(out, "base, revision 1:"), strings.Index(out, "The agent is enrolled"); first < made {
		t.Errorf("the enrolment stands at %d and a later revision at %d; want the newest first", first, made)
	}
	out = page("/ui/fleet/acme.a-2")
	has(t, "an agent that the documents of prod do not select", out, false, "prod, revision", "withheld")
	if last, before := strings.Index(out, "The agent is enrolled"), strings.Index(out, "base, revision 2:"); last < 0 || last > before {
		t.Errorf("the enrolment stands at %d and an earlier revision at %d; want the newest first", last, before)
	}
	has(t, "a part of the list that nothing is in", page("/ui/fleet?after=acme.z"), true, "No agent comes after these.", "From the first agent")

	for _, path := range []string{"/ui/fleet/acme.none", "/ui/fleet/no%00such"} {
		if out := b.do("GET", path); out.code != 404 || !strings.Contains(out.body, "There is no such agent.") {
			t.Errorf("%s = %d %s", path, out.code, out.body)
		}
	}
}

func TestLongListsOfTheFleetAreCut(t *testing.T) {
	l := looked(t)
	seededFleet(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	one, revision := l.agents.list[1], l.agents.revisions[0]
	l.agents.list, l.agents.revisions = nil, nil
	for i := range 60 {
		one.ID, one.Name = fmt.Sprintf("acme.%03d", i), ""
		l.agents.list = append(l.agents.list, one)
		revision.Number = 60 - i
		l.agents.revisions = append(l.agents.revisions, revision)
	}
	out := b.do("GET", "/ui/fleet").body
	has(t, "a long fleet", out, true, `href="/ui/fleet?after=acme.049"`)
	has(t, "a long fleet", out, false, "acme.050")
	has(t, "its second part", b.do("GET", "/ui/fleet?after=acme.049").body, true, "acme.050", "acme.059", "From the first agent")
	out = b.do("GET", "/ui/fleet/acme.000").body
	has(t, "a long history", out, true, "revision 60:", "revision 51:", "The list is cut: older revisions are not here.")
	has(t, "a long history", out, false, "revision 50:")
}

func TestTheFleetShowsTheseFieldsAlone(t *testing.T) {
	l := looked(t)
	l.bind("alice", tenants.Viewer)
	l.agents.list, l.agents.revisions = make([]fleet.Agent, 1), make([]fleet.Revision, 1)
	fill(reflect.ValueOf(&l.agents.list[0]).Elem(), "Agent")
	fill(reflect.ValueOf(&l.agents.revisions[0]).Elem(), "Revision")
	l.agents.list[0].ID = "acme.a-1"
	l.agents.revisions[0].Disabled, l.agents.revisions[0].Document.Metadata.Matchers = false, nil // it selects the agent
	markers(t, signedIn(l.site, "alice"), []string{"/ui/fleet", "/ui/fleet/acme.a-1"},
		"Agent.Config.Error", "Agent.Config.State", "Agent.Facts.Arch", "Agent.Facts.ClusterName", "Agent.Facts.Distro", "Agent.Facts.Kernel", "Agent.Facts.Kind", "Agent.Name", "Agent.ServedHash", "Agent.Version", "Agent.Withheld",
		"Revision.Author", "Revision.Operation", "Revision.Pipeline")
}

func TestTheFleetWithAStoppedService(t *testing.T) {
	l := looked(t)
	seededFleet(l, "")
	l.bind("alice", tenants.Viewer)
	b := signedIn(l.site, "alice")
	l.agents.failPast = errors.New("synthetic: the revisions are down")
	out := b.do("GET", "/ui/fleet/acme.a-1")
	has(t, "an agent with no history", out.body, true, "The service that keeps the revisions does not answer.", "The agent is enrolled", "two documents set one port")
	has(t, "an agent with no history", out.body, false, "synthetic")
	l.agents.fail = errors.New("synthetic: the store is down")
	has(t, "a fleet that is down", b.do("GET", "/ui/fleet").body, true, "The service that keeps the agents does not answer.", "The service that keeps the documents does not answer.")
	if out := b.do("GET", "/ui/fleet/acme.a-1"); out.code != 503 || strings.Contains(out.body, "synthetic") {
		t.Errorf("an agent of a stopped service = %d %s", out.code, out.body)
	}
}
