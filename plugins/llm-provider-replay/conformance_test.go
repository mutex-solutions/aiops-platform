// SPDX-License-Identifier: Apache-2.0

package llmproviderreplay_test

import (
	"testing"

	llmproviderreplay "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-replay"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, which answers from a cassette with the exchanges of the suite.
func TestConformance(t *testing.T) { conformance.Run(t, MountLlmproviders) }

// MountLlmproviders is the mount that step 5 of plugin check looks up by its name.
func MountLlmproviders(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(llmproviderreplay.Plugin, map[string]any{"cassettes": []any{suite}})), root
}
