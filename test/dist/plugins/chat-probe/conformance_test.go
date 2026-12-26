// SPDX-License-Identifier: Apache-2.0

package chatprobe_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	chatprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/chat-probe"
)

// The obligations half of the suite runs on the probe.
func TestConformance(t *testing.T) { conformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is the mount that step 5 of plugin check looks up by its name.
func MountChatsurfaces(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(chatprobe.Plugin, nil)), root
}
