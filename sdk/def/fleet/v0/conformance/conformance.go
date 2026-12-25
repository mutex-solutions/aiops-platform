// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the fleet definition (04-c3-agent-fleet-gateway.md sections
// 3.1 to 3.5; ADR-025 part 2; ADR-068 decisions 5, 7, 8 and 29). The obligations half enrols,
// polls and publishes as the callers of the key do; the guard half holds the provider to the
// tenant of the handle, to its method set and to its release. A provider that composes does so
// over the templates of Templates. The package imports the standard library, sdk/kernel and
// definitions only.
package conformance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is a provider with an empty fleet on a root of its own.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Advance lets time pass for the provider and for what it stored.
	Advance func(d time.Duration)
	// Outage makes every call of the database fail, or lets them through again.
	Outage func(down bool)
	// Templates has exactly these templates registered. Before the first call they are probe,
	// whose feature has that name and the one field text, and fleettemplates.SelfMonitoring. The
	// function Templates of this package makes it.
	Templates func(names ...string)
	// Events returns the events of a tenant so far, in the order of their commits.
	Events func(tenant string) []Event
}

// Event is one event of the outbox.
type Event struct {
	Topic string
	fleet.Notice
}

// Mount mounts a Site.
type Mount func(t *testing.T) Site

const tenant, other = "acme", "globex"

// margin is more than a case takes on a site whose clock runs.
const margin = 45 * time.Second

// env is a site and the consumer that the cases call as.
type env struct {
	*testing.T
	Site
	c     *kernel.Context
	fleet fleet.Fleet
	seen  map[string]int // the events that said returned, by tenant
}

// Run runs the suite, each case on a site of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "fleet", "obligations", "guard")
	for half, cases := range map[string][]check{"obligations": obligations, "guard": guards} {
		rec.Run(t, half, func(t *testing.T) {
			for _, c := range cases {
				rec.Run(t, c.id, func(t *testing.T) {
					e := &env{T: t, Site: mount(t), seen: map[string]int{}}
					deftest.Active(t, e.Provider)
					_, e.c, e.fleet = deftest.Consume(t, e.Root, fleet.Key)
					c.run(e)
				})
			}
		})
	}
}

type check struct {
	id  string
	run func(e *env)
}

func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.Context(), tenant) }

func (e *env) must(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e *env) want(what string, got, want error) {
	e.Helper()
	if !errors.Is(got, want) {
		e.Errorf("%s = %v, want %v", what, got, want)
	}
}

// said returns the events of tenant that no call returned before, as "<topic> <object>".
func (e *env) said(tenant string) (out []string, all []Event) {
	all = e.Events(tenant)
	all = all[e.seen[tenant]:]
	e.seen[tenant] += len(all)
	for _, ev := range all {
		out = append(out, ev.Topic+" "+ev.Object)
	}
	return out, all
}

func (e *env) wantSaid(when string, want ...string) []Event {
	e.Helper()
	got, all := e.said(tenant)
	if !slices.Equal(got, want) {
		e.Errorf("%s the events are %q, want %q", when, got, want)
	}
	return all
}

func host(name, machine string) fleet.EnrolFacts {
	return fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: machine, OS: "linux", Arch: "amd64", Distro: "rocky-8.10", Kernel: "4.18.0-553.el8_10.x86_64"}
}

// enrol enrols a machine that gets a secret: a match is confirmed.
func (e *env) enrol(f fleet.EnrolFacts) fleet.Enrolment {
	e.Helper()
	got, err := e.fleet.Enrol(e.as(tenant), f)
	if err == nil && got.Matched {
		err = e.fleet.Confirm(e.as(tenant), got.AgentID, f)
	}
	e.must(err)
	return got
}

// linux is what an agent of a host of tier A reports, with more.
func linux(more ...string) map[string]string {
	attrs := map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64", "host.kernel": "6.8.0", "host.btf": "true", "host.cgroup": "v2"}
	for i := 0; i < len(more); i += 2 {
		attrs[more[i]] = more[i+1]
	}
	return attrs
}

func (e *env) poll(id, hash string, more ...string) fleet.Served {
	e.Helper()
	got, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, Hash: hash, LocalAttributes: linux(more...)})
	e.must(err)
	return got
}

func (e *env) agent(id string) fleet.Agent {
	e.Helper()
	got, err := e.fleet.Agents(e.as(tenant), fleet.AgentQuery{ID: id})
	e.must(err)
	if len(got) != 1 || got[0].ID != id {
		e.Fatalf("Agents(%s) = %+v, want that one", id, got)
	}
	return got[0]
}

// document is a features document in which probe has the text.
func document(name, text string, priority int, matchers ...string) []byte {
	b, _ := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures",
		"metadata": map[string]any{"name": name, "priority": priority, "matchers": matchers},
		"features": map[string]any{"probe": map[string]any{"enabled": true, "text": text}}})
	return b
}

func (e *env) publish(doc []byte) fleet.Revision {
	e.Helper()
	r, err := e.fleet.PutPipeline(e.as(tenant), fleet.Pipeline{Document: doc}, false)
	e.must(err)
	return r
}

