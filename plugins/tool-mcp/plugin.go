// SPDX-License-Identifier: Apache-2.0

// Package toolmcp is the instantiable plugin aiops/tool-mcp: a row of it is one MCP server over
// Streamable HTTP, whose allow-listed read tools it registers with tools (05-c3-pillars.md section
// 5.5; ADR-047 decision 76). No first-party bundle has such a row: a connector pack with no code
// inserts it.
//
// The row holds the digest of the tool list that the pack recorded. It compares it with the list of
// the server when it connects, when the server says that its list changed and at each new session,
// and is FAILED and offers nothing where they differ, so no text that nobody has read reaches a
// model. That a tool only reads is what the pack says of it, and nothing here proves it.
//
// This file has the row; its sessions with the server and its tools are in internal/core.
package toolmcp

import (
	"github.com/mutex-solutions/aiops-platform/plugins/tool-mcp/internal/core"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tool-mcp"

// Config is the row config.
type Config = core.Config

// Recorded is what a recorded tool list says, for whoever checks a pack before a row of it runs.
type Recorded = core.Recorded

// Read reads the tools of a recorded list, a JSON array as a server answers it.
func Read(list []byte) (Recorded, error) { return core.Read(list) }

// NameOf is the name by which a run gets the tool that a server calls name.
func NameOf(name string) string { return core.NameOf(name) }

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(tools.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key), kernel.Need(tenants.Key),
		kernel.Need(tenants.MintKey), kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{tools.Key},
	Durable:   durable.Spec{Secrets: true},
	Validate:  core.Validate,
	Apply:     core.Apply,
})
