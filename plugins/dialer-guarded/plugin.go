// SPDX-License-Identifier: Apache-2.0

// Package dialerguarded is the row dialer-guarded of aiops-base, the provider of dialer
// (00-decisions.md §5.7; 03-c3-kernel.md:110). It refuses the address ranges of its row
// config where the connection is made, on the address that the name resolved to.
package dialerguarded

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/dialer-guarded"

// Config is the row config.
type Config struct {
	// Refuse are the ranges that no dial reaches, each a CIDR prefix. A row that has no
	// such field refuses the link-local ranges, the default of the self-host profiles. A
	// hosted cell lists its node, pod and service ranges, and the link-local ones with them.
	// An IPv4 range holds its addresses in NAT64 and 6to4 form too. A site lists by itself a
	// NAT64 prefix of its own and a metadata address that is no link-local one, as some
	// clouds have for IPv6.
	Refuse []string `json:"refuse"`
	// Timeout bounds one dial, the resolution of the name included.
	Timeout time.Duration `json:"timeout" default:"5s"`
}

// ranges reads Refuse. A prefix of the IPv4-mapped form would match nothing, since an
// address is unmapped before it is compared, so it is an error and not a hole.
func (c *Config) ranges() ([]netip.Prefix, error) {
	list := c.Refuse
	if list == nil {
		list = []string{"169.254.0.0/16", "fe80::/10"}
	}
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		p, err := netip.ParsePrefix(s)
		if err == nil && p.Addr().Is4In6() {
			err = errors.New("write the IPv4 range itself")
		}
		if err != nil {
			return nil, fmt.Errorf("refuse[%d]: %w", i, err)
		}
		out[i] = p
	}
	return out, nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Provides: []kernel.AnyKey{dialer.Key},
	Validate: func(cfg *Config) error {
		if cfg.Timeout <= 0 {
			return errors.New("timeout must be more than 0")
		}
		_, err := cfg.ranges()
		return err
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		refuse, err := cfg.ranges()
		if err != nil {
			return err
		}
		g := &guard{act: c, refuse: refuse}
		g.dial = net.Dialer{Timeout: cfg.Timeout, Control: g.control}
		return dialer.Key.Provide(c, g)
	},
})

type guard struct {
	act    *kernel.Context
	refuse []netip.Prefix
	dial   net.Dialer
}

// DialContext resolves the name once and tries its addresses in their order, so a name that
// has a refused address and another one reaches the other one alone.
func (g *guard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	leave, ok := g.act.Enter()
	if !ok {
		return nil, fmt.Errorf("dialer-guarded after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("%w: the network %q", dialer.ErrRefused, network)
	}
	return g.dial.DialContext(ctx, network, address)
}

// control runs between the socket and the connect, on the address that is dialled and never
// on a name.
func (g *guard) control(_, address string, _ syscall.RawConn) error {
	a, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %q holds no IP address", dialer.ErrRefused, address)
	}
	return dialer.Check(a.Addr(), g.refuse)
}
