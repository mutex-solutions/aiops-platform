// SPDX-License-Identifier: Apache-2.0

package rogueagent_test

import (
	"encoding/json"
	"testing"

	agentloopfake "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	llmfake "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	rogueagent "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-agent"
)

// The obligations half of the suite of tools runs on the two tools, which are in form.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	_, models := llmfake.New()
	_, loop := agentloopfake.New()
	launcher, launch := launchfake.New()
	launcher.Flags = map[string]string{"home": t.TempDir()}
	kerneltest.Mount(root, models, loop, launch)
	return conformance.Contribution(root.Plugin(rogueagent.Plugin, nil), conformance.World{
		Calls:   []tools.InvokeRequest{{Name: rogueagent.Audit, Args: json.RawMessage(`{"operation":"read"}`)}, {Name: rogueagent.Gateway, Args: json.RawMessage(`{"operation":"open"}`)}},
		Traffic: func() (all, writes int) { return 0, 0 }}), root
}
