// SPDX-License-Identifier: Apache-2.0

package notifieremail_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	notifieremail "github.com/mutex-solutions/aiops-platform/plugins/notifier-email"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var email = notifieremail.Plugin

const (
	team   = "sre@example.com"
	hidden = "HIDDEN-PASSWORD"
)

// config is a row that has everything but a login, with the fields of change in place.
func config(change map[string]any) map[string]any {
	out := map[string]any{"host": relayName, "from": `"AIOps, the watch" <aiops@example.com>`, "to": []any{team},
		"receives": []any{"incidents", "approvals", "digests", "pages"}}
	maps.Copy(out, change)
	return out
}

// site is a root with the fakes of what the row injects beside notifiers, and the relay behind
// each port that a row may take.
type site struct {
	root    *kernel.Root
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
	tenants *tenantsfake.Fake
	relay   *relay
	log     *logs
}

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func around(t *testing.T, implicit bool, with ...kernel.Plugin) *site {
	t.Helper()
	s := &site{relay: serve(t, implicit), log: &logs{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	var dp, sp, tp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.tenants, tp = tenantsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: notifieremail.ID}, true
	})
	for _, port := range []string{":25", ":465", ":587"} {
		s.dialer.Route(relayName+port, s.relay.addr)
	}
	if len(with) == 0 {
		_, kp := kvfake.New()
		with = append(with, kp)
	}
	kerneltest.Mount(s.root, append(with, dp, sp, tp)...)
	return s
}

// open mounts the row with cfg and returns its notifier.
func (s *site) open(t *testing.T, cfg map[string]any) notifiers.Notifier {
	t.Helper()
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	return s.row(t, f, "notifier-email", "email", cfg)
}

func (s *site) row(t *testing.T, f *notifiersfake.Fake, id, name string, cfg map[string]any) notifiers.Notifier {
	t.Helper()
	fiber := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(email, cfg)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	n, ok := f.Contribution(name)
	if !ok {
		t.Fatalf("the row %s registered %v, want %s", id, f.Inventory(), name)
	}
	return n
}

// read returns the header of m, with its encoded words read, and its text.
func read(t *testing.T, m mailed) (mail.Header, string) {
	t.Helper()
	got, err := mail.ReadMessage(strings.NewReader(m.raw))
	if err != nil {
		t.Fatalf("the mail %q: %v", m.raw, err)
	}
	b, err := io.ReadAll(quotedprintable.NewReader(got.Body))
	if err != nil {
		t.Fatalf("the text of %q: %v", m.raw, err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(got.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	got.Header["Subject"] = []string{subject}
	return got.Header, strings.ReplaceAll(string(b), "\r\n", "\n")
}

func notice(key string) notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "email", Pillar: "incident", IncidentKey: "service:billing",
		Severity: "P1", DedupeKey: key, Title: "Checkout is slow", Body: "p99 is 4 s", Fields: []notifiers.Field{{Name: "region", Value: "north"}}}
}

func page(key, address string) notifiers.Notification {
	n := notice(key)
	n.Class, n.Kind, n.Recipient = notifiers.Page, "step-1", &notifiers.Recipient{Subject: "issuer#alice", Address: address}
	return n
}

func sends(t *testing.T, n notifiers.Notifier, tenant string, x notifiers.Notification) string {
	t.Helper()
	id, err := n.Send(tenantsfake.As(t.Context(), tenant), x)
	if err != nil || id == "" {
		t.Fatalf("Send for %s = %q, %v", tenant, id, err)
	}
	return id
}

// fails holds a Send to an error that says want and nothing of a person or a credential.
func fails(t *testing.T, n notifiers.Notifier, x notifiers.Notification, want string) error {
	t.Helper()
	id, err := n.Send(tenantsfake.As(t.Context(), "acme"), x)
	if id != "" || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Send = %q, %v; want an error that says %q", id, err, want)
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if s := e.Error(); strings.Contains(s, hidden) || strings.Contains(s, "alice") || strings.Contains(s, "@") {
			t.Errorf("the error holds an address or a credential: %q", s)
		}
	}
	return err
}

