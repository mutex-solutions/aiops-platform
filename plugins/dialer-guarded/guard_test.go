// SPDX-License-Identifier: Apache-2.0

package dialerguarded

import (
	"errors"
	"net/netip"
	"testing"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// net unmaps an address before it dials it, so the forms below reach the check only from
// here. The check does not lean on that.
func TestControlReadsEachFormOfAnAddress(t *testing.T) {
	g := &guard{refuse: []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10")}}
	for address, want := range map[string]bool{
		"[::ffff:169.254.169.254]:80": true, "[::ffff:a9fe:a9fe]:80": true, "[fe80::1%eth0]:80": true, "[::ffff:0.0.0.0]:80": true,
		"[64:ff9b::a9fe:a9fe]:80": true, "[2002:a9fe:a9fe::1]:80": true, "[64:ff9b::c000:201]:80": false,
		"hooks.example.com:80": true, ":80": true, "": true,
		"[::ffff:192.0.2.1]:80": false, "192.0.2.1:80": false, "[2001:db8::1]:80": false,
	} {
		if err := g.control("tcp", address, nil); errors.Is(err, dialer.ErrRefused) != want {
			t.Errorf("control of %q = %v, want a refusal: %v", address, err, want)
		}
	}
}
