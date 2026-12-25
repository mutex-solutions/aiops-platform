// SPDX-License-Identifier: Apache-2.0

package notifieremail_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The suite runs on the row itself, over SMTP with STARTTLS to a relay that keeps every mail that
// it gets, so that a message sent twice counts twice.
func TestConformance(t *testing.T) { conformance.Run(t, MountNotifiers) }

// MountNotifiers is the mount that step 5 of plugin check looks up by its name.
func MountNotifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := around(t, false)
	return conformance.Contribution(s.root.Plugin(email, config(nil)), func() (out []conformance.Message) {
		for _, m := range s.relay.mails() {
			head, text := read(t, m)
			got := conformance.Message{ID: strings.Trim(head.Get("Message-ID"), "<>"), To: strings.Join(m.to, " "), Text: head.Get("Subject") + "\n" + text}
			if got.To == team {
				got.To = "" // the row's own destination
			}
			out = append(out, got)
		}
		return out
	}), s.root
}
