// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// The time after which a secret is out of use. A use may be written a minute late.
const idle = 2*tokens.TTL + 2*time.Minute

func (e *env) rotate(what, id, secret string) string {
	e.Helper()
	s, err := e.v.Reissue(e.Context(), id, secret, 0)
	if err != nil {
		e.Fatalf("%s: Reissue = %v", what, err)
	}
	return s
}

// rotation is the first table of ADR-001 decision 5, one agent for each row.
func rotation(e *env) {
	g := e.grant(a, 50)
	start := func() (id, secret string) {
		agent := host(a)
		secret = e.issue(g, agent)
		e.asks("the first secret", nil, agent.ID, secret)
		return agent.ID, secret
	}

	id, old := start()
	newer := e.rotate("one secret", id, old)
	e.asks("one secret: both", nil, id, old, newer)

	id, old = start()
	lost := e.rotate("the first run", id, old)
	newer = e.rotate("a newer one that was never used", id, old)
	e.checks("the secret of a run that died", tokens.ErrRefused, id, lost)
	e.asks("a newer one that was never used is replaced", nil, id, old, newer)

	id, old = start()
	once := e.rotate("the first run", id, old)
	e.asks("the newer one is used once", nil, id, once)
	for range 4 { // the host went back to an earlier copy of its file
		e.Advance(tokens.TTL / 2)
		e.asks("the older one goes on", nil, id, old)
	}
	e.Advance(2 * time.Minute)
	newer = e.rotate("a newer one that was used once and is not in use", id, old)
	e.checks("the newer one that was not in use", tokens.ErrRefused, id, once)
	e.asks("a newer one that is not in use is replaced", nil, id, old, newer)

	id, old = start()
	newer = e.rotate("the first run", id, old)
	for range 5 {
		e.asks("the newer one is in use", nil, id, newer)
		e.Advance(tokens.TTL / 2)
	}
	e.checks("the older one out of use", tokens.ErrRefused, id, old)
	third := e.rotate("an older one that is not in use", id, newer)
	e.asks("the older one out of use", tokens.ErrRefused, id, old)
	e.asks("an older one that is not in use retires", nil, id, newer, third)

	id, old = start()
	newer = e.rotate("the first run", id, old)
	e.asks("both are in use", nil, id, old, newer)
	for _, holder := range []string{old, newer} {
		_, err := e.v.Reissue(e.Context(), id, holder, 0)
		var busy *tokens.RotatingError
		if !errors.Is(err, tokens.ErrRotating) || !errors.As(err, &busy) || busy.RetryAfter <= tokens.TTL || busy.RetryAfter > idle {
			e.Errorf("both in use: Reissue = %v, %+v; want ErrRotating with the rest of two TTLs", err, busy)
		}
	}
	e.asks("both in use: nothing changes", nil, id, old, newer)

	// The older one goes on while it is in use, and until the newer one was used.
	id, old = start()
	newer = e.rotate("the first run", id, old)
	e.Advance(2*tokens.TTL + 10*time.Minute)
	e.asks("an older one out of use beside one that nobody used", nil, id, old)
	e.asks("the newer one", nil, id, newer)
	e.Advance(2*tokens.TTL - time.Second)
	e.checks("an older one one second before two TTLs", nil, id, old)
	e.Advance(idle - 2*tokens.TTL)
	e.checks("an older one after two TTLs", tokens.ErrRefused, id, old)
	e.asks("the newer one, alone", nil, id, newer)

	// A call of Reissue is a use too: the holder of a newer secret that asked for no token yet
	// does not lose it to the holder of the older one.
	id, old = start()
	newer = e.rotate("the first run", id, old)
	_, err := e.v.Reissue(e.Context(), id, newer, 0)
	e.is("Reissue by the newer one while the older is in use", err, tokens.ErrRotating)
	_, err = e.v.Reissue(e.Context(), id, old, 0)
	e.is("Reissue by the older one after it", err, tokens.ErrRotating)
	e.checks("both", nil, id, old, newer)
}