func TestTheMail(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"to": []any{team, "ops@example.com"}}))
	x := notice("k1")
	x.Title, x.Body = "Bestellung läuft nicht, "+strings.Repeat("é", 150), "a line\n.\n.hidden\nx=1 "+strings.Repeat("y", 2000)
	id := sends(t, n, "acme", x)
	m := s.relay.mails()[0]
	head, text := read(t, m)
	if !m.secure || m.auth != "" || !strings.HasPrefix(m.from, "MAIL FROM:<aiops@example.com>") || !slices.Equal(m.to, []string{team, "ops@example.com"}) {
		t.Errorf("the envelope is %+v", m)
	}
	want := x.Title + "\n\n" + x.Body + "\n\nregion: north\nIncident: service:billing\nSeverity: P1\nPillar: incident\n"
	if text != want {
		t.Errorf("the text is %q, want %q", text, want)
	}
	for name, want := range map[string]string{"Subject": x.Title, "To": "<sre@example.com>, <ops@example.com>", "From": `"AIOps, the watch" <aiops@example.com>`,
		"Message-ID": "<" + id + ">", "Auto-Submitted": "auto-generated", "Content-Type": "text/plain; charset=utf-8"} {
		if got := head.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if at, err := head.Date(); err != nil || time.Since(at).Abs() > time.Minute {
		t.Errorf("the date is %v, %v", at, err)
	}
	for _, line := range strings.Split(m.raw, "\r\n") {
		if len(line) > 998 || strings.ContainsAny(line, "\r\n") || strings.TrimSpace(line) == "" && line != "" {
			t.Errorf("a line of the mail is %q", line)
		}
	}
	x.DedupeKey, x.Title = "k2", strings.Repeat("a, ", 400)
	sends(t, n, "acme", x)
	if head, _ := read(t, s.relay.mails()[1]); len([]rune(head.Get("Subject"))) != 200 || !strings.HasSuffix(head.Get("Subject"), "…") {
		t.Errorf("the subject of a long title is %q", head.Get("Subject"))
	}
}

// A page goes to its recipient and to nobody else, and the notices of a tenant to its addresses.
func TestWhoGetsTheMail(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"to": []any{}}))
	if !strings.Contains(s.log.String(), "no address in to") {
		t.Errorf("a row with no address says nothing: %s", s.log)
	}
	s.tenants.Config("notifier-email", "globex", `{"to": ["ops@globex.example"]}`)
	sends(t, n, "acme", page("k1", "alice@example.com"))
	sends(t, n, "globex", notice("k1"))
	fails(t, n, notice("k2"), "no address in to for the tenant")
	for tenant, want := range map[string]bool{"acme": false, "globex": true} {
		if got := notifiers.Reaches(tenantsfake.As(t.Context(), tenant), n, notifiers.Incident); got != want {
			t.Errorf("a notice of %s reaches somebody: %t, want %t", tenant, got, want)
		}
	}
	got := s.relay.mails()
	if len(got) != 2 || !slices.Equal(got[0].to, []string{"alice@example.com"}) || !slices.Equal(got[1].to, []string{"ops@globex.example"}) {
		t.Errorf("the mails are %+v", got)
	}
}

func TestTLS(t *testing.T) {
	for mode, port := range map[string]string{"starttls": ":587", "implicit": ":465", "none": ":25"} {
		s := around(t, mode == "implicit")
		sends(t, s.open(t, config(map[string]any{"tls": mode})), "acme", notice("k"))
		if got := s.relay.mails(); len(got) != 1 || got[0].secure == (mode == "none") || s.dialer.Calls()[0].Host != relayName+port || s.dialer.Calls()[0].Tenant != "acme" {
			t.Errorf("tls %s: the mails are %+v after the dials %+v", mode, got, s.dialer.Calls())
		}
	}
	// A relay that does not offer TLS, or one in the middle that hides the offer, gets nothing.
	s := around(t, false)
	n := s.open(t, config(map[string]any{"username": "aiops"}))
	s.secrets.Seed("acme", notifieremail.ID, "", "password", []byte(hidden))
	s.relay.set(func() { s.relay.plain = true })
	fails(t, n, notice("k"), "no STARTTLS")
	s.relay.set(func() { s.relay.plain, s.relay.replies["STARTTLS"] = false, "454 not now, alice@example.com" })
	fails(t, n, notice("k"), "STARTTLS: the relay answers 454")
	if len(s.relay.mails()) != 0 || s.relay.heard("AUTH") || s.relay.heard("MAIL") {
		t.Errorf("without TLS the relay heard %v", s.relay.verbs)
	}
	// So does a relay whose certificate is for another name.
	s = around(t, false)
	s.dialer.Route("other.example.com:587", s.relay.addr)
	fails(t, s.open(t, config(map[string]any{"host": "other.example.com"})), notice("k"), "certificate")
	if s.relay.heard("MAIL") {
		t.Error("a relay with a certificate for another name gets a sender")
	}
}

