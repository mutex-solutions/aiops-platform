// SPDX-License-Identifier: Apache-2.0

// Package jobsprobe is the test-distribution consumer of jobs: it declares a kind,
// handles it and enqueues one job of it at each activation, under the default tenant. Its
// handler writes the id of the job to kv, so that a job which ran can be seen from outside
// (ADR-064 decisions 6 and 11).
package jobsprobe

import (
	"context"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, Kind the job kind and Ran the key of the entry in kv.
const (
	ID   = "aiops-test/jobs-probe"
	Kind = "probe"
	Ran  = "ran"
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test consumer.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:      ID,
	Inject:  []kernel.Dep{kernel.Need(jobs.Key), kernel.Need(kv.Key), kernel.Need(tenants.MintKey)},
	Durable: durable.Spec{KV: true, JobKinds: []durable.JobKind{{Name: Kind, Class: durable.QueueReconcile}}},
	Apply: func(c *kernel.Context, _ *Config) error {
		h, err := tenants.MintKey.Of(c).Mint("default")
		if err != nil {
			return err
		}
		queue, store := jobs.Key.Of(c), kv.Key.Of(c)
		if err := queue.Handle(c, Kind, func(ctx context.Context, j jobs.Job) error {
			return store.Set(ctx, Ran, []byte(j.ID), 0)
		}); err != nil {
			return err
		}
		_, err = queue.Enqueue(tenants.With(c.Std(), h), jobs.Job{Kind: Kind, Unique: Kind})
		return err
	},
})
