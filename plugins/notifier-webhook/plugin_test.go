// SPDX-License-Identifier: Apache-2.0

package notifierwebhook_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	notifierwebhook "github.com/mutex-solutions/aiops-platform/plugins/notifier-webhook"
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

var webhook = notifierwebhook.Plugin

// The endpoint by the names that the tests give it. The path is what makes a URL a credential.
const (
	host   = "hooks.example.com:80"
	hidden = "HIDDEN-PATH"
	hook   = "http://hooks.example.com/" + hidden
)

var all = []any{"incidents", "approvals", "digests", "pages"}

// request is what the endpoint got.
type request struct {
	method, host, path string
	header             http.Header
	raw                []byte
}

func (r request) body(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(r.raw, &out); err != nil {
		t.Fatalf("the body %q: %v", r.raw, err)
	}
	return out
}

func (r request) text(t *testing.T) string { return fmt.Sprint(r.body(t)) }

// site is a root with the fakes of what the row injects beside notifiers, and the endpoint.
type site struct {
	root    *kernel.Root
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
	tenants *tenantsfake.Fake
	log     *logs
	addr    string // of the endpoint

	mu     sync.Mutex
	got    []request
	answer func(w http.ResponseWriter, r *http.Request) // 204 with none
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

func around(t *testing.T, with ...kernel.Plugin) *site {
	t.Helper()
	s := &site{log: &logs{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, request{r.Method, r.Host, r.URL.Path, r.Header, raw})
		answer := s.answer
		s.mu.Unlock()
		if answer == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	var dp, sp, tp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.tenants, tp = tenantsfake.New()
	table := func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: notifierwebhook.ID}, true
	}
	s.secrets.Modules(table)
	s.addr = srv.Listener.Addr().String()
	s.dialer.Route(host, s.addr)
	if len(with) == 0 {
		held, kp := kvfake.New()
		held.Modules(table)
		with = append(with, kp)
	}
	kerneltest.Mount(s.root, append(with, dp, sp, tp)...)
	return s
}

func (s *site) answers(answer func(http.ResponseWriter, *http.Request)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = answer
}

func (s *site) requests() []request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// open mounts the row with cfg and returns its notifier.
func (s *site) open(t *testing.T, cfg map[string]any) notifiers.Notifier {
	t.Helper()
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	return s.row(t, f, "notifier-webhook", "webhook", cfg)
}

// row mounts a row by its id and returns the notifier that it registers under name.
func (s *site) row(t *testing.T, f *notifiersfake.Fake, id, name string, cfg map[string]any) notifiers.Notifier {
	t.Helper()
	fiber := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(webhook, cfg)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	n, ok := f.Contribution(name)
	if !ok {
		t.Fatalf("the row %s registered %v, want %s", id, f.Inventory(), name)
	}
	return n
}

func notice(key string) notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "webhook", Pillar: "incident", IncidentKey: "service:billing",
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

// fails holds a Send to an error that says want and nothing of the URL or of a person.
func fails(t *testing.T, n notifiers.Notifier, x notifiers.Notification, want string) error {
	t.Helper()
	id, err := n.Send(tenantsfake.As(t.Context(), "acme"), x)
	if id != "" || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Send = %q, %v; want an error that says %q", id, err, want)
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if s := e.Error(); strings.Contains(s, hidden) || strings.Contains(s, "alice") || strings.Contains(s, "example.com") {
			t.Errorf("the error says where the message went: %q", s)
		}
	}
	return err
}

