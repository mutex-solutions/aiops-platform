// SPDX-License-Identifier: Apache-2.0

// Package manager is the provider of pluginManager (03-c3-kernel.md section 2.1;
// 08-profiles-roadmap-adrs.md section 1.5; ADR-067 decisions 1 to 8 and 12). It has the operations
// library work on the files of the home of this process, on the profile that this process runs, and
// hands the library what that takes in a server: the reload queue, to which it submits, the
// dialer, through which alone it pulls, the paths of registry credentials it alone reads, and durablePurge.
//
// Every call needs a caller with platform.plugins, except Wants, which needs secrets.write. A change
// ends with its request until it has an id, which a purge never gets, and goes on without it from then
// on, as a purge does. It has one row on the audit chain of the platform and, once it completed,
// one plugin-manager/changed
// (internal/core/journal.go). A purge needs an approval too, whose one use is a lease of limiter
// (internal/core/purge.go). The rules on what may be disabled or removed are those of the definition of
// operations, which aiopsctl keeps too.
//
// Site, a read, says what the site added and whom it trusts, with no value of a config in it (ADR-073
// decision 23). An act started by Start has a record even if its caller or this row leaves.
//
// Where no operations is composed the row is PENDING, and says so. With no dialer it takes the
// artifact alone that aiopsctl left under incoming/ of the home.
package manager

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/plugin-manager/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/plugin-manager"

const registriesEnv = "AIOPS_REF_REGISTRIES"

// Config names the registries the server may reach on non-public addresses.
type Config struct {
	Registries []Registry `json:"registries" description:"Registries the server may reach on non-public addresses. Name each authority once."`
}

// Registry names one OCI authority and an optional Docker config.json file, not its contents.
type Registry struct {
	Host        string `json:"host" description:"The OCI authority, with a port when not 443, and no wildcard." pattern:"^([A-Za-z0-9]+(-+[A-Za-z0-9]+)*(\\.[A-Za-z0-9]+(-+[A-Za-z0-9]+)*)*|\\[[A-Fa-f0-9:.]+\\])(:[1-9][0-9]{0,4})?$"`
	Credentials string `json:"credentials" description:"An absolute path in the server to a registry config.json that may only pull, or empty for anonymous pulls." pattern:"^(/.*)?$"`
}

func validate(cfg *Config) error {
	seen := map[string]bool{}
	for i, r := range cfg.Registries {
		if strings.Contains(r.Host, "*") {
			return fmt.Errorf("registries[%d].host: wildcards are not allowed", i)
		}
		host, err := core.Authority(r.Host)
		if err != nil {
			return fmt.Errorf("registries[%d].host: %w", i, err)
		}
		if seen[host] {
			return fmt.Errorf("registries[%d].host: the registry is named twice", i)
		}
		seen[host] = true
		if r.Credentials != "" && !filepath.IsAbs(r.Credentials) {
			return fmt.Errorf("registries[%d].credentials: use an absolute path or leave it empty", i)
		}
	}
	return nil
}

func registriesFromEnv(value string, decode func(any) (any, error)) (*Config, error) {
	var list []any
	if err := json.Unmarshal([]byte(value), &list); err != nil || list == nil {
		return nil, fmt.Errorf("%s must be a JSON list of registries", registriesEnv)
	}
	cfg, err := decode(map[string]any{"registries": list})
	if err != nil {
		// A decode error may name a field from the environment.
		return nil, fmt.Errorf("%s must name each valid registry host once and use absolute credential paths or empty strings", registriesEnv)
	}
	return cfg.(*Config), nil
}

// New returns the row. Its activations share one journal, so that an operation that restarts the
// row, by the generation that it submits, has its row on the chain all the same.
func New() kernel.Plugin {
	j := core.NewJournal()
	var row kernel.Plugin
	row = plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(operations.Key), kernel.Need(reload.Key), kernel.Need(plugininventory.Key), kernel.Need(pluginindex.Key),
			kernel.Need(composition.Key), kernel.Need(tenants.AuthzKey), kernel.Need(audit.Key), kernel.Need(sql.PlatformKey), kernel.Need(launch.CmdlineKey), kernel.Need(kernel.LoggerKey),
			kernel.Want(limiter.Key)},
		Provides: []kernel.AnyKey{pluginmanager.Key},
		Durable:  durable.Spec{Schema: core.ActSchema()},
		Validate: validate,
		Apply: func(c *kernel.Context, cfg *Config) error {
			// An explicit empty list takes precedence too.
			if cfg.Registries == nil {
				if value, ok := launch.CmdlineKey.Of(c).Env(registriesEnv); ok && value != "" { // Compose sets it empty where nobody named one
					var err error
					if cfg, err = registriesFromEnv(value, row.Decode); err != nil {
						return err
					}
				}
			}
			registries := make([]operations.Registry, len(cfg.Registries))
			for i, r := range cfg.Registries {
				registries[i] = operations.Registry{Host: r.Host, Credentials: r.Credentials}
			}
			return core.Apply(c, j, registries)
		},
	})
	return row
}
