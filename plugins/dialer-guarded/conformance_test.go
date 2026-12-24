// SPDX-License-Identifier: Apache-2.0

package dialerguarded_test

import (
	"net"
	"testing"

	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	"github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, which refuses 127.0.0.2 beside its default ranges.
func TestConformance(t *testing.T) { conformance.Run(t, MountDialer) }

// MountDialer is the mount that step 5 of plugin check looks up by its name.
func MountDialer(t *testing.T) *conformance.Env {
	resolve(t, map[string][]net.IP{"inner.test.": {net.IPv4(127, 0, 0, 2)}})
	root := kerneltest.New(t)
	f := root.Plugin(dialerguarded.Plugin, map[string]any{"refuse": []any{"169.254.0.0/16", "fe80::/10", "127.0.0.2/32"}})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &conformance.Env{Root: root, Provider: f, Refused: []string{
		"169.254.169.254:80", "[fe80::1]:80", "[::ffff:169.254.169.254]:80", "127.0.0.2:80", "inner.test.:80",
	}}
}
