// SPDX-License-Identifier: Apache-2.0

// Package fleettemplateselfmonitoring is the row of the template self-monitoring
// (04-c3-agent-fleet-gateway.md sections 2.3 and 2.4): the metrics, the log and the profiles of
// the agent itself. It has no feature key, so no document switches it off, and nothing is composed
// without it. It drops no series: the state of the served configuration and the drop counters of
// the writers are what the status of an agent is read from.
package fleettemplateselfmonitoring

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
const ID = "aiops/fleet-template-self-monitoring"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row. It registers its template and does nothing else.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(fleettemplates.Key)},
	Registers: []kernel.AnyKey{fleettemplates.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		tmpl, err := template.New("self-monitoring").Option("missingkey=error").Parse(text)
		if err != nil {
			return err
		}
		return fleettemplates.Key.Of(c).Register(c, spec(), body{tmpl})
	},
})

func spec() fleettemplates.Spec {
	return fleettemplates.Spec{
		Name:      "self-monitoring",
		Floor:     fleettemplates.TierC,
		Receivers: []fleettemplates.Signal{fleettemplates.Metrics, fleettemplates.Logs, fleettemplates.Profiles},
		Digest:    fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
	}
}

//go:embed internal/self-monitoring.tmpl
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
