// SPDX-License-Identifier: Apache-2.0

// Package stackprovisioning is the row stack-provisioning of aiops-stack, which runs on the
// worker role alone (03-c3-kernel.md section 3; 00-decisions.md section 5.6; ADR-068 decision
// 30). It performs the step of the four stores in the sagas of a tenant: in tenant/create it
// proves that each store answers behind the gateway, since these stores make a tenant at its
// first write, and gives the alert router of the tenant its way to the platform with the two routes of
// the dead-man contract (ADR-021; 06-c3-chatops-oncall.md section 8.3); and in tenant/purge it has them delete what they hold of the tenant. Each store
// is an external namespace of the row, so the registry of durable knows what is left outside
// when the row is gone (ADR-042 decision 11).
package stackprovisioning

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/stack-provisioning/internal/stores"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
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
	Gateway string `json:"gateway" title:"Gateway URL" description:"HTTPS origin of the gateway's internal listener, with no path."`
	// CA is the PEM text of the certificates to trust in place of those of the system, normally
	// a ${file:...} reference.
	CA string `json:"ca" title:"Trusted gateway certificates" description:"PEM certificates to trust instead of the system certificate authorities for calls to the gateway."`
	// Timeout bounds one call to a store.
	Timeout time.Duration `json:"timeout" default:"10s" title:"Store request timeout" description:"Maximum time for one call to a store."`
	// AlertRouter is what the alert router of each tenant is told. With no ingest a tenant keeps the
	// configuration that the site gives every tenant, and nothing sends its alerts to the platform.
	AlertRouter AlertRouter `json:"alertRouter" title:"Tenant alert router" description:"Tenant alert routing and external delivery settings."`
}

// AlertRouter is the part of the site in the configuration of a tenant's alert router (ADR-021).
type AlertRouter struct {
	// Ingest is the address of the route signal-ingest-alert-webhook as the alert router reaches it, and
	// CA the PEM text of its authority where that is not one of the system.
	Ingest string `json:"ingest" default:"" title:"Alert ingestion URL" description:"Alert webhook URL as seen by the router. Leave blank to retain the site's default routing."`
	CA     string `json:"ca" default:"" title:"Trusted ingestion certificates" description:"PEM certificates to trust for the ingestion endpoint if it does not use a system-trusted certificate."`
	// PlatformHealth is who hears that the kernel is dead, as the operator gave it to the store for the
	// tenants with no configuration of their own: an https address, the fields of a receiver in YAML, or
	// none. The configuration of a tenant has to keep that route.
	PlatformHealth string `json:"platformHealth" default:"" title:"Platform health receiver" description:"External HTTPS webhook or receiver YAML for kernel outage alerts; leave blank to omit the external receiver." aiops:"secret"`
	// GroupInterval and RepeatInterval are those of the route of the beat. The watchdogRoute of paging
	// has the same ones.
	GroupInterval  time.Duration `json:"groupInterval" default:"1m" title:"Heartbeat group interval" description:"Alert router interval between sends for the same heartbeat group."`
	RepeatInterval time.Duration `json:"repeatInterval" default:"30s" title:"Heartbeat repeat interval" description:"Alert router interval at which to repeat an unchanged heartbeat alert."`
}

func (a AlertRouter) with(token, target string) (string, error) {
	return oncallproviders.AlertRouter{Ingest: a.Ingest, Token: token, CA: a.CA, PlatformHealth: a.PlatformHealth, Target: target, Group: a.GroupInterval, Repeat: a.RepeatInterval}.Render()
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
	case c.AlertRouter.CA != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.AlertRouter.CA)):
		return errors.New("alertRouter.ca holds no certificate in PEM")
	}
	if c.AlertRouter.Ingest != "" {
		if _, err := c.AlertRouter.with("token", ""); err != nil {
			return fmt.Errorf("alertRouter: %w", err)
		}
	}
	return nil
}

