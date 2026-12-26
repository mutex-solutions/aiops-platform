// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Provider pages with the engine: a policy is a service of it, and a page an alert. It keeps nothing. Each
// alert carries its mark, the tenant and the incident, by which a page is found again and by which the page
// of another tenant on the same engine is refused.
type Provider struct {
	act    *kernel.Context
	tenant string // whose tree the row is in, "" for none
	c      client
}

// New returns the provider of the activation act. at and key are as in client.
func New(act *kernel.Context, hc *http.Client, at func() (string, func(), error), key func(context.Context) (string, error)) *Provider {
	h, _ := tenants.Scope.From(act)
	return &Provider{act: act, tenant: h.Tenant(), c: client{http: hc, at: at, key: key}}
}

// do runs one call under the lease of the row, and hands fn the tenant.
func (p *Provider) do(ctx context.Context, what string, fn func(tenant string) error) error {
	leave, ok := p.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case h.Tenant() == "":
		return tenants.ErrNoTenant
	case p.tenant != "" && h.Tenant() != p.tenant:
		return errors.New("on-call-provider-external: the call is for another tenant than the one of the row")
	}
	if err := fn(h.Tenant()); err != nil {
		return cmp.Or(ctx.Err(), fmt.Errorf("on-call-provider-external: %s: %w", what, err))
	}
	return nil
}

var (
	errPolicy  = fmt.Errorf("%w: the engine has no service of that id", oncallproviders.ErrUnknownPolicy)
	errPage    = errors.New("the engine has no such page of the incident")
	errMonitor = errors.New("the engine has no heartbeat monitor of the id in the config")
)

// most is how many people an answer names: the first who are asked.
const most = 100

// WhoIsOnCall lists the people of each step of the service, the first step first and each person once.
func (p *Provider) WhoIsOnCall(ctx context.Context, req *oncallproviders.WhoRequest) (out *oncallproviders.OnCall, err error) {
	err = p.do(ctx, "who is on call", func(string) error {
		type user struct {
			UserID, UserName string
			StepNumber       int
		}
		var got struct {
			Service *struct{ OnCallUsers []user }
		}
		if _, err := p.c.ask(ctx, "AiopsWho", map[string]any{"service": req.Policy}, &got); err != nil {
			return err
		}
		if got.Service == nil {
			return errPolicy
		}
		users := got.Service.OnCallUsers
		slices.SortStableFunc(users, func(a, b user) int { return a.StepNumber - b.StepNumber })
		out = &oncallproviders.OnCall{}
		for _, u := range users {
			if len(out.Responders) < most && !slices.ContainsFunc(out.Responders, func(r oncallproviders.Responder) bool { return r.Subject == u.UserID }) {
				out.Responders = append(out.Responders, oncallproviders.Responder{Subject: u.UserID, Name: plain(u.UserName)})
			}
		}
		return nil
	})
	return out, err
}

// Page makes the one alert of the incident. It looks for it first, since an attempt whose answer was lost
// may have made it, and somebody may have closed it since. Two calls at once make one alert: the engine
// refuses a second open one of the same mark, and the loser finds that of the other.
func (p *Provider) Page(ctx context.Context, req *oncallproviders.PageRequest) (out *oncallproviders.PageRef, err error) {
	err = p.do(ctx, "page", func(tenant string) error {
		mark := markOf(tenant, req.IncidentID)
		ref, err := p.find(ctx, req.Policy, mark)
		if err != nil {
			return err
		}
		if ref == "" {
			details := "Key: " + req.Key + "\nPriority: " + req.Priority
			if req.URL != "" {
				details += "\n\n" + req.URL
			}
			var made struct{ CreateAlert *struct{ ID string } }
			_, err = p.c.ask(ctx, "AiopsPage", map[string]any{"input": map[string]any{"serviceID": req.Policy, "summary": req.Title, "details": details,
				"sanitize": true, "dedup": "aiops/" + mark, "meta": []any{map[string]any{"key": "aiops", "value": mark}}}}, &made)
			switch {
			case err != nil:
				if ref, _ = p.find(ctx, req.Policy, mark); ref == "" {
					return err
				}
			case made.CreateAlert == nil || made.CreateAlert.ID == "":
				return errors.New("the engine says nothing of the alert that it was to make")
			default:
				ref = made.CreateAlert.ID
			}
		}
		out = &oncallproviders.PageRef{IncidentID: req.IncidentID, Ref: ref}
		return nil
	})
	return out, err
}

