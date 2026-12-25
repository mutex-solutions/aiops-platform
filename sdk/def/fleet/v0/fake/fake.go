// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory fleet. What it serves is no configuration that an agent reads:
// it is the input of the composition as text, so a test of a consumer sees which revisions an
// agent gets. A test moves its time with Advance, takes its database away with Outage and says
// with Templates which templates are registered. A document holds what fleettemplates.ParseDocument
// takes and the features of a template that is there; one whose field text is "fail" composes to
// nothing. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ErrDown is what a call gets in an outage.
var ErrDown = errors.New("fleet fake: the database does not answer")

// Event is one event of a tenant.
type Event struct {
	Topic string
	fleet.Notice
}

// Fake holds the fleets. It outlives the activation of its plugin.
type Fake struct {
	calllog.Log

	mu        sync.Mutex
	now       time.Time
	down      bool
	held      []func() // the writes of an outage
	templates []string
	tenants   map[string]*site
}

type site struct {
	agents    map[string]*agent
	pipelines map[string]fleet.Revision
	history   map[string][]fleet.Revision // of each pipeline, the oldest first
	served    map[string]served           // by composition key
	events    []Event
}

type agent struct {
	fleet.Agent
	enrolled time.Time // last
	key      string
	status   string // as text, with the hash that it was about
	stopped  bool
	silent   string // the topic under which it fell silent
	loaded   []fleet.Effective
}

type served struct {
	fleettemplates.Output
	templates []string
}

// New returns a fleet with no agent and the plugin that provides it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), templates: []string{"probe", fleettemplates.SelfMonitoring}, tenants: map[string]*site{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/fleet-fake", Provides: []kernel.AnyKey{fleet.Key},
		Apply: func(c *kernel.Context, _ any) error { return fleet.Key.Provide(c, view{f, c}) }})
}

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// Advance moves the time.
func (f *Fake) Advance(d time.Duration) { f.mu.Lock(); defer f.mu.Unlock(); f.now = f.now.Add(d) }

// Outage takes the database away, and gives it back with the writes that were held.
func (f *Fake) Outage(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down = down; down {
		return
	}
	for _, write := range f.held {
		write()
	}
	f.held = nil
}

// Templates says which templates are registered. A feature has the name of its template, and
// without fleettemplates.SelfMonitoring nothing composes.
func (f *Fake) Templates(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templates = slices.Sorted(slices.Values(names))
}

// Events returns the events of a tenant, in order.
func (f *Fake) Events(tenant string) []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.tenants[tenant]; s != nil {
		return slices.Clone(s.events)
	}
	return nil
}

func (s *site) say(topic, object string, detail ...string) {
	n := fleet.Notice{Object: object}
	for i := 0; i < len(detail); i += 2 {
		if n.Detail == nil {
			n.Detail = map[string]string{}
		}
		n.Detail[detail[i]] = detail[i+1]
	}
	s.events = append(s.events, Event{topic, n})
}

type view struct {
	f   *Fake
	act *kernel.Context
}

var _ fleet.Fleet = view{}

// in runs fn on the fleet of the tenant of ctx. In an outage it holds fn where held says so.
func (v view) in(ctx context.Context, method string, held bool, fn func(*site) error) error {
	v.f.Add(ctx, method)
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	s := v.f.tenants[h.Tenant()]
	if s == nil {
		s = &site{agents: map[string]*agent{}, pipelines: map[string]fleet.Revision{}, history: map[string][]fleet.Revision{}, served: map[string]served{}}
		v.f.tenants[h.Tenant()] = s
	}
	if v.f.down && held {
		v.f.held = append(v.f.held, func() { _ = fn(s) })
		return nil
	} else if v.f.down {
		return ErrDown
	}
	return fn(s)
}

func (s *site) agent(id string) (*agent, error) {
	switch a := s.agents[id]; {
	case a == nil:
		return nil, fleet.ErrNotFound
	case a.Revoked:
		return a, fleet.ErrRevoked
	default:
		return a, nil
	}
}

