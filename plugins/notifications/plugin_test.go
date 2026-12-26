// SPDX-License-Identifier: Apache-2.0

package notifications_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/notifications"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]map[string]any{
		"digest":         {"digest": "10ms"},
		"pace.perSecond": {"pace": map[string]any{"perSecond": int64(0)}},
		"guard":          {"guard": map[string]any{"inFlight": int64(0)}},
		"breakAfter":     {"guard": map[string]any{"breakAfter": int64(-1)}},
		"deadline":       {"guard": map[string]any{"deadline": "0s"}},
		"rest":           {"guard": map[string]any{"rest": "-1s"}},
	} {
		if _, err := notifications.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want an error that names %s", cfg, err, want)
		}
	}
	raw, err := notifications.Plugin.Decode(nil)
	if cfg, ok := raw.(*notifications.Config); err != nil || !ok || cfg.Digest != 2*time.Minute || cfg.Pace.PerSecond != 1 || cfg.Guard.Deadline <= 30*time.Second {
		t.Errorf("the config of a row that says nothing is %+v, %v; want a digest of 2m, one notice a second and a deadline above those of the notifiers", raw, err)
	}
}

// The seeds of pii in every text of a notification, its dedupe key included, reach no notifier, no
// listener, no job, no record and no event, now or later.
func TestASeededAddressNeverLeavesUnscrubbed(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	var heard []string
	verdict := notifiers.Allow
	s.listens("rule", func(_ context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
		heard = append(heard, fmt.Sprint(r))
		return verdict, nil
	})
	var seeds []string
	for seed := range piifake.Seeds() {
		seeds = append(seeds, seed)
	}
	all := strings.Join(seeds, " and ")
	seeded := func(n notifiers.Notification) notifiers.Notification {
		n.IncidentKey, n.Title, n.Body, n.Fields[0].Value = "host:ext/"+all, n.Title+" "+all, n.Body+" "+all, all
		n.DedupeKey = n.IncidentKey + "/" + n.DedupeKey
		return n
	}
	s.notifies("acme", seeded(notice("a", "", "first")))
	s.notifies("acme", seeded(notice("a", "", "folded")))
	s.notifies("acme", seeded(notice("a", "", "folded too")))
	s.notifies("acme", seeded(page("a", "page")))
	verdict = notifiers.Drop
	s.notifies("acme", seeded(notice("a", "", "dropped")))
	verdict = notifiers.Delay
	s.notifies("acme", seeded(notice("a", "", "delayed")))
	verdict = notifiers.Allow
	var kept []string
	for _, j := range s.jobs.Held() {
		kept = append(kept, string(j.Job.Payload))
	}
	s.elapse(window)
	s.elapse(window)
	var sent []string
	for _, m := range k.sent() {
		n := m.n
		if n.Recipient != nil && *n.Recipient != (notifiers.Recipient{Subject: "alice", Address: "bob@example.org"}) {
			t.Errorf("the page goes to %+v, want its recipient as it was", n.Recipient)
		}
		n.Recipient = nil
		sent = append(sent, fmt.Sprintf("%+v", n))
	}
	if len(sent) != 4 || len(heard) != 6 || len(kept) != 2 {
		t.Errorf("%d messages, %d questions and %d jobs, want 4 (the first, the page, a digest of two, the delayed one), 6 and 2", len(sent), len(heard), len(kept))
	}
	for what, texts := range map[string][]string{"a notifier": sent, "a listener": heard, "a job": kept, "a record": s.records("acme")} {
		for _, text := range texts {
			for _, seed := range seeds {
				if strings.Contains(text, seed) {
					t.Errorf("%s got the identifier %q: %s", what, seed, text)
				}
			}
		}
	}
}

