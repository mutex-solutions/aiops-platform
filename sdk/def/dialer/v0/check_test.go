// SPDX-License-Identifier: Apache-2.0

package dialer_test

import (
	"errors"
	"net/netip"
	"testing"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// An IPv4 address is refused in each form in which a network may take it.
func TestCheckReadsTheAddressInsideAnAddress(t *testing.T) {
	ranges := []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("fe80::/10")}
	for ip, want := range map[string]bool{
		"169.254.169.254": true, "::ffff:169.254.169.254": true, "64:ff9b::a9fe:a9fe": true, "2002:a9fe:a9fe::1": true, "64:ff9b::c633:6401": true,
		"2002:c633:6401::1": true, "fe80::1%eth0": true, "0.0.0.0": true, "::": true, "::ffff:0.0.0.0": true, "64:ff9b::": true, "2002::1": true,
		"192.0.2.1": false, "64:ff9b::c000:201": false, "2002:c000:201::1": false, "2001:db8::a9fe:a9fe": false, "::1": false,
	} {
		if err := dialer.Check(netip.MustParseAddr(ip), ranges); errors.Is(err, dialer.ErrRefused) != want || (err != nil) != want {
			t.Errorf("Check of %s = %v, want a refusal: %v", ip, err, want)
		}
	}
}