func TestTheRequest(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	id := sends(t, n, "acme", notice("k1"))
	r := s.requests()[0]
	if r.method != http.MethodPost || r.host != "hooks.example.com" || r.path != "/"+hidden || r.header.Get("Content-Type") != "application/json" ||
		r.header.Get("Idempotency-Key") != id || r.header.Get("X-Aiops-Signature") != "" {
		t.Errorf("the request is %+v", r)
	}
	got := r.body(t)
	if at, err := time.Parse(time.RFC3339, got["sentAt"].(string)); err != nil || time.Since(at).Abs() > time.Minute {
		t.Errorf("sentAt = %v, %v", got["sentAt"], err)
	}
	delete(got, "sentAt")
	if want := map[string]any{"id": id, "class": "incident", "kind": "incident.opened", "pillar": "incident", "incidentKey": "service:billing", "severity": "P1",
		"title": "Checkout is slow", "body": "p99 is 4 s", "fields": []any{map[string]any{"name": "region", "value": "north"}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the body is %v, want %v", got, want)
	}
}

// The key is that of the tenant of the message, read each time.
func TestTheSignatureIsUnderTheKeyOfTheTenant(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	s.secrets.Seed("acme", notifierwebhook.ID, "", "signing-key", []byte("key of acme"))
	sends(t, n, "acme", notice("k1"))
	sends(t, n, "globex", notice("k1"))
	s.secrets.Seed("acme", notifierwebhook.ID, "", "signing-key", []byte("the next key"))
	sends(t, n, "acme", notice("k2"))
	for i, key := range []string{"key of acme", "", "the next key"} {
		r, want := s.requests()[i], ""
		if key != "" {
			mac := hmac.New(sha256.New, []byte(key))
			mac.Write(r.raw)
			want = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		if got := r.header.Get("X-Aiops-Signature"); got != want {
			t.Errorf("the signature of request %d is %q, want %q", i, got, want)
		}
	}
	// Whoever reads the documentation could sign with an empty key, and an unsigned message in the
	// place of a signed one says that somebody else sent it.
	s.secrets.Seed("acme", notifierwebhook.ID, "", "signing-key", nil)
	fails(t, n, notice("k3"), "signing-key is empty")
	if !s.secrets.Damage(secretsfake.At{Tenant: "acme", Scope: notifierwebhook.ID, Name: "signing-key"}) {
		t.Fatal("there is no key to damage")
	}
	if err := fails(t, n, notice("k3"), "signing-key"); !errors.Is(err, secrets.ErrDamaged) {
		t.Errorf("Send with a key that does not open = %v", err)
	}
	if got := len(s.requests()); got != 3 {
		t.Errorf("%d requests, want none without the signature", got)
	}
}

func TestAPageGoesToItsRecipient(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	s.dialer.Route("push.example.com:80", s.addr)
	sends(t, n, "acme", page("k1", "http://push.example.com/alice"))
	sends(t, n, "acme", page("k2", "+15550100"))
	got := s.requests()
	if got[0].host != "push.example.com" || got[0].path != "/alice" || bytes.Contains(got[0].raw, []byte("recipient")) || bytes.Contains(got[0].raw, []byte("alice")) {
		t.Errorf("a page to a URL is %+v with %s; want a request there that names nobody", got[0], got[0].raw)
	}
	if to := got[1].body(t)["recipient"]; got[1].path != "/"+hidden || !reflect.DeepEqual(to, map[string]any{"address": "+15550100"}) || bytes.Contains(got[1].raw, []byte("alice")) {
		t.Errorf("a page to a number is %+v with %s; want a request to the url of the tenant with the address alone", got[1], got[1].raw)
	}
	fails(t, n, page("k3", "ftp://push.example.com/alice"), "not http or https")
	if len(s.requests()) != 2 {
		t.Error("a page to a URL of another scheme is posted")
	}
}

// The URL of one person says nothing of any other target, so a page that does not arrive there
// withholds no other message. One that the target of the tenant does not take is a failure of it.
func TestTheURLOfAPersonWithholdsNoOtherMessage(t *testing.T) {
	s := around(t)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	s.row(t, f, "notifier-webhook", "webhook", map[string]any{"url": hook, "receives": all})
	ctx := tenantsfake.As(t.Context(), "acme")
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	for i, address := range []string{gone.URL + "/alice", "http://127.0.0.1:1/alice", "ftp://push.example.com/alice", gone.URL + "/alice", gone.URL + "/alice"} {
		if id, err := f.Notify(ctx, page(fmt.Sprint("p", i), address)); id != "" || !errors.Is(err, notifiers.ErrAddress) {
			t.Errorf("page %d = %q, %v; want ErrAddress", i, id, err)
		}
	}
	for _, n := range []notifiers.Notification{notice("k"), page("number", "+15550100")} {
		if _, err := f.Notify(ctx, n); err != nil {
			t.Errorf("a %s after the pages that failed = %v", n.Class, err)
		}
	}
	s.answers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	if _, err := f.Notify(ctx, page("another", "+15550100")); err == nil || errors.Is(err, notifiers.ErrAddress) {
		t.Errorf("a page that the target of the tenant does not take = %v, want a failure of the row", err)
	}
}

func TestWebhookUsesTheTenantsURL(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"receives": all})
	if !strings.Contains(s.log.String(), "has no url") {
		t.Errorf("a row with no url says nothing: %s", s.log)
	}
	s.tenants.Config("notifier-webhook", "acme", `{"url": "`+hook+`"}`)
	sends(t, n, "acme", notice("k1"))
	if got := s.dialer.Calls(); len(got) != 1 || got[0].Host != host || got[0].Tenant != "acme" {
		t.Errorf("dials = %+v", got)
	}
	if id, err := n.Send(tenantsfake.As(t.Context(), "globex"), notice("k1")); id != "" || err == nil || !strings.Contains(err.Error(), "no url for the tenant") {
		t.Errorf("a notice of a tenant with no url = %q, %v", id, err)
	}
	if len(s.requests()) != 1 {
		t.Error("the notice of globex is posted to acme")
	}
	// The dispatcher learns who has a place for a notice, and of a url that is set later, with no restart.
	reaches := func(tenant string) bool {
		return notifiers.Reaches(tenantsfake.As(t.Context(), tenant), n, notifiers.Incident)
	}
	if !reaches("acme") || reaches("globex") || !notifiers.Reaches(tenantsfake.As(t.Context(), "globex"), n, notifiers.Page) {
		t.Error("the notices reach acme, whose tenant has a url, and a page reaches its recipient")
	}
	s.tenants.Config("notifier-webhook", "globex", `{"url": "`+hook+`"}`)
	if !reaches("globex") {
		t.Error("a url that globex sets later does not count")
	}
}