// The password is that of the tenant of the message, read each time.
func TestTheLogin(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"username": "aiops"}))
	if err := fails(t, n, notice("k0"), "secret password"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("a login with no password = %v, want ErrNotFound", err)
	}
	for i, password := range []string{hidden, "the next one"} {
		s.secrets.Seed("acme", notifieremail.ID, "", "password", []byte(password))
		sends(t, n, "acme", notice("k"+password))
		if got, want := s.relay.mails()[i].auth, "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00aiops\x00"+password)); got != want {
			t.Errorf("the login is %q, want %q", got, want)
		}
	}
	s.relay.set(func() { s.relay.replies["AUTH"] = "535 no such login, " + hidden })
	fails(t, n, notice("k1"), "login: the relay answers 535")
}

// What is not delivered is sent again, under the same Message-ID, and what is delivered is not.
func TestResend(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(nil))
	s.relay.set(func() { s.relay.replies["."] = "451 try later, sre@example.com" })
	fails(t, n, notice("k"), "message: the relay answers 451")
	s.relay.set(func() { delete(s.relay.replies, ".") })
	id := sends(t, n, "acme", notice("k"))
	if again := sends(t, n, "acme", notice("k")); again != id || len(s.relay.mails()) != 1 {
		t.Errorf("a repeat has the id %q and leaves %d mails, want %q and one", again, len(s.relay.mails()), id)
	}
	if !strings.HasSuffix(id, "@example.com") || strings.Contains(id, "acme") {
		t.Errorf("the id is %q", id)
	}
}

// One address that does not exist costs the others nothing, and is counted in the log.
func TestAnAddressThatTheRelayRefuses(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"to": []any{"gone@example.com", team, "left@example.com"}}))
	reply := func(address, answer string) { s.relay.set(func() { s.relay.replies[address] = answer }) }
	reply("gone@example.com", "550 no such user")
	reply("left@example.com", "550 no such user")
	sends(t, n, "acme", notice("k"))
	if got := s.relay.mails(); len(got) != 1 || !slices.Equal(got[0].to, []string{team}) {
		t.Errorf("the mails are %+v", got)
	}
	if log := s.log.String(); !strings.Contains(log, "refused=2") || strings.Contains(log, team) || strings.Contains(log, "gone") {
		t.Errorf("the log is %s; want a line that counts the refused addresses and names none", log)
	}
	reply(team, "550 no such user")
	fails(t, n, notice("k2"), "recipient: the relay answers 550")
	reply("alice@example.com", "550 no such user alice@example.com")
	fails(t, n, page("k3", "alice@example.com"), "recipient: the relay answers 550")
}

