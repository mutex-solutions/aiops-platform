// SPDX-License-Identifier: Apache-2.0

// Package httpserver is the row http-server of aiops-base, the provider of http on net/http
// (ADR-064 decision 17; 03-c3-kernel.md:109). It opens the listeners of its role and keeps
// the route table. Until identities and authz exist it fails closed: a request to the route
// of an active owner is answered 401, and no handler runs.
package httpserver

import (
	"fmt"
	"net"
	"strconv"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/plugins/http-server/internal/core"
)

// ID is the plugin id.
const ID = "aiops/http-server"

// Config is the row config.
type Config struct{ Listen Listen }

// Listen is the address of each listener as host:port. All three are set, since the row is
// one for every role; a role opens its own. The row logs the address that it opened, which
// is how a reader of port 0 learns it.
type Listen struct{ Public, Internal, Edge string }

func (l Listen) addresses() map[httpdef.Listener]string {
	return map[httpdef.Listener]string{httpdef.Public: l.Public, httpdef.Internal: l.Internal, httpdef.Edge: l.Edge}
}

// New returns the row.
func New() kernel.Plugin {
	server := core.New()
	return plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.ModuleTableKey),
			kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Provides: []kernel.AnyKey{httpdef.Key},
		Validate: func(cfg *Config) error {
			for l, addr := range cfg.Listen.addresses() {
				_, port, err := net.SplitHostPort(addr)
				if err == nil {
					_, err = strconv.ParseUint(port, 10, 16)
				}
				if err != nil {
					return fmt.Errorf("http-server: listen.%s is no host:port: %w", l, err)
				}
			}
			return nil
		},
		Apply: func(c *kernel.Context, cfg *Config) error { return server.Apply(c, cfg.Listen.addresses()) },
	})
}
