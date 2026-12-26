// SPDX-License-Identifier: Apache-2.0

package toolsprobe_test

import (
	"encoding/json"
	"testing"

	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	toolsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tools-probe"
)

// The obligations half of the suite runs on the probe.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(toolsprobe.Plugin, map[string]any{}), conformance.World{
		Calls:   []tools.InvokeRequest{{Name: toolsprobe.Name, Args: json.RawMessage(`{"text":"up"}`)}},
		Traffic: func() (all, writes int) { return 0, 0 }}), root
}
