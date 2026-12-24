// SPDX-License-Identifier: Apache-2.0

// Package stackprovisioning is the row stack-provisioning of aiops-stack, which runs on the
// worker role alone (03-c3-kernel.md section 3; 00-decisions.md section 5.6; ADR-068 decision
// 30). It performs the step of the four stores in the sagas of a tenant: in tenant/create it
// proves that each store answers behind the gateway, since these stores make a tenant at its
// first write, and in tenant/purge it has them delete what they hold of the tenant. Each store
// is an external namespace of the row, so the registry of durable knows what is left outside
// when the row is gone (ADR-042 decision 11).
package stackprovisioning

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/stack-provisioning/internal/stores"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/stack-provisioning"

// tokenLife is the life of the administrator's token of one step.
const tokenLife = 5 * time.Minute

// Config is the row config.
type Config struct {
	// Gateway is the https URL of the internal listener of the gateway, the one that takes the
	// tokens of administrators, with no path.
	Gateway string `json:"gateway"`
	// CA is the PEM text of the certificates to trust in place of those of the system, normally
	// a ${file:...} reference.
	CA string `json:"ca"`
	// Timeout bounds one call to a store.
	Timeout time.Duration `json:"timeout" default:"10s"`
}

func (c *Config) check() error {
	u, err := url.Parse(c.Gateway)
	switch {
	case err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("gateway must be the https URL of the internal listener, with a host and no path: a token goes there")
	case c.CA != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.CA)):
		return errors.New("ca holds no certificate in PEM")
	case c.Timeout <= 0:
		return errors.New("timeout must be more than 0")
	}
	return nil
}

// Plugin is the row. It takes durable as a need, so on a process that does not lead the row is
// PENDING, and the sagas of tenants wait for the one that does.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(lifecycle.Key), kernel.Need(durable.Key), kernel.Need(gateway.Key), kernel.Need(tokens.Key),
		kernel.Need(dialer.Key), kernel.Need(kv.Key), kernel.Need(kernel.LoggerKey)},
	Hooks:    []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage), lifecycle.Purge.Use(kernel.DefaultStage)},
	Durable:  durable.Spec{KV: true, External: external()},
	Validate: (*Config).check,
	Apply:    apply,
})

func external() (out []durable.External) {
	for _, name := range stores.Names() {
		out = append(out, durable.External{Name: name})
	}
	return out
}

type row struct {
	log     *slog.Logger
	durable durable.Durable
	kv      kv.KV
	gateway gateway.Gateway
	tokens  tokens.Tokens
	admin   stores.Admin
}

func apply(c *kernel.Context, cfg *Config) error {
	client := dialer.Client(dialer.Key.Of(c), cfg.Timeout)
	if cfg.CA != "" {
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(cfg.CA)) // check read it
		dialer.Trust(client, roots)
	}
	c.Defer("connections to the gateway", func(context.Context) error { client.CloseIdleConnections(); return nil })
	r := &row{log: kernel.LoggerKey.Of(c).For(c), durable: durable.Key.Of(c), kv: kv.Key.Of(c), gateway: gateway.Key.Of(c), tokens: tokens.Key.Of(c),
		admin: stores.New(client, strings.TrimRight(cfg.Gateway, "/"))}
	lifecycle.Listen(c, lifecycle.Create, r.create)
	lifecycle.Listen(c, lifecycle.Purge, r.purge)
	return nil
}

// create proves that each store answers and records its namespace for the tenant. Its undo has
// nothing to take back outside, where nothing was made. It leaves the record: a purge that
// waits for a store that turns out empty costs a look, and one that does not wait for a store
// that somebody wrote to meanwhile loses sight of the data. On a fresh site the first key signs
// minutes after the gateway serves it, so without a key or a gateway the step waits, and fails only
// by a store.
func (r *row) create(ctx context.Context, s lifecycle.Step) error {
	if s.Undo {
		return nil
	}
	if err := r.each(ctx, r.admin.Probe); errors.Is(err, tokens.ErrNoKey) || errors.Is(err, stores.ErrGateway) {
		return fmt.Errorf("%w: %w", lifecycle.ErrNotYet, err)
	} else if err != nil {
		return err
	}
	return r.durable.Performed(ctx, durable.OpCreate, stores.Names()...)
}

// purge has each store delete what it holds of the tenant and records those that hold nothing
// any more. It fails until all four do, and is asked again: a store takes hours. Nothing takes
// a deletion back. Its undo says that the tenant lives on, so the stores have its data again, and a
// later purge begins anew.
func (r *row) purge(ctx context.Context, s lifecycle.Step) error {
	if s.Undo {
		return errors.Join(r.kv.Delete(ctx, begun), r.durable.Performed(ctx, durable.OpCreate, stores.Names()...))
	}
	return r.each(ctx, func(ctx context.Context, token, name string) error {
		var before []string
		if name == stores.Logs {
			var err error
			if before, err = r.before(ctx, token); err != nil {
				return err
			}
		}
		if err := r.admin.Purge(ctx, token, name, before); err != nil {
			return err
		}
		h, _ := tenants.FromContext(ctx)
		r.log.Info("a store holds nothing of a tenant any more", "store", name, "tenant", h.Tenant())
		return r.durable.Performed(ctx, durable.OpPurge, name)
	})
}

// begun is the entry of a tenant whose purge has begun: the deletions of its logs from before that.
const begun = "purge/logs"

// before returns the deletions of the logs store that are older than this purge, which it writes down
// at its first attempt.
func (r *row) before(ctx context.Context, token string) (ids []string, err error) {
	b, there, err := r.kv.Get(ctx, begun)
	if err != nil {
		return nil, err
	}
	if there {
		return ids, json.Unmarshal(b, &ids)
	}
	if ids, err = r.admin.Deletions(ctx, token); err != nil {
		return nil, err
	}
	if b, err = json.Marshal(ids); err != nil {
		return nil, err
	}
	return ids, r.kv.Set(ctx, begun, b, 0)
}

// each runs do for each store with one token, which names the tenant of ctx, and joins what
// failed. Where the gateway itself refuses or is away it asks no other store, and asks for a
// render: a gateway that lost its files, or has none yet that lists the key of the
// administrators, serves again with the next one, and the saga comes back.
func (r *row) each(ctx context.Context, do func(ctx context.Context, token, name string) error) error {
	token, err := r.tokens.MintAdmin(ctx, tokenLife)
	if err != nil {
		return fmt.Errorf("a token for the internal listener of the gateway: %w", err)
	}
	var errs []error
	for _, name := range stores.Names() {
		err := do(ctx, token, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
		if errors.Is(err, stores.ErrGateway) {
			if err := r.gateway.Render(ctx); err != nil {
				errs = append(errs, fmt.Errorf("ask the gateway for a render: %w", err))
			}
			break
		}
	}
	return errors.Join(errs...)
}
