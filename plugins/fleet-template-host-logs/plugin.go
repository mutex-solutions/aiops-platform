// SPDX-License-Identifier: Apache-2.0

// Package fleettemplatehostlogs is the row of the template host-logs
// (04-c3-agent-fleet-gateway.md section 2.4): the journal of the host and the files that the
// features document lists, on every tier and on by default. On Windows, which has no journal, the
// field journal stands for the event logs Application and System, and no file is read (section
// 2.4: event logs only). On Linux the change-evidence stages of section 2.9 are on whenever the
// template is, with inputs of their own: the journal and the logs of the package managers.
package fleettemplatehostlogs

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"text/template"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet-template-host-logs"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row. It registers its template and does nothing else.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(fleettemplates.Key)},
	Registers: []kernel.AnyKey{fleettemplates.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		tmpl, err := template.New("host-logs").Option("missingkey=error").Parse(text)
		if err != nil {
			return err
		}
		return fleettemplates.Key.Of(c).Register(c, spec(), body{tmpl})
	},
})

// notOfTheSystem matches an absolute path whose first name is none of proc, sys and dev: letter
// by letter, since a pattern has no negation.
const notOfTheSystem = `^/([^/pds][^/]*|p([^/r][^/]*|r([^/o][^/]*|o([^/c][^/]*|c[^/]+)?)?)?` +
	`|s([^/y][^/]*|y([^/s][^/]*|s[^/]+)?)?|d([^/e][^/]*|e([^/v][^/]*|v[^/]+)?)?)?(/|$)`

func spec() fleettemplates.Spec {
	return fleettemplates.Spec{
		Name:    "host-logs",
		Feature: "hostLogs",
		Floor:   fleettemplates.TierC,
		Default: true,
		// A file is named by an absolute path, which the agent needs. One under /proc, /sys or
		// /dev is no log, and the template leaves out what a wider glob matches there.
		Fields:    json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"journal":{"type":"boolean","default":true},"files":{"type":"array","items":{"type":"string","pattern":"` + notOfTheSystem + `"},"default":[]}}}`),
		Receivers: []fleettemplates.Signal{fleettemplates.Logs},
		Digest:    fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
	}
}

//go:embed internal/host-logs.tmpl
//kernelcheck:allow-var an embedded file is a variable, and nothing writes it
var text string

// body implements fleettemplates.Template.
type body struct{ tmpl *template.Template }

func (b body) Body(ctx context.Context, v fleettemplates.Values) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var out strings.Builder
	files, err := items(v.Fields["files"])
	if err == nil {
		err = b.tmpl.Execute(&out, struct {
			fleettemplates.Values
			Files []string
		}{v, files})
	}
	return out.String(), err
}

// items returns the literals of the strings that list, the literal of a list, holds. Each stays
// as the dispatcher escaped it: the agent wants an object per file, and its stable syntax makes no
// list from another. What this function returns is not in Digest, so a change of it changes text.
func items(list string) (out []string, err error) {
	rest := strings.TrimPrefix(list, "[")
	for rest != "]" {
		lit, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, fmt.Errorf("files is no list of strings: %w", err)
		}
		out, rest = append(out, lit), strings.TrimLeft(rest[len(lit):], ", ")
	}
	return out, nil
}
