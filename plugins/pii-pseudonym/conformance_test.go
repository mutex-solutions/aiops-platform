// SPDX-License-Identifier: Apache-2.0

package piipseudonym_test

import (
	"testing"

	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/conformance"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself.
func TestConformance(t *testing.T) { conformance.Run(t, MountPii) }

// MountPii is the mount that step 5 of plugin check looks up by its name.
func MountPii(t *testing.T) *conformance.Env {
	root := kerneltest.New(t)
	_, p := secretsfake.New()
	kerneltest.Mount(root, p)
	f := root.Plugin(piipseudonym.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &conformance.Env{Root: root, Provider: f}
}