// Where nothing scrubs nothing leaves: no notice, and no page.
func TestAFailedScrubSendsNothing(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	s.pii.Fail(errDown)
	for _, n := range []notifiers.Notification{notice("a", "i", "k1"), page("a", "p1")} {
		if id, err := s.reg.Notify(s.as("acme"), n); id != "" || !errors.Is(err, errDown) || k.called() != 0 {
			t.Errorf("Notify of a %s with no scrub = %q, %v after %d calls; want the error of pii alone", n.Class, id, err, k.called())
		}
	}
}

// The notices of one target leave no faster than its pace, those of another tenant have their own,
// and no page waits. A notice that would wait for longer than a call may leaves by a job, at its
// place in the pace and as it is, with its actions.
func TestThePaceOfATarget(t *testing.T) {
	s := newSite(t, config(1, nil), false) // the clock stands still
	k := s.adds("a", "", able)
	s.notifies("acme", notice("a", "i-0", "k0"))
	s.notifies("globex", notice("a", "i-0", "k0"))
	answers := make(chan string, 5)
	for i := 1; i <= 5; i++ {
		go func() {
			id, err := s.reg.Notify(s.as("acme"), notice("a", fmt.Sprint("i-", i), fmt.Sprint("k", i)))
			answers <- fmt.Sprint(id, err)
		}()
		for s.clk.Pending() != i { // it waits for its place
			time.Sleep(time.Millisecond)
		}
	}
	for i := range 3 {
		s.notifies("acme", page("a", fmt.Sprint("p", i)))
	}
	if got := len(k.sent()); got != 5 {
		t.Fatalf("%d messages at one moment, want the first notice of each tenant and three pages", got)
	}
	if id := s.notifies("acme", notice("a", "i-6", "k6")); id != "" {
		t.Errorf("a notice whose place is six seconds away gets the id %q, want none: it leaves by a job", id)
	}
	for i := 1; i <= 5; i++ {
		s.clk.Advance(time.Second)
		if got := <-answers; !strings.HasPrefix(got, "m-") {
			t.Errorf("the notice %d in the pace gets %s", i, got)
		}
		if got := len(k.sent()); got != 5+i {
			t.Fatalf("after %d seconds %d messages are out, want one more for each second", i, got)
		}
	}
	s.elapse(time.Second)
	got := k.sent()
	if last := got[len(got)-1].n; len(got) != 11 || last.Title != "title of k6" || last.Kind != "incident.opened" || len(last.Actions) != 1 {
		t.Errorf("at the place of the last notice %d messages are out, the last %+v; want 11 and the notice as it was", len(got), last)
	}
}

// Digests keep to the pace too: those of many incidents whose windows end at once leave one after
// another.
func TestDigestsKeepThePace(t *testing.T) {
	s := newSite(t, config(1, nil), false)
	k := s.adds("a", "", able)
	const incidents = 9
	for i := range incidents {
		s.notifies("acme", notice("a", fmt.Sprint("i-", i), fmt.Sprint("first", i)))
		s.notifies("acme", notice("a", fmt.Sprint("i-", i), fmt.Sprint("second", i)))
		s.clk.Advance(time.Second)
	}
	s.clk.Advance(window)
	start := s.clk.Now()
	var out []time.Duration
	k.does(func(context.Context, notifiers.Notification) error {
		out = append(out, s.clk.Now().Sub(start))
		return nil
	})
	for len(out) < incidents {
		if s.clk.Now().Sub(start) > time.Minute {
			t.Fatalf("a minute after the windows ended %d of %d digests are out", len(out), incidents)
		}
		s.runDue(time.Second)
		s.clk.Advance(time.Second)
	}
	for i, at := range out {
		if at < time.Duration(i)*time.Second {
			t.Errorf("the digests leave %v after the end of their windows, want one a second", out)
			break
		}
	}
}

