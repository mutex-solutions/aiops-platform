// SPDX-License-Identifier: Apache-2.0

// Package credentiallease is the row credential-lease of aiops-base, on the worker role: the one way
// to a write credential (00-decisions.md sections 2.2 and 5.4; ADR-019; ADR-066 decision 9). For
// a token that the ledger of changes takes it has the mechanism of the kind of target make one
// credential, which ends with the call. Its keys are credentials, which the dispatcher of executors
// alone may inject, and leases, the registry of the mechanisms.
//
// It injects secrets and reads none: a mechanism reads what it makes a credential with under its own
// scope, and without that store there is none to be read (03-c3-kernel.md section 5).
//
// This file holds the row; the provider is in internal/vault.
package credentiallease

import (
	"github.com/mutex-solutions/aiops-platform/plugins/credential-lease/internal/vault"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/credential-lease"

// Config is the row config.
type Config = vault.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(changes.Key), kernel.Need(secrets.Key), kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(jobs.Key), kernel.Need(clock.Key),
		kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{credentials.Key, credentials.MechanismKey},
	Durable:  vault.Durable(),
	Validate: vault.Validate,
	Apply:    vault.Apply,
})
