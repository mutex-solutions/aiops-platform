// SPDX-License-Identifier: Apache-2.0

package stackprovisioning_test

import (
	"context"
	"strings"
	"testing"
	"time"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// sink is a notifier that takes everything. The fake of the dispatcher records what it gets.
type sink struct{}

func (sink) Send(context.Context, notifiers.Notification) (string, error) { return "1", nil }
func (sink) Capabilities() notifiers.Capabilities                         { return notifiers.Capabilities{} }

// round has the clock at the time when so much is left of the certificate of the gateway, and waits for the
// round over the tenants that this brings.
func (s *site) round(left time.Duration) {
	s.Helper()
	armed := func() {
		for end := time.Now().Add(20 * time.Second); s.clk.Pending() == 0; time.Sleep(100 * time.Microsecond) {
			if time.Now().After(end) {
				s.Fatal("the round does not end")
			}
		}
	}
	armed()
	s.clk.Advance(s.server.Certificate().NotAfter.Add(-left).Sub(s.clk.Now()))
	armed()
}

// The certificate of the gateway ends as a service token does: whoever gets the notices of incidents hears of
// it once, 30 days before, with the command that makes the next one. No alert router has to be set up for it.
func TestTheNoticeOfACertificateThatEnds(t *testing.T) {
	const day = 24 * time.Hour
	s := newSite(t)
	dispatcher, provider := notifiersfake.New()
	kerneltest.Mount(s.root, provider, kernel.Define(kernel.Plugin{ID: "test/targets", Inject: []kernel.Dep{kernel.Need(notifiers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		if err := notifiers.Key.Of(c).Register(c, "chat", notifiers.Options{Receives: []notifiers.Class{notifiers.Digest}}, sink{}); err != nil {
			return err
		}
		return notifiers.Key.Of(c).Register(c, "mail", notifiers.Options{Receives: []notifiers.Class{notifiers.Incident}}, sink{})
	}}))
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.round(31 * day)
	if got := dispatcher.Sent(); len(got) != 0 {
		t.Errorf("31 days before the end the notices are %+v", got)
	}
	s.round(29 * day)
	s.round(28 * day)
	told := map[string]int{}
	for _, n := range dispatcher.Sent() {
		told[n.Tenant]++
		if n.Name != "mail" || !strings.Contains(n.Notification.Title, "ends at "+s.server.Certificate().NotAfter.UTC().Format(time.RFC3339)) || !strings.Contains(n.Notification.Body, "secrets.sh --renew - ") {
			t.Errorf("a notice is %+v", n)
		}
	}
	if told["acme"] != 1 || told["globex"] != 1 {
		t.Errorf("29 and 28 days before the end the tenants were told %v, want each once", told)
	}
}
