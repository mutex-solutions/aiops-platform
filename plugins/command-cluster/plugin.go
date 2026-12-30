// SPDX-License-Identifier: Apache-2.0

// Package commandcluster is the row command-cluster of aiops-stack-cli: the command agent cluster
// enrol, which the enrol Job of the chart aiops-agent runs before an install and before an upgrade
// (ADR-005 decisions 3 and 10). It gives a cluster its one client and keeps the client in a Secret
// that Helm does not own.
//
// This file holds the row, and internal/enrol what the job does.
package commandcluster

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"path/filepath"

	"github.com/mutex-solutions/aiops-platform/plugins/command-cluster/internal/enrol"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-cluster"

// Config is where the command runs.
type Config struct {
	// APIURL is the API server of the cluster, and Account the directory of the service account of
	// the job, with token, ca.crt and namespace. Each is empty for that of the pod of the command.
	APIURL  string `json:"apiUrl"`
	Account string `json:"account" title:"Service account directory" description:"Absolute directory containing the enrolment service account's token and certificate; leave blank to use the pod's account." aiops:"secret"`
	// CAFile holds the authorities of the certificate of the gateway, in PEM. Empty takes those of
	// the system.
	CAFile string `json:"caFile"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Validate: func(cfg *Config) error {
		if u, err := url.Parse(cmp.Or(cfg.APIURL, enrol.Server)); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("command-cluster: apiUrl is no https address")
		}
		if cfg.Account != "" && !filepath.IsAbs(cfg.Account) || cfg.CAFile != "" && !filepath.IsAbs(cfg.CAFile) {
			return errors.New("command-cluster: account and caFile are absolute paths")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return commands.Key.Of(c).Register(c, enrol.Spec(), command{enrol.Job{Dialer: dialer.Key.Of(c), APIURL: cmp.Or(cfg.APIURL, enrol.Server), Account: cmp.Or(cfg.Account, enrol.Account), CAFile: cfg.CAFile}})
	},
})

type command struct{ job enrol.Job }

func (x command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return x.job.Run(ctx, inv)
}