func markOf(tenant, incident string) string { return tenant + "/" + incident }

// find returns the id of the newest alert of the service with the mark, "" for none.
//
// ponytail: it reads the last 1000 alerts of the service, the most that the engine gives at once. An
// incident that is paged for again after more than that has a second alert. Read further pages when a
// service has so many while one incident lasts.
func (p *Provider) find(ctx context.Context, service, mark string) (string, error) {
	var got struct {
		Service *struct{ ID string }
		Alerts  struct {
			Nodes []struct{ ID, MetaValue string }
		}
	}
	if _, err := p.c.ask(ctx, "AiopsFind", map[string]any{"service": service}, &got); err != nil {
		return "", err
	}
	if got.Service == nil {
		return "", errPolicy
	}
	for _, a := range got.Alerts.Nodes {
		if a.MetaValue == mark {
			return a.ID, nil
		}
	}
	return "", nil
}

// status is where an alert stands. None goes back to an earlier one.
type status int

const (
	open status = iota
	acked
	closed
)

// statuses are the words of the engine, in their order.
func statuses() []string {
	return []string{"StatusUnacknowledged", "StatusAcknowledged", "StatusClosed"}
}

// alert is what the engine says of one.
type alert struct {
	Status    string
	MetaValue string
	State     *struct {
		LastEscalation *time.Time // nil until the engine took its first step
		StepNumber     int
		RepeatCount    int
	}
	Service *struct {
		EscalationPolicy *struct {
			Repeat int // -1 for ever
			Steps  []struct{ StepNumber, DelayMinutes int }
		}
	}
	RecentEvents struct{ Nodes []struct{ Message string } } // the newest first
}

// look returns the page of the tenant, its status and the time that the engine has.
func (p *Provider) look(ctx context.Context, tenant string, ref oncallproviders.PageRef) (a *alert, id int, at status, now time.Time, err error) {
	id, err = strconv.Atoi(ref.Ref)
	if err != nil {
		return nil, 0, 0, now, errPage
	}
	var got struct{ Alert *alert }
	if now, err = p.c.ask(ctx, "AiopsLook", map[string]any{"page": id}, &got); err != nil {
		return nil, 0, 0, now, err
	}
	if got.Alert == nil { // its own clean-up took it, or it went with its service
		return nil, 0, 0, now, oncallproviders.ErrGone
	}
	if got.Alert.MetaValue != markOf(tenant, ref.IncidentID) {
		return nil, 0, 0, now, errPage
	}
	if at = status(slices.Index(statuses(), got.Alert.Status)); at < 0 {
		return nil, 0, 0, now, errors.New("the engine has a status of a page that this plugin does not know")
	}
	return got.Alert, id, at, now, nil
}

// Ack acknowledges the alert, after which the engine asks nobody more.
func (p *Provider) Ack(ctx context.Context, req *oncallproviders.PageAction) error {
	return p.set(ctx, "acknowledge", req, acked)
}

// Resolve closes the alert.
func (p *Provider) Resolve(ctx context.Context, req *oncallproviders.PageAction) error {
	return p.set(ctx, "resolve", req, closed)
}

// set brings the page to a status, unless it is there or past it. One with no reference is found by its mark,
// and where there is none, as in a service that the engine does not have, nothing is done.
func (p *Provider) set(ctx context.Context, what string, req *oncallproviders.PageAction, to status) error {
	return p.do(ctx, what, func(tenant string) error {
		ref := req.Page
		if ref.Ref == "" {
			var err error
			switch ref.Ref, err = p.find(ctx, req.Policy, markOf(tenant, ref.IncidentID)); {
			case errors.Is(err, errPolicy):
				return nil
			case err != nil || ref.Ref == "":
				return err
			}
		}
		_, id, at, _, err := p.look(ctx, tenant, ref)
		if err != nil || at >= to {
			return err
		}
		var got struct{ UpdateAlerts []struct{ ID string } }
		_, err = p.c.ask(ctx, "AiopsSet", map[string]any{"page": id, "status": statuses()[to]}, &got)
		return err
	})
}

// Status says where the alert stands, whoever changed it.
func (p *Provider) Status(ctx context.Context, ref *oncallproviders.PageRef) (out *oncallproviders.PageStatus, err error) {
	err = p.do(ctx, "status", func(tenant string) error {
		a, _, at, now, err := p.look(ctx, tenant, *ref)
		if err != nil {
			return err
		}
		switch at {
		case acked:
			out = &oncallproviders.PageStatus{State: oncallproviders.PageAcked, By: a.acker()}
		case closed:
			out = &oncallproviders.PageStatus{State: oncallproviders.PageResolved}
		default:
			out = &oncallproviders.PageStatus{State: oncallproviders.PageOpen, Unanswered: a.over(now)}
		}
		return nil
	})
	return out, err
}