func abandoned(e *env) {
	g := e.grant(a, 9)
	agent := host(a)
	first := e.issue(g, agent)
	e.asks("the first secret", nil, agent.ID, first)
	newer := e.rotate("a rotation", agent.ID, first)
	beside := e.issue(g, agent)
	e.Advance(24*time.Hour - time.Minute)
	e.checks("one minute before a day", nil, agent.ID, first, newer, beside)
	e.Advance(time.Minute)
	e.checks("the first secret after a day", nil, agent.ID, first)
	e.asks("a rotation and a line that nobody used for a day", tokens.ErrRefused, agent.ID, newer, beside)
	e.asks("the one that stays", nil, agent.ID, first)

	// The first line never ends by itself, although nobody used it.
	other := host(a)
	unused := e.issue(g, other)
	e.Advance(29 * 24 * time.Hour)
	e.asks("the first line after 29 days", nil, other.ID, unused)
}

// enrolment is the second table of ADR-001 decision 5.
func enrolment(e *env) {
	raw, text := e.token(a, 50)
	g := tokens.Grant{Tenant: a, ID: raw.ID}
	agent := host(a)
	lines := func(want ...int) tokens.Client {
		e.Helper()
		c, err := e.v.Client(e.as(a), agent.ID)
		var got []int
		for _, l := range c.Lines {
			got = append(got, l.N)
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			e.Errorf("the lines of the agent are %v, %v; want %v", got, err, want)
		}
		return c
	}
	first := e.issue(g, agent)
	lines(1)
	e.asks("no line: the first one", nil, agent.ID, first)
	next := e.rotate("one line, whatever its state", agent.ID, first)
	second := e.issue(g, agent)
	lines(1, 2)
	e.asks("one line: a second beside it, and nothing ends", nil, agent.ID, first, next, second)

	_, err := e.v.Issue(e.Context(), g, agent)
	e.is("two lines that are in use", err, tokens.ErrTwoLines)
	for range 5 { // the second machine is away for 25 days, the first one not
		e.Advance(5 * 24 * time.Hour)
		e.asks("the first machine", nil, agent.ID, next)
	}
	_, err = e.v.Issue(e.Context(), g, agent)
	e.is("two lines, one with no use for 25 days", err, tokens.ErrTwoLines)
	e.asks("neither line ended", nil, agent.ID, next)
	e.checks("neither line ended", nil, agent.ID, next, second)
	e.Advance(5*24*time.Hour + 2*time.Minute)
	third := e.issue(g, agent)
	lines(1, 2)
	e.asks("the line with no use for 30 days", tokens.ErrRefused, agent.ID, second)
	e.asks("the line in use, and the new one", nil, agent.ID, next, third)

	// What was refused spent no use of the token.
	for left := 50 - 3; left > 0; left-- {
		e.issue(g, host(a))
	}
	_, err = e.v.CheckBootstrap(e.Context(), text, netip.Addr{})
	e.is("the token after its last use", err, tokens.ErrSpent)
}

// threeMachines tells ADR-001 decision 5 (a) from its other options.
func threeMachines(e *env) {
	g := e.grant(a, 9)
	shared := host(a)
	one, two := e.issue(g, shared), e.issue(g, shared)
	_, err := e.v.Issue(e.Context(), g, shared)
	e.is("the third machine under the same id", err, tokens.ErrTwoLines)
	own := host(a) // so its match does not hold, and fleet makes a new agent
	three := e.issue(g, own)
	e.Advance(20 * time.Minute) // each fetches its package
	e.asks("the first and the second machine", nil, shared.ID, one, two)
	e.asks("the third machine", nil, own.ID, three)
}

func offForAnHour(e *env) {
	g := e.grant(a, 9)
	agent := host(a)
	own := e.issue(g, agent)
	e.asks("the host", nil, agent.ID, own)
	second := e.issue(g, agent)
	e.asks("the second machine", nil, agent.ID, second)
	next := e.rotate("the first rotation of the second machine", agent.ID, second)
	e.asks("the second machine", nil, agent.ID, next)
	e.Advance(time.Hour)
	last := e.rotate("its second rotation", agent.ID, next)
	e.asks("the second machine", nil, agent.ID, last)
	e.asks("the host when it is back", nil, agent.ID, own)
}

