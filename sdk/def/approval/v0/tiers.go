// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// MaxTier is the highest tier, L3 (00-decisions.md section 2.2).
const MaxTier = 3

// Tier is what one tier asks for.
type Tier struct {
	// Approvers is how many distinct people have to approve: one at least, and two at tier 3.
	Approvers int `json:"approvers"`
	// Roles are roles of the tenant that each approver holds too, beside approvals.decide.
	Roles []string `json:"roles"`
	// TTL is how long a ticket is open. 0 is the time of the provider's config.
	TTL time.Duration `json:"ttl"`
}

// Tiers says what each tier asks for, by the number of the tier.
type Tiers map[string]Tier

// Raises says at which higher tier an action is decided, by the action class: "L1" to "L3".
type Raises map[string]string

// Table is the tier table. It can only add to the floor: that of the site to what Check asks, and
// that of a tenant to that of the site (Over).
type Table struct {
	Tiers Tiers
	Raise Raises
}

// Within returns a copy in which each tier that names no time has ttl.
func (t Table) Within(ttl time.Duration) Table {
	t.Tiers = maps.Clone(t.Tiers)
	for n, r := range t.Tiers {
		if r.TTL == 0 {
			r.TTL = ttl
			t.Tiers[n] = r
		}
	}
	return t
}

func (t Table) tier(n int) Tier { return t.Tiers[strconv.Itoa(n)] }

// level is the number of a tier that Raises names, 0 for none.
func level(s string) int { return slices.Index([]string{"", "L1", "L2", "L3"}, s) }

// Check refuses a table that lacks a tier or names another, one below the floor, one in which a
// higher tier asks less than a lower one, since a raise would then loosen, and a raise to no tier.
func (t Table) Check() error {
	for n := range t.Tiers {
		if i, err := strconv.Atoi(n); err != nil || i < 0 || i > MaxTier || strconv.Itoa(i) != n {
			return fmt.Errorf("tiers: there is no tier %q", n)
		}
	}
	var before Tier
	for i := range MaxTier + 1 {
		_, ok := t.Tiers[strconv.Itoa(i)]
		r, floor := t.tier(i), 1
		if i == MaxTier {
			floor = 2
		}
		switch {
		case !ok:
			return fmt.Errorf("tiers: the tier %d is missing", i)
		case r.Approvers < floor:
			return fmt.Errorf("tiers: the tier %d needs %d approvers at least", i, floor)
		case r.TTL <= 0:
			return fmt.Errorf("tiers: a ticket of the tier %d has no time", i)
		case r.Approvers < before.Approvers || !holds(r.Roles, before.Roles):
			return fmt.Errorf("tiers: the tier %d asks less than the one below", i)
		}
		for _, role := range r.Roles {
			if (tenants.Binding{Subject: "x", Role: tenants.Role(role)}).Validate() != nil {
				return fmt.Errorf("tiers: %q is no role of a tenant", role)
			}
		}
		before = r
	}
	for action, to := range t.Raise {
		if !oneWord(action) || level(to) < 1 {
			return fmt.Errorf("raise: %q cannot be raised to %q", action, to)
		}
	}
	return nil
}

// Over returns the table of a tenant on top of site, whose raises hold for the tenant too. It
// refuses one that asks less than site anywhere: fewer approvers, a role less or more time at a
// tier, or a lower tier for an action. Both passed Check.
func (t Table) Over(site Table) (Table, error) {
	for i := range MaxTier + 1 {
		own, base := t.tier(i), site.tier(i)
		if own.Approvers < base.Approvers || own.TTL > base.TTL || !holds(own.Roles, base.Roles) {
			return Table{}, fmt.Errorf("tiers: the tier %d of the tenant asks less than that of the site", i)
		}
	}
	raise := maps.Clone(site.Raise)
	if raise == nil {
		raise = Raises{}
	}
	for action, to := range t.Raise {
		if level(to) < level(raise[action]) {
			return Table{}, errors.New("raise: the tenant decides " + strconv.Quote(action) + " at a lower tier than the site")
		}
		raise[action] = to
	}
	return Table{Tiers: t.Tiers, Raise: raise}, nil
}

// At returns the tier at which a request of the tier asked for the action is decided, and what that
// one asks for. With raised a listener of Gates asks for one more. t passed Check.
func (t Table) At(action string, asked int, raised bool) (int, Tier) {
	n := max(asked, level(t.Raise[action]))
	if raised {
		n = min(n+1, MaxTier)
	}
	return n, t.tier(n)
}

// holds reports whether roles has each of need.
func holds(roles, need []string) bool {
	return !slices.ContainsFunc(need, func(r string) bool { return !slices.Contains(roles, r) })
}
