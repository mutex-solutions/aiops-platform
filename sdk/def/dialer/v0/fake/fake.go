// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dialer (07-c4-plugin-sdk.md §8.1). It keeps every dial and
// reaches what a test routes and what already listens on a loopback address, and nothing
// else, so a test needs no network. It imports the standard library, sdk/kernel and sdk/def
// only.
package fake

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Call is one dial, one that was refused included. Tenant is that of the handle in its
// context, "" with none.
type Call struct{ Network, Host, Tenant string }

// Fake is the recorder.
type Fake struct {
	calllog.Log

	mu     sync.Mutex
	calls  []Call
	routes map[string]string // host:port to the address that serves it; "" refuses it
	open   map[*conn]string
}

// New returns the recorder and the plugin that provides dialer.Key. It takes no argument, so
// the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{routes: map[string]string{}, open: map[*conn]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/dialer-fake",
		Provides: []kernel.AnyKey{dialer.Key},
		Apply:    func(c *kernel.Context, _ any) error { return dialer.Key.Provide(c, view{f, c}) },
	})
}

// Route has a dial of host, a host:port such as hooks.example.com:443, reach the listener
// at target, which is normally the address of an httptest server.
func (f *Fake) Route(host, target string) { f.set(host, target) }

// Refuse has a dial of host refused, as the provider refuses an address of its ranges.
func (f *Fake) Refuse(host string) { f.set(host, "") }

func (f *Fake) set(host, target string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[host] = target
}

// Calls returns the dials in their order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Inventory lists the connections that nobody closed, sorted.
func (f *Fake) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, host := range f.open {
		out = append(out, "connection to "+host)
	}
	slices.Sort(out)
	return out
}

// target records the dial and says where it goes.
func (f *Fake) target(ctx context.Context, network, host string) (string, error) {
	h, _ := tenants.FromContext(ctx)
	f.AddTenant(ctx, "DialContext", []byte(host)) // the platform dials too
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{network, host, h.Tenant()})
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return "", fmt.Errorf("%w: the network %s", dialer.ErrRefused, network)
	}
	if to, ok := f.routes[host]; ok {
		if to == "" {
			return "", fmt.Errorf("%w: %s", dialer.ErrRefused, host)
		}
		return to, nil
	}
	if a, err := netip.ParseAddrPort(host); err != nil || !a.Addr().IsLoopback() {
		return "", fmt.Errorf("dialer fake: no route to %s: call Route", host)
	}
	return host, nil
}

// conn leaves the inventory when it is closed.
type conn struct {
	net.Conn
	f *Fake
}

func (c *conn) Close() error {
	c.f.mu.Lock()
	delete(c.f.open, c)
	c.f.mu.Unlock()
	return c.Conn.Close()
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("dialer fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	to, err := v.f.target(ctx, network, address)
	if err != nil {
		return nil, err
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, network, to)
	if err != nil {
		return nil, err
	}
	c := &conn{raw, v.f}
	v.f.mu.Lock()
	v.f.open[c] = address
	v.f.mu.Unlock()
	return c, nil
}
