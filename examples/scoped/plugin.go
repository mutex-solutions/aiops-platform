// SPDX-License-Identifier: Apache-2.0

// Package scoped is example-scoped, the toy instantiable echoer of the test release that
// keeps something: it declares a kv prefix, a blob prefix and a secret scope, the three
// kinds that an instantiable plugin may own (ADR-064 decisions 26 and 43). A pack with no
// code instantiates it by a row, so two packs show that each reads and writes only what is
// its own. It is in no shipped bundle.
//
// It answers four messages, under the tenant default:
//
//   - "put <v>" writes v under Name, one fixed name, in each of the three stores;
//   - "get", or "get" and a space and anything, reads the three again;
//   - "delete" deletes the value from each of them;
//   - any other message is answered as it is.
//
// Each reply ends with the message, as echoers asks. That of a get has what is stored now
// before it, so it is the same each time only until a put or a delete.
//
// Its config is Config, decoded by the rules of sdk/plugin.
package scoped

import (
	"context"
	"errors"
	"fmt"
	"strings"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id; Name is what each store keeps the value under.
const (
	ID   = "aiops/example-scoped"
	Name = "value"
)

// Config is the row config.
type Config struct {
	// Name is the name the echoer registers under, not empty.
	Name string `default:"scoped" example:"vault"`
	// Note is a text that every get answers, which a test points at a secret.
	Note string `aiops:"secret" title:"Test secret" description:"A synthetic secret echoed by the get command to demonstrate secret references. Do not use a live credential."`
}

// Plugin is the echoer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(echoers.Key), kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(secrets.Key),
		kernel.Need(tenants.MintKey)},
	Registers: []kernel.AnyKey{echoers.Key},
	Durable:   sd.Spec{KV: true, Blob: true, Secrets: true},
	Validate: func(cfg *Config) error {
		if cfg.Name == "" {
			return errors.New("name is empty")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		tenant, err := tenants.MintKey.Of(c).Mint("default")
		if err != nil {
			return err
		}
		return echoers.Key.Of(c).Register(c, cfg.Name, &echo{c, cfg, tenant, kv.Key.Of(c), blob.Key.Of(c), secrets.Key.Of(c)})
	},
})

// Values is what a row holds, "" for a store that holds nothing, and its Note.
type Values struct{ KV, Blob, Secret, Note string }

// Reply is what the row name answers to the get msg.
func (v Values) Reply(name, msg string) string {
	return fmt.Sprintf("%s: kv %q blob %q secret %q note %q: %s", name, v.KV, v.Blob, v.Secret, v.Note, msg)
}

// echo answers while its fiber is live.
type echo struct {
	c       *kernel.Context
	cfg     *Config
	tenant  tenants.Handle
	kv      kv.KV
	blob    blob.Blob
	secrets secrets.Secrets
}

func (e *echo) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := e.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx = tenants.With(ctx, e.tenant)
	switch verb, v, has := strings.Cut(msg, " "); {
	case verb == "put" && has:
		if err := errors.Join(e.kv.Set(ctx, Name, []byte(v), 0), e.blob.Put(ctx, Name, []byte(v)), e.secrets.Put(ctx, Name, []byte(v))); err != nil {
			return "", err
		}
	case msg == "delete":
		if err := errors.Join(e.kv.Delete(ctx, Name), e.blob.Delete(ctx, Name), e.secrets.Delete(ctx, Name)); err != nil {
			return "", err
		}
	case verb == "get":
		held, err := e.get(ctx)
		if err != nil {
			return "", err
		}
		return held.Reply(e.cfg.Name, msg), nil
	}
	return e.cfg.Name + ": " + msg, nil
}

func (e *echo) get(ctx context.Context) (Values, error) {
	entry, _, kerr := e.kv.Get(ctx, Name)
	object, _, berr := e.blob.Get(ctx, Name)
	secret, serr := e.secrets.Get(ctx, Name)
	if errors.Is(serr, secrets.ErrNotFound) {
		serr = nil
	}
	return Values{string(entry), string(object), string(secret), e.cfg.Note}, errors.Join(kerr, berr, serr)
}
