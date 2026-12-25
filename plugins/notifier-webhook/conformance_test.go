// SPDX-License-Identifier: Apache-2.0

package notifierwebhook_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The suite runs on the row itself, over HTTP to an endpoint that takes every request that it gets
// for a message, so that a message sent twice counts twice.
func TestConformance(t *testing.T) { conformance.Run(t, MountNotifiers) }

// MountNotifiers is the mount that step 5 of plugin check looks up by its name.
func MountNotifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := around(t)
	fiber := s.root.Plugin(webhook, map[string]any{"url": hook, "receives": all})
	return conformance.Contribution(fiber, func() (out []conformance.Message) {
		for _, r := range s.requests() {
			m := conformance.Message{ID: r.header.Get("Idempotency-Key"), Text: r.text(t)}
			if to, ok := r.body(t)["recipient"].(map[string]any); ok {
				m.To, _ = to["address"].(string)
			}
			out = append(out, m)
		}
		return out
	}), s.root
}