// The calls of notices that fail open a breaker, and the notices that hang fill a cap, and a page
// to the same row for the same tenant leaves all the same.
func TestNoticesThatFailWithholdNoPage(t *testing.T) {
	s := newSite(t, config(1000, map[string]any{"breakAfter": int64(2), "inFlight": int64(1), "rest": "1h"}), false)
	k := s.adds("a", "", able)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	k.does(func(_ context.Context, n notifiers.Notification) error {
		switch {
		case n.Class == notifiers.Page:
			return nil
		case n.DedupeKey == "hangs":
			entered <- struct{}{}
			<-release
		}
		return errDown
	})
	hangs := make(chan error, 1)
	go func() { _, err := s.reg.Notify(s.as("acme"), notice("a", "i-h", "hangs")); hangs <- err }()
	<-entered
	s.clk.Advance(time.Second) // past the pace
	if _, err := s.reg.Notify(s.as("acme"), notice("a", "i-1", "busy")); !errors.Is(err, guard.ErrBusy) {
		t.Errorf("a second notice at the cap of one = %v, want guard.ErrBusy", err)
	}
	s.notifies("acme", page("a", "p1"))
	close(release)
	if err := <-hangs; !errors.Is(err, errDown) {
		t.Errorf("the notice that hung = %v, want the error of the notifier", err)
	}
	for range 2 {
		s.clk.Advance(time.Second)
		_, _ = s.reg.Notify(s.as("acme"), notice("a", "i-2", "fails"))
	}
	s.clk.Advance(time.Second)
	if _, err := s.reg.Notify(s.as("acme"), notice("a", "i-2", "fails")); !errors.Is(err, guard.ErrOpen) {
		t.Errorf("a notice after the failures = %v, want guard.ErrOpen", err)
	}
	s.notifies("acme", page("a", "p2"))
	if got := k.sent(); len(got) != 2 {
		t.Errorf("%d messages are out, want the two pages", len(got))
	}
}

// A digest has each notice once, the most urgent first and those with no priority last, with its
// fields, and says of how many it left the text out.
func TestADigestIsWhole(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	first := s.notifies("acme", notice("a", "i", "first"))
	for _, c := range []struct{ key, severity, body string }{
		{"none", "", "x"}, {"late", "P3", "x"}, {"urgent", "P1", "x"}, {"long", "P2", strings.Repeat("long ", 5000)}, {"longer", "P2", strings.Repeat("longer ", 5000)},
	} {
		n := notice("a", "i", c.key)
		n.Severity, n.Body, n.Update = c.severity, c.body, true
		s.notifies("acme", n)
	}
	s.elapse(window)
	got := k.sent()
	if len(got) != 2 {
		t.Fatalf("%d messages, want the first and one digest", len(got))
	}
	n := got[1].n
	if n.Kind != "digest" || n.Severity != "P1" || n.IncidentKey != "i" || n.ReplyTo != first || n.Update || !strings.HasPrefix(n.Title, "5 ") {
		t.Errorf("the digest is %+v; want one of five notices, P1, as a new message under the first", n)
	}
	for _, text := range []string{"title of urgent", "north of urgent", "title of long"} {
		if strings.Count(n.Body, text) != 1 {
			t.Errorf("the digest does not have %q once:\n%.300s", text, n.Body)
		}
	}
	if !strings.HasPrefix(n.Body, "P1 title of urgent") || !strings.HasSuffix(n.Body, "and 3 more, of the same or a lower priority") || len(n.Body) > 31_000 {
		t.Errorf("the digest of %d bytes begins with %.40q and ends with %.60q", len(n.Body), n.Body, n.Body[len(n.Body)-60:])
	}
}