func (v view) Enrol(ctx context.Context, f fleet.EnrolFacts) (out fleet.Enrolment, err error) {
	if err := f.Check(); err != nil {
		return out, err
	}
	err = v.in(ctx, "Enrol", false, func(s *site) error {
		var a *agent
		for _, o := range s.agents {
			if f.New || f.Kind != fleet.Host || f.Hostname == "" || f.MachineID == "" || o.Revoked || o.Facts.Kind != f.Kind || o.Facts.MachineID != f.MachineID || o.Name != f.Hostname {
				continue
			}
			if out.Matched = a == nil; !out.Matched {
				break
			}
			a = o
		}
		if !out.Matched {
			h, _ := tenants.FromContext(ctx)
			b := make([]byte, 16)
			_, _ = rand.Read(b)
			id := fmt.Sprintf("%s.%x-%x-%x-%x-%x", h.Tenant(), b[:4], b[4:6], b[6:8], b[8:10], b[10:])
			a = &agent{Agent: fleet.Agent{ID: id, Name: f.Name(), Entity: f.Kind.Entity(id, f.Name()), EnrolledAt: v.f.now, RemoteAttributes: map[string]string{}}}
			s.agents[id] = a
		}
		if a.enrolled, out.AgentID = v.f.now, a.ID; !out.Matched {
			v.enrols(s, a, f, false)
		}
		return nil
	})
	return out, err
}

func (v view) Confirm(ctx context.Context, id string, f fleet.EnrolFacts) error {
	if err := f.Check(); err != nil {
		return err
	}
	return v.in(ctx, "Confirm", false, func(s *site) error {
		a, err := s.agent(id)
		if err == nil {
			v.enrols(s, a, f, true)
		}
		return err
	})
}

// enrols gives a what f says, and tells of it.
func (v view) enrols(s *site, a *agent, f fleet.EnrolFacts, matched bool) {
	maps.Copy(a.RemoteAttributes, f.Attributes)
	s.say(fleet.Enrolled, a.ID, "kind", string(f.Kind), "matched", fmt.Sprint(matched), "token", f.Token)
	if matched && !a.LastSeen.IsZero() && v.f.now.Sub(a.LastSeen) <= fleet.InactiveAfter {
		s.say(fleet.ReEnrolled, a.ID, "address", f.Address, "token", f.Token)
	}
	a.Facts = f
	a.Facts.Attributes, a.Facts.New, a.Facts.Address, a.Facts.Token = nil, false, "", ""
}

func (v view) heard(a *agent, attrs map[string]string) {
	a.LocalAttributes, a.LastSeen, a.stopped = fleet.Reported(attrs), v.f.now, false
	a.Version = a.LocalAttributes["collector.version"]
}

func (v view) Serve(ctx context.Context, r fleet.ServeRequest) (out fleet.Served, err error) {
	if len(r.EffectiveConfig) > fleet.MaxEffective {
		return out, fleet.ErrInvalid
	}
	err = v.in(ctx, "Serve", false, func(s *site) error {
		a, err := s.agent(r.AgentID)
		if err != nil {
			return err
		}
		v.heard(a, r.LocalAttributes)
		if r.Status != nil {
			a.Config = fleet.ConfigStatus{State: r.Status.State, Error: fleet.Text(r.Status.Error)}
		}
		if r.Status != nil || r.Hash != "" && a.status != "" { // silence is the same outcome, of the hash that the agent has now
			if text := fmt.Sprint(a.Config, r.Hash); text != a.status {
				a.status = text
				switch a.Config.State {
				case fleet.ConfigApplied:
					s.say(fleet.Applied, a.ID, "hash", r.Hash)
				case fleet.ConfigFailed:
					s.say(fleet.Failed, a.ID, "hash", r.Hash, "error", a.Config.Error)
				}
			}
		}
		if r.EffectiveConfig != nil && (len(a.loaded) == 0 || !bytes.Equal(a.loaded[0].Body, r.EffectiveConfig)) {
			a.loaded = slices.Insert(a.loaded, 0, fleet.Effective{At: v.f.now, Body: bytes.Clone(r.EffectiveConfig)})
			a.loaded = a.loaded[:min(len(a.loaded), 20)]
		}
		in := fleet.InputOf(slices.Collect(maps.Values(s.pipelines)), a.LocalAttributes, a.RemoteAttributes, strings.Join(v.f.templates, " "))
		c, ok := s.served[in.Key()]
		if !ok {
			if c.Output, err = v.compose(in); err != nil {
				if a.Withheld == "" {
					s.say(fleet.Withheld, a.ID, "error", fleet.Text(err.Error()))
				}
				a.Withheld = fleet.Text(err.Error())
				if last := s.served[a.key]; r.Hash == "" {
					out = fleet.Served{Hash: last.Hash, Content: last.Content}
				} else {
					out = fleet.Served{NotModified: true, Hash: r.Hash}
				}
				return nil
			}
			c.templates = v.f.templates
			gone := slices.DeleteFunc(slices.Clone(s.served[a.key].templates), func(name string) bool { return slices.Contains(c.templates, name) })
			if len(gone) > 0 {
				s.say(fleet.Reduced, in.Key(), "templates", strings.Join(gone, " "))
			}
			s.served[in.Key()] = c
		}
		a.key, a.ServedHash, a.Withheld = in.Key(), c.Hash, ""
		if out = (fleet.Served{NotModified: r.Hash == c.Hash, Hash: c.Hash}); !out.NotModified {
			out.Content = c.Content
		}
		return nil
	})
	return out, err
}

