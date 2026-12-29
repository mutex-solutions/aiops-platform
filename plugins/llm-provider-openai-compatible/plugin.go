// SPDX-License-Identifier: Apache-2.0

// Package llmprovideropenaicompatible is the row llm-provider-openai-compatible: one upstream that
// serves models over the OpenAI-compatible API, a server that the customer runs, a hosted one, or
// a proxy in front of others (00-decisions.md section 2.1 row 13; 03-c3-kernel.md section 7). It
// reaches the upstream through dialer and reads its key from secrets for each call, so no model is
// called and no key is held while nobody asks. Only the dispatcher of llmProviders calls it, after
// it has scrubbed the request.
package llmprovideropenaicompatible

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/llm-provider-openai-compatible/internal/wire"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/llm-provider-openai-compatible"

// Config is the row config.
type Config struct {
	// Name is what the row registers under. Two rows, two upstreams, have a name each.
	Name string `json:"name" default:"openai-compatible"`
	// BaseURL is the address of the API with its version, http or https, such as
	// https://models.example.com/v1, with no user and no query.
	BaseURL string `json:"baseURL"`
	// KeySecret names the secret of the row, of the tenant that a call is for, that holds the key of
	// the upstream. While there is no such secret a call carries no key, for a server that asks for
	// none.
	KeySecret string `json:"keySecret" default:"api-key"`
	// LimitField is the field of a request that bounds the tokens of its answer: max_tokens, or
	// max_completion_tokens for an upstream that refuses that.
	LimitField string `json:"limitField" default:"max_tokens"`
	// AnswerFormat is how a request asks for an answer of a schema: json_schema, or json_object for an
	// upstream that has no more, which then reads the schema as text.
	AnswerFormat string `json:"answerFormat" default:"json_schema"`
	// Extra is a JSON object with more fields of a chat request, for what an upstream has of its own. It
	// names no field that the row writes, and holds no secret.
	Extra string `json:"extra"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(llmproviders.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key)},
	Durable:   sd.Spec{Secrets: true},
	Registers: []kernel.AnyKey{llmproviders.Key},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		if err := validate(cfg); err != nil {
			return err
		}
		extra, err := extraOf(cfg.Extra)
		if err != nil {
			return err
		}
		hc := dialer.Client(dialer.Key.Of(c), 0) // the context of a call bounds it
		c.Defer("llm-provider-openai-compatible connections", func(context.Context) error { hc.CloseIdleConnections(); return nil })
		p := wire.New(hc, wire.Config{BaseURL: strings.TrimRight(cfg.BaseURL, "/"), LimitField: cfg.LimitField, AnswerFormat: cfg.AnswerFormat, Extra: extra, Key: key(secrets.Key.Of(c), cfg.KeySecret)})
		return llmproviders.Key.Of(c).Register(c, cfg.Name, llmproviders.Bind(c, p))
	},
})

// key returns the read of the secret name, "" where there is none.
func key(s secrets.Secrets, name string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		b, err := s.Get(ctx, name)
		switch {
		case errors.Is(err, secrets.ErrNotFound):
			return "", nil
		case err != nil:
			return "", fmt.Errorf("read the secret %s: %w", name, err)
		case len(b) == 0 || strings.ContainsFunc(string(b), func(r rune) bool { return r <= ' ' || r > '~' }):
			return "", fmt.Errorf("the secret %s is no key: it is empty, or holds a space, a line end or a character outside ASCII", name)
		}
		return string(b), nil
	}
}

// validate checks cfg. An error names the field and never its value.
func validate(cfg *Config) error {
	u, err := url.Parse(cfg.BaseURL)
	switch {
	case cfg.Name == "":
		return errors.New("name is empty")
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return errors.New("baseURL must be an http or https URL with a host")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("baseURL must hold no user, query or fragment: the key goes in the secret that keySecret names")
	case secrets.CheckName(cfg.KeySecret) != nil:
		return errors.New("keySecret must be the name of a secret")
	case cfg.LimitField != "max_tokens" && cfg.LimitField != "max_completion_tokens":
		return errors.New("limitField must be max_tokens or max_completion_tokens")
	case cfg.AnswerFormat != "json_schema" && cfg.AnswerFormat != "json_object":
		return errors.New("answerFormat must be json_schema or json_object")
	}
	_, err = extraOf(cfg.Extra)
	return err
}

// extraOf reads Extra, "" for no field. Its error quotes nothing of it.
func extraOf(s string) (map[string]json.RawMessage, error) {
	if s == "" {
		return nil, nil
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil { // null is no error
		return nil, errors.New("extra must be a JSON object")
	}
	for field := range out {
		if wire.Writes(field) {
			return nil, errors.New("extra names a field that the row writes")
		}
	}
	return out, nil
}
