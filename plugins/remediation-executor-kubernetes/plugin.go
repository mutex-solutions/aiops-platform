// SPDX-License-Identifier: Apache-2.0

// Package remediationexecutorkubernetes is the row remediation-executor-kubernetes of pillar-incident,
// which the worker role runs: the executor of the five actions on a cluster (00-decisions.md section 2.2;
// 05-c3-pillars.md sections 5.6 and 6.2; ADR-019). A plan and a read-back use the read credential of the
// row. A write goes through the client of the lease that comes with the call and through nothing else, on
// the version of the object that the plan saw, and an undo goes back to the state that the plan holds.
//
// The row decides nothing: approval, the ledger, the lease and the deadline are held by others.
//
// This file holds the row; the executor is in internal/core.
package remediationexecutorkubernetes

import (
	"github.com/mutex-solutions/aiops-platform/plugins/remediation-executor-kubernetes/internal/core"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the executor is registered as.
const (
	ID   = "aiops/remediation-executor-kubernetes"
	Name = core.Name
)

// Config is the row config.
type Config = core.Config

// Plugin is the row. It reads which kinds of target have a mechanism of leases, and asks it for none.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(executors.Key), kernel.Need(credentials.MechanismKey), kernel.Need(secrets.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{executors.Key},
	Durable:   durable.Spec{Secrets: true},
	Validate:  core.Validate,
	Apply:     core.Apply,
})
