// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Agent composes a text that names the host and the features of every document, which no agent
// reads, and judges it with Judge of the config. It reads documents in JSON only, and knows no
// template, so it takes every feature key.
func (s served) Agent(ctx context.Context, r operations.AgentRequest) ([]operations.AgentConfig, error) {
	return do(s, "Agent", func() ([]operations.AgentConfig, error) {
		if err := operations.AgentForm(r); err != nil {
			return nil, err
		}
		var features []string
		explained := map[string]operations.AgentFeature{}
		for _, f := range r.Files {
			b, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			d, err := fleettemplates.ParseDocument(b)
			if err != nil {
				return nil, refused("%s: %v", f, err)
			}
			for _, key := range r.Features {
				if block := d.Features[key]; block != nil {
					explained[key] = operations.AgentFeature{Block: block, On: block[fleettemplates.Enabled] == true}
				}
			}
			b, _ = json.Marshal(d.Features)
			features = append(features, string(b))
		}
		points := r.Points
		if r.Facts != "" {
			b, err := os.ReadFile(r.Facts)
			if err != nil {
				return nil, err
			}
			p, err := operations.AgentHost(string(b))
			if err != nil {
				return nil, err
			}
			points = []operations.AgentPoint{p}
		}
		var out []operations.AgentConfig
		for _, p := range points {
			c := operations.AgentConfig{AgentPoint: p, Content: strings.Join(append([]string{"fake", p.Tier, p.OS, p.Arch}, features...), " ")}
			if r.Features != nil {
				b, _ := json.Marshal(explained)
				c.Features = string(b)
			}
			sum := sha256.Sum256([]byte(c.Content))
			c.Hash = hex.EncodeToString(sum[:])
			if r.Binary != "" && s.f.cfg.Judge != nil {
				c.Refusal = s.f.cfg.Judge(c.Content)
			}
			out = append(out, c)
		}
		return out, ctx.Err()
	})
}
