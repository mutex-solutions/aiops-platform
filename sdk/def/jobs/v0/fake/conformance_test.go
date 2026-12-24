// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		solo := &conformance.Solo{}
		f.Modules(solo)
		return mount(t, f, solo, p)
	})
}

func mount(t *testing.T, f *fake.Fake, solo *conformance.Solo, p kernel.Plugin) *conformance.Env {
	env := &conformance.Env{Root: kerneltest.New(t), Now: f.Now,
		Purge: func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
		Advance: func(d time.Duration) {
			f.Advance(d)
			_, _ = f.RunDue(context.Background())
		},
		Replica: func(t *testing.T) *conformance.Env { return mount(t, f, solo, f.Provider("aiops/jobs-fake-replica")) }}
	env.Consumer = solo.Consumer(env.Root)
	launcher, lp := launchfake.New()
	kerneltest.Mount(env.Root, lp)
	env.Mounts(t, launcher, launchfake.Registers(p, jobs.Key, f.Drained))
	return env
}