var agentID = regexp.MustCompile(`^acme\.[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var obligations = []check{
	{"fleet.O1 an enrolment gives an agent with an id of its tenant", func(e *env) {
		f := host("web-1", "m1")
		f.Attributes, f.Token = map[string]string{"env": "prod"}, "bt-1"
		got := e.enrol(f)
		a := e.agent(got.AgentID)
		if got.Matched || !agentID.MatchString(got.AgentID) || a.Name != "web-1" || a.Entity.String() != "host:agent/"+got.AgentID || a.Facts.MachineID != "m1" ||
			a.Facts.Distro != "rocky-8.10" || a.RemoteAttributes["env"] != "prod" || a.Revoked || !a.Inactive || !a.LastSeen.IsZero() || a.EnrolledAt.IsZero() {
			e.Errorf("Enrol = %+v, and the inventory holds %+v", got, a)
		}
		if ev := e.wantSaid("after an enrolment", fleet.Enrolled+" "+got.AgentID); len(ev) == 1 && (ev[0].Detail["token"] != "bt-1" || ev[0].Detail["matched"] != "false" || ev[0].Detail["kind"] != "host") {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		c := fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: 12}
		one, two := e.enrol(c), e.enrol(c)
		if one.AgentID == two.AgentID || one.Matched || two.Matched {
			e.Errorf("two clusters of one name are %+v and %+v, want an agent each and no refusal", one, two)
		}
		if a := e.agent(one.AgentID); a.Entity.String() != "cluster:prod" || a.Name != "prod" || a.Facts.PodCount != 12 {
			e.Errorf("the cluster is %+v", a)
		}
		_, err := e.fleet.Enrol(e.as(tenant), fleet.EnrolFacts{})
		e.want("Enrol of nothing", err, fleet.ErrInvalid)
	}},
	{"fleet.O2 one active host with the machine id and the name keeps its id", func(e *env) {
		first := e.enrol(host("web-1", "m1"))
		f := host("web-1", "m1")
		f.Kernel, f.Attributes = "5.14.0-427.el9.x86_64", map[string]string{"ring": "canary"}
		if again := e.enrol(f); !again.Matched || again.AgentID != first.AgentID {
			e.Errorf("a reinstalled host is %+v, want %s", again, first.AgentID)
		}
		if a := e.agent(first.AgentID); a.Facts.Kernel != f.Kernel || a.RemoteAttributes["ring"] != "canary" {
			e.Errorf("the match left the facts of the enrolment before: %+v", a)
		}
		fresh := map[string]bool{first.AgentID: true}
		isNew := func(why string, f fleet.EnrolFacts) string {
			e.Helper()
			got := e.enrol(f)
			if got.Matched || fresh[got.AgentID] {
				e.Errorf("%s: %+v, want a new agent", why, got)
			}
			fresh[got.AgentID] = true
			return got.AgentID
		}
		isNew("another name", host("web-2", "m1"))
		isNew("another machine", host("web-1", "m2"))
		isNew("another case of the name", host("WEB-1", "m1"))
		for range 2 {
			isNew("no machine id", host("web-1", ""))
			isNew("no name", host("", "m1"))
		}
		e.must(e.fleet.Revoke(e.as(tenant), first.AgentID))
		second := isNew("a revoked match", host("web-1", "m1"))
		f = host("web-1", "m1")
		f.New = true
		third := isNew("a caller that asks for a new one", f)
		isNew("two matches", host("web-1", "m1"))
		e.must(e.fleet.Revoke(e.as(tenant), third))
		for _, a := range must(e.fleet.Agents(e.as(tenant), fleet.AgentQuery{}))(e) {
			if !a.Revoked && a.Name == "web-1" && a.Facts.MachineID == "m1" && a.ID != second {
				e.must(e.fleet.Revoke(e.as(tenant), a.ID))
			}
		}
		if got := e.enrol(host("web-1", "m1")); !got.Matched || got.AgentID != second {
			e.Errorf("with all but one revoked the host is %+v, want %s", got, second)
		}
	}},
	{"fleet.O3 a match that polled a moment ago is reported", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		e.enrol(host("web-1", "m1"))
		e.wantSaid("with an agent that was never heard", fleet.Enrolled+" "+id, fleet.Enrolled+" "+id)
		e.poll(id, "")
		e.Advance(fleet.InactiveAfter - margin)
		f := host("web-1", "m1")
		f.Address, f.Token = "192.0.2.7", "bt-2"
		e.enrol(f)
		if ev := e.wantSaid("within three polls", fleet.Enrolled+" "+id, fleet.ReEnrolled+" "+id); len(ev) == 2 && (ev[1].Detail["address"] != "192.0.2.7" || ev[1].Detail["token"] != "bt-2") {
			e.Errorf("the event says %v", ev[1].Detail)
		}
		e.Advance(2 * margin)
		e.enrol(f)
		e.wantSaid("behind them", fleet.Enrolled+" "+id)
	}},
	{"fleet.O18 a match changes nothing of the agent before it is confirmed", func(e *env) {
		f := host("web-1", "m1")
		f.Attributes = map[string]string{"env": "prod"}
		id := e.enrol(f).AgentID
		served := e.poll(id, "")
		before := e.agent(id)
		e.wantSaid("behind the first enrolment", fleet.Enrolled+" "+id)
		f.Kernel, f.Attributes = "5.14.0-427.el9.x86_64", map[string]string{"env": "dev"}
		if got := must(e.fleet.Enrol(e.as(tenant), f))(e); !got.Matched || got.AgentID != id {
			e.Errorf("the match = %+v, want %s", got, id)
		}
		if a := e.agent(id); a.Facts.Kernel != before.Facts.Kernel || a.RemoteAttributes["env"] != "prod" || a.ServedHash != before.ServedHash {
			e.Errorf("a match that nobody confirmed changes %+v to %+v", before, a)
		}
		if again := e.poll(id, served.Hash); !again.NotModified {
			e.Errorf("the next poll behind it = %+v, want the configuration of before", again)
		}
		e.wantSaid("with a match that nobody confirmed")
		e.must(e.fleet.Confirm(e.as(tenant), id, f))
		if a := e.agent(id); a.Facts.Kernel != f.Kernel || a.RemoteAttributes["env"] != "dev" {
			e.Errorf("the confirmed match leaves %+v", a)
		}
		e.wantSaid("with a match that is confirmed", fleet.Enrolled+" "+id, fleet.ReEnrolled+" "+id)
		e.want("Confirm of an agent that is not there", e.fleet.Confirm(e.as(tenant), id+"0", f), fleet.ErrNotFound)
		e.must(e.fleet.Revoke(e.as(tenant), id))
		e.want("Confirm of a revoked agent", e.fleet.Confirm(e.as(tenant), id, f), fleet.ErrRevoked)
	}},
	{"fleet.O4 a poll gets the whole configuration once", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		first := e.poll(id, "")
		sum := sha256.Sum256([]byte(first.Content))
		if first.NotModified || first.Content == "" || first.Hash != hex.EncodeToString(sum[:]) {
			e.Fatalf("the first poll = %+v", first)
		}
		e.Advance(time.Minute)
		if again := e.poll(id, first.Hash); !again.NotModified || again.Content != "" || again.Hash != first.Hash {
			e.Errorf("the next poll = %+v, want not modified", again)
		}
		if started := e.poll(id, ""); started != first {
			e.Errorf("a poll after a start = %+v, want the content again", started)
		}
		if older := e.poll(id, "of another configuration"); older != first {
			e.Errorf("a poll with another hash = %+v, want the content", older)
		}
		if a := e.agent(id); a.Inactive || a.Version != "v1.21.3" || a.LocalAttributes["host.btf"] != "true" || a.ServedHash != first.Hash || a.Withheld != "" {
			e.Errorf("the inventory holds %+v", a)
		}
		seen := e.agent(id).LastSeen
		e.Advance(fleet.InactiveAfter + time.Second)
		if a := e.agent(id); !a.Inactive {
			e.Errorf("an agent of three polls ago is %+v", a)
		}
		e.poll(id, first.Hash)
		if a := e.agent(id); a.Inactive || !a.LastSeen.After(seen) {
			e.Errorf("a poll is no heartbeat: %+v", a)
		}
		two := e.enrol(host("web-2", "m2")).AgentID
		if got := e.poll(two, ""); got != first {
			e.Error("two agents with one input get two texts")
		}
	}},
	{"fleet.O5 a pipeline reaches the agents that its matchers select", func(e *env) {
		f := host("web-1", "m1")
		f.Attributes = map[string]string{"ring": "canary"}
		canary, plain := e.enrol(f).AgentID, e.enrol(host("web-2", "m2")).AgentID
		base := e.poll(canary, "")
		r := e.publish(document("canary", "of the ring", 1, `ring="canary"`))
		got := e.poll(canary, base.Hash)
		if got.NotModified || !strings.Contains(got.Content, "of the ring") {
			e.Errorf("the selected agent gets %+v", got)
		}
		if other := e.poll(plain, base.Hash); !other.NotModified {
			e.Errorf("an agent that no matcher selects gets %+v", other)
		}
		if local := e.poll(plain, base.Hash, "ring", "canary"); local != got {
			e.Errorf("what the agent reports selects as well: %+v", local)
		}
		e.publish(document("canary", "of the next revision", 1, `ring="canary"`))
		if next := e.poll(canary, got.Hash); !strings.Contains(next.Content, "of the next revision") || strings.Contains(next.Content, "of the ring") {
			e.Errorf("the next revision gives %+v", next)
		}
		if _, err := e.fleet.PutPipeline(e.as(tenant), fleet.Pipeline{Document: document("canary", "of the next revision", 1, `ring="canary"`), Disabled: true}, false); err != nil {
			e.Fatal(err)
		}
		if off := e.poll(canary, base.Hash); !off.NotModified {
			e.Errorf("with the pipeline %s disabled the agent gets %+v, want what it had", r.Pipeline, off)
		}
	}},
	{"fleet.O6 what a poll reports is kept, and what it leaves out is unchanged", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		first := e.poll(id, "")
		e.said(tenant)
		report := func(state fleet.ConfigState, message, hash string, loaded []byte) {
			e.Helper()
			e.Advance(time.Second)
			_, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, Hash: hash, LocalAttributes: linux(), Status: &fleet.ConfigStatus{State: state, Error: message}, EffectiveConfig: loaded})
			e.must(err)
		}
		report(fleet.ConfigApplied, "", first.Hash, []byte(first.Content))
		report(fleet.ConfigApplied, "", first.Hash, []byte(first.Content)) // sent again, since the answer was lost
		if ev := e.wantSaid("after APPLIED twice", fleet.Applied+" "+id); len(ev) == 1 && ev[0].Detail["hash"] != first.Hash {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		e.poll(id, first.Hash)
		if a := e.agent(id); a.Config.State != fleet.ConfigApplied {
			e.Errorf("a poll with no status leaves %+v", a.Config)
		}
		report(fleet.ConfigApplying, "", "h2", nil)
		report(fleet.ConfigFailed, "line 3:\nno such component", "h2", nil)
		if ev := e.wantSaid("after FAILED", fleet.Failed+" "+id); len(ev) == 1 && (ev[0].Detail["hash"] != "h2" || !strings.Contains(ev[0].Detail["error"], "no such component")) {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		if a := e.agent(id); a.Config.State != fleet.ConfigFailed || !strings.Contains(a.Config.Error, "no such component") {
			e.Errorf("the inventory holds %+v", a.Config)
		}
		report(fleet.ConfigApplied, "", "h3", []byte("another"))
		report(fleet.ConfigApplied, "", "h4", []byte(first.Content))
		e.wantSaid("after two more", fleet.Applied+" "+id, fleet.Applied+" "+id)
		loaded, err := e.fleet.EffectiveConfigs(e.as(tenant), id, 10)
		var bodies []string
		for _, l := range loaded {
			bodies = append(bodies, string(l.Body))
		}
		if err != nil || !slices.Equal(bodies, []string{first.Content, "another", first.Content}) || !loaded[0].At.After(loaded[2].At) {
			e.Errorf("the configurations that it loaded are %q, %v; want one for each change, the newest first", bodies, err)
		}
		if one, err := e.fleet.EffectiveConfigs(e.as(tenant), id, 1); err != nil || len(one) != 1 {
			e.Errorf("one of them = %v, %v", one, err)
		}
		_, err = e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, EffectiveConfig: make([]byte, fleet.MaxEffective+1)})
		e.want("a configuration above the bound", err, fleet.ErrInvalid)
	}},
	{"fleet.O7 a registration is never refused", func(e *env) {
		id, gone := e.enrol(host("web-1", "m1")).AgentID, e.enrol(host("web-2", "m2")).AgentID
		e.must(e.fleet.Started(e.as(tenant), id, "web-1.example.org", linux("env", "prod")))
		if a := e.agent(id); a.Name != "web-1.example.org" || a.LocalAttributes["env"] != "prod" || a.Inactive {
			e.Errorf("a registration leaves %+v", a)
		}
		e.must(e.fleet.Started(e.as(tenant), id, "", linux("env", "dev")))
		if a := e.agent(id); a.Name != "web-1.example.org" || a.LocalAttributes["env"] != "dev" {
			e.Errorf("one with no name leaves %+v", a)
		}
		e.must(e.fleet.Started(e.as(tenant), id, "a\x00b", map[string]string{"\xff": "x", "k": strings.Repeat("v", 2*fleet.MaxText)}))
		e.must(e.fleet.Revoke(e.as(tenant), gone))
		e.must(e.fleet.Started(e.as(tenant), gone, "back", linux()))
		e.must(e.fleet.Started(e.as(tenant), "acme.nobody", "x", linux()))
		if a := e.agent(gone); a.Name != "web-2" || !a.Revoked {
			e.Errorf("a registration changed a revoked agent: %+v", a)
		}
		if all := must(e.fleet.Agents(e.as(tenant), fleet.AgentQuery{}))(e); len(all) != 2 {
			e.Errorf("a registration made an agent: %+v", all)
		}
	}},
	{"fleet.O8 a registration of an outage is made when the database is back", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		had := e.poll(id, "")
		e.Advance(time.Hour)
		e.Outage(true)
		if err := e.fleet.Started(e.as(tenant), id, "renamed", linux("env", "prod")); err != nil {
			e.Errorf("Started with no database = %v, which would end the polling of the agent", err)
		}
		if got, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, Hash: had.Hash, LocalAttributes: linux("env", "prod")}); err == nil {
			e.Errorf("Serve with no database = %+v, want an error, on which the agent goes on", got)
		}
		if _, err := e.fleet.Enrol(e.as(tenant), host("web-2", "m2")); err == nil {
			e.Error("Enrol with no database is no error")
		}
		e.Outage(false)
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			a := e.agent(id)
			if a.Name == "renamed" && a.LocalAttributes["env"] == "prod" && !a.Inactive {
				return
			}
			if time.Now().After(end) {
				e.Fatalf("20 s after the outage the inventory holds %+v", a)
			}
		}
	}},
	{"fleet.O9 an agent for which nothing composes keeps what it runs", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		had := e.poll(id, "")
		e.said(tenant)
		e.Templates("probe")
		for range 2 {
			if got := e.poll(id, had.Hash); !got.NotModified || got.Hash != had.Hash {
				e.Errorf("a poll = %+v, want not modified", got)
			}
		}
		if ev := e.wantSaid("after two polls", fleet.Withheld+" "+id); len(ev) == 1 && ev[0].Detail["error"] == "" {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		if got := e.poll(id, ""); got != had {
			e.Errorf("a poll after a start = %+v, want what it was served last", got)
		}
		if a := e.agent(id); a.Withheld == "" || a.ServedHash != had.Hash {
			e.Errorf("the inventory holds %+v", a)
		}
		fresh := e.enrol(host("web-2", "m2")).AgentID
		if got := e.poll(fresh, ""); got != (fleet.Served{}) {
			e.Errorf("an agent that never had a configuration gets %+v, want nothing and no error", got)
		}
		e.Templates("probe", fleettemplates.SelfMonitoring)
		if got := e.poll(id, had.Hash); !got.NotModified {
			e.Errorf("with the template back a poll = %+v", got)
		}
		if a := e.agent(id); a.Withheld != "" {
			e.Errorf("the inventory still holds %q", a.Withheld)
		}
		if got := e.poll(fresh, ""); got != had {
			e.Errorf("the new agent then gets %+v", got)
		}
		e.said(tenant)
		if got, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, Hash: had.Hash, LocalAttributes: linux("collector.os", "plan9")}); err != nil || !got.NotModified {
			e.Errorf("an agent of no known system gets %+v, %v", got, err)
		}
		e.wantSaid("of a system that nothing composes for", fleet.Withheld+" "+id)
	}},
	{"fleet.O10 a template that left is said once", func(e *env) {
		one, two := e.enrol(host("web-1", "m1")).AgentID, e.enrol(host("web-2", "m2")).AgentID
		e.publish(document("all", "a text", 1))
		had := e.poll(one, "")
		e.poll(two, "")
		e.said(tenant)
		e.Templates(fleettemplates.SelfMonitoring)
		got := e.poll(one, had.Hash)
		if got.NotModified || got.Content == "" {
			e.Errorf("without its template the agent gets %+v", got)
		}
		e.poll(two, had.Hash)
		if _, all := e.said(tenant); len(all) != 1 || all[0].Topic != fleet.Reduced || all[0].Detail["templates"] != "probe" {
			e.Errorf("the events are %+v, want one that names probe", all)
		}
	}},
	{"fleet.O11 a revision is made for a change that composes", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		had := e.poll(id, "")
		e.said(tenant)
		put := func(p fleet.Pipeline, only bool) (fleet.Revision, error) {
			return e.fleet.PutPipeline(e.as(tenant), p, only)
		}
		doc := document("all", "one", 1)
		if r, err := put(fleet.Pipeline{Document: doc}, true); err != nil || r.Pipeline != "all" || r.Number != 1 || r.Parsed < 1 {
			e.Errorf("a validation = %+v, %v", r, err)
		}
		if all := must(e.fleet.Pipelines(e.as(tenant)))(e); len(all) != 0 || !e.poll(id, had.Hash).NotModified {
			e.Errorf("a validation published %+v", all)
		}
		first := e.publish(doc)
		if again := e.publish(doc); first.Number != 1 || again.Number != 1 {
			e.Errorf("the document gave the revisions %d and %d, want one", first.Number, again.Number)
		}
		if ev := e.wantSaid("after the document twice", fleet.RevisionMade+" all"); len(ev) == 1 && ev[0].Detail["revision"] != "1" {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		served := e.poll(id, "")
		_, err := put(fleet.Pipeline{Document: document("all", "fail", 1)}, false)
		e.want("a document that does not compose", err, fleet.ErrRefused)
		_, err = put(fleet.Pipeline{Document: document("all", "fail", 1)}, true)
		e.want("its validation", err, fleet.ErrRefused)
		_, err = put(fleet.Pipeline{Document: []byte(strings.ReplaceAll(string(doc), "probe", "nothing"))}, false)
		e.want("a document with a feature of no template", err, fleettemplates.ErrDocument)
		_, err = put(fleet.Pipeline{Document: []byte("{")}, false)
		e.want("a document that is none", err, fleettemplates.ErrDocument)
		if !e.poll(id, served.Hash).NotModified {
			e.Error("a revision that was refused reached the agent")
		}
		if off, err := put(fleet.Pipeline{Document: doc, Disabled: true}, false); err != nil || off.Number != 2 || !off.Disabled {
			e.Errorf("the disabled document = %+v, %v; want revision 2", off, err)
		}
		e.publish(document("a", "of a", 2))
		all := must(e.fleet.Pipelines(e.as(tenant)))(e)
		if len(all) != 2 || all[0].Pipeline != "a" || all[1].Pipeline != "all" || all[1].Number != 2 || !all[1].Disabled || all[0].Document.Features["probe"]["text"] != "of a" || all[0].At.IsZero() {
			e.Errorf("Pipelines = %+v", all)
		}
	}},
	{"fleet.O17 an older revision is restored as a new one", func(e *env) {
		e.publish(document("all", "one", 1))
		if _, err := e.fleet.PutPipeline(e.as(tenant), fleet.Pipeline{Document: document("all", "two", 1), Disabled: true}, false); err != nil {
			e.Fatal(err)
		}
		e.said(tenant)
		restore := func(n int, only bool) (fleet.Revision, error) { return e.fleet.Restore(e.as(tenant), "all", n, only) }
		_, err := restore(1, true)
		e.must(err)
		r, err := restore(1, false)
		if err != nil || r.Number != 3 || r.Operation != fleet.Restored || r.Disabled || r.Document.Features["probe"]["text"] != "one" {
			e.Fatalf("Restore of revision 1 = %+v, %v; want it as revision 3 after a validation, enabled as it was", r, err)
		}
		if again, err := restore(1, false); err != nil || again.Number != 3 {
			e.Errorf("the same restore again = %+v, %v; want no further revision", again, err)
		}
		if ev := e.wantSaid("after the restore", fleet.RevisionMade+" all"); len(ev) == 1 && (ev[0].Detail["revision"] != "3" || ev[0].Detail["restored"] != "1") {
			e.Errorf("the event says %v", ev[0].Detail)
		}
		_, err = restore(4, false)
		e.want("Restore of a revision that is not there", err, fleet.ErrNoRevision)
		if off, err := restore(2, false); err != nil || !off.Disabled || off.Number != 4 {
			e.Errorf("Restore of a disabled revision = %+v, %v; want it disabled", off, err)
		}
		list := func(before, limit int) (out []int) {
			all, err := e.fleet.Revisions(e.as(tenant), "all", before, limit)
			e.must(err)
			for _, r := range all {
				out = append(out, r.Number)
			}
			return out
		}
		if all, page := list(0, fleet.MaxRevisions), list(4, 2); !slices.Equal(all, []int{4, 3, 2, 1}) || !slices.Equal(page, []int{3, 2}) {
			e.Errorf("the revisions are %v, and two before the fourth %v", all, page)
		}
		first := must(e.fleet.Revisions(e.as(tenant), "all", 2, 1))(e)
		if len(first) != 1 || first[0].Operation != fleet.Created || first[0].At.IsZero() || first[0].Document.Features["probe"]["text"] != "one" {
			e.Errorf("the first revision is %+v", first)
		}
		for _, bad := range [][2]int{{-1, 1}, {0, 0}, {0, fleet.MaxRevisions + 1}} {
			_, err = e.fleet.Revisions(e.as(tenant), "all", bad[0], bad[1])
			e.want(fmt.Sprintf("the revisions of the page %v", bad), err, fleet.ErrInvalid)
		}
	}},
	{"fleet.O12 a revoked agent is served nothing, for good", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		e.poll(id, "")
		e.said(tenant)
		for range 2 {
			e.must(e.fleet.Revoke(e.as(tenant), id))
		}
		e.wantSaid("after two calls", fleet.Revoked+" "+id)
		_, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, LocalAttributes: linux()})
		e.want("Serve for a revoked agent", err, fleet.ErrRevoked)
		_, err = e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: "acme.nobody", LocalAttributes: linux()})
		e.want("Serve for nobody", err, fleet.ErrNotFound)
		e.want("Revoke of nobody", e.fleet.Revoke(e.as(tenant), "acme.nobody"), fleet.ErrNotFound)
		if a := e.agent(id); !a.Revoked {
			e.Errorf("the inventory holds %+v", a)
		}
		e.Advance(time.Hour)
		if r, err := e.fleet.Sweep(e.as(tenant), fleet.Probe{}); err != nil || r.Lapsed != 0 {
			e.Errorf("a revoked agent fell silent: %+v, %v", r, err)
		}
	}},
	{"fleet.O13 a sweep reports each transition once", func(e *env) {
		var asked []string
		arriving := map[string]bool{}
		probe := fleet.Probe{Arriving: func(ctx context.Context, id string) (bool, error) {
			if h, _ := tenants.FromContext(ctx); h.Tenant() != tenant {
				e.Errorf("the probe is asked under %q", h.Tenant())
			}
			asked = append(asked, id)
			return arriving[id], nil
		}}
		lapse, deaf, stops := e.enrol(host("web-1", "m1")).AgentID, e.enrol(host("web-2", "m2")).AgentID, e.enrol(host("web-3", "m3")).AgentID
		for _, id := range []string{lapse, deaf, stops} {
			e.poll(id, "")
		}
		arriving[deaf], arriving[stops] = true, true
		e.must(e.fleet.Stopped(e.as(tenant), stops))
		e.must(e.fleet.Stopped(e.as(tenant), "acme.nobody"))
		e.said(tenant)
		sweep := func(when string, want fleet.SweepReport, events ...string) {
			e.Helper()
			got, err := e.fleet.Sweep(e.as(tenant), probe)
			if got.Compositions = 0; err != nil || got != want {
				e.Errorf("%s: Sweep = %+v, %v; want %+v", when, got, err, want)
			}
			said, _ := e.said(tenant)
			slices.Sort(said)
			slices.Sort(events)
			if !slices.Equal(said, events) {
				e.Errorf("%s: the events are %q, want %q", when, said, events)
			}
		}
		e.Advance(fleet.InactiveAfter - margin)
		sweep("within three polls", fleet.SweepReport{})
		e.Advance(2 * margin)
		sweep("behind them", fleet.SweepReport{Lapsed: 2, Deaf: 1}, fleet.Lapsed+" "+lapse, fleet.Lapsed+" "+stops, fleet.Deaf+" "+deaf)
		if slices.Contains(asked, stops) {
			e.Error("the telemetry of an agent that said that it stops was asked for")
		}
		sweep("again", fleet.SweepReport{})
		back := func(when string) {
			e.Helper()
			for _, id := range []string{lapse, deaf, stops} {
				e.poll(id, "")
			}
			sweep(when, fleet.SweepReport{Recovered: 3}, fleet.Recovered+" "+lapse, fleet.Recovered+" "+deaf, fleet.Recovered+" "+stops)
			sweep(when+", twice", fleet.SweepReport{})
			e.Advance(fleet.InactiveAfter + time.Second)
		}
		back("heard again")
		sweep("with one that stopped and started again", fleet.SweepReport{Lapsed: 1, Deaf: 2}, fleet.Lapsed+" "+lapse, fleet.Deaf+" "+deaf, fleet.Deaf+" "+stops)
		// An agent that is deaf lapses once its telemetry ends too, and not while nobody can tell.
		asks := probe
		probe = fleet.Probe{}
		sweep("deaf, with nobody to ask", fleet.SweepReport{})
		probe = fleet.Probe{Arriving: func(context.Context, string) (bool, error) { return false, errors.New("no metrics") }}
		sweep("deaf, with a probe that fails", fleet.SweepReport{})
		probe = asks
		sweep("still deaf", fleet.SweepReport{})
		arriving[deaf] = false
		sweep("with telemetry that ended", fleet.SweepReport{Lapsed: 1}, fleet.Lapsed+" "+deaf)
		sweep("with telemetry that ended, again", fleet.SweepReport{})
		arriving[deaf] = true
		back("heard once more")
		probe = fleet.Probe{Arriving: func(context.Context, string) (bool, error) { return true, errors.New("no metrics") }}
		sweep("with a probe that fails", fleet.SweepReport{Lapsed: 3}, fleet.Lapsed+" "+lapse, fleet.Lapsed+" "+deaf, fleet.Lapsed+" "+stops)
	}},
	{"fleet.O14 a sweep removes what nobody uses", func(e *env) {
		cut, slow := e.enrol(host("cut-off", "m1")).AgentID, e.enrol(host("slow", "m2")).AgentID
		runs := e.enrol(host("runs", "m3")).AgentID
		e.poll(runs, "")
		e.publish(document("all", "one", 1))
		had := e.poll(runs, "")
		probe := fleet.Probe{HasClient: func(_ context.Context, id string) (bool, error) { return id != cut, nil }}
		sweep := func(p fleet.Probe) fleet.SweepReport {
			e.Helper()
			return must(e.fleet.Sweep(e.as(tenant), p))(e)
		}
		e.Advance(23 * time.Hour)
		if got := sweep(probe); got.Removed != 0 {
			e.Errorf("within a day a sweep removed %+v", got)
		}
		e.poll(runs, had.Hash)
		e.said(tenant)
		e.Advance(time.Hour + time.Minute)
		for why, p := range map[string]fleet.Probe{"no answer": {}, "an error": {HasClient: func(context.Context, string) (bool, error) { return false, errors.New("no auth") }}} {
			if got := sweep(p); got.Removed != 0 {
				e.Errorf("with %s of auth a sweep removed %+v", why, got)
			}
		}
		e.said(tenant)
		if got := sweep(probe); got.Removed != 1 {
			e.Errorf("a sweep = %+v, want the enrolment that was cut off removed", got)
		}
		e.wantSaid("of the removal", fleet.Removed+" "+cut)
		var ids []string
		for _, a := range must(e.fleet.Agents(e.as(tenant), fleet.AgentQuery{}))(e) {
			ids = append(ids, a.ID)
		}
		if want := []string{slow, runs}; !same(ids, want) {
			e.Errorf("the inventory holds %q, want %q", ids, want)
		}
		if got := e.poll(runs, ""); got != had {
			e.Errorf("the composition that an agent has is gone: %+v", got)
		}
	}},
	{"fleet.O15 the inventory is read in pages", func(e *env) {
		var want, got []string
		for i := range 7 {
			want = append(want, e.enrol(host(fmt.Sprint("web-", i), fmt.Sprint("m", i))).AgentID)
		}
		for after := ""; ; {
			page := must(e.fleet.Agents(e.as(tenant), fleet.AgentQuery{After: after, Limit: 3}))(e)
			for _, a := range page {
				got = append(got, a.ID)
			}
			if len(page) < 3 {
				break
			}
			after = page[2].ID
		}
		if !same(got, want) || len(got) != 7 {
			e.Errorf("the pages hold %q, want %q", got, want)
		}
		if none := must(e.fleet.Agents(e.as(tenant), fleet.AgentQuery{ID: "acme.nobody"}))(e); len(none) != 0 {
			e.Errorf("nobody is %+v", none)
		}
		_, err := e.fleet.Agents(e.as(tenant), fleet.AgentQuery{Limit: fleet.MaxPage + 1})
		e.want("a page above the bound", err, fleet.ErrInvalid)
	}},
	// An agent sends its status where the state or the error is another one than it sent last, and
	// not where the configuration is: the next one that loads comes with what was loaded alone, and
	// the next one that fails in the same way with nothing but its hash.
	{"fleet.O16 an outcome that is not told again is that of the next configuration", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		tell := func(hash string, status *fleet.ConfigStatus, loaded []byte) {
			e.Helper()
			e.Advance(time.Second)
			_, err := e.fleet.Serve(e.as(tenant), fleet.ServeRequest{AgentID: id, Hash: hash, LocalAttributes: linux(), Status: status, EffectiveConfig: loaded})
			e.must(err)
		}
		of := func(what, topic, hash string) {
			e.Helper()
			if ev := e.wantSaid(what, topic+" "+id); len(ev) == 1 && ev[0].Detail["hash"] != hash {
				e.Errorf("%s the event says %v, want the hash %s", what, ev[0].Detail, hash)
			}
		}
		tell("", &fleet.ConfigStatus{State: fleet.ConfigUnset}, nil)
		tell("h1", &fleet.ConfigStatus{State: fleet.ConfigApplied}, []byte("one"))
		e.said(tenant)
		tell("h1", nil, nil)
		e.wantSaid("after a poll that says nothing")
		tell("h2", nil, []byte("two"))
		of("after the next one that loads", fleet.Applied, "h2")
		tell("h2", nil, nil)
		e.wantSaid("after another poll that says nothing")
		tell("h3", &fleet.ConfigStatus{State: fleet.ConfigFailed, Error: "no such component"}, nil)
		of("after one that fails", fleet.Failed, "h3")
		tell("h4", nil, nil)
		of("after the next one that fails in the same way", fleet.Failed, "h4")
		if a := e.agent(id); a.Config != (fleet.ConfigStatus{State: fleet.ConfigFailed, Error: "no such component"}) {
			e.Errorf("the inventory holds %+v", a.Config)
		}
	}},
}

func same(a, b []string) bool {
	return maps.Equal(count(a), count(b))
}

func count(of []string) map[string]int {
	out := map[string]int{}
	for _, s := range of {
		out[s]++
	}
	return out
}

func must[T any](v T, err error) func(*env) T {
	return func(e *env) T { e.Helper(); e.must(err); return v }
}

// calls are the calls of the key, for the cases that hold for each.
func (e *env) calls(ctx context.Context, id string) map[string]error {
	out := map[string]error{}
	_, out["Enrol"] = e.fleet.Enrol(ctx, host("x", "y"))
	out["Confirm"] = e.fleet.Confirm(ctx, id, host("x", "y"))
	_, out["Serve"] = e.fleet.Serve(ctx, fleet.ServeRequest{AgentID: id})
	out["Started"] = e.fleet.Started(ctx, id, "x", nil)
	out["Stopped"] = e.fleet.Stopped(ctx, id)
	_, out["Agents"] = e.fleet.Agents(ctx, fleet.AgentQuery{})
	_, out["EffectiveConfigs"] = e.fleet.EffectiveConfigs(ctx, id, 1)
	out["Revoke"] = e.fleet.Revoke(ctx, id)
	_, out["PutPipeline"] = e.fleet.PutPipeline(ctx, fleet.Pipeline{Document: document("x", "y", 1)}, false)
	_, out["Pipelines"] = e.fleet.Pipelines(ctx)
	_, out["Revisions"] = e.fleet.Revisions(ctx, "x", 0, 1)
	_, out["Restore"] = e.fleet.Restore(ctx, "x", 1, false)
	_, out["Sweep"] = e.fleet.Sweep(ctx, fleet.Probe{})
	return out
}

var guards = []check{
	{"fleet.G1 a call reaches the tenant of its handle alone", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		had := e.poll(id, "")
		e.publish(document("all", "of acme", 1))
		theirs, err := e.fleet.Enrol(e.as(other), host("web-1", "m1"))
		if err != nil || theirs.Matched || !strings.HasPrefix(theirs.AgentID, other+".") {
			e.Errorf("the same machine under another tenant = %+v, %v", theirs, err)
		}
		_, err = e.fleet.Serve(e.as(other), fleet.ServeRequest{AgentID: id, LocalAttributes: linux()})
		e.want("Serve for an agent of another tenant", err, fleet.ErrNotFound)
		e.want("Revoke of one", e.fleet.Revoke(e.as(other), id), fleet.ErrNotFound)
		e.must(e.fleet.Started(e.as(other), id, "stolen", linux()))
		if a := e.agent(id); a.Name != "web-1" || a.Revoked {
			e.Errorf("another tenant changed the agent to %+v", a)
		}
		if got := must(e.fleet.Agents(e.as(other), fleet.AgentQuery{}))(e); len(got) != 1 || got[0].ID != theirs.AgentID {
			e.Errorf("the other tenant sees %+v", got)
		}
		if got := must(e.fleet.EffectiveConfigs(e.as(other), id, 5))(e); len(got) != 0 {
			e.Errorf("the other tenant sees the configurations %+v", got)
		}
		if got := must(e.fleet.Pipelines(e.as(other)))(e); len(got) != 0 {
			e.Errorf("the other tenant sees the pipelines %+v", got)
		}
		_, err = e.fleet.Revisions(e.as(other), "all", 0, 1)
		e.want("the revisions of a pipeline of another tenant", err, fleet.ErrNoRevision)
		_, err = e.fleet.Restore(e.as(other), "all", 1, false)
		e.want("Restore of one", err, fleet.ErrNoRevision)
		got, err := e.fleet.Serve(e.as(other), fleet.ServeRequest{AgentID: theirs.AgentID, LocalAttributes: linux()})
		if err != nil || got != had {
			e.Errorf("the agent of the other tenant gets %+v, %v; want no pipeline of acme", got, err)
		}
		e.Advance(time.Hour)
		if r, err := e.fleet.Sweep(e.as(other), fleet.Probe{}); err != nil || r.Lapsed != 1 {
			e.Errorf("the sweep of the other tenant = %+v, %v; want its one agent", r, err)
		}
		if _, all := e.said(other); !slices.ContainsFunc(all, func(ev Event) bool { return ev.Topic == fleet.Lapsed }) || slices.ContainsFunc(all, func(ev Event) bool { return ev.Object == id }) {
			e.Errorf("the events of the other tenant are %+v", all)
		}
	}},
	{"fleet.G2 a call with no tenant is refused", func(e *env) {
		for name, err := range e.calls(e.Context(), "acme.x") {
			e.want(name+" with no handle", err, tenants.ErrNoTenant)
		}
	}},
	{"fleet.G3 a call after the release is ErrInactive", func(e *env) {
		id := e.enrol(host("web-1", "m1")).AgentID
		deftest.Dispose(e.T, e.Root, e.Provider)
		for name, err := range e.calls(e.as(tenant), id) {
			e.want(name+" after the release", err, kernel.ErrInactive)
		}
		e.want("a read of the key", deftest.ReadError(func() { _ = fleet.Key.Of(e.c) }), kernel.ErrInactive)
	}},
	{"fleet.G4 no side door", func(e *env) {
		if doors := deftest.SideDoors[fleet.Fleet](e.fleet); len(doors) > 0 {
			e.Errorf("the provided value has methods outside fleet.Fleet: %v", doors)
		}
	}},
	{"fleet.G5 a call with no agent id is refused", func(e *env) {
		e.want("Started", e.fleet.Started(e.as(tenant), "", "x", nil), fleet.ErrInvalid)
		e.want("Stopped", e.fleet.Stopped(e.as(tenant), ""), fleet.ErrInvalid)
		_, err := e.fleet.EffectiveConfigs(e.as(tenant), "acme.x", 0)
		e.want("EffectiveConfigs of none", err, fleet.ErrInvalid)
	}},
}