// Plugin is the row. It takes durable as a need, so on a process that does not lead the row is
// PENDING, and the sagas of tenants wait for the one that does.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(lifecycle.Key), kernel.Need(durable.Key), kernel.Need(gateway.Key), kernel.Need(tokens.Key),
		kernel.Need(dialer.Key), kernel.Need(kv.Key), kernel.Need(clock.Key), kernel.Need(tenants.Key), kernel.Need(tenants.MintKey), kernel.Need(composition.Key), kernel.Need(launch.CatalogKey), kernel.Need(kernel.LoggerKey), kernel.Want(signals.Key), kernel.Want(oncallproviders.Key)},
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
	clk     clock.Clock
	router  AlertRouter
	turn    sync.Mutex                       // of watch: of two tokens one would end the other's
	senders atomic.Pointer[signals.Registry] // nil while the key has no provider, as the next
	oncall  atomic.Pointer[oncallproviders.Registry]
	notices atomic.Pointer[notifiers.Registry]
	pages   *kernel.Fiber // it takes oncallProviders up
	rows    composition.Reader
	catalog launch.Catalog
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
		admin: stores.New(client, strings.TrimRight(cfg.Gateway, "/")), clk: clock.Key.Of(c), router: cfg.AlertRouter, rows: composition.Key.Of(c), catalog: launch.CatalogKey.Of(c)}
	r.watches(c, tenants.Key.Of(c), tenants.MintKey.Of(c))
	lifecycle.Listen(c, lifecycle.Create, r.create)
	lifecycle.Listen(c, lifecycle.Purge, r.purge)
	return nil
}

// create proves that each store answers, tells the alert router and the ruler of the tenant where its
// alerts go, and records the namespaces for the tenant. Its undo takes the second back. It leaves the
// record: a purge that
// waits for a store that turns out empty costs a look, and one that does not wait for a store
// that somebody wrote to meanwhile loses sight of the data. On a fresh site the first key signs
// minutes after the gateway serves it, so without a key or a gateway the step waits, and fails only
// by a store.
func (r *row) create(ctx context.Context, s lifecycle.Step) error {
	if s.Undo {
		return r.unwatch(ctx)
	}
	if err := r.each(ctx, r.admin.Probe); errors.Is(err, tokens.ErrNoKey) || errors.Is(err, stores.ErrGateway) {
		return fmt.Errorf("%w: %w", lifecycle.ErrNotYet, err)
	} else if err != nil {
		return err
	}
	if err := r.watch(ctx); err != nil {
		return err
	}
	return r.durable.Performed(ctx, durable.OpCreate, stores.Names()...)
}

