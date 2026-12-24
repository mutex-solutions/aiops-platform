// SPDX-License-Identifier: Apache-2.0

// Package readback is the client of the internal listener of the gateway (ADR-068 decisions 14
// and 18): which render each ready replica serves.
package readback

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// Client reads the replicas. It takes an answer only from a peer whose certificate is of the authorities, has not ended and
// names the host of the row.
type Client struct {
	Dialer   dialer.Dialer
	Replicas []string       // host:port
	Roots    *x509.CertPool // nil for those of the system
	// Lookup is net.DefaultResolver.LookupHost.
	Lookup func(ctx context.Context, host string) (addrs []string, err error)
}

// The bound of one replica, and that of all.
const oneRead, allReads = 3 * time.Second, 10 * time.Second

// Serving returns the version that each ready replica serves. An address on which nothing
// listens is no ready replica, since the proxy opens both listeners by one file. One that answers
// otherwise, or not at all, is an error: nobody knows which keys it has.
func (r Client) Serving(ctx context.Context) (out []string, err error) {
	ctx, end := context.WithTimeout(ctx, allReads)
	defer end()
	for _, replica := range r.Replicas {
		host, port, err := net.SplitHostPort(replica)
		if err != nil {
			return nil, err
		}
		// Each address of the name is a replica, so the name is resolved here and not by the dial.
		addrs, err := r.Lookup(ctx, host)
		if unknown := (*net.DNSError)(nil); errors.As(err, &unknown) && unknown.IsNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			version, err := r.ask(ctx, replica, net.JoinHostPort(a, port))
			if errors.Is(err, syscall.ECONNREFUSED) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("the replica of %s at %s: %w", replica, a, err)
			}
			out = append(out, version)
		}
	}
	return out, nil
}

// at dials one address whatever the URL names.
type at struct {
	dialer.Dialer
	addr string
}

func (d at) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	return d.Dialer.DialContext(ctx, network, d.addr)
}

// ask reads the version of the replica at addr on a connection of its own: one that was open
// through a replace would answer with the version before it.
func (r Client) ask(ctx context.Context, replica, addr string) (string, error) {
	c := dialer.Client(at{r.Dialer, addr}, oneRead)
	if r.Roots != nil {
		dialer.Trust(c, r.Roots)
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+replica+"/ready", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	version, err := io.ReadAll(io.LimitReader(resp.Body, 128)) // twice a version
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("it answers %d", resp.StatusCode)
	}
	return string(version), nil
}
