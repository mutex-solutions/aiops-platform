// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The typed base of the private addresses here, independent of the production tables.
var privateAddr = netip.AddrFrom4([4]byte{10}).Next()

type recordingDialer struct {
	addresses []string
	accept    bool
}

func (d *recordingDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	d.addresses = append(d.addresses, address)
	if !d.accept {
		return nil, errors.New("not listening")
	}
	a, b := net.Pipe()
	_ = b.Close()
	return a, nil
}

func TestOnlyNamedAuthoritiesDialNonPublicAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "0.0.0.0", privateAddr.String(), "169.254.0.1", "224.0.0.1", "::1", "::", "fd00::1", "fe80::1%eth0", "ff05::1",
		"::ffff:127.0.0.1", "64:ff9b::a00:1", "64:ff9b:1::c0a8:1", "2002:c0a8:100::1",
		// The first and last address of each RFC 1918 range.
		netip.AddrFrom4([4]byte{10}).String(), netip.AddrFrom4([4]byte{10, 255, 255, 255}).String(),
		netip.AddrFrom4([4]byte{172, 16}).String(), netip.AddrFrom4([4]byte{172, 31, 255, 255}).String(),
		netip.AddrFrom4([4]byte{192, 168}).String(), netip.AddrFrom4([4]byte{192, 168, 255, 255}).String()} {
		ip := netip.MustParseAddr(address)
		literal := net.JoinHostPort(address, "5443")
		for _, host := range []string{"internal.example", address} {
			for _, named := range []bool{false, true} {
				d := &recordingDialer{accept: true}
				lookup := func(_ context.Context, _, got string) ([]netip.Addr, error) {
					if got != "internal.example" {
						t.Fatalf("looked up %q instead of using the literal address", got)
					}
					return []netip.Addr{ip}, nil
				}
				conn, err := registryDial(t.Context(), "tcp", net.JoinHostPort(host, "5443"), lookup,
					func(_ context.Context, got string) bool { return named && got == authority(host, "5443") }, d)
				if conn != nil {
					_ = conn.Close()
				}
				var want []string
				if named {
					want = []string{net.JoinHostPort(ip.String(), "5443")}
				}
				if (err == nil) != named || !slices.Equal(d.addresses, want) {
					t.Errorf("%s (%s), named %v: dialed %v, error %v", host, literal, named, d.addresses, err)
				}
			}
		}
	}
}

func TestAMixedAnswerDialsOnlyThePublicAddress(t *testing.T) {
	d := &recordingDialer{}
	n := 0
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		n++
		if n > 1 {
			t.Fatal("the name was resolved more than once")
		}
		return []netip.Addr{privateAddr, netip.MustParseAddr("192.0.2.1")}, nil
	}
	_, err := registryDial(t.Context(), "tcp", "registry.example:443", lookup, func(context.Context, string) bool { return false }, d)
	if err == nil || n != 1 || !slices.Equal(d.addresses, []string{"192.0.2.1:443"}) {
		t.Errorf("mixed answer: %d lookups, dials %v, error %v", n, d.addresses, err)
	}
}

type trustLibrary struct {
	operations.Operations
	seen operations.HomeRequest
}

func (l *trustLibrary) Home(_ context.Context, r operations.HomeRequest) (operations.Home, error) {
	l.seen = r
	return operations.Home{Indexes: []operations.Index{{URL: "http://127.0.0.1:8443/index.json"}}}, nil
}

func TestTheOperatorsIndexAuthorityMayDialLoopback(t *testing.T) {
	lib := &trustLibrary{}
	m := &manager{home: "/srv/site", ops: lib, log: slog.Default(), caller: operations.Caller{Trust: "/etc/site/trust.yaml"}}
	d := &recordingDialer{accept: true}
	for _, port := range []string{"8444", "8443"} {
		conn, err := registryDial(t.Context(), "tcp", "127.0.0.1:"+port, nil, m.permitsPrivate, d)
		if conn != nil {
			_ = conn.Close()
		}
		if (err == nil) != (port == "8443") {
			t.Errorf("port %s: %v", port, err)
		}
	}
	if !slices.Equal(d.addresses, []string{"127.0.0.1:8443"}) || lib.seen.Home != m.home || lib.seen.Trust != m.caller.Trust || lib.seen.Dial != nil || !lib.seen.IndexesOnly {
		t.Errorf("trust read from %q and %q, dials %v", lib.seen.Home, lib.seen.Trust, d.addresses)
	}
}

func TestTheDialRefusalLogsACauseWithoutTheTarget(t *testing.T) {
	var out bytes.Buffer
	m := &manager{log: slog.New(slog.NewTextHandler(&out, nil))}
	root := kerneltest.New(t)
	m.dialer.on = root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/registry-dial", Apply: func(c *kernel.Context, _ any) error {
		return m.dialer.hold(c, &recordingDialer{})
	}}), nil)
	if _, err := m.dial(t.Context(), "tcp", "untrusted-target"); err != operations.ErrUnreachable {
		t.Fatal("the public error should be ErrUnreachable")
	}
	if log := out.String(); !strings.Contains(log, "not a host and port") || strings.Contains(log, "untrusted-target") {
		t.Fatal("the log should give the category, not the untrusted target")
	}
}
