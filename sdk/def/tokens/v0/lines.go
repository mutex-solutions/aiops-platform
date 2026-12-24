// SPDX-License-Identifier: Apache-2.0

package tokens

import (
	"crypto/sha256"
	"crypto/subtle"
	"slices"
	"sync"
	"time"
)

// The times of ADR-001 decision 5.
const (
	useEvery   = time.Minute         // a use is written so often at most
	inUse      = 2*TTL + useEvery    // the last written use may be useEvery older than the last one
	dropAfter  = 24 * time.Hour      // of a secret that nobody used
	reuseAfter = 30 * 24 * time.Hour // of a line that nobody used
)

// Secret is one secret as it is stored. Used is zero until the first use.
type Secret struct {
	Hash         [sha256.Size]byte
	Issued, Used time.Time
}

func (s Secret) is() bool { return !s.Issued.IsZero() }

func (s Secret) inUse(now time.Time) bool { return !s.Used.IsZero() && now.Sub(s.Used) < inUse }

// Line is the secrets of one holder of an agent id, a machine or a cluster: the one in use and,
// during a rotation, the newer one beside it.
type Line struct {
	N int // 1 or 2
	// Beside is true for a line that opened while the agent had another one.
	Beside bool
	Secret Secret
	Newer  Secret // zero for none
}

// last is the last use of the line, or its issue where it had none.
func (l Line) last() time.Time {
	last := l.Secret.Issued
	for _, t := range []time.Time{l.Secret.Used, l.Newer.Used} {
		if t.After(last) {
			last = t
		}
	}
	return last
}

// settle applies what time did to l, and reports whether the line is still there: a newer secret
// that nobody used for a day is dropped, and so is a line that opened beside another; the older
// secret retires once the newer one was used and the older is not in use.
func (l *Line) settle(now time.Time) bool {
	switch {
	case !l.Newer.is():
	case l.Newer.Used.IsZero():
		if now.Sub(l.Newer.Issued) >= dropAfter {
			l.Newer = Secret{}
		}
	case !l.Secret.inUse(now):
		l.Secret, l.Newer = l.Newer, Secret{}
	}
	return !(l.Beside && l.Secret.Used.IsZero() && now.Sub(l.Secret.Issued) >= dropAfter)
}

// Client is one agent as the token service knows it (ADR-001 decision 5): one line of secrets
// for each of at most two holders of its id. Its methods are the rules. They keep nothing and
// lock nothing: a provider reads a Client, asks it, and writes what changed, in one transaction.
type Client struct {
	ID      string
	Kind    Kind
	Pods    int
	Revoked bool
	Lines   []Line
}

// Place is one secret of a Client: the number of its line, and whether it is the newer one.
type Place struct {
	Line  int
	Newer bool
}

func (c Client) clone() Client { c.Lines = slices.Clone(c.Lines); return c }

func (c *Client) settle(now time.Time) {
	kept := c.Lines[:0]
	for _, l := range c.Lines {
		if l.settle(now) {
			kept = append(kept, l)
		}
	}
	c.Lines = kept
}

// Find returns the place of the secret with the hash, as c is stored, and ErrRefused for one that c
// does not have or that has retired, and ErrRevoked for a client that is revoked. It makes four
// comparisons whatever c holds, each in constant time, so an unknown client costs the same.
func (c Client) Find(hash [sha256.Size]byte, now time.Time) (Place, error) {
	var held [4]Secret
	var at [4]Place
	for i, l := range c.Lines[:min(2, len(c.Lines))] {
		held[2*i], at[2*i] = l.Secret, Place{l.N, false}
		held[2*i+1], at[2*i+1] = l.Newer, Place{l.N, true}
	}
	found := -1
	for i, s := range held { // no secret hashes to zeros
		found = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare(hash[:], s.Hash[:]), i, found)
	}
	if found < 0 {
		return Place{}, ErrRefused
	}
	if c.Revoked {
		return Place{}, ErrRevoked
	}
	still := c.clone()
	still.settle(now)
	if !slices.ContainsFunc(still.Lines, func(l Line) bool { return l.Secret.Hash == held[found].Hash || l.Newer.Hash == held[found].Hash }) {
		return Place{}, ErrRefused
	}
	return at[found], nil
}

func (c Client) secret(p Place) *Secret {
	for i := range c.Lines {
		if l := &c.Lines[i]; l.N == p.Line && p.Newer {
			return &l.Newer
		} else if l.N == p.Line {
			return &l.Secret
		}
	}
	return &Secret{}
}

// Use notes a use of the secret at p and reports whether it is to be written: the first one is,
// and then one a minute.
func (c Client) Use(p Place, now time.Time) bool {
	s := c.secret(p)
	if !s.Used.IsZero() && now.Sub(s.Used) < useEvery {
		return false
	}
	s.Used = now
	return true
}

