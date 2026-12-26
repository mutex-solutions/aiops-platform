// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"net/mail"
	"strings"
	"testing"
	"time"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
)

// Whatever a caller lets through, no header value holds a line end.
func TestAHeaderValueRefusesALineEnd(t *testing.T) {
	from := &mail.Address{Address: "aiops@example.com"}
	for _, bad := range []string{"x\r\nBcc: eve@example.org", "x\nBcc: eve@example.org", "x\r"} {
		for name, b := range map[string]func() ([]byte, error){
			"To": func() ([]byte, error) {
				return Compose(notifiers.Notification{Title: "t"}, from, []string{bad}, "id", time.Now())
			},
			"Message-ID": func() ([]byte, error) {
				return Compose(notifiers.Notification{Title: "t"}, from, []string{"a@example.com"}, bad, time.Now())
			},
		} {
			if got, err := b(); err == nil || got != nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "eve") {
				t.Errorf("%s of %q: %q, %v; want an error that names the header", name, bad, got, err)
			}
		}
	}
}