func atOnce(e *env) {
	const rounds, calls = 5, 3
	for range rounds {
		g := e.grant(a, 9)
		agent := host(a)
		secrets, errs := make([]string, calls), make([]error, calls)
		var wg sync.WaitGroup
		for i := range calls {
			wg.Go(func() { secrets[i], errs[i] = e.v.Issue(e.Context(), g, agent) })
		}
		wg.Wait()
		given := []string{}
		for i, err := range errs {
			if err == nil {
				given = append(given, secrets[i])
				continue
			}
			e.is("an enrolment beside two others", err, tokens.ErrTwoLines)
		}
		if len(given) != 2 {
			e.Fatalf("%d of three enrolments at once got a line, want two", len(given))
		}
		e.asks("the two enrolments", nil, agent.ID, given...)

		// Two runs of one holder: the later one replaces the secret of the other.
		for i := range 2 {
			wg.Go(func() { secrets[i], errs[i] = e.v.Reissue(e.Context(), agent.ID, given[0], 0) })
		}
		wg.Wait()
		works := 0
		for i := range 2 {
			if errs[i] != nil {
				e.Errorf("one of two rotations at once = %v", errs[i])
			} else if e.ask(agent.ID, secrets[i]) == nil {
				works++
			}
		}
		if works != 1 {
			e.Errorf("%d secrets of two rotations at once are good, want one", works)
		}
		e.asks("the older secret and the other line", nil, agent.ID, given...)
	}
}

func operator(e *env) {
	g := e.grant(a, 9)
	agent := host(a)
	first := e.issue(g, agent)
	e.asks("the first secret", nil, agent.ID, first)
	newer := e.rotate("a rotation", agent.ID, first)
	second := e.issue(g, agent)
	c, err := e.v.Client(e.as(a), agent.ID)
	if err != nil || len(c.Lines) != 2 || c.Revoked || c.Kind != tokens.Host {
		e.Fatalf("the client is %+v, %v", c, err)
	}
	for _, l := range c.Lines {
		if l.Secret.Hash != ([32]byte{}) || l.Newer.Hash != ([32]byte{}) {
			e.Error("Client shows a hash")
		}
		if l.Secret.Issued.IsZero() || (l.N == 1) == l.Secret.Used.IsZero() || (l.N == 1) == l.Newer.Issued.IsZero() {
			e.Errorf("the line %d shows %+v", l.N, l)
		}
	}
	e.is("the older secret of a line with one", e.v.Retire(e.as(a), agent.ID, 2, true), tokens.ErrNotFound)
	e.is("a line that is not there", e.v.Retire(e.as(a), agent.ID, 3, false), tokens.ErrNotFound)
	e.must("Retire of the older secret", e.v.Retire(e.as(a), agent.ID, 1, true))
	e.asks("the older secret", tokens.ErrRefused, agent.ID, first)
	e.asks("the others", nil, agent.ID, newer, second)
	e.must("Retire of a line", e.v.Retire(e.as(a), agent.ID, 1, false))
	e.asks("the line", tokens.ErrRefused, agent.ID, newer)
	e.asks("the other line", nil, agent.ID, second)
	again := e.issue(g, agent) // in the place of the line that ended
	e.asks("a line after it", nil, agent.ID, second, again)
	e.must("Revoke", e.v.Revoke(e.as(a), agent.ID))
	e.asks("a revoked agent", tokens.ErrRevoked, agent.ID, second, again)
	if c, err := e.v.Client(e.as(a), agent.ID); err != nil || !c.Revoked {
		e.Errorf("a revoked client is %+v, %v", c, err)
	}
	alone := host(a)
	last := e.issue(g, alone)
	e.must("Retire of the only line", e.v.Retire(e.as(a), alone.ID, 1, false))
	e.asks("the only line", tokens.ErrRefused, alone.ID, last)
	e.asks("an enrolment after it", nil, alone.ID, e.issue(g, alone))
}