// Open puts a new secret into a line of its own and returns the number of the line. A line that
// is there never ends for it, but one that nobody used for 30 days: with two others it is
// ErrTwoLines.
func (c *Client) Open(hash [sha256.Size]byte, now time.Time) (int, error) {
	if c.Revoked {
		return 0, ErrRevoked
	}
	c.settle(now)
	l := Line{N: 1, Beside: len(c.Lines) > 0, Secret: Secret{Hash: hash, Issued: now}}
	if len(c.Lines) == 2 {
		slices.SortFunc(c.Lines, func(a, b Line) int { return a.last().Compare(b.last()) })
		if now.Sub(c.Lines[0].last()) < reuseAfter+useEvery {
			return 0, ErrTwoLines
		}
		c.Lines = c.Lines[1:]
	}
	if len(c.Lines) == 1 && c.Lines[0].N == 1 {
		l.N = 2
	}
	c.Lines = append(c.Lines, l)
	return l.N, nil
}

// Rotate puts a new secret beside the one at p, whose holder asks for it, and so uses it. A
// newer one that is not in use is replaced, since its holder died before it wrote its file, or
// went back to an earlier copy; an older one that is not in use retires. With both in use it is a
// RotatingError, and the use alone is noted.
func (c *Client) Rotate(p Place, hash [sha256.Size]byte, now time.Time) error {
	s := c.secret(p)
	s.Used = now
	own := s.Hash
	c.settle(now)
	i := slices.IndexFunc(c.Lines, func(l Line) bool { return l.Secret.Hash == own || l.Newer.Hash == own })
	if i < 0 {
		return ErrRefused
	}
	l := &c.Lines[i]
	if l.Newer.is() && l.Newer.inUse(now) {
		other := l.Newer
		if l.Newer.Hash == own {
			other = l.Secret
		}
		return &RotatingError{RetryAfter: other.Used.Add(inUse).Sub(now)}
	}
	l.Newer = Secret{Hash: hash, Issued: now}
	return nil
}

// End ends the line n, or with older the older of its two secrets, whatever uses it. It is
// ErrNotFound for what is not there.
func (c *Client) End(n int, older bool) error {
	i := slices.IndexFunc(c.Lines, func(l Line) bool { return l.N == n })
	switch {
	case i < 0, older && !c.Lines[i].Newer.is():
		return ErrNotFound
	case older:
		c.Lines[i].Secret, c.Lines[i].Newer = c.Lines[i].Newer, Secret{}
	default:
		c.Lines = slices.Delete(c.Lines, i, i+1)
	}
	return nil
}

// Shown is c as it is now, with no hash.
func (c Client) Shown(now time.Time) Client {
	c = c.clone()
	c.settle(now)
	for i := range c.Lines {
		c.Lines[i].Secret.Hash, c.Lines[i].Newer.Hash = [sha256.Size]byte{}, [sha256.Size]byte{}
	}
	return c
}

// budget is how many tokens the client may ask for in one TTL, and at once: a host has five
// token clients, and a cluster four in each pod, which a roll-out starts all together
// (04-c3-agent-fleet-gateway.md section 3.1 token).
func (c Client) budget() (rate, burst float64) {
	if c.Kind == Cluster {
		n := 4 * float64(max(1, c.Pods))
		return n, n
	}
	return 5, 10
}

// Meter watches the budgets of the clients of one process. Its zero value is ready.
//
// ponytail: each replica counts what it serves, so N replicas let N budgets pass unseen. Count
// in kv when hosted has more than one edge replica (S9b).
type Meter struct {
	mu    sync.Mutex
	spent map[string]*spent
}

type spent struct {
	left      float64
	at, alert time.Time
}

// Over counts one token of c and reports whether it is over the budget, and whether to say so:
// once in a TTL.
func (m *Meter) Over(c Client, now time.Time) (over, tell bool) {
	rate, burst := c.budget()
	m.mu.Lock()
	defer m.mu.Unlock()
	const many = 200_000 // clients, before those that asked for nothing in a TTL are forgotten
	if m.spent == nil || len(m.spent) > many {
		kept := map[string]*spent{}
		for id, s := range m.spent {
			if now.Sub(s.at) < TTL {
				kept[id] = s
			}
		}
		m.spent = kept
	}
	s := m.spent[c.ID]
	if s == nil {
		s = &spent{left: burst, at: now}
		m.spent[c.ID] = s
	}
	s.left, s.at = min(burst, s.left+rate*float64(now.Sub(s.at))/float64(TTL)), now
	if s.left >= 1 {
		s.left--
		return false, false
	}
	if !s.alert.IsZero() && now.Sub(s.alert) < TTL {
		return true, false
	}
	s.alert = now
	return true, true
}
