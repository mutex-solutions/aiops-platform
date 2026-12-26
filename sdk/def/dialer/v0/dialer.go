// SPDX-License-Identifier: Apache-2.0

// Package dialer is the definition of the outbound dial for an address that a tenant
// supplied: a webhook, a runbook, a model endpoint, a cluster, an MCP server
// (00-decisions.md §4.1 and §5.7; 03-c3-kernel.md:110). The provider refuses the address
// ranges of its row after the name is resolved. Plugin vet refuses every other dial and
// HTTP client to a plugin (ADR-061 decision 38; ADR-062 decision 14).
package dialer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the dialer key, class P: the provider is bound and any plugin may consume it.
var Key = kernel.NewKey[Dialer]("dialer", 0, kernel.ProviderBound())

// ErrRefused refuses an address that the provider does not dial, a network other than TCP,
// and a redirect to another scheme.
var ErrRefused = errors.New("dialer: refused")

// Dialer is the dialer view.
type Dialer interface {
	// DialContext connects to address, a host:port, over the network tcp, tcp4 or tcp6. The
	// name is resolved once, and what it resolves to is checked where it is dialled, so
	// another answer of the resolver reaches nothing that is refused. ctx bounds the dial and
	// not the connection, which is the caller's to close. It returns kernel.ErrInactive once
	// the provider is released.
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// The two prefixes under which a network may route an IPv4 address that an IPv6 one holds:
// the well-known one of NAT64 (RFC 6052), whose last four bytes it is, and 6to4 (RFC 3056).
var nat64, sixToFour = netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2002::/16")

// Check returns ErrRefused for an address that lies in one of ranges, and for the unspecified
// address, which the system takes for its own loopback address. An address that holds an
// IPv4 address, mapped, by NAT64 or by 6to4, is refused with that one too, and a zone is no
// part of a range. A NAT64 prefix of a site's own is not known here.
func Check(ip netip.Addr, ranges []netip.Prefix) error {
	ip = ip.Unmap().WithZone("") // a prefix contains neither a mapped address nor one with a zone
	forms, b := []netip.Addr{ip}, ip.As16()
	switch {
	case nat64.Contains(ip):
		forms = append(forms, netip.AddrFrom4([4]byte(b[12:])))
	case sixToFour.Contains(ip):
		forms = append(forms, netip.AddrFrom4([4]byte(b[2:6])))
	}
	for _, a := range forms {
		if a.IsUnspecified() {
			return fmt.Errorf("%w: the unspecified address", ErrRefused)
		}
		for _, r := range ranges {
			if r.Contains(a) {
				return fmt.Errorf("%w: the address is in %s", ErrRefused, r)
			}
		}
	}
	return nil
}

// Trust has c, a client that Client returned and that made no call yet, trust the authorities
// of roots in place of those of the system.
func Trust(c *http.Client, roots *x509.CertPool) { TLS(c, &tls.Config{RootCAs: roots}) }

// TLS has such a client take conf, for a caller that knows the one certificate of the site.
func TLS(c *http.Client, conf *tls.Config) { c.Transport.(*http.Transport).TLSClientConfig = conf }

// maxRedirects is the bound of net/http.
const maxRedirects = 10

// Client returns an HTTP client whose every connection d dials. It takes no proxy from the
// environment, since a proxy would resolve and dial the address itself, and it follows no
// redirect to another scheme. timeout bounds a whole call, the body included; 0 leaves that
// to the context of the request. The caller closes the idle connections when its fiber
// unloads (CloseIdleConnections).
func Client(d Dialer, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{DialContext: d.DialContext, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout: 90 * time.Second, MaxIdleConns: 100},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			switch from, to := via[0].URL.Scheme, req.URL.Scheme; {
			case from != to:
				return fmt.Errorf("%w: a redirect from %s to %s", ErrRefused, from, to)
			case len(via) >= maxRedirects:
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return nil
		},
	}
}
