// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/content/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/content/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		root := kerneltest.New(t)
		f, p := fake.New()
		return &conformance.Env{Root: root, Provider: root.Plugin(p, nil), Down: func(owner string) { f.Down(owner, true) },
			Carry: func(tenant, owner string, files ...conformance.File) {
				for _, x := range files {
					var book *content.Runbook
					if x.Title != "" {
						book = &content.Runbook{Title: x.Title, Match: x.Match}
					}
					f.Carry(tenant, owner, x.Path, x.Text, book)
				}
			}}
	})
}
