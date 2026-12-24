// SPDX-License-Identifier: Apache-2.0

// Package tenantdirectory is the row tenant-directory of aiops-base, which every role runs
// (03-c3-kernel.md section 3; 00-decisions.md section 5.1; ADR-065 decisions 3, 12, 13 and
// 15). It keeps the record, the limits and the role bindings of each tenant, answers what a
// subject may do, and hands out the context of a tenant's tree. A write commits together with
// its audit record and its event.
//
// This file holds the row; the provider is in internal/directory.
package tenantdirectory

import (
	"github.com/mutex-solutions/aiops-platform/plugins/tenant-directory/internal/directory"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tenant-directory"

// Config is the row config.
type Config = directory.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(jobs.Key),
		kernel.Need(tenants.MintKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey},
	Hooks:    []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
	Durable:  durable.Spec{Schema: directory.Schema()},
	Validate: directory.Validate,
	Apply:    directory.Apply,
})