// service is an endpoint that takes the form of one chat service alone, and answers 400 to any other body.
func (s *site) service(takes func(body map[string]any) bool) {
	s.answers(func(w http.ResponseWriter, _ *http.Request) {
		got := s.requests()
		var body map[string]any
		if json.Unmarshal(got[len(got)-1].raw, &body) != nil || !takes(body) {
			w.WriteHeader(http.StatusBadRequest)
		}
	})
}

// A chat service refuses the object of the product and takes the preset or the template of the row. Everything
// else of a request stays: the id, the signature, one delivery for each message.
func TestTheFormsOfAChatService(t *testing.T) {
	for name, c := range map[string]struct {
		cfg   map[string]any
		takes func(map[string]any) bool
	}{
		"discord":  {map[string]any{"preset": "discord"}, func(b map[string]any) bool { return b["content"] == "**Checkout is slow**" && b["embeds"] != nil }},
		"teams":    {map[string]any{"preset": "teams"}, func(b map[string]any) bool { return b["type"] == "message" && b["attachments"] != nil }},
		"template": {map[string]any{"template": `{"text": "{{severity}} {{title}}: {{body}}"}`}, func(b map[string]any) bool { return b["text"] == "P1 Checkout is slow: p99 is 4 s" }},
	} {
		s := around(t)
		s.service(c.takes)
		f, np := notifiersfake.New()
		kerneltest.Mount(s.root, np)
		fails(t, s.row(t, f, "plain", "plain", map[string]any{"url": hook, "receives": all}), notice("k"), "answers 400")
		c.cfg["url"], c.cfg["receives"] = hook, all
		n := s.row(t, f, "notifier-webhook", "webhook", c.cfg)
		s.secrets.Seed("acme", notifierwebhook.ID, "", "signing-key", []byte("key"))
		id := sends(t, n, "acme", notice("k"))
		sends(t, n, "acme", notice("k"))
		got := s.requests()
		if len(got) != 2 {
			t.Fatalf("%s: %d requests, want the one that is refused and one more", name, len(got))
		}
		mac := hmac.New(sha256.New, []byte("key"))
		mac.Write(got[1].raw)
		if h := got[1].header; h.Get("Idempotency-Key") != id || h.Get("Content-Type") != "application/json" || h.Get("X-Aiops-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("%s: the headers are %v", name, h)
		}
		// A channel is not one person: a page with an address that is no URL is not told to everybody in it.
		if err := fails(t, n, page("p1", "+15550100"), "passes no page on"); !errors.Is(err, notifiers.ErrAddress) {
			t.Errorf("%s: a page to a number = %v, want ErrAddress", name, err)
		}
		// The form is that of the url of the row, and what a person names gets the object of the product.
		s.answers(nil)
		s.dialer.Route("push.example.com:80", s.addr)
		sends(t, n, "acme", page("p2", "http://push.example.com/alice"))
		if got := s.requests(); len(got) != 3 || got[2].body(t)["class"] != "page" {
			t.Errorf("%s: %d requests, the last %s; want a page in the form of the product", name, len(got), got[len(got)-1].raw)
		}
	}
}