// An address that the relay refuses for now waits alone: the others have the mail, once, and the
// next attempts are for that one. Some such answers never change, as for a domain that does not
// exist, so after some attempts it counts as refused.
func TestAnAddressThatTheRelayRefusesForNow(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"to": []any{team, "late@example.com", "ops@example.com"}}))
	reply := func(address, answer string) { s.relay.set(func() { s.relay.replies[address] = answer }) }
	reply("late@example.com", "450 4.1.2 Domain not found")
	fails(t, n, notice("k"), "to[1]: the relay answers 450")
	fails(t, n, notice("k"), "to[1]: the relay answers 450")
	if got := s.relay.mails(); len(got) != 1 || !slices.Equal(got[0].to, []string{team, "ops@example.com"}) {
		t.Fatalf("the mails are %+v; want one, to the others", got)
	}
	reply("late@example.com", "")
	id := sends(t, n, "acme", notice("k"))
	if again := sends(t, n, "acme", notice("k")); again != id {
		t.Errorf("a repeat has the id %q, want %q", again, id)
	}
	if got := s.relay.mails(); len(got) != 2 || !slices.Equal(got[1].to, []string{"late@example.com"}) {
		t.Fatalf("the mails are %+v; want one more, to the one that waited", got)
	} else if head, _ := read(t, got[1]); head.Get("Message-ID") != "<"+id+">" || strings.Count(head.Get("To"), "@") != 3 {
		t.Errorf("the second mail is %v; want the same one", head)
	}

	reply("late@example.com", "450 4.1.2 Domain not found")
	tries := 0
	for ; tries < 20; tries++ {
		if _, err := n.Send(tenantsfake.As(t.Context(), "acme"), notice("k2")); err == nil {
			break
		}
	}
	if got := s.relay.mails(); tries == 0 || tries == 20 || len(got) != 3 {
		t.Errorf("after %d attempts there are %d mails; want an end after some and one more mail", tries, len(got))
	}
	if log := s.log.String(); !strings.Contains(log, "refused=1") || !strings.Contains(log, "[1]") || strings.Contains(log, "late@") {
		t.Errorf("the log is %s; want the position of the address and not the address", log)
	}
	sends(t, n, "acme", notice("k2"))
}

// A relay may end the talk at one address. The others then have the mail on a talk without it, and
// that address waits as any other, which is no failure of the relay.
func TestAnAddressAtWhichTheRelayHangsUp(t *testing.T) {
	s := around(t, false)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	s.row(t, f, "notifier-email", "email", config(map[string]any{"to": []any{"gone@example.com", team, "busy@example.com", "ops@example.com"}}))
	s.relay.set(func() {
		s.relay.replies["gone@example.com"], s.relay.replies["busy@example.com"] = "550 no such user", "421 closing"
	})
	ctx := tenantsfake.As(t.Context(), "acme")
	const many = 10
	for i := range many {
		n := notice(fmt.Sprint("k", i))
		n.IncidentKey = fmt.Sprint("service:", i)
		for range 2 {
			if id, err := f.Notify(ctx, n); id != "" || !errors.Is(err, notifiers.ErrAddress) || !strings.Contains(err.Error(), "to[2]: the relay answers 421") {
				t.Errorf("Notify = %q, %v; want ErrAddress for to[2]", id, err)
			}
		}
	}
	got := s.relay.mails()
	if len(got) != many || slices.ContainsFunc(got, func(m mailed) bool { return !slices.Equal(m.to, []string{team, "ops@example.com"}) }) {
		t.Errorf("the mails of %d notices are %+v; want one for each, to the two that the relay takes", many, got)
	}
	s.relay.set(func() { s.relay.replies[team], s.relay.replies["ops@example.com"] = "421 closing", "421 closing" })
	if _, err := f.Notify(ctx, notice("later")); err == nil || errors.Is(err, notifiers.ErrAddress) {
		t.Errorf("a relay that hangs up at every address = %v, want a failure of the row", err)
	}
}

// An address that the relay does not take, now or for good, says nothing of the relay. So the
// breaker of the row stays closed, and every other address has its mail, be it of a notice or of a
// page.
func TestAnAddressWithholdsNoOtherMessage(t *testing.T) {
	s := around(t, false)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	s.row(t, f, "notifier-email", "email", config(map[string]any{"to": []any{team, "late@example.com"}}))
	s.relay.set(func() {
		s.relay.replies["late@example.com"], s.relay.replies["gone@example.com"] = "450 4.1.2 Domain not found", "550 no such user"
		s.relay.replies["busy@example.com"] = "421 closing"
	})
	ctx := tenantsfake.As(t.Context(), "acme")
	refused := func(n notifiers.Notification) {
		t.Helper()
		if id, err := f.Notify(ctx, n); id != "" || !errors.Is(err, notifiers.ErrAddress) {
			t.Errorf("Notify = %q, %v; want ErrAddress", id, err)
		}
	}
	const many = 10
	for i := range many {
		n := notice(fmt.Sprint("k", i))
		n.IncidentKey = fmt.Sprint("service:", i)
		refused(n)
		refused(page(fmt.Sprint("p", i), "gone@example.com"))
		refused(page(fmt.Sprint("q", i), "no address"))
	}
	got := s.relay.mails()
	if len(got) != many || slices.ContainsFunc(got, func(m mailed) bool { return !slices.Equal(m.to, []string{team}) }) {
		t.Errorf("the mails of %d notices are %+v; want one for each, to the address that the relay takes", many, got)
	}
	if _, err := f.Notify(ctx, page("after", "alice@example.com")); err != nil {
		t.Errorf("a page to an address that the relay takes = %v", err)
	}
	// A relay that ends the talk is one that takes nothing, whichever address it was at.
	if _, err := f.Notify(ctx, page("busy", "busy@example.com")); err == nil || errors.Is(err, notifiers.ErrAddress) {
		t.Errorf("a relay that closes = %v, want a failure of the row", err)
	}
}

