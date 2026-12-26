// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// keeps answers with every question that it ever heard.
type keeps struct {
	fake.Loop
	heard []string
}

func (k *keeps) Run(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
	k.heard = append(k.heard, req.Task.Question)
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: strings.Join(k.heard, " "), StoppedBy: harnesses.Done}})
}

// The generated two-tenant test sees each harness that is registered, and one that keeps something of a
// tenant for the next one.
func TestDrive(t *testing.T) {
	for name, h := range map[string]harnesses.Harness{"loop": fake.NewLoop(), "keeps": &keeps{Loop: fake.NewLoop()}} {
		f, p := fake.New()
		kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
			Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, name, h) }}))
		if got := f.Inventory(); !slices.Equal(got, []string{harnesses.Label(name)}) {
			t.Errorf("the fake holds %v, want the registration of %s", got, name)
		}
		if err := f.Drive(tenantsfake.As(t.Context(), "acme")); err != nil {
			t.Errorf("Drive of %s = %v", name, err)
		}
		if err := f.Drive(tenantsfake.As(t.Context(), "globex")); (err != nil) != (name == "keeps") {
			t.Errorf("Drive of %s as another tenant = %v", name, err)
		}
	}
}