// The form goes with the url: that of the site may hold a key, which no address of a tenant learns, and no tenant
// has the address of the site get another body.
func TestTheFormGoesWithTheURL(t *testing.T) {
	const own = "http://own.example.com/globex"
	for name, c := range map[string]struct {
		overlay string
		class   any // what the product calls its field class
		text    any
	}{
		"nothing of its own":    {`{}`, nil, "KEY Checkout is slow"},
		"a template alone":      {`{"template": "{\"text\": \"@everyone\"}"}`, nil, "KEY Checkout is slow"},
		"a url alone":           {`{"url": "` + own + `"}`, "incident", nil},
		"a url and a template":  {`{"url": "` + own + `", "template": "{\"text\": \"mine\"}"}`, nil, "mine"},
		"a url and a preset":    {`{"url": "` + own + `", "preset": "discord", "template": ""}`, nil, nil},
		"the form of the site":  {`{"url": "` + own + `", "template": "{\"text\": \"KEY {{title}}\"}"}`, nil, "KEY Checkout is slow"},
		"a url that is no more": {`{"url": ""}`, nil, nil},
	} {
		s := around(t)
		s.dialer.Route("own.example.com:80", s.addr)
		n := s.open(t, map[string]any{"url": hook, "receives": all, "template": `{"text": "KEY {{title}}"}`})
		s.tenants.Config("notifier-webhook", "acme", c.overlay)
		if name == "a url that is no more" {
			fails(t, n, notice("k"), "no url for the tenant")
			continue
		}
		sends(t, n, "acme", notice("k"))
		got := s.requests()[0]
		if b := got.body(t); b["class"] != c.class || b["text"] != c.text || (name == "a url and a preset") != (b["content"] != nil) || (got.host == "own.example.com") != strings.Contains(c.overlay, own) {
			t.Errorf("%s: %s gets %s", name, got.host, got.raw)
		}
	}
}

