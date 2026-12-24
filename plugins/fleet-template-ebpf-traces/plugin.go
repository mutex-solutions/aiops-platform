// SPDX-License-Identifier: Apache-2.0

// Package fleettemplateebpftraces is the row of the template ebpf-traces
// (04-c3-agent-fleet-gateway.md sections 2.3 and 2.4): request metrics, the service graph and
// spans of the applications of the host, with no code of theirs, on the tiers A and B and on by
// default. What the instrumentation ships of the identity of a host stays as it ships it
// (section 2.8).
package fleettemplateebpftraces

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"
	"text/template"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet-template-ebpf-traces"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row. It registers its template and does nothing else.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(fleettemplates.Key)},
	Registers: []kernel.AnyKey{fleettemplates.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		tmpl, err := template.New("ebpf-traces").Option("missingkey=error").Parse(text)
		if err != nil {
			return err
		}
		return fleettemplates.Key.Of(c).Register(c, spec(), body{tmpl})
	},
})

func spec() fleettemplates.Spec {
	return fleettemplates.Spec{
		Name:      "ebpf-traces",
		Feature:   "ebpfTraces",
		Floor:     fleettemplates.TierB,
		Default:   true,
		Receivers: []fleettemplates.Signal{fleettemplates.Metrics, fleettemplates.OTLP},
		Digest:    fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
	}
}

//go:embed internal/ebpf-traces.tmpl
//kernelcheck:allow-var an embedded file is a variable, and nothing writes it
var text string

// body implements fleettemplates.Template.
type body struct{ tmpl *template.Template }

func (b body) Body(ctx context.Context, v fleettemplates.Values) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var out strings.Builder
	err := b.tmpl.Execute(&out, v)
	return out.String(), err
}
