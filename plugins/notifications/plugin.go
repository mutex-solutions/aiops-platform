// SPDX-License-Identifier: Apache-2.0

// Package notifications is the row notifications of aiops-base, which runs on the worker role
// alone: the provider of notifiers and the only caller of a notifier (06-c3-chatops-oncall.md
// sections 1.4, 3 and 5; ADR-066 decision 13). A notice is scrubbed, passes the gate
// notify/pre-send, the digest window of its incident on its target and the pace of the target,
// and is then sent. A notification of the class page is scrubbed and sent.
//
// This file holds the row; the dispatcher is in internal/core.
package notifications

import (
	"github.com/mutex-solutions/aiops-platform/plugins/notifications/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/notifications"

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(pii.Key), kernel.Need(kv.Key), kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(events.Key),
		kernel.Need(audit.Key), kernel.Need(clock.Key), kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey),
		kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key)},
	Provides: []kernel.AnyKey{notifiers.Key},
	Durable:  core.Durable(),
	Validate: core.Validate,
	Apply:    core.Apply,
})
