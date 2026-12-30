// SPDX-License-Identifier: Apache-2.0

// Package llmprovideropenaicompatible is the row llm-provider-openai-compatible: one upstream that
// serves models over the OpenAI-compatible API, a server that the customer runs, a hosted one, or
// a proxy in front of others (00-decisions.md section 2.1 row 13; 03-c3-kernel.md section 7). It
// reaches the upstream through dialer and reads its key from secrets for each call, unless the row config
// has the key, so no model is called while nobody asks. Only the dispatcher of llmProviders calls it,
// after it has scrubbed the request.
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
	Name string `json:"name" default:"openai-compatible" title:"Provider name" description:"Name used by model configurations to select this provider. Use different names for different upstreams."`
	// BaseURL is the address of the API with its version, http or https, such as
	// https://models.example.com/v1, with no user and no query.
	BaseURL string `json:"baseURL" title:"API base URL" description:"HTTP or HTTPS base URL including the API version path, with no credentials or query string."`
	// Key is the key of the upstream for every tenant, normally a ${file:...} reference to a file that the
	// deployment mounts. A line end behind it is no part of it. With it KeySecret is not read, so a key that
	// was handed over before never stands in for it. An empty one, and so an empty file, is none.
	Key string `json:"key" title:"Shared API key" description:"Upstream API key used by every tenant. Leave blank to look up a key for each tenant instead." aiops:"secret"`
	// KeySecret names the secret of the row, of the tenant that a call is for, that holds the key of
	// the upstream. While there is no such secret a call carries no key, for a server that asks for
	// none.
	KeySecret string `json:"keySecret" default:"api-key" title:"API key secret name" description:"Name of the tenant secret to read when no shared key is set, not its value or a reference expression."`
	// LimitField is the field of a request that bounds the tokens of its answer: max_tokens, or
	// max_completion_tokens for an upstream that refuses that.
	LimitField string `json:"limitField" default:"max_tokens" title:"Output limit field" description:"API request field for the output token limit: max_tokens or max_completion_tokens."`
	// AnswerFormat is how a request asks for an answer of a schema: json_schema, or json_object for an
	// upstream that has no more, which then reads the schema as text.
	AnswerFormat string `json:"answerFormat" default:"json_schema" title:"Structured response format" description:"Use json_schema when supported, or json_object for servers that only support JSON mode."`
	// Extra is a JSON object with more fields of a chat request, for what an upstream has of its own. It
	// names no field that the row writes, and holds no secret.
	Extra string `json:"extra" title:"Extra request fields" description:"JSON object of additional upstream request fields. Do not include credentials or override fields this provider sets."`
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
		p := wire.New(hc, wire.Config{BaseURL: strings.TrimRight(cfg.BaseURL, "/"), LimitField: cfg.LimitField, AnswerFormat: cfg.AnswerFormat, Extra: extra, Key: key(secrets.Key.Of(c), cfg)})
		return llmproviders.Key.Of(c).Register(c, cfg.Name, llmproviders.Bind(c, p))
	},
})

// given returns the key of the row config, "" where it has none.
func (cfg *Config) given() string { return strings.TrimRight(cfg.Key, "\r\n") }

// isKey reports whether s can go in a header as a key.
func isKey(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

// key returns the read of the key: that of cfg or, where it has none, the secret that it names, "" where there
// is no such secret.
func key(s secrets.Secrets, cfg *Config) func(context.Context) (string, error) {
	name, given := cfg.KeySecret, cfg.given()
	return func(ctx context.Context) (string, error) {
		if given != "" {
			return given, nil
		}
		b, err := s.Get(ctx, name)
		switch {
		case errors.Is(err, secrets.ErrNotFound):
			return "", nil
		case err != nil:
			return "", fmt.Errorf("read the secret %s: %w", name, err)
		case !isKey(string(b)):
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
		return errors.New("baseURL must hold no user, query or fragment: the key goes in key or in the secret that keySecret names")
	case cfg.Key != "" && !isKey(cfg.given()):
		return errors.New("key is no key: it is empty, or holds a space, a line end or a character outside ASCII")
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
