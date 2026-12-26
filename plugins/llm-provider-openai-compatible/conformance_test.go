// SPDX-License-Identifier: Apache-2.0

package llmprovideropenaicompatible_test

import (
	"testing"

	llmprovideropenaicompatible "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-openai-compatible"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, against an upstream that answers from a cassette.
func TestConformance(t *testing.T) { conformance.Run(t, MountLlmproviders) }

// MountLlmproviders is the mount that step 5 of plugin check looks up by its name.
func MountLlmproviders(t *testing.T) (conformance.Subject, *kernel.Root) {
	const key = "suite-key"
	s := upstream(t, recorded(t, "testdata/upstream.cassette.jsonl"), key)
	r := around(t)
	r.secrets.Seed(conformance.Tenant, llmprovideropenaicompatible.ID, "", "api-key", []byte(key))
	return conformance.Contribution(r.root.Plugin(llmprovideropenaicompatible.Plugin, map[string]any{"baseURL": s.URL + "/v1/"})), r.root
}

// site is a root with the fakes of the keys that the row needs beside its registry.
type site struct {
	root    *kernel.Root
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
}

func around(t *testing.T) site {
	t.Helper()
	d, dp := dialerfake.New()
	s, sp := secretsfake.New()
	s.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: llmprovideropenaicompatible.ID, Scope: llmprovideropenaicompatible.ID}, true
	})
	root := kerneltest.New(t)
	kerneltest.Mount(root, dp, sp)
	return site{root, d, s}
}