func (v view) compose(in fleettemplates.Input) (fleettemplates.Output, error) {
	b, err := json.MarshalIndent(in, "", "\t")
	switch {
	case !slices.Contains(v.f.templates, fleettemplates.SelfMonitoring):
		return fleettemplates.Output{}, fleettemplates.ErrSelfMonitoring
	case in.OS != "linux" && in.OS != "windows":
		return fleettemplates.Output{}, fleettemplates.ErrInput
	case slices.ContainsFunc(in.Pipelines, func(p fleettemplates.Selected) bool { return p.Document.Features["probe"]["text"] == "fail" }):
		return fleettemplates.Output{}, errors.New("the template fails")
	}
	return fleettemplates.NewOutput(string(b)), err
}

func (v view) Started(ctx context.Context, id, name string, attrs map[string]string) error {
	if id == "" {
		return fleet.ErrInvalid
	}
	return v.in(ctx, "Started", true, func(s *site) error {
		if a, err := s.agent(id); err == nil {
			v.heard(a, attrs)
			a.Name = cmp.Or(fleet.Text(name), a.Name)
		}
		return nil
	})
}

func (v view) Stopped(ctx context.Context, id string) error {
	if id == "" {
		return fleet.ErrInvalid
	}
	return v.in(ctx, "Stopped", true, func(s *site) error {
		if a, err := s.agent(id); err == nil {
			a.stopped = true
		}
		return nil
	})
}

func (v view) Agents(ctx context.Context, q fleet.AgentQuery) (out []fleet.Agent, err error) {
	if q.Limit < 0 || q.Limit > fleet.MaxPage {
		return nil, fleet.ErrInvalid
	}
	err = v.in(ctx, "Agents", false, func(s *site) error {
		for _, id := range slices.Sorted(maps.Keys(s.agents)) {
			if a := s.agents[id].Agent; (q.ID == "" || q.ID == id) && id > q.After && len(out) < cmp.Or(q.Limit, 100) {
				a.RemoteAttributes, a.LocalAttributes = maps.Clone(a.RemoteAttributes), maps.Clone(a.LocalAttributes)
				a.Inactive = a.LastSeen.IsZero() || v.f.now.Sub(a.LastSeen) > fleet.InactiveAfter
				out = append(out, a)
			}
		}
		return nil
	})
	return out, err
}

func (v view) EffectiveConfigs(ctx context.Context, id string, limit int) (out []fleet.Effective, err error) {
	if limit < 1 {
		return nil, fleet.ErrInvalid
	}
	err = v.in(ctx, "EffectiveConfigs", false, func(s *site) error {
		if a := s.agents[id]; a != nil {
			out = slices.Clone(a.loaded[:min(limit, len(a.loaded))])
		}
		return nil
	})
	return out, err
}

func (v view) Revoke(ctx context.Context, id string) error {
	return v.in(ctx, "Revoke", false, func(s *site) error {
		a, err := s.agent(id)
		if errors.Is(err, fleet.ErrRevoked) {
			return nil
		} else if err != nil {
			return err
		}
		a.Revoked = true
		s.say(fleet.Revoked, id)
		return nil
	})
}

func (v view) PutPipeline(ctx context.Context, p fleet.Pipeline, validateOnly bool) (fleet.Revision, error) {
	return v.put(ctx, "PutPipeline", p, validateOnly, 0)
}

func (v view) Restore(ctx context.Context, pipeline string, number int, validateOnly bool) (fleet.Revision, error) {
	all, err := v.revisions(ctx, "Restore", pipeline)
	if err != nil {
		return fleet.Revision{}, err
	}
	if number < 1 || number > len(all) {
		return fleet.Revision{}, fleet.ErrNoRevision
	}
	b, _ := json.Marshal(all[number-1].Document) // which was read from JSON
	return v.put(ctx, "Restore", fleet.Pipeline{Document: b, Disabled: all[number-1].Disabled}, validateOnly, number)
}