// A digest has the steps of every notice in it, also of one whose text did not fit.
func TestADigestKeepsTheStepsOfANoticeWhoseTextIsLeftOut(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	s.notifies("acme", notice("a", "i", "first"))
	long := notice("a", "i", "long")
	long.Body = strings.Repeat("long ", 7000)
	long.Actions = []notifiers.Action{{Kind: notifiers.Ack, Ref: "long"}}
	s.notifies("acme", long)
	late := notice("a", "i", "late")
	late.Actions = []notifiers.Action{{Kind: notifiers.Investigate, Ref: "late"}}
	s.notifies("acme", late)
	s.elapse(window)
	got := k.sent()
	if len(got) != 2 {
		t.Fatalf("%d messages, want the first and one digest", len(got))
	}
	n := got[1].n
	want := []notifiers.Action{{Kind: notifiers.Ack, Ref: "long"}, {Kind: notifiers.Investigate, Ref: "late"}}
	if !slices.Equal(n.Actions, want) || !strings.HasPrefix(n.Title, "2 more notices") || !strings.Contains(n.Body, "and 1 more") {
		t.Errorf("the digest is %+v with the steps %+v; want both notices and their steps", n, n.Actions)
	}
}

// A digest that failed is still the one that is due: a notice that comes before its retry folds
// behind it, and starts no message of its own.
func TestANoticeThatComesWhileADigestFailsFoldsBehindIt(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	s.notifies("acme", notice("a", "i", "k1"))
	failed := true
	k.does(func(_ context.Context, n notifiers.Notification) error {
		if n.Kind == string(notifiers.Digest) && failed {
			return errDown
		}
		return nil
	})
	s.notifies("acme", notice("a", "i", "k2"))
	s.notifies("acme", notice("a", "i", "k3"))
	s.elapse(window)
	if got := len(k.sent()); got != 1 {
		t.Fatalf("%d messages, want the opening only while the digest fails", got)
	}
	if id := s.notifies("acme", notice("a", "i", "k4")); id != "" {
		t.Errorf("a notice behind a failed digest gets the id %q, want it folded", id)
	}
	failed = false
	for range 3 {
		s.elapse(window)
	}
	got := k.sent()
	if len(got) != 3 || !strings.Contains(got[1].n.Body, "k2") || !strings.Contains(got[1].n.Body, "k3") || !strings.Contains(got[2].n.Body, "k4") {
		t.Errorf("the messages are %+v, want the opening, the failed digest unchanged and then the notice behind it", got)
	}
}

