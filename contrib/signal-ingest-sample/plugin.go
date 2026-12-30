// SPDX-License-Identifier: Apache-2.0

// Package signalingestsample is the plugin contrib/signal-ingest-sample: the parser of the alarms of a
// sample sender, a contribution to the signals registry (sdk/def/signals/v0). It is what a contributor
// writes for a system whose alerts no shipped row reads (07-c4-plugin-sdk.md section 8.3), from the
// template of aiopsctl plugin new signals, and leg C2 of the release test takes it that way
// (00-decisions.md section 7.1). The parser itself is in internal/payload.
package signalingestsample

import (
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/contrib/signal-ingest-sample/internal/payload"
)

// ID is the plugin id.
const ID = "contrib/signal-ingest-sample"

// Config is the row config.
type Config struct {
	// Name is the name the parser registers under. The route is that of the row:
	// /v1/ingest/<the id of the row>.
	Name string `default:"signal-ingest-sample" title:"Parser registration name" description:"Name used to register the parser. The ingest URL uses the plugin row ID, not this name."`
}

// routes are the routes that the platform opens for the senders of the family. The platform says
// whose a request is, by the bearer token of the tenant, and keeps the payload before Parse sees it.
func routes() *signals.RouteList {
	return &signals.RouteList{Routes: []signals.Route{{
		Family: "signal-ingest-sample",
		Auth:   signals.Bearer(),
		// The sender tries again after a 5xx alone, so an alarm behind a 429 would be lost.
		Busy: signals.Busy503,
		DefaultLabelMap: append(signals.SameNames(), signals.Rule{To: "service", From: []string{"app"}},
			signals.Rule{To: "severity", From: []string{"grade"}}),
	}}}
}

// Plugin is the plugin: it registers one parser under the name of its config.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Validate:  func(*Config) error { return routes().Check() },
	Apply: func(c *kernel.Context, cfg *Config) error {
		return signals.Key.Of(c).Register(c, cfg.Name, signals.Reader(c, routes(), payload.Parse))
	},
})
