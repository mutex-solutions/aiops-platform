// SPDX-License-Identifier: Apache-2.0

package tokens_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// A payload is taken where the header, the purpose of the key and the claims agree, until a skew
// behind its end. Each case changes one thing of a good token.
func TestDecodeClaims(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	agent, other := tokens.NewClientID("acme"), tokens.NewClientID("globex")
	type token struct {
		typ     string
		p       tokens.Purpose
		payload map[string]any
	}
	good := func(typ string, p tokens.Purpose, subject string) token {
		return token{typ, p, map[string]any{"iss": "i", "sub": subject, "tenant": "acme", "orgid": "acme", "scope": "a b", "aud": tokens.Audience, "exp": now.Add(time.Minute).Unix(), "jti": "j"}}
	}
	for name, c := range map[string]struct {
		of     token
		change func(*token)
		ok     bool
	}{
		"an agent":                        {of: good(tokens.AgentType, tokens.Edge, agent), ok: true},
		"a service":                       {of: good(tokens.ServiceType, tokens.Edge, "ci"), ok: true},
		"an administrator":                {of: good(tokens.AdminType, tokens.Admins, "w"), ok: true},
		"an administrator with no tenant": {good(tokens.AdminType, tokens.Admins, "w"), func(c *token) { delete(c.payload, "tenant"); delete(c.payload, "orgid") }, true},
		"an administrator by an edge key": {of: good(tokens.AdminType, tokens.Edge, "w")},
		"an agent by the other key":       {of: good(tokens.AgentType, tokens.Admins, agent)},
		"a service by the other key":      {of: good(tokens.ServiceType, tokens.Admins, "ci")},
		"an unknown type":                 {of: good("jwt", tokens.Edge, agent)},
		"no type":                         {of: good("", tokens.Edge, agent)},
		"an agent of another tenant":      {of: good(tokens.AgentType, tokens.Edge, other)},
		"an agent that is none":           {of: good(tokens.AgentType, tokens.Edge, "ci")},
		"another issuer":                  {good(tokens.AgentType, tokens.Edge, agent), func(c *token) { c.payload["iss"] = "x" }, false},
		"another audience":                {good(tokens.AgentType, tokens.Edge, agent), func(c *token) { c.payload["aud"] = "x" }, false},
		"another org":                     {good(tokens.AgentType, tokens.Edge, agent), func(c *token) { c.payload["orgid"] = "globex" }, false},
		"no tenant":                       {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { delete(c.payload, "tenant"); delete(c.payload, "orgid") }, false},
		"a tenant that is no id":          {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { c.payload["tenant"], c.payload["orgid"] = "a|b", "a|b" }, false},
		"no subject":                      {of: good(tokens.ServiceType, tokens.Edge, "")},
		"no id":                           {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { delete(c.payload, "jti") }, false},
		"no end":                          {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { delete(c.payload, "exp") }, false},
		"at the end of the skew":          {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { c.payload["exp"] = now.Add(-tokens.Skew).Unix() }, true},
		"a second behind the skew":        {good(tokens.ServiceType, tokens.Edge, "ci"), func(c *token) { c.payload["exp"] = now.Add(-tokens.Skew - time.Second).Unix() }, false},
	} {
		if c.change != nil {
			c.change(&c.of)
		}
		b, err := json.Marshal(c.of.payload)
		if err != nil {
			t.Fatal(err)
		}
		got, err := tokens.DecodeClaims(b, c.of.typ, c.of.p, "i", tokens.Audience, now)
		if c.ok && (err != nil || got.Type != c.of.typ || got.Subject != c.of.payload["sub"]) || !c.ok && (!errors.Is(err, tokens.ErrRefused) || got.Subject != "") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if _, err := tokens.DecodeClaims([]byte("{"), tokens.AgentType, tokens.Edge, "i", tokens.Audience, now); !errors.Is(err, tokens.ErrRefused) {
		t.Errorf("no JSON: %v", err)
	}
}