// What is delivered and what is dropped is in the audit chain of the tenant and in its outbox, with
// the rows that dropped it, and neither has a text of the notification or its recipient.
func TestDeliveriesAndDropsAreRecorded(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	verdict := notifiers.Allow
	s.listens("quiet-hours", func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) { return verdict, nil })
	s.notifies("acme", notice("a", "service:billing", "k1"))
	s.notifies("acme", page("a", "p1"))
	s.notifies("acme", notice("a", "service:billing", "k2"))
	s.notifies("acme", notice("a", "service:billing", "k3"))
	s.elapse(window)
	verdict = notifiers.Drop
	s.notifies("acme", notice("a", "service:billing", "k4"))
	got := s.records("acme")
	want := []string{
		"notification.sent a class=incident delivery=m-1 incident=# kind=incident.opened message=# severity=P2",
		"notification.sent a class=page delivery=m-2 incident=# kind=step-1 message=# severity=P2",
		"notification.sent a class=incident delivery=m-3 incident=# kind=digest message=# notices=2 severity=P2",
		"notification.dropped a by=quiet-hours class=incident incident=# kind=incident.opened message=# notices=1 severity=P2",
	}
	for i := range got {
		words := strings.Fields(got[i])
		for j, w := range words {
			if name, value, _ := strings.Cut(w, "="); (name == "message" || name == "incident") && len(value) == 32 {
				words[j] = name + "=#"
			}
		}
		got[i] = strings.Join(words, " ")
	}
	if !slices.Equal(got, want) {
		t.Errorf("the chain says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Nor does the id of a delivery bring one in.
	mail := s.adds("mail", "", able)
	mail.ids = "bob@example.org/"
	if id := s.notifies("acme", page("mail", "p2")); id != "bob@example.org/m-1" {
		t.Errorf("the id of the page is %q, want that of its notifier", id)
	}
	if got := s.records("acme"); len(got) != 5 || strings.Contains(strings.Join(got, ""), "bob") {
		t.Errorf("the chain says %q, want five records and no address", got)
	}
	if other := s.records("globex"); len(other) != 0 || len(k.sent()) != 3 {
		t.Errorf("the chain of globex says %q, and %d messages are out", other, len(k.sent()))
	}
}

// A message that nobody could record is an error, so its sender comes again, and the notifier
// takes the same key for the same message.
func TestAMessageWithNoRecordComesAgain(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	for i, n := range []notifiers.Notification{notice("a", "i", "k1"), page("a", "p1")} {
		s.chain.fail(errDown)
		if id, err := s.reg.Notify(s.as("acme"), n); id != "" || !errors.Is(err, errDown) {
			t.Errorf("Notify of a %s that the chain does not take = %q, %v; want its error", n.Class, id, err)
		}
		s.chain.fail(nil)
		s.clk.Advance(time.Second)
		if id := s.notifies("acme", n); id != fmt.Sprint("m-", i+1) || len(k.sent()) != i+1 {
			t.Errorf("the %s that comes again gets %q with %d messages out", n.Class, id, len(k.sent()))
		}
	}
	// So does a digest, and a drop.
	s.notifies("acme", notice("a", "i", "k2"))
	s.chain.fail(errDown)
	s.elapse(window)
	s.chain.fail(nil)
	s.elapse(window)
	if got := k.sent(); len(got) != 3 || len(s.records("acme")) != 3 {
		t.Errorf("%d messages and %d records, want three of each", len(got), len(s.records("acme")))
	}
	s.listens("rule", func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
		return notifiers.Drop, nil
	})
	s.chain.fail(errDown)
	if _, err := s.reg.Notify(s.as("acme"), notice("a", "i", "k3")); !errors.Is(err, errDown) {
		t.Errorf("Notify of a notice whose drop is not on record = %v, want the error of the chain", err)
	}
}

// An address that takes no message now does not end the window: the others may have the notice. Its
// repeats go to the notifier, which knows who has it, and what comes meanwhile is folded, behind the
// first notice and behind a digest.
func TestAnAddressThatWaitsOpensNoWindow(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	var good []string // what the address that takes messages has, each once
	waits := true
	k.does(func(_ context.Context, n notifiers.Notification) error {
		if !slices.Contains(good, n.DedupeKey) {
			good = append(good, n.DedupeKey)
		}
		if waits {
			return fmt.Errorf("to[1]: %w", notifiers.ErrAddress)
		}
		return nil
	})
	partly := func(key string) {
		t.Helper()
		if _, err := s.reg.Notify(s.as("acme"), notice("a", "i", key)); !errors.Is(err, notifiers.ErrAddress) {
			t.Fatalf("Notify of %s = %v, want ErrAddress", key, err)
		}
		s.clk.Advance(time.Second)
	}
	partly("k0")
	for i := 1; i < 5; i++ {
		if id := s.notifies("acme", notice("a", "i", fmt.Sprint("k", i))); id != "" {
			t.Errorf("a notice in the window gets the id %q, want it folded", id)
		}
		partly("k0")
	}
	if len(good) != 1 {
		t.Errorf("within one window the address has %q, want the first notice alone", good)
	}
	waits = false
	if id := s.notifies("acme", notice("a", "i", "k0")); id == "" || len(good) != 1 {
		t.Errorf("the repeat of the first gets %q with %q out, want it delivered", id, good)
	}
	waits = true
	s.elapse(window)
	if s.notifies("acme", notice("a", "i", "k5")); len(good) != 2 {
		t.Errorf("behind a digest that left in part the address has %q, want the first and the digest", good)
	}
	waits = false
	s.elapse(window)
	s.elapse(window)
	if len(good) != 3 || len(s.records("acme")) != 3 {
		t.Errorf("the address has %q and the chain says %q, want the first, the digest and the notice behind it, once each", good, s.records("acme"))
	}
}

