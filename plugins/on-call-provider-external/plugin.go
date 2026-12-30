// SPDX-License-Identifier: Apache-2.0

// Package oncallproviderexternal is the row on-call-provider-external of the optional bundle
// aiops-oncall-external: the on-call provider for a site that runs GoAlert (00-decisions.md section 2.1 row
// 3; 06-c3-chatops-oncall.md sections 8.2 to 8.4; ADR-055 part 2). The engine keeps the schedules, the
// steps and the ways to reach a person, and this row maps the methods of oncallProviders onto its API. The
// README has the mapping, the credential and the setup.
//
// The row is of tenant scope: the copy in the tree of each tenant reads the key of that tenant from the
// bound view of secrets, for each call. The engine is the one at the address in the config, or the one
// process oncall-engine beside the kernel, which sidecars names.
package oncallproviderexternal

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/on-call-provider-external/internal/engine"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

const (
	// ID is the plugin id, and Name what the row registers under: its own id, which a binding names.
	ID   = "aiops/" + Name
	Name = "on-call-provider-external"
	// Instance is the role name of the process beside the kernel (00-decisions.md section 3.2).
	Instance = "oncall-engine"
	// APIKey is the secret of the row, of each tenant, that has the key of the engine.
	APIKey = "api-key"
	// Document is what the key has to be made for.
	Document = engine.Document

	// limit bounds a call whose context sets no earlier end.
	limit = 30 * time.Second
)

// Config is the row config.
type Config struct {
	// Endpoint is the address of the engine, http or https, with the path that it is served under. With
	// none the row uses the process oncall-engine of the site, and waits while there is none.
	Endpoint string `json:"endpoint" title:"On-call engine endpoint" description:"HTTP or HTTPS base URL of the on-call engine. Leave blank to use the site's oncall-engine process."`
	// CA is the PEM text of the authorities to trust in place of those of the system, normally a
	// ${file:...} reference.
	CA        string    `json:"ca" title:"Trusted certificates" description:"PEM certificate authorities for HTTPS; leave blank to use the system trust store."`
	Heartbeat Heartbeat `json:"heartbeat" title:"Heartbeat monitors" description:"Configure separate monitors for the platform and alert router, or leave both blank to notify without paging on silence."`
}

// Heartbeat has the ids of the monitors of the engine, each the last part of the address that the engine
// shows for it. In a site with several tenants an id is a reference such as ${secret:monitor}, which is
// read for the tenant of the copy.
type Heartbeat struct {
	// Monitor is beaten by the platform for each beat of the dead-man watch that came the whole way. With
	// none a silence is told to the notifiers, and nobody is paged for it.
	Monitor string `json:"monitor" title:"Platform heartbeat monitor" description:"ID at the end of the platform monitor URL. Leave blank to notify without paging when the heartbeat stops." aiops:"secret"`
	// Direct is another monitor, which the alert router beats itself, past the kernel. It is not the first
	// one: beaten by both, that one would not show that the way to the kernel is broken.
	Direct string `json:"direct" title:"Direct heartbeat monitor" description:"ID of the separate monitor the alert router beats directly; leave blank if there is no independent alert router check." aiops:"secret"`
}

func validate(cfg *Config) error {
	u, err := url.Parse(cfg.Endpoint)
	switch {
	case cfg.Endpoint == "" && cfg.CA != "":
		return errors.New("ca is for an https endpoint")
	case cfg.Endpoint == "":
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return errors.New("endpoint must be an http or https address with a host")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("endpoint must hold no user, query or fragment: the key is the secret " + APIKey)
	case cfg.CA != "" && (u.Scheme != "https" || !x509.NewCertPool().AppendCertsFromPEM([]byte(cfg.CA))):
		return errors.New("ca must be PEM certificates, for an https endpoint")
	}
	for _, id := range []string{cfg.Heartbeat.Monitor, cfg.Heartbeat.Direct} {
		if strings.ContainsFunc(id, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("/?#%", r) }) {
			return errors.New("a monitor of heartbeat is the id alone, the last part of its address")
		}
	}
	if d := cfg.Heartbeat.Direct; d != "" && (cfg.Heartbeat.Monitor == "" || d == cfg.Heartbeat.Monitor) {
		return errors.New("heartbeat.direct is a second monitor, beside another one in heartbeat.monitor")
	}
	return nil
}

// Plugin is the row. It takes the process of the site in a When, so that a row with an endpoint does not
// wait for one. The bound view says where the process is, and the key below it whether it is there.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(oncallproviders.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Bound), kernel.Need(sidecars.Bound),
		kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{oncallproviders.Key},
	Durable:   durable.Spec{Secrets: true},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		if err := validate(cfg); err != nil {
			return err
		}
		entry, _ := composition.RowOf(c)
		name := tenants.RowID(entry)
		if name == "" {
			name = Name
		}
		reg, dial, key, log := oncallproviders.Key.Of(c), dialer.Key.Of(c), apiKey(secrets.Bound.Of(c)), kernel.LoggerKey.Of(c).For(c)
		register := func(c *kernel.Context, at func() (string, func(), error)) error {
			hc := dialer.Client(dial, limit)
			// A redirect would carry the key to where no config points.
			hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			if cfg.CA != "" {
				roots := x509.NewCertPool()
				roots.AppendCertsFromPEM([]byte(cfg.CA))
				dialer.Trust(hc, roots)
			}
			c.Defer("connections to the engine", func(context.Context) error { hc.CloseIdleConnections(); return nil })
			p := engine.New(c, hc, at, key)
			var out oncallproviders.Provider = p
			if hb := cfg.Heartbeat; hb.Monitor != "" { // a Heartbeater too
				out = &engine.Watched{Provider: p, Monitor: hb.Monitor, Direct: hb.Direct, Log: log}
			}
			return reg.Register(c, name, out)
		}
		if cfg.Endpoint != "" {
			base := strings.TrimRight(cfg.Endpoint, "/")
			return register(c, func() (string, func(), error) { return base, func() {}, nil })
		}
		log.Info("the row has no endpoint, and pages with the process of the site once that is there", "instance", Instance)
		c.When([]kernel.Dep{kernel.NeedWith(sidecars.Bound, sidecars.Instances{Instance}), kernel.Need(sidecars.Key)}, func(w *kernel.Context) error {
			beside := sidecars.Bound.Of(w)
			return register(w, func() (string, func(), error) {
				e, err := beside.Endpoint(Instance)
				return "http://" + e.Address, func() { beside.Report(Instance, e.Attempt) }, err
			})
		})
		return nil
	},
})

// apiKey reads the key of the engine for each call, so a new one counts at once.
func apiKey(s secrets.Secrets) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		b, err := s.Get(ctx, APIKey)
		switch {
		case errors.Is(err, secrets.ErrNotFound):
			return "", fmt.Errorf("the tenant has no secret %s in the scope of the row, which is the key of the engine", APIKey)
		case err != nil:
			return "", fmt.Errorf("read the secret %s: %w", APIKey, err)
		case len(b) == 0 || strings.ContainsFunc(string(b), func(r rune) bool { return r <= ' ' || r > '~' }):
			return "", fmt.Errorf("the secret %s is no key: it is empty, or holds a space, a line end or a character outside ASCII", APIKey)
		}
		return string(b), nil
	}
}
