// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/identity"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The dispatcher passes the guard half of the suite.
func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities mounts the plugin for its suite (plugin check step 5), with short limits.
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Dispatcher(root.Plugin(identity.Plugin, map[string]any{"deadline": "1s", "rest": "100ms"})), root
}