func (v view) Revisions(ctx context.Context, pipeline string, before, limit int) (out []fleet.Revision, err error) {
	if before < 0 || limit < 1 || limit > fleet.MaxRevisions {
		return nil, fleet.ErrInvalid
	}
	all, err := v.revisions(ctx, "Revisions", pipeline)
	for _, r := range slices.Backward(all) {
		if (before == 0 || r.Number < before) && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, err
}

func (v view) revisions(ctx context.Context, method, pipeline string) (out []fleet.Revision, err error) {
	err = v.in(ctx, method, false, func(s *site) error {
		if out = slices.Clone(s.history[pipeline]); out == nil {
			return fleet.ErrNoRevision
		}
		return nil
	})
	return out, err
}

// put publishes p, which is the revision restored where that is not 0.
func (v view) put(ctx context.Context, method string, p fleet.Pipeline, validateOnly bool, restored int) (out fleet.Revision, err error) {
	doc, err := fleettemplates.ParseDocument(p.Document)
	if err != nil {
		return out, err
	}
	err = v.in(ctx, method, false, func(s *site) error {
		for key, block := range doc.Features {
			if !slices.Contains(v.f.templates, key) && (len(block) != 1 || block[fleettemplates.Enabled] != false) {
				return fmt.Errorf("%w: no template has the key %s", fleettemplates.ErrDocument, key)
			}
		}
		old := s.pipelines[doc.Metadata.Name]
		out = fleet.Revision{Pipeline: doc.Metadata.Name, Number: old.Number + 1, Document: doc, Disabled: p.Disabled, At: v.f.now, Parsed: 1, Operation: fleet.Created}
		detail := []string{"revision", fmt.Sprint(out.Number)}
		if old.Number > 0 {
			out.Operation = fleet.Updated
		}
		if restored > 0 {
			out.Operation, detail = fleet.Restored, append(detail, "restored", fmt.Sprint(restored))
		}
		a, _ := json.Marshal(old.Document)
		if b, _ := json.Marshal(doc); old.Number > 0 && bytes.Equal(a, b) && old.Disabled == p.Disabled {
			out = old
			return nil
		}
		if _, err := v.compose(fleettemplates.Input{OS: "linux", Pipelines: []fleettemplates.Selected{{Document: doc}}}); err != nil && !p.Disabled {
			return fmt.Errorf("%w: %w", fleet.ErrRefused, err)
		}
		if !validateOnly {
			s.pipelines[out.Pipeline], s.history[out.Pipeline] = out, append(s.history[out.Pipeline], out)
			s.say(fleet.RevisionMade, out.Pipeline, detail...)
		}
		return nil
	})
	return out, err
}

func (v view) Pipelines(ctx context.Context) (out []fleet.Revision, err error) {
	err = v.in(ctx, "Pipelines", false, func(s *site) error {
		for _, name := range slices.Sorted(maps.Keys(s.pipelines)) {
			out = append(out, s.pipelines[name])
		}
		return nil
	})
	return out, err
}

// apart runs fn, a question of a sweep, without the lock, since its answer may call the fake.
func (f *Fake) apart(fn func()) { f.mu.Unlock(); defer f.mu.Lock(); fn() }

func (v view) Sweep(ctx context.Context, p fleet.Probe) (out fleet.SweepReport, err error) {
	err = v.in(ctx, "Sweep", false, func(s *site) error {
		used := map[string]bool{}
		for _, id := range slices.Sorted(maps.Keys(s.agents)) {
			a := s.agents[id]
			used[a.key] = true
			quiet := v.f.now.Sub(a.LastSeen) > fleet.InactiveAfter
			switch {
			case a.Revoked:
			case a.LastSeen.IsZero():
				if p.HasClient == nil || v.f.now.Sub(a.enrolled) < 24*time.Hour {
					continue
				}
				var has bool
				var err error
				v.f.apart(func() { has, err = p.HasClient(ctx, id) })
				if err == nil && !has {
					delete(s.agents, id)
					s.say(fleet.Removed, id)
					out.Removed++
				}
			case quiet && a.silent != fleet.Lapsed:
				was, now := a.silent, fleet.Lapsed
				if p.Arriving != nil && !a.stopped {
					v.f.apart(func() {
						if arriving, err := p.Arriving(ctx, id); err == nil && arriving || err != nil && was == fleet.Deaf {
							now = fleet.Deaf
						}
					})
				} else if p.Arriving == nil && was == fleet.Deaf {
					now = was
				}
				if a.silent = now; now == was {
					continue
				}
				if a.silent == fleet.Deaf {
					out.Deaf++
				} else {
					out.Lapsed++
				}
				s.say(a.silent, id)
			case !quiet && a.silent != "":
				a.silent = ""
				s.say(fleet.Recovered, id)
				out.Recovered++
			}
		}
		for key := range s.served {
			if !used[key] {
				delete(s.served, key)
				out.Compositions++
			}
		}
		return nil
	})
	return out, err
}
