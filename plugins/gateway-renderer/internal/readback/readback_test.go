// SPDX-License-Identifier: Apache-2.0

package readback

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
)

// routes dials an address of the test at the server that stands for it.
type routes map[string]string

func (r routes) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	to, ok := r[address]
	if !ok {
		return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
	}
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

// Each address of a name is a replica, and each shows the certificate of the name.
func TestEveryAddressOfANameIsAReplica(t *testing.T) {
	authority, dials := conformance.NewAuthority(t), routes{}
	for addr, r := range map[string]struct{ host, version string }{
		"192.0.2.1:8444": {"gateway", "one"}, "[2001:db8::2]:8444": {"gateway", "two"}, "192.0.2.3:8444": {"other", "three"}, "192.0.2.4:8444": {"192.0.2.4", "four"},
	} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, r.version) }))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{authority.Issue(t, r.host, time.Hour)}}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		dials[addr] = srv.Listener.Addr().String()
	}
	pool := x509.NewCertPool()
	pool.AddCert(authority.Leaf)
	for _, c := range []struct {
		name  string
		addrs []string
		err   error
		want  []string
		fails bool
	}{
		{"two addresses", []string{"192.0.2.1", "2001:db8::2"}, nil, []string{"one", "two"}, false},
		{"one that nothing listens on", []string{"192.0.2.9", "192.0.2.1"}, nil, []string{"one"}, false},
		{"one that shows the certificate of another host", []string{"192.0.2.1", "192.0.2.3"}, nil, nil, true},
		{"one that shows a certificate of its address and not of the name", []string{"192.0.2.4"}, nil, nil, true},
		{"a name that is not there, as that of a service with no container", nil, &net.DNSError{IsNotFound: true}, nil, false},
		{"a resolver that does not answer", nil, errors.New("timeout"), nil, true},
	} {
		r := Client{dials, []string{"gateway:8444"}, pool, func(context.Context, string) ([]string, error) { return c.addrs, c.err }}
		if got, err := r.Serving(t.Context()); !slices.Equal(got, c.want) || (err != nil) != c.fails {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
}