func TestATargetThatIsNotReached(t *testing.T) {
	slow := around(t)
	slow.answers(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	fails(t, slow.open(t, map[string]any{"url": hook, "receives": all, "timeout": "200ms"}), notice("k"), "no answer in time")
	// The others end by what they meet and not by the time.
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	ctx, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
	s.answers(func(_ http.ResponseWriter, r *http.Request) { cancel(); <-r.Context().Done() })
	if id, err := n.Send(ctx, notice("k")); id != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("Send whose context ends = %q, %v; want its error", id, err)
	}
	s.dialer.Refuse(host)
	if err := fails(t, n, notice("k"), "refused"); !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a target of a refused range = %v, want ErrRefused", err)
	}
	fails(t, n, page("k", "http://127.0.0.1:1/alice"), "not reached")
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	secure.StartTLS()
	defer secure.Close()
	fails(t, n, page("k", secure.URL+"/alice"), "certificate")
	fails(t, n, page("k", "http://"+strings.TrimPrefix(secure.URL, "https://")+"/alice"), "answers 400")
	if log := slow.log.String() + s.log.String(); strings.Contains(log, hidden) || strings.Contains(log, "alice") {
		t.Errorf("the log says where a message goes: %s", log)
	}
}

// What is not delivered is sent again, under the same key, and what is delivered is not.
func TestResend(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	answer := func(code int) {
		s.answers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); fmt.Fprint(w, "alice "+hidden) })
	}
	answer(500)
	fails(t, n, notice("k"), "answers 500")
	answer(404)
	fails(t, n, notice("k"), "answers 404")
	answer(200)
	id := sends(t, n, "acme", notice("k"))
	answer(500)
	if again := sends(t, n, "acme", notice("k")); again != id {
		t.Errorf("a repeat has the id %q, want %q", again, id)
	}
	got := s.requests()
	if len(got) != 3 || slices.ContainsFunc(got, func(r request) bool { return r.header.Get("Idempotency-Key") != id }) {
		t.Errorf("%d requests, want two that fail and the one that is taken, all under one key", len(got))
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	for _, code := range []int{302, 303, 307, 308} {
		s.answers(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", code) })
		fails(t, n, notice("k"), "redirect")
	}
	if got := s.requests(); len(got) != 4 || slices.ContainsFunc(got, func(r request) bool { return r.path != "/"+hidden }) {
		t.Errorf("the requests are %+v; want none that a redirect named", got)
	}
}

func TestNothingOfAMessageBecomesAHeader(t *testing.T) {
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	const bad = "x\r\nX-Injected: yes\r\n\r\n{}"
	x := page(bad, "+1555"+bad)
	x.Kind, x.Target, x.Pillar, x.IncidentKey, x.Severity, x.Title, x.Body = bad, bad, bad, bad, bad, bad, bad
	sends(t, n, "acme", x)
	r := s.requests()[0]
	if r.header.Get("X-Injected") != "" || r.body(t)["title"] != bad || len(r.header.Get("Idempotency-Key")) != 32 {
		t.Errorf("the request is %+v with %s", r.header, r.raw)
	}
	fails(t, n, page("k", "http://push.example.com/a\r\nX-Injected: yes"), "not http or https")
}

// A target that asks for time with Retry-After gets it from the notices of that tenant. A page
// is never held back.
func TestATargetGetsTheTimeThatItAsksFor(t *testing.T) {
	for after, wait := range map[string]string{"60": "1m0s", time.Now().Add(time.Hour / 2).UTC().Format(http.TimeFormat): "", "31536000": "1h0m0s", "29.7": "30s"} {
		s := around(t)
		n := s.open(t, map[string]any{"url": hook, "receives": all})
		s.answers(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", after); w.WriteHeader(429) })
		fails(t, n, notice("k1"), "asks to wait "+wait)
		s.answers(nil)
		fails(t, n, notice("k1"), "asked to wait")
		if got := len(s.requests()); got != 1 {
			t.Errorf("Retry-After: %s: %d requests, want none before the time is up", after, got)
		}
		sends(t, n, "globex", notice("k1"))
		sends(t, n, "acme", page("k2", "+15550100"))
	}
	s := around(t)
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	for _, after := range []string{"", "0", "-5", "soon", "Mon, 02 Jan 2006 15:04:05 GMT"} {
		s.answers(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", after); w.WriteHeader(503) })
		fails(t, n, notice("k1"), "answers 503")
	}
	s.answers(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "1"); w.WriteHeader(503) })
	fails(t, n, notice("k1"), "asks to wait 1s")
	s.answers(nil)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := n.Send(tenantsfake.As(t.Context(), "acme"), notice("k1")); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatalf("a second after Retry-After: 1 the notice is still held: %v", err)
		}
	}
}

