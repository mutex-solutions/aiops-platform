// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
)

func hash(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("%q is no hash", s)
	}
	return [32]byte(b)
}

// The hashes were computed from the text of Digest and Link by a program in another
// language. A chain that is stored has them for good, so this test changes with the major of
// the definition alone.
func TestHashesAreThoseOfTheWrittenForm(t *testing.T) {
	at := time.Date(2026, 12, 23, 8, 2, 3, 40_500_000, time.FixedZone("", 7*3600))
	one := audit.Event{Seq: 1, At: at, Plugin: "aiops/reload", Row: "reload", Record: audit.Record{Actor: "user:ada",
		Action: "composition.applied", Object: "7", Detail: map[string]string{"plan": "é<&>", "change": "17"}}}
	one.Digest = audit.Digest(one.Detail)
	if want := hash(t, "833195f84e8ad561713fc10e7cf96e87b6efea162788b4eabdda1a6293f67300"); one.Digest != want {
		t.Errorf("Digest = %x, want %x", one.Digest, want)
	}
	first := audit.Link([32]byte{}, "acme", one)
	if want := hash(t, "95b5f228ee402f8c354ad8c127a5788454aeab89c65c4f9f5ed41ee9450041b8"); first != want {
		t.Errorf("Link of the first event = %x, want %x", first, want)
	}
	two := audit.Event{Seq: 2, At: at.Add(959_500 * time.Microsecond).Truncate(time.Second), Plugin: "aiops/reload",
		Record: audit.Record{Action: "bare"}, Digest: audit.Digest(nil)}
	if got, want := audit.Link(first, "acme", two), hash(t, "131522ddca66845b6042455172165d20eb341a33b29b2303c436d907a4941701"); got != want {
		t.Errorf("Link of the second event = %x, want %x", got, want)
	}
	if audit.Digest(nil) != audit.Digest(map[string]string{}) {
		t.Error("no detail and an empty one have two digests")
	}
}

// chained is a page of n events, sealed after each seq of seals by the event that follows it.
func chained(n int, seals ...int64) audit.Page {
	p := audit.Page{Tenant: "acme"}
	at := p.Prev
	for i := range int64(n) {
		e := audit.Event{Seq: i + 1, At: time.Unix(i, 0), Plugin: "test/plugin", Record: audit.Record{Action: "toy.changed"}}
		if slices.Contains(seals, i) {
			p.Head = audit.Checkpoint{Seq: i, Hash: at}
			p.Checkpoints = append(p.Checkpoints, p.Head)
			e.Record = p.Head.Record()
		}
		e.Digest = audit.Digest(e.Detail)
		at = audit.Link(at, p.Tenant, e)
		p.Events = append(p.Events, e)
	}
	return p
}

// relink gives the events of p the seqs and digests of their place, as a forger would, and
// leaves the seals.
func relink(p audit.Page) audit.Page {
	p.Events = slices.Clone(p.Events)
	for i := range p.Events {
		p.Events[i].Seq, p.Events[i].Digest = p.After+int64(i)+1, audit.Digest(p.Events[i].Detail)
	}
	return p
}

func TestVerifyRefusesAForgedPage(t *testing.T) {
	if err := audit.Verify(chained(8, 2, 6)); err != nil {
		t.Fatalf("a chain as it was written: %v", err)
	}
	for name, forge := range map[string]func(*audit.Page){
		"no event 2":                 func(p *audit.Page) { p.Events = slices.Delete(slices.Clone(p.Events), 1, 2) },
		"no event 2, numbered again": func(p *audit.Page) { p.Events = slices.Delete(slices.Clone(p.Events), 1, 2); *p = relink(*p) },
		"two events in another order": func(p *audit.Page) {
			p.Events = slices.Clone(p.Events)
			p.Events[3], p.Events[4] = p.Events[4], p.Events[3]
			p.Events[3].Object = "x"
			*p = relink(*p)
		},
		"another id":               func(p *audit.Page) { p.Tenant = "other" },
		"a first page with a Prev": func(p *audit.Page) { p.Prev[0] = 1 },
		"a negative After":         func(p *audit.Page) { p.After = -1 },
		"another head":             func(p *audit.Page) { p.Head.Hash[0]++ },
		"another checkpoint": func(p *audit.Page) {
			p.Checkpoints = slices.Clone(p.Checkpoints)
			p.Checkpoints[0].Hash[0]++
		},
		"a head below a seal": func(p *audit.Page) { p.Head, p.Checkpoints = p.Checkpoints[0], p.Checkpoints[:1] },
		"no head":             func(p *audit.Page) { p.Head, p.Checkpoints = audit.Checkpoint{}, nil },
		"a seal of itself": func(p *audit.Page) {
			p.Events = slices.Clone(p.Events)
			p.Events[6].Record = audit.Checkpoint{Seq: 7}.Record()
			*p = relink(*p)
		},
		"a seal with no hash": func(p *audit.Page) {
			p.Events = slices.Clone(p.Events)
			p.Events[6].Detail = nil
			*p = relink(*p)
		},
		"a byte that is no text": func(p *audit.Page) {
			p.Events = slices.Clone(p.Events)
			p.Events[7].Row = "\xff"
		},
	} {
		p := chained(8, 2, 6)
		forge(&p)
		if err := audit.Verify(p); !errors.Is(err, audit.ErrBroken) {
			t.Errorf("%s: %v, want ErrBroken", name, err)
		}
	}
}

// Two pages of one chain verify together, and a second page of another chain does not.
func TestVerifyHoldsThePagesTogether(t *testing.T) {
	whole := chained(8, 2, 6)
	first, second := whole, whole
	first.Events, first.Checkpoints = whole.Events[:4], whole.Checkpoints[:1]
	second.Events, second.Checkpoints, second.After = whole.Events[4:], whole.Checkpoints[1:], 4
	for _, e := range first.Events {
		second.Prev = audit.Link(second.Prev, whole.Tenant, e)
	}
	if err := errors.Join(audit.Verify(first, second), audit.Verify(second)); err != nil {
		t.Errorf("a chain in two pages: %v", err)
	}
	for name, forge := range map[string]func(*audit.Page){
		"another Prev": func(p *audit.Page) { p.Prev[0]++ }, "another After": func(p *audit.Page) { p.After-- },
		"another chain": func(p *audit.Page) { p.Tenant = "other"; p.Events, p.Checkpoints = nil, nil },
	} {
		p := second
		forge(&p)
		if err := audit.Verify(first, p); !errors.Is(err, audit.ErrBroken) {
			t.Errorf("%s: %v, want ErrBroken", name, err)
		}
	}
}

// A page that has an error is broken, also where its end is missing.
func TestVerifyTellsAnErrorFromAMissingEnd(t *testing.T) {
	p := chained(8, 2, 6)
	p.Events, p.Checkpoints = p.Events[:4], p.Checkpoints[:1]
	if err := audit.Verify(p); !errors.Is(err, audit.ErrPartial) || errors.Is(err, audit.ErrBroken) {
		t.Errorf("a chain without its end = %v, want ErrPartial", err)
	}
	p.Events[0].Object = "x"
	if err := audit.Verify(p); !errors.Is(err, audit.ErrBroken) {
		t.Errorf("a changed chain without its end = %v, want ErrBroken", err)
	}
}
