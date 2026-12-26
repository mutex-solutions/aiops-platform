// SPDX-License-Identifier: Apache-2.0

// Package leasekubernetes is the row lease-kubernetes of pillar-incident, which the worker role runs:
// the mechanism that makes the write credential of one action on a cluster (00-decisions.md sections
// 2.2 and 5.4; 05-c3-pillars.md section 6.2; ADR-019). It is a token of the one account that the
// action has, bound to a Secret that goes when the call ends. The executor never sees it: it gets a
// client that sends the write which the approved plan says, with the get of the same object, and
// refuses every other request before it is sent.
//
// The right to ask for those tokens is a credential of its own, the lease issuer, which this row
// alone reads: from the secrets of the tenant, or for the tenant of a site with one from the directory
// where the chart mounts it.
//
// This file holds the row; the mechanism is in internal/lease.
package leasekubernetes

import (
	"github.com/mutex-solutions/aiops-platform/plugins/lease-kubernetes/internal/lease"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/lease-kubernetes"

// Config is the row config.
type Config = lease.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(credentials.MechanismKey), kernel.Need(changes.Key), kernel.Need(secrets.Key), kernel.Need(dialer.Key), kernel.Need(clock.Key)},
	Registers: []kernel.AnyKey{credentials.MechanismKey},
	Durable:   durable.Spec{Secrets: true},
	Validate:  lease.Validate,
	Apply:     lease.Apply,
})