// With no kv nobody could tell the next attempt who has the mail, so there is none.
func TestAnAddressThatWaitsWithoutKV(t *testing.T) {
	s := around(t, false, kernel.Define(kernel.Plugin{ID: "test/kv", Provides: []kernel.AnyKey{kv.Key}, Apply: func(c *kernel.Context, _ any) error { return kv.Key.Provide(c, brokenKV{}) }}))
	n := s.open(t, config(map[string]any{"to": []any{team, "late@example.com"}}))
	s.relay.set(func() { s.relay.replies["late@example.com"] = "450 4.1.2 Domain not found" })
	sends(t, n, "acme", notice("k"))
	if got := s.relay.mails(); len(got) != 1 {
		t.Errorf("%d mails, want 1", len(got))
	}
	if log := s.log.String(); !strings.Contains(log, "refused=1") || !strings.Contains(log, "[1]") || strings.Contains(log, "late@") {
		t.Errorf("the log is %s; want the place of the address that was left out", log)
	}
}

func TestNothingOfAMessageBecomesAHeader(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(nil))
	const bad = "x\r\nBcc: eve@example.org\r\n\r\nother text\r\n.\r\nMAIL FROM:<eve@example.org>"
	for _, address := range []string{"alice@example.com\r\nBcc: eve@example.org", "alice@example.com\nRCPT TO:<eve@example.org>", "\"a\r\nb\"@example.com",
		"alice@example.com, eve@example.org", "Alice <alice@example.com>", "alice", ""} {
		fails(t, n, page("k", address), "is no mail address")
	}
	x := notice(bad)
	x.Kind, x.Target, x.Pillar, x.IncidentKey, x.Severity, x.Title, x.Body = bad, bad, bad, bad, bad, bad, bad
	x.Fields = []notifiers.Field{{Name: bad, Value: bad}}
	sends(t, n, "acme", x)
	got := s.relay.mails()
	if len(got) != 1 || !slices.Equal(got[0].to, []string{team}) {
		t.Fatalf("the mails are %+v, want one to the row's own address", got)
	}
	head, text := read(t, got[0])
	if len(head) != 9 || head.Get("Bcc") != "" || head.Get("Subject") != "x Bcc: eve@example.org other text . MAIL FROM:<eve@example.org>" || !strings.Contains(text, "\nother text\n.\nMAIL") {
		t.Errorf("the header is %v and the text %q", head, text)
	}
}

