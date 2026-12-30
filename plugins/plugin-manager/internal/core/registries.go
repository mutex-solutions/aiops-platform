// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Authority is the dial address of an OCI authority. The config schema holds its syntax.
func Authority(host string) (string, error) {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "["), "443"
	}
	if strings.ContainsAny(name, "[]:") || strings.HasPrefix(host, "[") {
		ip, err := netip.ParseAddr(name)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", errors.New("use a bracketed IPv6 address")
		}
	} else if len(name) > 253 || slices.ContainsFunc(strings.Split(name, "."), func(label string) bool { return label == "" || len(label) > 63 }) {
		return "", errors.New("the host is no name of the web")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", errors.New("port must be between 1 and 65535")
	}
	return authority(name, port), nil
}

func authority(host, port string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

// Only the site's trust.yaml counts, not a signed document or an addition by a person.
func (m *manager) permitsPrivate(ctx context.Context, address string) bool {
	for _, r := range m.caller.Registries {
		if named, _ := Authority(r.Host); named == address {
			return true
		}
	}
	h, err := m.ops.Home(ctx, operations.HomeRequest{Home: m.home, Caller: operations.Caller{Trust: m.caller.Trust}, IndexesOnly: true})
	if err != nil {
		m.log.Warn("the index authorities of the site were not read")
		return false
	}
	return indexPermits(h.Indexes, address)
}

func indexPermits(indexes []operations.Index, address string) bool {
	for _, x := range indexes {
		u, _ := url.Parse(x.URL) // Home has already validated the index URL.
		if u == nil || u.Host == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = "443"
			if u.Scheme == "http" {
				port = "80"
			}
		}
		if authority(u.Hostname(), port) == address {
			return true
		}
	}
	return false
}

// Check also holds mapped, well-known NAT64 and 6to4 addresses to the IPv4 ranges.
// The local-use NAT64 prefix is itself non-public.
//
//kernelcheck:allow-var a table, which nothing writes
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	// The three RFC 1918 private networks, built from bytes.
	netip.PrefixFrom(netip.AddrFrom4([4]byte{10}), 8), netip.PrefixFrom(netip.AddrFrom4([4]byte{172, 16}), 12), netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 168}), 16), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("255.255.255.255/32"),
}

// errRegistry is every refusal of a registry: the same words whether it is away, has no such artifact or is
// private, so that nobody reads the network of the site from it, and the setting that names a private one.
var errRegistry = fmt.Errorf("%w: it does not answer or has no such artifact; one on a private address, or with a password, has to be named "+
	"in registries of plugin-manager (kernel.registries of the chart, prepare.sh --registry)", operations.ErrUnreachable)

// named puts errRegistry in the place of what the library says of a registry; the log has the cause.
func named(err error) error {
	if errors.Is(err, operations.ErrUnreachable) {
		return errRegistry
	}
	return err
}

// dial returns a fixed refusal; a realm or redirect can put arbitrary text in its address.
func (m *manager) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if d := m.dialer.get(ctx); d != nil {
		conn, err := registryDial(ctx, network, address, net.DefaultResolver.LookupNetIP, m.permitsPrivate, *d)
		if err == nil {
			return conn, nil
		}
		m.log.Warn("the server could not reach a registry or index", "cause", err)
	} else {
		m.log.Warn("the server could not reach a registry or index", "cause", "no dialer is composed")
	}
	return nil, operations.ErrUnreachable
}

func registryDial(ctx context.Context, network, address string,
	lookup func(context.Context, string, string) ([]netip.Addr, error), permits func(context.Context, string) bool, d dialer.Dialer,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("the target is not a host and port")
	}
	ip, err := netip.ParseAddr(host)
	addrs := []netip.Addr{ip}
	if err != nil {
		addrs, err = lookup(ctx, "ip", host)
		if err != nil || len(addrs) == 0 {
			return nil, errors.New("the target name did not resolve")
		}
	}
	allowed := false
	var skipped, tried bool
	var cause error
	for _, ip := range addrs {
		if !ip.IsValid() || network == "tcp4" && !ip.Unmap().Is4() || network == "tcp6" && ip.Unmap().Is4() {
			continue
		}
		if !allowed && dialer.Check(ip, nonPublic) != nil {
			if !skipped {
				allowed = permits(ctx, authority(host, port))
			}
			if !allowed {
				skipped = true
				continue
			}
		}
		// The dialer receives only the literal address that passed the check.
		tried = true
		var errno syscall.Errno
		if conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return conn, nil
		} else if errors.Is(err, dialer.ErrRefused) {
			cause = errors.New("the dialer refused the address")
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if errors.As(err, &errno) {
			cause = errno
		}
	}
	if !tried && skipped {
		return nil, errors.New("it is on an address that is not public, and registries of plugin-manager does not name it")
	}
	if cause == nil {
		cause = errors.New("no permitted address could be reached")
	}
	return nil, cause
}