// over reports whether the engine is through with the steps of an open alert: the last one had its time,
// in the last of the repeats. A policy with no step asks nobody at all.
func (a *alert) over(now time.Time) bool {
	if a.Service == nil || a.Service.EscalationPolicy == nil {
		return false
	}
	policy := a.Service.EscalationPolicy
	if len(policy.Steps) == 0 {
		return true
	}
	last := policy.Steps[0]
	for _, s := range policy.Steps {
		if s.StepNumber > last.StepNumber {
			last = s
		}
	}
	s := a.State
	return s != nil && s.LastEscalation != nil && !now.IsZero() && policy.Repeat >= 0 && s.StepNumber >= last.StepNumber && s.RepeatCount >= policy.Repeat &&
		!now.Before(s.LastEscalation.Add(time.Duration(last.DelayMinutes)*time.Minute))
}

// acker returns who acknowledged the alert, as the engine names the person, or "" where it was no person,
// such as this plugin. The engine has no field for it: the first line of its log that says so has the name,
// and behind it, in brackets, the way.
func (a *alert) acker() string {
	for _, e := range slices.Backward(a.RecentEvents.Nodes) {
		if e.Message != "Acknowledged" && !strings.HasPrefix(e.Message, "Acknowledged ") {
			continue
		}
		name, is := strings.CutPrefix(e.Message, "Acknowledged by ")
		if !is {
			return ""
		}
		if strings.HasSuffix(name, ")") { // the way may have brackets of its own: Text Message (SMS)
			for i, open := len(name)-1, 0; i > 0; i-- {
				switch name[i] {
				case ')':
					open++
				case '(':
					open--
				}
				if open == 0 {
					name = strings.TrimSpace(name[:i])
					break
				}
			}
		}
		if name == "[unknown]" {
			return ""
		}
		return plain(name)
	}
	return ""
}

// plain is a name as an answer may hold it.
func plain(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	return strings.ToValidUTF8(name[:min(len(name), 200)], "")
}

// Watched is a Provider with a monitor of the engine: it is a Heartbeater, and a row with no monitor is
// none, so that paging tells the notifiers of a silence itself (ADR-021 decision 4).
type Watched struct {
	*Provider
	Monitor string // that the platform beats
	Direct  string // that the alert router beats, "" for none
	Log     *slog.Logger

	said sync.Once
}

// leastTimeout is the shortest timeout of a monitor with which a restart pages nobody (ADR-021 decision 2).
const leastTimeout = 10

// Heartbeat beats the monitor. It asks for it first, because the engine takes a beat of a monitor that is
// not there, and because a key that has expired then stops the beats: no page could leave, and the monitor
// pages for that.
func (w *Watched) Heartbeat(ctx context.Context) (out *oncallproviders.HeartbeatTarget, err error) {
	err = w.do(ctx, "heartbeat", func(string) error {
		out = &oncallproviders.HeartbeatTarget{}
		var odd []string
		for _, id := range []string{w.Monitor, w.Direct} {
			if id == "" {
				continue
			}
			var got struct {
				HeartbeatMonitor *struct {
					Href, Muted    string
					TimeoutMinutes int
				}
			}
			if _, err := w.c.ask(ctx, "AiopsMonitor", map[string]any{"monitor": id}, &got); err != nil {
				return err
			}
			m := got.HeartbeatMonitor
			if m == nil {
				return errMonitor
			}
			if m.TimeoutMinutes < leastTimeout {
				odd = append(odd, fmt.Sprintf("a monitor has a timeout of %d minutes, and under %d a restart of the site pages somebody", m.TimeoutMinutes, leastTimeout))
			}
			if m.Muted != "" {
				odd = append(odd, "a monitor is muted, so a silence pages nobody")
			}
			if id == w.Direct {
				out.URL = m.Href
				if out.Check() != nil {
					out.URL = ""
					odd = append(odd, "the engine has no https address of its own, so the alert router does not beat its monitor")
				}
			}
		}
		if len(odd) > 0 {
			w.said.Do(func() {
				w.Log.WarnContext(ctx, "the heartbeat monitors of the engine are not as the README asks for", "found", odd)
			})
		}
		return w.c.beat(ctx, w.Monitor)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