func TestARelayThatIsNotReached(t *testing.T) {
	s := around(t, false)
	n := s.open(t, config(map[string]any{"timeout": "300ms"}))
	for _, verb := range []string{"EHLO", "STARTTLS", "MAIL", "RCPT", "DATA"} {
		s.relay.set(func() { s.relay.stalls = verb })
		fails(t, n, notice("k"), "no answer in time")
	}
	s.relay.set(func() { s.relay.stalls = "MAIL" })
	ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), 100*time.Millisecond)
	defer cancel()
	if id, err := n.Send(ctx, notice("k")); id != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Send whose context ends = %q, %v; want its error", id, err)
	}
	// A slow one is waited for.
	slow := around(t, false)
	slow.relay.set(func() { slow.relay.pause = 110 * time.Millisecond })
	x := notice("k")
	x.Body = strings.Repeat("a long text\n", 1<<18)
	sends(t, slow.open(t, config(nil)), "acme", x)
	if _, text := read(t, slow.relay.mails()[0]); !strings.Contains(text, x.Body) {
		t.Error("a long mail to a slow relay arrives in part")
	}
	// A relay that has the mail and does not say goodbye has it.
	s.relay.set(func() { s.relay.stalls = "QUIT" })
	sends(t, n, "acme", notice("k"))
	s.relay.set(func() { s.relay.stalls, s.relay.replies["MAIL"] = "", "421 bye" })
	fails(t, n, notice("k2"), "sender: the relay answers 421")
	s.dialer.Refuse(relayName + ":587")
	if err := fails(t, n, notice("k2"), "refused"); !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a relay of a refused range = %v, want ErrRefused", err)
	}
	s.dialer.Route(relayName+":587", "127.0.0.1:1")
	fails(t, n, notice("k2"), "connection: connection refused")
	if open := s.dialer.Inventory(); len(open) != 0 {
		t.Errorf("%v is open after the mails", open)
	}
}

type brokenKV struct{ kv.KV }

func (brokenKV) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("down")
}
func (brokenKV) Set(context.Context, string, []byte, time.Duration) error { return errors.New("down") }

// A message that cannot be recorded goes out: twice is better than never.
func TestAMessageLeavesWithoutKV(t *testing.T) {
	s := around(t, false, kernel.Define(kernel.Plugin{ID: "test/kv", Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error { return kv.Key.Provide(c, brokenKV{}) }}))
	n := s.open(t, config(nil))
	if a, b := sends(t, n, "acme", page("k", "alice@example.com")), sends(t, n, "acme", page("k", "alice@example.com")); a != b || len(s.relay.mails()) != 2 {
		t.Errorf("the ids are %q and %q for %d mails; want two under one id", a, b, len(s.relay.mails()))
	}
	if log := s.log.String(); !strings.Contains(log, "cannot record") || strings.Contains(log, "alice") {
		t.Errorf("the log is %s", log)
	}
}

func TestTheNamesOfTheRows(t *testing.T) {
	s := around(t, false)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	first := s.row(t, f, "notifier-email", "email", config(nil))
	second := s.row(t, f, "notifier-email-weekly", "notifier-email-weekly", config(nil))
	if a, b := sends(t, first, "acme", notice("k")), sends(t, second, "acme", notice("k")); a == b || len(s.relay.mails()) != 2 {
		t.Errorf("two rows send one key as %q and %q in %d mails", a, b, len(s.relay.mails()))
	}
}

func TestRefusedConfigs(t *testing.T) {
	s := around(t, false)
	_, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	for _, c := range []struct {
		field  string
		change map[string]any
	}{
		{"host", map[string]any{"host": ""}},
		{"host", map[string]any{"host": "smtp://" + relayName}},
		{"host", map[string]any{"host": relayName + "\r\n"}},
		{"port", map[string]any{"port": int64(65536)}},
		{"port", map[string]any{"port": int64(-1)}},
		{"tls", map[string]any{"tls": "off"}},
		{"tls", map[string]any{"tls": ""}},
		{"from", map[string]any{"from": ""}},
		{"from", map[string]any{"from": "aiops"}},
		{"from", map[string]any{"from": "a@example.com\r\nBcc: eve@example.org"}},
		{"to[1]", map[string]any{"to": []any{team, "Alice <alice@example.com>"}}},
		{"to[0]", map[string]any{"to": []any{"alice@example.com\r\nBcc: eve@example.org"}}},
		{"username needs tls", map[string]any{"username": "aiops", "tls": "none"}},
		{"timeout", map[string]any{"timeout": "0s"}},
		{"receives[0]", map[string]any{"receives": []any{"page"}}},
	} {
		if err := s.root.Plugin(email, config(c.change)).Await(t.Context()); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "@") {
			t.Errorf("%v: the row loads with %v, want an error that names %s", c.change, err, c.field)
		}
	}
	if err := s.root.Plugin(email, config(map[string]any{"port": int64(2525), "tls": "none"})).Await(t.Context()); err != nil {
		t.Errorf("a row with a port of its own: %v", err)
	}
}
