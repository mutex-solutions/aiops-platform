// SPDX-License-Identifier: Apache-2.0

// Package annotator is the row annotator of aiops-dashboards, the provider of annotations through the
// HTTP API of a dashboard server (00-decisions.md sections 4.4 and 5.4; 05-c3-pillars.md sections 5.3
// and 6). It is also the one plugin that writes them for the platform: from the events of the outbox it
// marks that an incident opened, what its analysis says and that it ended, and every change that wrote to
// its target, one of this platform and one that a sender told of alike.
//
// The server shows them in the one organisation that the credential of the tenant is of. A tenant that
// has none gets no annotation. The server is asked by the job of an event, so while it is away no event
// waits, and nothing but the graphs lacks anything.
//
// This file holds the row; the provider is in internal/core.
package annotator

import (
	"github.com/mutex-solutions/aiops-platform/plugins/annotator/internal/core"
	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/annotator"

// Config is the row config.
type Config = core.Config

// Plugin is the row. It takes changes in a When, a bound key that it runs without: the incidents have
// their annotations while there is no ledger.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(jobs.Key), kernel.Need(pii.Key), kernel.Need(secrets.Key), kernel.Need(dialer.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(incidents.Key)},
	Provides: []kernel.AnyKey{annotations.Key},
	Durable:  durable.Spec{Secrets: true, JobKinds: []durable.JobKind{{Name: core.Kind, Class: durable.QueueNotify}}},
	Validate: core.Validate,
	Apply:    core.Apply,
})
