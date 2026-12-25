// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"

	"go.yaml.in/yaml/v3"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// agentVersion is the one version of the agent that a fleet serves (04-c3-agent-fleet-gateway.md
// section 2.4, "Validated whole"), that of the entry agent of the upstream register.
const agentVersion = "1.21"

// Agent is agent render and agent check: the registry fleetTemplates of the agent profile, which
// the toolbox runs in this process, composes for each host what fleet serves for the same
// documents (ADR-061 decisions 89 and 90), and the agent's binary, where the request names one,
// judges it once the profile has stopped.
func (l Library) Agent(ctx context.Context, r def.AgentRequest) ([]def.AgentConfig, error) {
	if err := def.AgentForm(r); err != nil {
		return nil, err
	}
	points := r.Points
	if r.Facts != "" {
		b, err := readSmall(r.Facts)
		if err != nil {
			return nil, err
		}
		p, err := def.AgentHost(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Facts, err)
		}
		points = []def.AgentPoint{p}
	}
	docs := make([][]byte, len(r.Files))
	for i, f := range r.Files {
		b, err := readSmall(f)
		if err != nil {
			return nil, err
		}
		if docs[i], err = documentJSON(b); err != nil {
			return nil, refused("%s: %v", f, err)
		}
	}
	var out []def.AgentConfig
	err := l.Box.Run(ctx, launch.RunRequest{Home: r.Home, Profile: r.Profile, Needs: []kernel.Dep{kernel.Need(fleettemplates.Key)},
		Use: func(ctx context.Context, c *kernel.Context) error {
			reg := fleettemplates.Key.Of(c)
			in := fleettemplates.Input{AgentMinor: agentVersion, Composer: reg.Version(ctx)}
			for i, b := range docs {
				d, err := reg.Validate(ctx, b)
				if errors.Is(err, fleettemplates.ErrDocument) {
					return refused("%s: %v", r.Files[i], err)
				}
				if err != nil {
					return err
				}
				in.Pipelines = append(in.Pipelines, fleettemplates.Selected{Revision: d.Metadata.Name, Document: d})
			}
			for _, p := range points {
				in.Tier, in.OS, in.Arch = fleettemplates.Tier(p.Tier), p.OS, p.Arch
				o, err := reg.Compose(ctx, in)
				if errors.Is(err, fleettemplates.ErrInput) {
					return usage("%v", err)
				}
				if err != nil {
					return err
				}
				features, err := explain(ctx, reg, in, o.Content, r.Features)
				if err != nil {
					return err
				}
				out = append(out, def.AgentConfig{AgentPoint: p, Content: o.Content, Hash: o.Hash, Features: features})
			}
			return nil
		}})
	if err != nil {
		return nil, err
	}
	if r.Binary == "" {
		return out, nil
	}
	q := launch.AgentRequest{Binary: r.Binary, Version: agentVersion}
	for _, c := range out {
		q.Configs = append(q.Configs, c.Content)
	}
	said, err := l.Box.Agent(ctx, q)
	if err == nil && len(said) != len(out) {
		err = fmt.Errorf("the agent judged %d of %d configurations", len(said), len(out))
	}
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Refusal = said[i]
	}
	return out, nil
}

// explain returns the JSON of the AgentFeature of each of keys that a template has: the block of the
// document that wins it, or its defaults. A feature is on where the configuration content of in is
// another one without it.
func explain(ctx context.Context, reg fleettemplates.Registry, in fleettemplates.Input, content string, keys []string) (string, error) {
	if keys == nil {
		return "", nil
	}
	out := map[string]def.AgentFeature{}
	for _, key := range keys {
		of := func(block string) (fleettemplates.Document, error) {
			return reg.Validate(ctx, fmt.Appendf(nil, `{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"x"},"features":{%q:%s}}`, key, block))
		}
		standard, err := of("{}")
		if errors.Is(err, fleettemplates.ErrDocument) {
			continue // no template has the key
		}
		if err != nil {
			return "", err
		}
		won, stated := standard.Features[key], math.MinInt
		for _, p := range in.Pipelines {
			if b := p.Document.Features[key]; b != nil && (stated == math.MinInt || p.Document.Metadata.Priority > stated) {
				won, stated = b, p.Document.Metadata.Priority
			}
		}
		off, err := of(`{"enabled":false}`)
		if err != nil {
			return "", err
		}
		without := in
		without.Pipelines = []fleettemplates.Selected{{Revision: "x", Document: off}}
		for _, p := range in.Pipelines {
			p.Document.Features = maps.Clone(p.Document.Features)
			delete(p.Document.Features, key)
			without.Pipelines = append(without.Pipelines, p)
		}
		o, err := reg.Compose(ctx, without)
		if err != nil {
			return "", err
		}
		out[key] = def.AgentFeature{Block: won, On: o.Content != content}
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// readSmall reads the file at p up to one byte past the size of the largest document, which the
// reader of a document refuses.
func readSmall(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, fleettemplates.MaxDocument+1))
}

// documentJSON returns the one document of b, JSON as it is and YAML as JSON: the registry reads
// that alone. The YAML reader takes no JSON whose escapes name a character by two halves.
func documentJSON(b []byte) ([]byte, error) {
	if len(b) > fleettemplates.MaxDocument {
		return nil, fmt.Errorf("it is larger than %d bytes", fleettemplates.MaxDocument)
	}
	if json.Valid(b) {
		return b, nil
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	var n yaml.Node
	if err := d.Decode(&n); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("text follows the document")
	}
	dates(&n)
	var doc map[string]any
	if err := n.Decode(&doc); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// dates makes texts of the plain dates below n: YAML 1.2 has no time, and a document none either.
func dates(n *yaml.Node) {
	if n.ShortTag() == "!!timestamp" && n.Style&yaml.TaggedStyle == 0 {
		n.Tag = "!!str"
	}
	for _, c := range n.Content {
		dates(c)
	}
}