// A call that hangs keeps neither its notifier nor the dispatcher from unloading: each waits for it, and
// one that is still there at its drain deadline has the process replaced.
func TestACallThatHangsEndsWithItsFibers(t *testing.T) {
	for what, unloads := range map[string]func(*site, *sink) *kernel.Fiber{
		"the notifier":   func(_ *site, k *sink) *kernel.Fiber { return k.fiber },
		"the dispatcher": func(s *site, _ *sink) *kernel.Fiber { return s.fiber },
	} {
		s := newSite(t, config(1000, nil), false)
		k, entered, answer := s.adds("a", "", able), make(chan struct{}), make(chan error, 1)
		k.does(func(ctx context.Context, _ notifiers.Notification) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		})
		go func() { _, err := s.reg.Notify(s.as("acme"), notice("a", "i", "k1")); answer <- err }()
		<-entered
		f, begun := unloads(s, k), time.Now()
		if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
			t.Errorf("%s unloads with %v", what, err)
		}
		if err := <-answer; !errors.Is(err, guard.ErrLeaving) || time.Since(begun) > 8*time.Second {
			t.Errorf("%s unloads: the call that hung = %v after %s, want guard.ErrLeaving within a few seconds", what, err, time.Since(begun))
		}
	}
}

// The event of a delivery, of a digest and of a drop is written before its record, in the order of
// the two locks that every other row takes (ADR-045): the other order waits in a ring with them.
func TestTheEventIsWrittenBeforeTheRecord(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	s.adds("a", "", able)
	verdict := notifiers.Allow
	s.listens("rule", func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) { return verdict, nil })
	s.notifies("acme", notice("a", "i", "first"))
	s.notifies("acme", notice("a", "i", "folded"))
	s.elapse(window)
	verdict = notifiers.Drop
	s.notifies("acme", notice("a", "j", "dropped"))
	if want := []int{1, 2, 3}; !slices.Equal(s.chain.seen, want) {
		t.Errorf("at each record %v events were written, want %v: the event of a record goes before it", s.chain.seen, want)
	}
}

// A row that is disabled for a tenant is called for it neither now nor at the end of a window or
// of a delay, and goes on for the others.
func TestDisabledForATenantMeansNoCall(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "notifier-a", able)
	verdict := notifiers.Allow
	s.listens("rule", func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) { return verdict, nil })
	for _, tenant := range []string{"acme", "globex"} {
		verdict = notifiers.Allow
		s.notifies(tenant, notice("a", "i", "k1"))
		s.notifies(tenant, notice("a", "i", "k2"))
		verdict = notifiers.Delay
		s.notifies(tenant, notice("a", "j", "k3"))
	}
	verdict = notifiers.Allow
	calls := k.called()
	s.tenants.Disable("notifier-a", "globex")
	for _, n := range []notifiers.Notification{notice("a", "l", "k4"), page("a", "p1")} {
		if _, err := s.reg.Notify(s.as("globex"), n); !errors.Is(err, tenants.ErrDisabled) {
			t.Errorf("Notify of a %s for a tenant that the row is disabled for = %v", n.Class, err)
		}
	}
	for range 3 {
		s.elapse(window)
	}
	for _, m := range k.sent()[calls:] {
		if m.tenant != "acme" {
			t.Errorf("the notifier is called with %q for %s", m.n.Title, m.tenant)
		}
	}
	if got := k.called() - calls; got != 2 {
		t.Errorf("%d calls after the row was disabled for globex, want the digest and the delayed notice of acme", got)
	}
}

