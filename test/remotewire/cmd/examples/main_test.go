// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	echoersconformance "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	notifiersconformance "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	notifiersfake "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	stampersconformance "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

func TestMain(m *testing.M) { proxytest.Main(m, main) }

// home makes the home with the plugin process of which as the instance of its id, and
// its line, and returns the home, the id and the kept manifest.
func home(t *testing.T, which string) (*proxytest.Home, string, []byte) {
	p, m, _ := served(which)
	h := proxytest.NewHome(t)
	h.Line(p.ID, h.Instance(p.ID, "", Example+"="+which), proxytest.Attempt(1))
	return h, p.ID, m
}

// The obligations half of the suite of each toy registry runs through its remote adapter
// on the proxy fiber as its subject (ADR-063 decisions 14 and 28; the note of 2026-11-30
// at decision 30): the plugin process serves the Plugin value of examples/echoer, or of
// examples/stamper, unchanged, and each case mounts on a kernel of its own the proxy
// value of the factory of plugins/remote for its kept manifest, whose need of sidecars
// names its id and which sidecars-static admits on the line of the instance (ADR-047
// decision 64), where the suite mounts the recording fake of the registry under it.
func TestTheObligationsOfEachToyRegistryOnTheProxyFiber(t *testing.T) {
	for _, which := range []string{"echoer", "stamper"} {
		t.Run(which, func(t *testing.T) {
			h, _, m := home(t, which)
			mount := func(t *testing.T) (*kernel.Fiber, *kernel.Root) {
				k := h.Kernel(t)
				return k.Root.Plugin(proxytest.Suite(t, m), map[string]any{"name": "remote"}), k.Root
			}
			if which == "echoer" {
				echoersconformance.Run(t, func(t *testing.T) (echoersconformance.Subject, *kernel.Root) {
					f, root := mount(t)
					return echoersconformance.Contribution(f), root
				})
				return
			}
			stampersconformance.Run(t, func(t *testing.T) (stampersconformance.Subject, *kernel.Root) {
				f, root := mount(t)
				return stampersconformance.Contribution(f), root
			})
		})
	}
}

// The obligations half of the suite of notifiers runs through its remote adapter on the proxy fiber
// (ADR-066 decision 12), with the process of examples/notifier-remote, and the gate that the same
// process listens on is asked through the proxy, which scrubs what it asks: in quiet hours a notice
// waits, and one of the highest severity does not.
func TestTheObligationsOfNotifiersOnTheProxyFiber(t *testing.T) {
	h, _, m := home(t, "notifier")
	notifiersconformance.Run(t, func(t *testing.T) (notifiersconformance.Subject, *kernel.Root) {
		k := h.Kernel(t, piifake.Plugin)
		return notifiersconformance.Contribution(k.Root.Plugin(proxytest.Suite(t, m), map[string]any{"name": "remote"})), k.Root
	})
	t.Run("the gate", func(t *testing.T) {
		disp, p := notifiersfake.New()
		k := h.Kernel(t, piifake.Plugin, p)
		hour := time.Now().UTC().Hour()
		f := k.Root.Plugin(proxytest.Value(t, m, proxytest.Short), map[string]any{"name": "remote", "quietFrom": int64((hour + 23) % 24), "quietTo": int64((hour + 2) % 24)})
		k.Want(f, kernel.Active)
		before := len(k.Logs())
		for severity, sent := range map[string]bool{"P1": true, "P3": false} {
			ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "default"), 10*time.Second)
			id, err := disp.Notify(ctx, notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "remote", IncidentKey: "host:ext/bob@example.org", Severity: severity, DedupeKey: "gate " + severity, Title: "a title"})
			cancel()
			if err != nil || (id != "") != sent {
				t.Errorf("Notify of %s = %q, %v; want it sent: %v", severity, id, err, sent)
			}
		}
		if said := k.Logs()[before:]; strings.Contains(said, "a gate counts a listener") {
			t.Errorf("the gate denied for the listener:\n%s", said)
		}
	})
}

// A process at the endpoint of an instance with another identity is refused by the dial
// before Hello, and the row is not ACTIVE (ADR-063 decisions 23 and 28; ADR-041 decision
// 21): with the pin of the id replaced by another certificate, the proxy fails with the
// reason of row 4 of ADR-061 decision 52, which names the two fingerprints.
func TestTheProxyRefusesAnInstanceOfAnotherIdentity(t *testing.T) {
	h, id, m := home(t, "echoer")
	other, err := os.ReadFile(filepath.Join(h.Dir, "remote", "kernel", "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.Dir, "remote", "pins", filepath.FromSlash(id), "cert.pem"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	_, ep := echoersfake.New()
	k := h.Kernel(t, ep)
	f := k.Root.Plugin(proxytest.Value(t, m, proxytest.Short), nil)
	k.Want(f, kernel.Failed)
	if said := k.Snapshot(f).Error; !strings.Contains(said, "is not the pinned instance: expected ") || !strings.Contains(said, ", saw ") {
		t.Errorf("the reason of the row: %s; want the refusal of another certificate with both fingerprints", said)
	}
}
