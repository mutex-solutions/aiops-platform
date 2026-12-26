// SPDX-License-Identifier: Apache-2.0

// Package issuer is the provider behind plugins/auth: issuer.go holds the row and its config,
// store.go its schema, bootstrap.go and clients.go the credentials of the agents, services.go the
// service tokens with the denylist, keys.go the signing keys, and tokens.go what is made and
// checked with them.
package issuer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Issuer is the iss of the tokens of agents and services, and AdminIssuer that of the
	// administrators', which the gateway takes on its internal listener alone.
	Issuer      string `json:"issuer" default:"aiops-edge"`
	AdminIssuer string `json:"adminIssuer" default:"aiops-admin"`
}

// Validate checks a config.
func Validate(cfg *Config) error {
	if cfg.Issuer == "" || cfg.AdminIssuer == "" || cfg.Issuer == cfg.AdminIssuer {
		return errors.New("issuer and adminIssuer must be two names: one key set for both would let the key of an agent sign an administrator")
	}
	if strings.Contains(cfg.Issuer+cfg.AdminIssuer, "#") {
		return errors.New("issuer and adminIssuer hold no #, which stands between an issuer and a subject")
	}
	return nil
}

type row struct {
	act      *kernel.Context
	cfg      *Config
	log      *slog.Logger
	db       sql.DB
	cell     sql.Platform
	kek      kek.KEK
	tenants  tenants.Tenants
	mint     tenants.Mint
	audit    audit.Audit
	events   events.Events
	clk      clock.Clock
	worker   bool // may hold the key of the administrators
	platform tenants.Handle
	keys     ring
	meter    tokens.Meter
	asked    metrics.Instrument
}

// Apply provides tokens in every role. The worker role alone has the key of the administrators,
// warns of the service tokens that end, and deletes what has ended.
func Apply(c *kernel.Context, cfg *Config) error {
	role, _ := launch.CmdlineKey.Of(c).Flag("role")
	r := &row{act: c, cfg: cfg, log: kernel.LoggerKey.Of(c).For(c), db: sql.Key.Of(c), cell: sql.PlatformKey.Of(c), kek: kek.Key.Of(c), tenants: tenants.Key.Of(c),
		mint: tenants.MintKey.Of(c), audit: audit.Key.Of(c), events: events.Key.Of(c), clk: clock.Key.Of(c), worker: role == "" || role == launch.RoleAll || role == "worker",
		asked: metrics.For(c).Counter("aiops_auth_token_total", "The token requests of the agents.", "outcome")}
	r.keys.turn = make(chan struct{}, 1)
	var err error
	if r.platform, err = r.mint.Mint(tenants.Platform); err != nil {
		return err
	}
	if r.worker {
		c.Go("ends", func(ctx context.Context) error { r.follow(ctx); return nil })
	}
	return tokens.Key.Provide(c, view{r})
}

type view struct{ r *row }

func (v view) Issuers() (edge, admin string) { return v.r.cfg.Issuer, v.r.cfg.AdminIssuer }
func (v view) Keys() tokens.Keys             { return keys(v) }

func (r *row) now() time.Time { return r.clk.Now().UTC() }

func (r *row) enter() (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("auth after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// of is enter for a call of the tenant of ctx, whose id it returns.
func (r *row) of(ctx context.Context) (tenant string, leave func(), err error) {
	if leave, err = r.enter(); err != nil {
		return "", nil, err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		leave()
		return "", nil, tenants.ErrNoTenant
	}
	return h.Tenant(), leave, nil
}

// as is ctx under the handle of the tenant that a credential names. Nothing is written, logged as
// that tenant or answered before the hash of the secret fits (ADR-068 decision 2).
func (r *row) as(ctx context.Context, tenant string) (context.Context, error) {
	h, err := r.mint.Mint(tenant)
	return tenants.With(ctx, h), err
}

func (r *row) asPlatform(ctx context.Context) context.Context { return tenants.With(ctx, r.platform) }

// active refuses the tenant of ctx unless it is active (00-decisions.md section 5.5).
func (r *row) active(ctx context.Context) error {
	t, err := r.tenants.Record(ctx)
	switch {
	case errors.Is(err, tenants.ErrNotFound):
		return tokens.ErrRefused
	case err != nil:
		return err
	case t.Status != tenants.StatusActive:
		return tokens.ErrSuspended
	}
	return nil
}

// actor is who asked for the call, "" where nobody did.
func actor(ctx context.Context) string {
	by, _ := identities.FromContext(ctx)
	return by.Subject()
}

// said writes what a transaction did to the audit chain of its tenant, or of the platform.
func (r *row) said(ctx context.Context, tx sql.Tx, action, object string, detail map[string]string) error {
	return r.audit.AppendTx(tx, audit.Record{Actor: actor(ctx), Action: action, Object: object, Detail: detail})
}

// raise writes an event about object into the transaction.
func (r *row) raise(tx sql.Tx, topic, object string, detail map[string]string) error {
	payload, err := json.Marshal(struct {
		Object string            `json:"object"`
		Detail map[string]string `json:"detail,omitempty"`
	}{object, detail})
	if err != nil {
		return err
	}
	return r.events.EmitTx(tx, events.Event{Topic: topic, Payload: payload})
}

// errAgain is a transaction that another one overtook.
var errAgain = errors.New("auth: another call changed the rows")

// attempts bounds how often a transaction is tried: each failed one means that another committed.
const attempts = 20

// again runs fn until no other transaction is in its way: one that took the key of a row that fn
// inserts, or that waits for what fn holds.
func again(ctx context.Context, fn func() error) (err error) {
	for range attempts {
		err = fn()
		var pg interface{ SQLState() string }
		conflict := errors.Is(err, errAgain)
		if errors.As(err, &pg) {
			state := pg.SQLState() // unique_violation, deadlock_detected, serialization_failure
			conflict = conflict || state == "23505" || state == "40P01" || state == "40001"
		}
		if !conflict || ctx.Err() != nil {
			return err
		}
	}
	return err
}

// missing is err, with want for a row that is not there.
func missing(err, want error) error {
	if errors.Is(err, sql.ErrNotFound) {
		return want
	}
	return err
}
