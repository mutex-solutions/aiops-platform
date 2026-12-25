// SPDX-License-Identifier: Apache-2.0

// Package telemetryotlp is the row telemetry-otlp of aiops-base, the one exporter
// (03-c3-kernel.md:69; ADR-064 decision 18 and its note on the exporter; ADR-054 decision
// 23). It wraps the OpenTelemetry Go SDK with its exporters of spans and of log records, and
// sends protobuf over HTTP.
//
// It reads what telemetry and log-export hold: metrics.Gather, tracer.Finished and
// logs.Since, each on a timer of its own. So a plugin that counts, ends a span or logs never
// waits for the network, and an endpoint that does not answer costs memory that those rows
// bound already. What was not taken is read again with the next round, until it gives way
// there. While the kill switch telemetry-disabled is on the row exports nothing and stays
// ACTIVE.
package telemetryotlp

import (
	"github.com/mutex-solutions/aiops-platform/plugins/telemetry-otlp/internal/otlp"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = otlp.ID

// Config is the row config.
type Config = otlp.Config

// New returns the row. What each receiver has taken outlives an activation, so a restart of
// the row in place sends nothing twice.
func New() kernel.Plugin {
	p := otlp.New()
	return plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(launch.KillSwitchesKey), kernel.Need(clock.Key), kernel.Need(dialer.Key), kernel.Need(kernel.LoggerKey),
			kernel.Want(metrics.Key), kernel.Want(tracer.Key), kernel.Want(logs.Key)},
		Validate: (*Config).Check,
		Apply: func(c *kernel.Context, cfg *Config) error {
			if !launch.KillSwitchesKey.Of(c).On(launch.TelemetryDisabled) {
				p.Export(c, cfg)
			}
			return nil
		},
	})
}
