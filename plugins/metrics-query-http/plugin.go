// SPDX-License-Identifier: Apache-2.0

// Package metricsqueryhttp is the row metrics-query-http of the default connector pack, the
// provider of metricsQuery: the Prometheus HTTP query API at the endpoint of the row config
// (00-decisions.md §4.4 and §5.4; 03-c3-kernel.md §5). It dials nothing before the first call,
// so while the store is away the row stays ACTIVE and each call fails.
package metricsqueryhttp

import (
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/metrics-query-http"

// api is the base of the API of the dialect.
const api = "/api/v1/"

// Config is the row config, whose endpoint is the URL that stands before the path of the API.
type Config = metricsquery.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(dialer.Key), kernel.Need(secrets.Key)},
	Durable:  sd.Spec{Secrets: true},
	Provides: []kernel.AnyKey{metricsquery.Key},
	Validate: func(cfg *Config) error { _, err := cfg.Check(api); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		store, err := cfg.Open(c, dialer.Key.Of(c), secrets.Key.Of(c), api)
		if err != nil {
			return err
		}
		return metricsquery.Key.Provide(c, metricsquery.Client(store.Ask))
	},
})
