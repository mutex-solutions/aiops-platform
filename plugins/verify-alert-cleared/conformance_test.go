// SPDX-License-Identifier: Apache-2.0

package verifyalertcleared_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	verifyalertcleared "github.com/mutex-solutions/aiops-platform/plugins/verify-alert-cleared"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/conformance"
	verifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// sender is a family whose payload is the list of its signals. A route of it never says that an alert is over.
type sender struct{}

func (sender) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: []signals.Route{{Family: "test", Auth: signals.Bearer()}, {Suffix: "mute", Family: "test-mute", Auth: signals.Bearer(), NoResolve: true}}}, nil
}

func (sender) Parse(_ context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
	p := &signals.Parsed{}
	if json.Unmarshal(raw.Body, &p.Signals) != nil {
		return nil, signals.ErrPayload
	}
	return p, nil
}

// site is the row beside the stored signals and the incidents of its tenants.
type site struct {
	testing.TB
	root      *kernel.Root
	row       *kernel.Fiber
	signals   *signalsfake.Fake
	incidents *incidentsfake.Fake
	clock     *clockfake.Clock
	now       time.Time // of the first write
	n         int
}

func open(t testing.TB, cfg any) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), now: time.Now()}
	var sp, ip, cp kernel.Plugin
	s.signals, sp = signalsfake.New()
	s.incidents, ip = incidentsfake.New()
	s.clock, cp = clockfake.NewAt(s.now)
	kerneltest.Mount(s.root, sp, ip, cp, kernel.Define(kernel.Plugin{ID: "test/sender", Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error { return signals.Key.Of(c).Register(c, "sender", sender{}) }}))
	s.row = s.root.Plugin(verifyalertcleared.Plugin, cfg)
	return s
}

// hears has the sender say that the alert has the state, since at.
func (s *site) hears(path, id string, state signals.State, at time.Time) {
	s.Helper()
	x := signals.Signal{Kind: signals.Alert, State: state, SourceID: id, IdempotencyKey: id + "/1", StartsAt: s.now.Add(-time.Hour)}
	if state == signals.Resolved {
		x.EndsAt = at
	}
	raw, err := json.Marshal([]signals.Signal{x})
	if err == nil {
		_, err = s.signals.Deliver(tenantsfake.As(s.Context(), "acme"), path, raw)
	}
	if err != nil {
		s.Fatal(err)
	}
}

// change returns a change that was applied at the time of the site, for an incident of acme with alerts.
func (s *site) change(alerts ...incidents.Alert) changes.Change {
	s.Helper()
	s.n++
	c := changes.Change{ID: fmt.Sprint("change-", s.n), State: changes.Verifying, Applied: s.now, Updated: s.now.Add(time.Second)}
	key, err := entity.New(entity.Workload, "prod", "shop", "Deployment", fmt.Sprint("web-", s.n))
	if err != nil {
		s.Fatal(err)
	}
	in := s.incidents.Apply("acme", signals.Placement{Key: key, Fingerprint: c.ID, Rule: correlator.Open})
	s.incidents.Tie("acme", in.ID, c.ID, alerts...)
	return c
}

func alert(row, id string) incidents.Alert { return incidents.Alert{Row: row, SourceID: id} }

// The obligations half of the suite of verifiers runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountVerifiers) }

// MountVerifiers is the mount that step 5 of plugin check looks up by its name.
func MountVerifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := open(t, nil)
	s.hears("sender", "over", signals.Resolved, s.now.Add(time.Minute))
	s.hears("sender", "fires", signals.Firing, s.now)
	return conformance.Contribution(s.row, map[verifiers.Finding]changes.Change{
		verifiers.Cleared: s.change(alert("sender", "over")), verifiers.NotYet: s.change(alert("sender", "over"), alert("sender", "fires")),
		verifiers.Unreadable: s.change()}), s.root
}

