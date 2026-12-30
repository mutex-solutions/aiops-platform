// SPDX-License-Identifier: Apache-2.0

// Package commandfindings is the row command-findings of aiops-stack-cli: the command findings push,
// which runs on the side of the customer, in the CronJob of the chart aiops-agent or in a pipeline
// that has just run a scanner (ADR-018 decisions 1 to 5). It holds a signal-ingest token of the
// tenant and no client of the agent, and the kernel holds no credential of the cluster.
//
// This file holds the row, and internal/push what the command does.
package commandfindings

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"path/filepath"

	"github.com/mutex-solutions/aiops-platform/plugins/command-findings/internal/push"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-findings"

// Config is where the command runs.
type Config struct {
	// APIURL is the API server of the cluster, and Account the directory of a service account that
	// may list the reports and the namespaces, with token and ca.crt. Each is empty for that of the
	// pod of the command.
	APIURL  string `json:"apiUrl"`
	Account string `json:"account" title:"Service account directory" description:"Absolute directory containing the findings reader's token and certificate; leave blank to use the pod's account." aiops:"secret"`
	// CAFile holds the authorities of the certificate of the site, in PEM. Empty takes those of the
	// system.
	CAFile string `json:"caFile"`
	// TokenFile holds the signal-ingest token where neither a flag nor the environment gives one.
	TokenFile string `json:"tokenFile" title:"Signal ingestion token file" description:"Absolute path to the signal ingestion token file, used when neither a flag nor the environment supplies the token." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if u, err := url.Parse(cmp.Or(cfg.APIURL, push.Server)); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("command-findings: apiUrl is no https address")
		}
		for _, path := range []string{cfg.Account, cfg.CAFile, cfg.TokenFile} {
			if path != "" && !filepath.IsAbs(path) {
				return errors.New("command-findings: account, caFile and tokenFile are absolute paths")
			}
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return commands.Key.Of(c).Register(c, push.Spec(), command{push.Job{Dialer: dialer.Key.Of(c), APIURL: cmp.Or(cfg.APIURL, push.Server), Account: cmp.Or(cfg.Account, push.Account), CAFile: cfg.CAFile, TokenFile: cfg.TokenFile}})
	},
})

type command struct{ job push.Job }

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.job.Run(ctx, inv)
}
