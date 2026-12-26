// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	notifieremail "github.com/mutex-solutions/aiops-platform/plugins/notifier-email"
	notifierwebhook "github.com/mutex-solutions/aiops-platform/plugins/notifier-webhook"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// notifiersSite is what the notifiers inject on the real chain, secrets, kv and dialer, with an
// endpoint that takes every request that it gets for a message.
type notifiersSite struct {
	*secretsSite
	url string

	mu  sync.Mutex
	got []conformance.Message
}

func newNotifiersSite(t *testing.T, refuse ...any) *notifiersSite {
	t.Helper()
	s := &notifiersSite{secretsSite: newSecretsSite(t, kvpostgres.Plugin)}
	s.mount(kvpostgres.Plugin, nil, moduleOf(t, kvpostgres.Plugin))
	cfg := map[string]any{}
	if len(refuse) > 0 {
		cfg["refuse"] = refuse
	}
	s.mount(dialerguarded.Plugin, cfg, moduleOf(t, dialerguarded.Plugin))
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		m := conformance.Message{ID: r.Header.Get("Idempotency-Key"), Text: fmt.Sprint(body)}
		if to, ok := body["recipient"].(map[string]any); ok {
			m.To, _ = to["address"].(string)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.got = append(s.got, m)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL + "/hook"
	return s
}

func (s *notifiersSite) messages() []conformance.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

var everyClass = []any{"incidents", "approvals", "digests", "pages"}

// TestNotifierWebhookSuiteOnDSN is the suite of a notifier on the row beside the real rows of
// kv, secrets, sql, durable and dialer.
func TestNotifierWebhookSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		s := newNotifiersSite(t)
		// The suite mounts the registry after the row, so nothing waits for the row here.
		s.pgSite.mu.Lock()
		s.mounting = moduleOf(t, notifierwebhook.Plugin)
		s.pgSite.mu.Unlock()
		return conformance.Contribution(s.root.Plugin(notifierwebhook.Plugin, map[string]any{"url": s.url, "receives": everyClass}), s.messages), s.root
	})
}

// TestNotifiersOnDSN: what a notifier delivered is known to the next activation and to its tenant
// alone, a purge forgets it, and no message reaches a range that dialer-guarded refuses.
func TestNotifiersOnDSN(t *testing.T) {
	needDSN(t)
	s := newNotifiersSite(t)
	f, np := notifiersfake.New()
	kerneltest.Mount(s.root, np)
	cfg := map[string]any{"url": s.url, "receives": everyClass}
	row := s.mount(notifierwebhook.Plugin, cfg, moduleOf(t, notifierwebhook.Plugin))
	n := notifiers.Notification{Class: notifiers.Page, Kind: "step-1", Target: "webhook", DedupeKey: "k", Title: "t", Recipient: &notifiers.Recipient{Subject: "alice", Address: "+15550100"}}
	send := func(name, tenant string) (string, error) {
		t.Helper()
		c, ok := f.Contribution(name)
		if !ok {
			t.Fatalf("no notifier %s in %v", name, f.Inventory())
		}
		return c.Send(tenantsfake.As(t.Context(), tenant), n)
	}
	count := func(when string, want int, tenants ...string) {
		t.Helper()
		for _, tenant := range tenants {
			if _, err := send("webhook", tenant); err != nil {
				t.Fatalf("%s: Send for %s: %v", when, tenant, err)
			}
		}
		if got := len(s.messages()); got != want {
			t.Errorf("%s: %d messages, want %d", when, got, want)
		}
	}
	count("the first time", 2, "acme", "globex")
	s.unload(row)
	s.mount(notifierwebhook.Plugin, cfg, moduleOf(t, notifierwebhook.Plugin))
	count("after a restart of the row", 2, "acme", "globex")
	if err := s.Purge(tenantsfake.As(t.Context(), "acme"), notifierwebhook.ID, "acme"); err != nil {
		t.Fatal(err)
	}
	count("after a purge of acme", 3, "acme", "globex")

	guarded := newNotifiersSite(t, "127.0.0.0/8", "::1/128")
	f, np = notifiersfake.New()
	kerneltest.Mount(guarded.root, np)
	guarded.mount(notifierwebhook.Plugin, map[string]any{"url": guarded.url, "receives": everyClass}, moduleOf(t, notifierwebhook.Plugin))
	guarded.mount(notifieremail.Plugin, map[string]any{"host": "127.0.0.1", "from": "aiops@example.com", "receives": everyClass}, moduleOf(t, notifieremail.Plugin))
	n.Recipient.Address = guarded.url
	if _, err := send("webhook", "acme"); !errors.Is(err, dialer.ErrRefused) || len(guarded.messages()) != 0 {
		t.Errorf("a page to a refused range = %v with %d messages, want ErrRefused and none", err, len(guarded.messages()))
	}
	n.Recipient.Address = "alice@example.com"
	if _, err := send("email", "acme"); !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a mail over a relay in a refused range = %v, want ErrRefused", err)
	}
}
