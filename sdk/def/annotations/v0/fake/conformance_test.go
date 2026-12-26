// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		root := kerneltest.New(t)
		f, p := fake.New()
		return &conformance.Env{Root: root, Provider: root.Plugin(p, nil),
			Shown: func(tenant string) (out []conformance.Shown) {
				for _, a := range f.Written(tenant) {
					out = append(out, conformance.Shown{At: a.At, Until: a.Until, Text: a.Text, Tags: a.AllTags(), Link: a.Link})
				}
				return out
			},
			Away: func(away bool) {
				f.Fail(nil)
				if away {
					f.Fail(errors.New("the server does not answer"))
				}
			}}
	})
}
