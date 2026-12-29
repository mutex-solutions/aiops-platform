// SPDX-License-Identifier: Apache-2.0

package approval_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{approval.Key}, Signed: []string{"approval"},
		Hooks:   []deftest.Hook{deftest.Gate(approval.Gates, "window", "policy")},
		Provide: func(c *kernel.Context) error { return approval.Key.Provide(c, nil) }})
}

const h = time.Hour

func table(do ...func(*approval.Table)) approval.Table {
	t := approval.Table{Tiers: approval.Tiers{"0": {Approvers: 1}, "1": {Approvers: 1}, "2": {Approvers: 1}, "3": {Approvers: 2}}}.Within(h)
	for _, f := range do {
		f(&t)
	}
	return t
}

func set(n string, r approval.Tier) func(*approval.Table) {
	return func(t *approval.Table) { t.Tiers[n] = r }
}

func raise(to approval.Raises) func(*approval.Table) {
	return func(t *approval.Table) { t.Raise = to }
}

func TestATableIsAtLeastTheFloor(t *testing.T) {
	for name, c := range map[string]struct {
		table approval.Table
		want  string // "" for a good one
	}{
		"the floor":   {table(), ""},
		"more":        {table(raise(approval.Raises{"delete-pod": "L2"}), set("3", approval.Tier{Approvers: 5, Roles: []string{"operator"}, TTL: h})), ""},
		"none":        {approval.Table{}, "the tier 0 is missing"},
		"a tier 4":    {table(set("4", approval.Tier{Approvers: 2, TTL: h})), `no tier "4"`},
		"a tier 01":   {table(set("01", approval.Tier{Approvers: 2, TTL: h})), `no tier "01"`},
		"nobody":      {table(set("0", approval.Tier{TTL: h})), "needs 1 approvers"},
		"one at L3":   {table(set("3", approval.Tier{Approvers: 1, TTL: h})), "needs 2 approvers"},
		"no time":     {table(set("2", approval.Tier{Approvers: 1})), "has no time"},
		"less time":   {table(set("2", approval.Tier{Approvers: 1, TTL: -h})), "has no time"},
		"no role":     {table(set("3", approval.Tier{Approvers: 2, Roles: []string{"platform-admin"}, TTL: h})), "no role of a tenant"},
		"fewer above": {table(set("1", approval.Tier{Approvers: 3, TTL: h})), "asks less than the one below"},
		"a role less": {table(set("2", approval.Tier{Approvers: 1, Roles: []string{"operator"}, TTL: h})), "asks less than the one below"},
		"past L3":     {table(raise(approval.Raises{"delete-pod": "L4"})), "cannot be raised"},
		"to L0":       {table(raise(approval.Raises{"delete-pod": "L0"})), "cannot be raised"},
		"to nothing":  {table(raise(approval.Raises{"delete-pod": ""})), "cannot be raised"},
		"no action":   {table(raise(approval.Raises{"": "L2"})), "cannot be raised"},
	} {
		if err := c.table.Check(); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestAt(t *testing.T) {
	up := table(raise(approval.Raises{"delete-pod": "L2"}))
	for _, c := range []struct {
		action string
		asked  int
		raised bool
		tier   int
		by     int
	}{{"scale", 0, false, 0, 1}, {"scale", 0, true, 1, 1}, {"scale", 2, true, 3, 2}, {"scale", 3, true, 3, 2}, {"delete-pod", 0, false, 2, 1}, {"delete-pod", 1, true, 3, 2}, {"delete-pod", 3, false, 3, 2}} {
		if tier, r := up.At(c.action, c.asked, c.raised); tier != c.tier || r.Approvers != c.by {
			t.Errorf("%s of the tier %d, raised %t, is decided at %d by %d, want %d by %d", c.action, c.asked, c.raised, tier, r.Approvers, c.tier, c.by)
		}
	}
}

// A revision changes with each thing that a person votes on, and with nothing else.
func TestRevision(t *testing.T) {
	at := time.Date(2026, 12, 29, 3, 0, 0, 1000, time.UTC)
	read := approval.Ticket{ID: "t", Digest: [32]byte{1}, Asked: 1, Tier: 1, Quorum: 2, State: approval.Open, Warning: "w", Expires: at,
		Decisions: []approval.Decision{{Subject: "i#ann", Vote: approval.VoteApprove, At: at}, {Subject: "i#bob", Vote: approval.VoteApprove, Void: true, At: at}}}
	for name, c := range map[string]struct {
		do   func(*approval.Ticket)
		same bool
	}{
		"nothing":            {func(*approval.Ticket) {}, true},
		"another zone":       {func(t *approval.Ticket) { t.Expires = at.In(time.FixedZone("x", 3600)) }, true},
		"the order of votes": {func(t *approval.Ticket) { t.Decisions[0], t.Decisions[1] = t.Decisions[1], t.Decisions[0] }, true},
		"no void vote":       {func(t *approval.Ticket) { t.Decisions = t.Decisions[:1] }, true},
		"the plan":           {func(t *approval.Ticket) { t.Digest[31] = 1 }, false},
		"the tier asked for": {func(t *approval.Ticket) { t.Asked = 0 }, false},
		"the tier":           {func(t *approval.Ticket) { t.Tier = 2 }, false},
		"the quorum":         {func(t *approval.Ticket) { t.Quorum = 1 }, false},
		"the warning":        {func(t *approval.Ticket) { t.Warning = "" }, false},
		"what it stands for": {func(t *approval.Ticket) { t.For.Kind = approval.ForRisk }, false},
		"the end":            {func(t *approval.Ticket) { t.Expires = at.Add(time.Microsecond) }, false},
		"a vote more":        {func(t *approval.Ticket) { t.Decisions[1].Void = false }, false},
		"a vote less":        {func(t *approval.Ticket) { t.Decisions[0].Void = true }, false},
		"another vote":       {func(t *approval.Ticket) { t.Decisions[0].Vote = approval.VoteDeny }, false},
	} {
		now := read.Clone()
		c.do(&now)
		if got := now.Revision() == read.Revision(); got != c.same || len(now.Revision()) != 64 {
			t.Errorf("%s: the same revision = %v, want %v", name, got, c.same)
		}
	}
}

// A table of a tenant can only raise that of the site, whose raises it keeps.
func TestOver(t *testing.T) {
	site := table(raise(approval.Raises{"scale": "L2"}), set("3", approval.Tier{Approvers: 2, Roles: []string{"operator"}, TTL: h}))
	own := func(do ...func(*approval.Table)) approval.Table {
		return table(append([]func(*approval.Table){set("3", site.Tiers["3"])}, do...)...)
	}
	for name, c := range map[string]struct {
		own   approval.Table
		scale int // the tier of a scale of the tier 1, 0 for a table that is refused
	}{
		"the same":     {own(), 2},
		"more":         {own(raise(approval.Raises{"scale": "L3"}), set("3", approval.Tier{Approvers: 3, Roles: []string{"viewer", "operator"}, TTL: time.Minute})), 3},
		"another":      {own(raise(approval.Raises{"delete-pod": "L2"})), 2},
		"lowered":      {own(raise(approval.Raises{"scale": "L1"})), 0},
		"no role":      {own(set("3", approval.Tier{Approvers: 2, TTL: h})), 0},
		"more time":    {own(set("2", approval.Tier{Approvers: 1, TTL: 2 * h})), 0},
		"another role": {own(set("3", approval.Tier{Approvers: 2, Roles: []string{"viewer"}, TTL: h})), 0},
	} {
		if err := c.own.Check(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := c.own.Over(site)
		if n, _ := got.At("scale", 1, false); (err == nil) != (c.scale != 0) || err == nil && n != c.scale {
			t.Errorf("%s: a scale of the tier 1 is decided at %d, %v; want %d", name, n, err, c.scale)
		}
	}
	if site.Raise["scale"] != "L2" || len(site.Raise) != 1 {
		t.Errorf("a table of a tenant changes that of the site: %v", site.Raise)
	}
}

// A Deny that a listener gave ends a ticket. One in the place of a listener is an error, also beside
// listeners that allow and raise.
func TestRuled(t *testing.T) {
	type votes = []gate.Vote[approval.Verdict]
	fault := gate.Vote[approval.Verdict]{Row: "gone", Verdict: approval.Deny, Err: &gate.Fault{Gate: "approval/gates", Row: "gone", State: kernel.Pending, Cause: gate.ErrAbsent}}
	yes, no := gate.Vote[approval.Verdict]{Row: "a", Verdict: approval.Allow}, gate.Vote[approval.Verdict]{Row: "freeze", Verdict: approval.Deny}
	for name, c := range map[string]struct {
		d      gate.Decision[approval.Verdict]
		reason string
		err    bool
	}{
		"nobody":       {gate.Decision[approval.Verdict]{Verdict: approval.Allow}, "", false},
		"a raise":      {gate.Decision[approval.Verdict]{Verdict: approval.Raise, Votes: votes{yes}}, "", false},
		"a deny":       {gate.Decision[approval.Verdict]{Verdict: approval.Deny, Votes: votes{yes, no}}, "freeze", false},
		"a fault":      {gate.Decision[approval.Verdict]{Verdict: approval.Deny, Votes: votes{yes, fault}}, "", true},
		"both of them": {gate.Decision[approval.Verdict]{Verdict: approval.Deny, Votes: votes{fault, no}}, "freeze", false},
	} {
		v, reason, err := approval.Ruled(c.d)
		if v != c.d.Verdict || (err != nil) != c.err || err != nil && (!errors.Is(err, approval.ErrGate) || !errors.Is(err, gate.ErrAbsent)) || (reason == "") != (c.reason == "") || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: %s, %q, %v", name, v, reason, err)
		}
	}
}