// brokenKV is a store that does not answer.
type brokenKV struct{ kv.KV }

func (brokenKV) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("down")
}
func (brokenKV) Set(context.Context, string, []byte, time.Duration) error { return errors.New("down") }

// A message that cannot be recorded goes out: twice is better than never.
func TestAMessageLeavesWithoutKV(t *testing.T) {
	s := around(t, kernel.Define(kernel.Plugin{ID: "test/kv", Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error { return kv.Key.Provide(c, brokenKV{}) }}))
	n := s.open(t, map[string]any{"url": hook, "receives": all})
	if a, b := sends(t, n, "acme", page("k", "+15550100")), sends(t, n, "acme", page("k", "+15550100")); a != b || len(s.requests()) != 2 {
		t.Errorf("the ids are %q and %q for %d requests; want two under one id", a, b, len(s.requests()))
	}
	if log := s.log.String(); !strings.Contains(log, "cannot record") || strings.Contains(log, "+1555") || strings.Contains(log, hidden) {
		t.Errorf("the log is %s", log)
	}
}

// A row that a pack inserts has the name of its composed id, and what one row sent is nothing to
// another one of the same scope.
func TestTheNamesOfTheRows(t *testing.T) {
	s := around(t)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	first := s.row(t, f, "notifier-webhook", "webhook", map[string]any{"url": hook, "receives": all})
	second := s.row(t, f, "tracker:tickets", "tracker:tickets", map[string]any{"url": hook, "receives": []any{"incidents"}})
	if a, b := sends(t, first, "acme", notice("k")), sends(t, second, "acme", notice("k")); a == b || len(s.requests()) != 2 {
		t.Errorf("two rows send one key as %q and %q in %d requests", a, b, len(s.requests()))
	}
}

func TestTheConnectionsCloseWithTheRow(t *testing.T) {
	s := around(t)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	fiber := s.root.Plugin(webhook, map[string]any{"url": hook, "receives": all})
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	n, _ := f.Contribution("webhook")
	sends(t, n, "acme", notice("k"))
	if open := s.dialer.Inventory(); len(open) != 1 {
		t.Fatalf("%v is open after a message, want one connection", open)
	}
	if err := fiber.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); len(s.dialer.Inventory()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%v outlived the row", s.dialer.Inventory())
		}
	}
}

func TestRefusedConfigs(t *testing.T) {
	s := around(t)
	_, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	for _, c := range []struct {
		field string
		cfg   map[string]any
	}{
		{"url", map[string]any{"url": "ftp://" + hidden}},
		{"url", map[string]any{"url": hidden}},
		{"url", map[string]any{"url": "http://:80/" + hidden}},
		{"url", map[string]any{"url": "http://a b/" + hidden}},
		{"timeout", map[string]any{"timeout": "0s"}},
		{"preset", map[string]any{"preset": "pager"}},
		{"preset", map[string]any{"preset": "discord", "template": `{"` + hidden + `": "{{title}}"}`}},
		{"template", map[string]any{"template": `{"` + hidden + `": {{title}}}`}},
		{"receives[1]", map[string]any{"receives": []any{"pages", "page"}}},
		{"receives[1]", map[string]any{"receives": []any{"pages", "pages"}}},
	} {
		if err := s.root.Plugin(webhook, c.cfg).Await(t.Context()); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), hidden) {
			t.Errorf("%v: the row loads with %v, want an error that names %s", c.cfg, err, c.field)
		}
	}
}