// What the alerts of the incident say, and what the ledger makes of it when the write is there.
func TestWhatTheAlertsSay(t *testing.T) {
	const quiet = 5 * time.Minute
	for name, c := range map[string]struct {
		alerts []incidents.Alert
		later  time.Duration // than the write
		found  verifiers.Finding
	}{
		"an alert that ended after the write":                        {[]incidents.Alert{alert("sender", "after")}, 0, verifiers.Cleared},
		"one of two still fires":                                     {[]incidents.Alert{alert("sender", "after"), alert("sender", "fires")}, time.Hour, verifiers.NotYet},
		"an alert that ended before the write":                       {[]incidents.Alert{alert("sender", "before")}, quiet - time.Second, verifiers.Unreadable},
		"the same, once it was quiet long enough":                    {[]incidents.Alert{alert("sender", "before")}, quiet, verifiers.Cleared},
		"the same beside one that fires":                             {[]incidents.Alert{alert("sender", "before"), alert("sender", "fires")}, 0, verifiers.NotYet},
		"an alert whose sender has a clock ahead":                    {[]incidents.Alert{alert("sender", "ahead")}, 0, verifiers.Cleared},
		"an alert that came back after it was over before":           {[]incidents.Alert{alert("sender", "again")}, quiet, verifiers.NotYet},
		"an alert of a sender that never tells the end":              {[]incidents.Alert{alert("sender/mute", "fires")}, time.Hour, verifiers.Unreadable},
		"the same beside one that is over":                           {[]incidents.Alert{alert("sender/mute", "fires"), alert("sender", "after")}, time.Hour, verifiers.Unreadable},
		"the same beside one that fires and whose sender tells":      {[]incidents.Alert{alert("sender/mute", "fires"), alert("sender", "fires")}, time.Hour, verifiers.NotYet},
		"an alert that is not kept any more":                         {[]incidents.Alert{alert("sender", "gone")}, time.Hour, verifiers.Unreadable},
		"an alert of the id from another row":                        {[]incidents.Alert{alert("other", "after")}, time.Hour, verifiers.Unreadable},
		"an incident with no alert, as that of a control that fails": {nil, time.Hour, verifiers.Unreadable},
	} {
		s := open(t, map[string]any{"quiet": quiet.String()})
		for id, at := range map[string]time.Time{"after": s.now.Add(time.Millisecond), "before": s.now.Add(-time.Minute), "ahead": s.now.Add(time.Hour)} {
			s.hears("sender", id, signals.Resolved, at)
		}
		s.hears("sender", "again", signals.Resolved, s.now.Add(-time.Minute))
		s.signals.Advance(time.Minute)
		s.hears("sender", "again", signals.Firing, s.now)
		s.hears("sender", "fires", signals.Firing, s.now)
		s.hears("sender/mute", "fires", signals.Firing, s.now)
		s.clock.Advance(c.later)
		rec, vp := verifiersfake.New()
		kerneltest.Mount(s.root, vp)
		if err := s.row.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		v, ok := rec.Contribution(verifyalertcleared.Name)
		if !ok {
			t.Fatal("the row registers no verifier")
		}
		of := s.change(c.alerts...)
		if got, err := v.Verify(tenantsfake.As(t.Context(), "acme"), of); err != nil || got != c.found {
			t.Errorf("%s: %q, %v; want %q", name, got, err, c.found)
		}
		if got, err := v.Verify(tenantsfake.As(t.Context(), "globex"), of); err != nil || got != verifiers.Unreadable {
			t.Errorf("%s, asked for another tenant: %q, %v", name, got, err)
		}
		want := map[verifiers.Finding]changes.Verdict{verifiers.Cleared: changes.VerdictCleared, verifiers.NotYet: changes.VerdictStillPresent, verifiers.Unreadable: changes.VerdictUncertain}[c.found]
		got, reason, _ := verifiers.Judge([]verifiers.Answer{{Question: verifiers.Condition, Finding: c.found}, {Question: verifiers.Write, Finding: verifiers.Written}}, true)
		if got != want || (reason == changes.NoData) != (got == changes.VerdictUncertain) {
			t.Errorf("%s: the verdict is %q for %q, want %q", name, got, reason, want)
		}
	}
}