// What cannot be delivered for a week is given up, and that is on record.
func TestWhatCannotBeDeliveredEnds(t *testing.T) {
	s := newSite(t, config(1000, map[string]any{"rest": "1ms"}), false)
	k := s.adds("a", "", able)
	verdict := notifiers.Allow
	s.listens("rule", func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) { return verdict, nil })
	s.notifies("acme", notice("a", "i", "k1"))
	s.notifies("acme", notice("a", "i", "k2"))
	s.notifies("acme", notice("a", "i", "k3"))
	verdict = notifiers.Delay
	s.notifies("acme", notice("a", "j", "k4"))
	k.does(func(context.Context, notifiers.Notification) error { return errDown })
	for range 7*24 - 1 {
		s.elapse(window)
	}
	if got := s.records("acme"); len(got) != 1 || len(s.waiting()) != 2 {
		t.Fatalf("within a week the chain says %q, and %d jobs wait; want the first message alone, and both", got, len(s.waiting()))
	}
	for range 4 {
		s.elapse(window)
	}
	got := s.records("acme")
	if len(got) != 3 || !strings.Contains(got[1]+got[2], "by=expired") || !strings.Contains(got[1]+got[2], "notices=2") || !strings.Contains(got[1]+got[2], "notices=1") {
		t.Errorf("after a week the chain says %q, want the digest of two and the delayed notice dropped as expired", got)
	}
	for range 2 {
		s.elapse(window)
	}
	if left := s.waiting(); len(left) != 0 {
		t.Errorf("the jobs %+v wait for nothing", left)
	}
}

// A notice that comes again while its window has it, and a digest whose job is lost: the next
// notice brings another job, and each is delivered once.
func TestALostJobOfAWindowIsReplaced(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	k := s.adds("a", "", able)
	s.notifies("acme", notice("a", "i", "k1"))
	s.notifies("acme", notice("a", "i", "k2"))
	lost := s.waiting()
	if len(lost) != 1 {
		t.Fatalf("the jobs of one window are %+v, want one", lost)
	}
	if err := s.jobs.Reconcile(s.as("acme"), durable.OpPurge, lost[0].Plugin); err != nil {
		t.Fatal(err)
	}
	s.notifies("acme", notice("a", "i", "k2"))
	s.notifies("acme", notice("a", "i", "k3"))
	s.elapse(window)
	if got := k.sent(); len(got) != 2 || !strings.HasPrefix(got[1].n.Title, "2 ") {
		t.Errorf("the messages are %+v, want the first and a digest of two", got)
	}
	s.elapse(window)
	if held := s.waiting(); len(held) != 0 {
		t.Errorf("a window with nothing in it leaves the jobs %+v", held)
	}
	if id := s.notifies("acme", notice("a", "i", "k4")); id != "m-3" {
		t.Errorf("the first notice after the window gets %q, want it sent at once", id)
	}
}

// Before a generation is committed nobody knows whom to ask: a notice is an error, and no drop. A
// page asks nobody.
func TestNoGenerationDropsNoNotice(t *testing.T) {
	s := newSite(t, config(1000, nil), true)
	k := s.adds("a", "", able)
	if _, err := s.reg.Notify(s.as("acme"), notice("a", "i", "k1")); !errors.Is(err, gate.ErrNoGeneration) {
		t.Errorf("Notify before the first commit = %v, want gate.ErrNoGeneration", err)
	}
	s.notifies("acme", page("a", "p1"))
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	s.notifies("acme", notice("a", "i", "k1"))
	if got := len(k.sent()); got != 2 || len(s.records("acme")) != 2 {
		t.Errorf("%d messages, want the page and the notice", got)
	}
	// A listener that the generation expects and that is away drops the notice.
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "rule", Plugin: "acme/rule", State: kernel.Pending, Hooks: []string{notifiers.PreSend.Name()}}}})
	s.notifies("acme", notice("a", "j", "k2"))
	if got := s.records("acme"); len(k.sent()) != 2 || !strings.Contains(got[len(got)-1], "notification.dropped a by=rule ") {
		t.Errorf("with the listener rule away the chain says %q", got)
	}
}

