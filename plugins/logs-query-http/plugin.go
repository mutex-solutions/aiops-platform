// SPDX-License-Identifier: Apache-2.0

// Package logsqueryhttp is the row logs-query-http of the default connector pack, the
// provider of logsQuery: the Loki HTTP query API at the endpoint of the row config
// (00-decisions.md §4.4 and §5.4; 03-c3-kernel.md §5). It dials nothing before the first call,
// so while the store is away the row stays ACTIVE and each call fails.
package logsqueryhttp

import (
	"context"
	"errors"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/logs-query-http"

// api is the base of the API of the dialect.
const api = "/loki/api/v1/"

// maxCap is the highest byte cap. An answer is held in memory whole, and the text of a
// line is copied once more.
const maxCap = 256 << 20

// Config is the row config.
type Config struct {
	// Endpoint is the URL that stands before /loki/api/v1: that of the store itself or of the
	// gateway.
	Endpoint string `json:"endpoint"`
	Auth     Auth   `json:"auth"`
	// Timeout bounds one call, the body included.
	Timeout time.Duration `json:"timeout" default:"30s"`
	// MaxBytes is the size of the largest answer.
	MaxBytes int64 `json:"maxBytes" default:"8388608"`
}

// Auth is the credential for the store.
type Auth struct {
	// Secret is the name of the secret that holds a bearer token: the secret of the tenant
	// of the call in the scope of this row, read for each call. It is a name and no
	// ${secret:...} reference, which would be resolved once, for one tenant. With none a call
	// carries no credential, and the row serves the tenant of a site with one and no other.
	Secret string `json:"secret"`
}

func (c *Config) check() (base string, err error) {
	base, err = logsquery.BaseURL(c.Endpoint, api)
	switch {
	case err != nil:
		return "", err
	case c.Auth.Secret != "" && secrets.CheckName(c.Auth.Secret) != nil:
		return "", errors.New("auth.secret must be the name of a secret")
	case c.Timeout <= 0:
		return "", errors.New("timeout must be more than 0")
	case c.MaxBytes < 1 || c.MaxBytes > maxCap:
		return "", errors.New("maxBytes must be from 1 to 268435456")
	}
	return base, nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(dialer.Key), kernel.Need(secrets.Key)},
	Durable:  sd.Spec{Secrets: true},
	Provides: []kernel.AnyKey{logsquery.Key},
	Validate: func(cfg *Config) error { _, err := cfg.check(); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		base, err := cfg.check()
		if err != nil {
			return err
		}
		hc := dialer.Client(dialer.Key.Of(c), cfg.Timeout)
		c.Defer("connections to the store", func(context.Context) error { hc.CloseIdleConnections(); return nil })
		store := &logsquery.Server{Act: c, Client: hc, Base: base, MaxBytes: cfg.MaxBytes}
		if held, name := secrets.Key.Of(c), cfg.Auth.Secret; name != "" {
			store.Token = func(ctx context.Context) ([]byte, error) { return held.Get(ctx, name) }
		}
		return logsquery.Key.Provide(c, logsquery.Client(store.Ask))
	},
})