// An alert that was heard to be over before the write ended before it, whatever the clock of its sender says.
func TestASenderWithAClockAheadGainsNothing(t *testing.T) {
	s := open(t, nil)
	rec, vp := verifiersfake.New()
	kerneltest.Mount(s.root, vp)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.hears("sender", "ahead", signals.Resolved, s.now.Add(time.Hour))
	v, ok := rec.Contribution(verifyalertcleared.Name)
	if !ok {
		t.Fatal("the row registers no verifier")
	}
	c := s.change(alert("sender", "ahead"))
	c.Applied = s.now.Add(time.Minute)
	s.clock.Advance(2 * time.Minute)
	if got, err := v.Verify(tenantsfake.As(t.Context(), "acme"), c); err != nil || got != verifiers.Unreadable {
		t.Errorf("a minute after the write: %q, %v; want %q", got, err, verifiers.Unreadable)
	}
	s.clock.Advance(4 * time.Minute)
	if got, err := v.Verify(tenantsfake.As(t.Context(), "acme"), c); err != nil || got != verifiers.Cleared {
		t.Errorf("once it was quiet for five minutes: %q, %v; want %q", got, err, verifiers.Cleared)
	}
}

// A repeat after the write is not a second end, even where the sender gives no time.
func TestARepeatedEndWaitsForQuiet(t *testing.T) {
	s := open(t, nil)
	rec, vp := verifiersfake.New()
	kerneltest.Mount(s.root, vp)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	v, ok := rec.Contribution(verifyalertcleared.Name)
	if !ok {
		t.Fatal("the row registers no verifier")
	}
	ends := map[string]time.Time{"silent": {}, "ahead": s.now.Add(time.Hour)}
	for id, at := range ends {
		s.hears("sender", id, signals.Resolved, at)
	}
	s.signals.Advance(2 * time.Minute)
	s.clock.Advance(2 * time.Minute)
	check := func(id string, want verifiers.Finding) {
		t.Helper()
		c := s.change(alert("sender", id))
		c.Applied = s.now.Add(time.Minute)
		if got, err := v.Verify(tenantsfake.As(t.Context(), "acme"), c); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", id, got, err, want)
		}
	}
	for id, at := range ends {
		s.hears("sender", id, signals.Resolved, at)
		check(id, verifiers.Unreadable)
	}
	// Some senders reuse the id without a new start. A firing separates the two ends.
	s.signals.Advance(time.Second)
	s.hears("sender", "ahead", signals.Firing, s.now)
	check("ahead", verifiers.NotYet)
	s.signals.Advance(time.Minute)
	s.clock.Advance(time.Minute)
	s.hears("sender", "ahead", signals.Resolved, ends["ahead"])
	check("ahead", verifiers.Cleared)
	s.hears("sender", "new", signals.Resolved, time.Time{})
	check("new", verifiers.Cleared)
	s.clock.Advance(3 * time.Minute)
	check("silent", verifiers.Cleared)
}

// Nobody could look: the ledger hears an error, and no finding.
func TestAStoreThatFailsIsNoFinding(t *testing.T) {
	s := open(t, nil)
	rec, vp := verifiersfake.New()
	kerneltest.Mount(s.root, vp)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	v, ok := rec.Contribution(verifyalertcleared.Name)
	if !ok {
		t.Fatal("the row registers no verifier")
	}
	away := errors.New("the store is away")
	s.incidents.Fail(away)
	if got, err := v.Verify(tenantsfake.As(t.Context(), "acme"), changes.Change{ID: "change-1"}); got != "" || !errors.Is(err, away) {
		t.Errorf("Verify = %q, %v", got, err)
	}
}

func TestConfigIsChecked(t *testing.T) {
	for quiet, good := range map[string]bool{"0s": true, "5m": true, "24h": true, "25h": false, "-1s": false} {
		if _, err := verifyalertcleared.Plugin.Decode(map[string]any{"quiet": quiet}); (err == nil) != good {
			t.Errorf("quiet %s: %v", quiet, err)
		}
	}
}