// A row of tenant scope with a gate denies while no tree is mounted. So a notice of a composition whose
// provider of the trees is away goes back to its sender and is not dropped for that.
func TestANoticeWaitsForTheProviderOfTheTrees(t *testing.T) {
	s := newSite(t, config(1000, nil), false)
	s.adds("a", "", able)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "tenant-trees", Plugin: "aiops/tenant-trees", State: kernel.Failed}},
		Unmounted: []composition.Row{{ID: "rule", Plugin: "test/rule", Scoped: true, Hooks: []string{notifiers.PreSend.Name()}}}})
	for _, n := range []notifiers.Notification{notice("a", "i", "k1"), page("a", "p1")} {
		if _, err := s.reg.Notify(s.as("acme"), n); !errors.Is(err, tenanttrees.ErrNoTree) {
			t.Errorf("Notify of a %s = %v, want tenanttrees.ErrNoTree", n.Class, err)
		}
	}
	if got := s.records("acme"); len(got) != 0 {
		t.Errorf("the chain says %q", got)
	}
}

// The tree of the tenant is there before a target is looked up.
func TestTheTreeComesFirst(t *testing.T) {
	trees, tp := treesfake.New()
	s := newSite(t, config(1000, nil), false, tp)
	k := s.adds("a", "", able)
	trees.Set("globex", false)
	for _, n := range []notifiers.Notification{notice("a", "i", "k1"), page("a", "p1")} {
		if _, err := s.reg.Notify(s.as("globex"), n); !errors.Is(err, tenanttrees.ErrNoTree) {
			t.Errorf("Notify of a %s with no tree = %v, want tenanttrees.ErrNoTree", n.Class, err)
		}
		s.notifies("acme", n)
	}
	if got, _ := s.reg.Targets(s.as("globex"), notifiers.Incident); len(got) != 0 || len(k.sent()) != 2 {
		t.Errorf("the targets with no tree are %v, and %d messages are out", got, len(k.sent()))
	}
}

// TestTheTargetsOfAnOutage: a tenant with no notifier has no target, and one whose notifier is away
// now is told so, with the names of those that are there.
func TestTheTargetsOfAnOutage(t *testing.T) {
	trees, tp := treesfake.New()
	s := newSite(t, config(1000, nil), false, tp)
	is := func(what, tenant string, want []string, cause error) {
		t.Helper()
		if got, err := s.reg.Targets(s.as(tenant), notifiers.Incident); !slices.Equal(got, want) || !errors.Is(err, cause) || (cause == nil) != (err == nil) {
			t.Errorf("%s: the targets are %v, %v; want %v, %v", what, got, err, want, cause)
		}
	}
	is("a tenant with no notifier", "acme", nil, nil)
	s.adds("a", "", able)
	is("one notifier", "acme", []string{"a"}, nil)
	trees.Set("globex", false)
	is("a tenant whose tree is not there", "globex", nil, tenanttrees.ErrNoTree)
	mail := composition.Row{ID: "mail", Plugin: "acme/mail", State: kernel.Failed, Registers: []string{notifiers.Key.Name()}}
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{mail}})
	is("a row of the process that failed", "acme", []string{"a"}, notifiers.ErrAway)
	up := mail
	up.State = kernel.Active
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{up}})
	is("a row that is there", "acme", []string{"a"}, nil)
	s.tenants.Disable("mail", "acme")
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{mail}})
	is("a row that the tenant has not", "acme", []string{"a"}, nil)
	own := composition.Row{ID: "own", Plugin: "acme/own", Scoped: true, Registers: mail.Registers}
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{own}})
	is("a row of the tree that has not come and may hold any name", "acme", nil, notifiers.ErrAway)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "off", Plugin: "acme/off", Registers: mail.Registers}}})
	is("a row that is switched off", "acme", []string{"a"}, nil)
}
