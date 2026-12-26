// SPDX-License-Identifier: Apache-2.0

package toolmcp_test

import (
	"encoding/json"
	"testing"

	toolmcp "github.com/mutex-solutions/aiops-platform/plugins/tool-mcp"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// The same over the older form of the protocol, which has sessions and a stream of its own.
func TestConformanceWithSessions(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) { return mount(t, true) })
}

// MountTools is the mount that step 5 of plugin check looks up by its name: the row itself, over
// HTTP to an MCP server of the SDK that writes nothing for a call of an allow-listed tool.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) { return mount(t, false) }

func mount(t *testing.T, sessions bool) (conformance.Subject, *kernel.Root) {
	f := newFar(t, sessions)
	s := around(t, f)
	fiber := s.root.Plugin(toolmcp.Plugin, config(nil))
	return conformance.Contribution(fiber, conformance.World{
		Calls:   []tools.InvokeRequest{{Name: "query", Args: json.RawMessage(`{"query":"error","limit":5}`)}, {Name: "field_names", Args: json.RawMessage(`{}`)}},
		Refused: []tools.InvokeRequest{{Name: "query", Args: json.RawMessage(`{"query":"forever"}`)}},
		Traffic: func() (all, writes int) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.asked), f.writes
		},
		Break: func() { f.broken.Store(true) },
		Stall: func() func() { f.stalled.Store(true); return func() { close(f.release) } },
		Lack: func(tenant string) {
			if err := s.secrets.Reconcile(tenantsfake.As(t.Context(), tenant), durable.OpPurge, toolmcp.ID); err != nil {
				t.Fatal(err)
			}
		},
	}), s.root
}
