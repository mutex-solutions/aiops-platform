// SPDX-License-Identifier: Apache-2.0

// Package httpprobe is the test-distribution consumer of http (ADR-064 decision 17): it
// registers GET /probe on the public and the internal listener while toy.store is there.
// Its handler writes a file, so a test sees whether it ever ran.
package httpprobe

import (
	nethttp "net/http"
	"os"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	toy "github.com/mutex-solutions/aiops-platform/test/dist/def/toy/v0"
)

// ID is the plugin id.
const ID = "aiops-test/http-probe"

// Config is the row config: the file that the handler writes.
type Config struct{ File string }

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(toy.StoreKey)},
	Apply: func(c *kernel.Context, cfg *Config) error {
		handler := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
			if err := os.WriteFile(cfg.File, []byte("the handler ran\n"), 0o600); err != nil {
				nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
			}
		})
		for _, l := range []httpdef.Listener{httpdef.Public, httpdef.Internal} {
			if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: l, Pattern: "GET /probe", Permission: tenants.IncidentsView, Handler: handler}); err != nil {
				return err
			}
		}
		return nil
	},
})
