// SPDX-License-Identifier: Apache-2.0

// Package toolkubernetesread is the row tool-kubernetes-read: the one tool with which a run reads the
// state of a Kubernetes cluster, its events, the end of a pod log and the revisions of a workload
// (05-c3-pillars.md section 5.5; ADR-053 decisions 9 to 15). The kinds are a closed list without
// Secret, and no value of a ConfigMap and no literal value of an environment variable leaves it.
//
// The credential is read for each call: the kubeconfig that a secret of the tenant holds, or for the
// tenant default the ServiceAccount of the pod that the kernel runs in. client-go makes the calls,
// over the connections of dialer. Each is a GET, and none watches.
//
// This file holds the row; the tool is in internal/core.
package toolkubernetesread

import (
	"github.com/mutex-solutions/aiops-platform/plugins/tool-kubernetes-read/internal/core"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-kubernetes-read"
	Name = core.Name
)

// Config is the row config.
type Config = core.Config

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key), kernel.Need(clock.Key)},
	Durable:   sd.Spec{Secrets: true},
	Registers: []kernel.AnyKey{tools.Key},
	Validate:  core.Validate,
	Apply:     core.Apply,
})