// purge has each store delete what it holds of the tenant and records those that hold nothing
// any more. It fails until all four do, and is asked again: a store takes hours. Nothing takes
// a deletion back. Its undo says that the tenant lives on, so the stores have its data again, its alert
// router gets its configuration anew, and a later purge begins anew.
func (r *row) purge(ctx context.Context, s lifecycle.Step) error {
	if s.Undo {
		return errors.Join(r.kv.Delete(ctx, begun), r.kv.Delete(ctx, written), r.durable.Performed(ctx, durable.OpCreate, stores.Names()...))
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

const (
	// sender is the name of the ingest token that the alert router of a tenant has.
	sender = "alert-router"
	// written is the entry of a tenant whose alert router has its configuration: the digest of what the
	// site and the provider say in it, without the token.
	written = "alert-router/digest"
	// look is how often the configuration of each tenant is compared with that.
	look = time.Minute
)

// watches follows the two keys that the configuration of an alert router needs, and compares that of each
// tenant once a minute: a site may name another receiver for a dead kernel, and a provider another target
// for the beat, long after the saga of the tenant. The same round looks when the certificate of the gateway ends.
func (r *row) watches(c *kernel.Context, dir tenants.Tenants, mint tenants.Mint) {
	c.When([]kernel.Dep{kernel.Need(signals.Key)}, func(w *kernel.Context) error { return hold(w, &r.senders, signals.Key.Of(w)) })
	r.pages = c.When([]kernel.Dep{kernel.Need(oncallproviders.Key)}, func(w *kernel.Context) error { return hold(w, &r.oncall, oncallproviders.Key.Of(w)) })
	// A bound key is no Want: the row runs without it, as router does.
	c.When([]kernel.Dep{kernel.Need(notifiers.Key)}, func(w *kernel.Context) error { return hold(w, &r.notices, notifiers.Key.Of(w)) })
	if r.router.Ingest == "" {
		r.log.Warn("alertRouter.ingest is not set: the alerts of no tenant reach the platform, and nobody watches that they would")
	}
	c.Go("alert routers", func(ctx context.Context) error {
		for {
			t, err := r.clk.After(c, look)
			if err != nil {
				return nil // the row unloads
			}
			select {
			case <-t.C():
			case <-ctx.Done():
				return nil
			}
			ends := r.ending(ctx)
			ids, err := dir.List(ctx)
			for _, id := range ids {
				h, failed := mint.Mint(id)
				if failed == nil {
					of := tenants.With(ctx, h)
					failed = errors.Join(r.watch(of), r.tells(of, ends))
				}
				if failed != nil {
					err = errors.Join(err, fmt.Errorf("the tenant %s: %w", id, failed))
				}
			}
			if err != nil && ctx.Err() == nil {
				r.log.WarnContext(ctx, "a tenant has not the configuration of its alert router, or a notice, yet", "tried again in", look, "error", err)
			}
		}
	})
}

// hold keeps v in at while w lives.
func hold[T any](w *kernel.Context, at *atomic.Pointer[T], v T) error {
	return w.Effect("alert routers", func() (kernel.Disposer, error) {
		at.Store(&v)
		return func(context.Context) error { at.Store(nil); return nil }, nil
	})
}

// ending returns when the certificate of the gateway ends, where that is near, and else the zero time. Near is
// tokens.Warn, as for a service token, and the last quarter of a shorter life: a controller that renews one
// each few months has done so by then (ADR-068, the addition of 2026-12-29).
func (r *row) ending(ctx context.Context) time.Time {
	c, err := r.admin.Certificate(ctx)
	if err != nil || c.NotAfter.Sub(r.clk.Now()) > min(tokens.Warn, c.NotAfter.Sub(c.NotBefore)/4) {
		return time.Time{} // gateway-renderer says it where the gateway does not answer
	}
	return c.NotAfter
}

// tells sends each target for the notices of incidents, who are told of a service token that ends too, one
// notice that the certificate of the gateway ends.
func (r *row) tells(ctx context.Context, ends time.Time) error {
	reg := r.notices.Load()
	if reg == nil || ends.IsZero() {
		return nil
	}
	var errs []error
	at := ends.UTC().Format(time.RFC3339)
	to, _ := (*reg).Targets(ctx, notifiers.Incident) // a target that is away is told in a later round
	for _, target := range to {
		key := "certificate/" + target
		has, _, err := r.kv.Get(ctx, key)
		if err == nil && string(has) != at {
			if _, err = (*reg).Notify(ctx, notifiers.Notification{Class: notifiers.Incident, Kind: "gateway_certificate.expiring", Target: target, Pillar: "incident", Severity: "P3",
				DedupeKey: strings.Join([]string{"gateway-certificate", at, target}, "/"),
				Title:     "The certificate of the gateway ends at " + at,
				Body: "From then on no agent gets in, and nothing reads or writes the stores. With the chart this makes the next one, with every name of the gateway given again: " +
					"kubectl -n <namespace> get secret aiops-authority -o yaml | sh secrets.sh --renew - --namespace <namespace> --edge-host <name> | kubectl apply -f - " +
					"With the compose files run prepare.sh again, and then the command that it prints. A certificate that the site brought is renewed where it was made."}); err == nil {
				err = r.kv.Set(ctx, key, []byte(at), 0)
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// away reports whether the committed composition has a provider of oncallProviders that is to run here and
// is not ACTIVE, or that admission alone keeps out. With no generation yet nobody can tell, and it is true, as
// it is of a row that nothing describes.
func (r *row) away() bool {
	g, ok := r.rows.Committed(composition.ScopeProcess)
	is := func(x composition.Row) bool {
		e, known := r.catalog.Lookup(x.Plugin)
		return slices.Contains(e.Provides, oncallproviders.Key.Name()) || x.Denied && !known
	}
	return !ok || slices.ContainsFunc(g.Rows, func(x composition.Row) bool { return x.State != kernel.Active && is(x) }) ||
		slices.ContainsFunc(g.Unmounted, func(x composition.Row) bool { return x.Denied && is(x) })
}

// watch gives the alert router and the ruler of the tenant what they should have, where they have
// something else. While the dispatcher of on-call providers is away nobody can say that the tenant has no
// target any more, so what stands stays, and a tenant with nothing yet gets a configuration with none. Each time the alert router gets a token of its own, and the one before ends once the
// new one is in place, so nobody has to keep the text of one.
func (r *row) watch(ctx context.Context) error {
	if r.router.Ingest == "" {
		return nil
	}
	reg := r.senders.Load()
	if reg == nil {
		return errors.New("the ingest of the platform is not there to make a token for the alert router")
	}
	r.turn.Lock()
	defer r.turn.Unlock()
	away := r.away()
	if err := r.pages.Await(ctx); err != nil {
		return err
	}
	target, o := "", r.oncall.Load()
	away = o == nil && (away || r.away())
	if o != nil {
		w, err := (*o).Watch(ctx)
		if err != nil {
			return err
		}
		target = w.Target
	}
	plain, err := r.router.with("token", target)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(oncallproviders.BeatRule + plain))
	want := hex.EncodeToString(sum[:])
	if has, there, err := r.kv.Get(ctx, written); err != nil || there && (away || string(has) == want) {
		return err
	}
	made, text, err := (*reg).CreateToken(ctx, sender)
	if err != nil {
		return fmt.Errorf("a token for the alert router: %w", err)
	}
	router, err := r.router.with(text, target)
	if err == nil {
		err = r.asks(ctx, func(token string) error {
			return r.admin.Watch(ctx, token, oncallproviders.RuleNamespace, oncallproviders.BeatRule, router)
		})
	}
	if err != nil {
		return errors.Join(err, (*reg).RevokeToken(ctx, made.ID))
	}
	if err := r.revokes(ctx, *reg, made.ID); err != nil {
		return err
	}
	return r.kv.Set(ctx, written, []byte(want), 0)
}

// revokes ends every token of the alert router of the tenant but the one of the id keep.
func (r *row) revokes(ctx context.Context, reg signals.Registry, keep string) error {
	list, err := reg.Tokens(ctx)
	for _, t := range list {
		if t.Name == sender && t.ID != keep {
			err = errors.Join(err, reg.RevokeToken(ctx, t.ID))
		}
	}
	return err
}

// unwatch takes back what watch did for a tenant whose saga is undone.
func (r *row) unwatch(ctx context.Context) error {
	if _, there, err := r.kv.Get(ctx, written); err != nil || !there {
		return err
	}
	if err := r.asks(ctx, func(token string) error { return r.admin.Unwatch(ctx, token) }); err != nil {
		return err
	}
	if reg := r.senders.Load(); reg != nil {
		if err := r.revokes(ctx, *reg, ""); err != nil {
			return err
		}
	}
	return r.kv.Delete(ctx, written)
}

// asks runs do with a token of the administrators for the tenant of ctx.
func (r *row) asks(ctx context.Context, do func(token string) error) error {
	token, err := r.tokens.MintAdmin(ctx, tokenLife)
	if err != nil {
		return fmt.Errorf("a token for the internal listener of the gateway: %w", err)
	}
	return do(token)
}
