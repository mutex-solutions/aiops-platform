// SPDX-License-Identifier: Apache-2.0

package jobsline_test

import (
	"sync"
	"testing"
	"time"

	"example.com/acme/jobsline"
	"example.com/acme/jobsline/internal/line"
	"example.com/acme/jobsline/internal/queue"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountJobs) }

// sites bounds the cases that run at once, each on a database of its own.
var sites = make(chan struct{}, 4)

// MountJobs mounts the row on PostgreSQL, over the schema that its own migrator makes.
func MountJobs(t *testing.T) *conformance.Env {
	sites <- struct{}{}
	t.Cleanup(func() { <-sites })
	module, err := plugin.DurableModule(jobsline.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	db := sqlfake.New(t)
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "acme__jobs_line", Migrator: module.Migrator.(durable.Migrator), Version: line.Version}); err != nil {
		t.Fatal(err)
	}
	at := &clock{at: time.Now()}
	return process(t, db.Plugin, at, queue.Open(at.now), &conformance.Solo{})
}

// clock stands still but for add, so that a schedule needs no minute.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) add(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
	return c.at
}

func (c *clock) now() time.Time { return c.add(0) }

// process mounts one process of a site on database, over the queue s.
func process(t *testing.T, database kernel.Plugin, at *clock, s *queue.Store, solo *conformance.Solo) *conformance.Env {
	launcher, launchPlugin := launchfake.New()
	launcher.TableFn = solo.Lookup
	declared, durablePlugin := conformance.NewDeclared()
	env := &conformance.Env{Root: kerneltest.New(t), Now: at.now, Purge: declared.Purge,
		Advance: func(d time.Duration) { at.add(d); time.Sleep(20 * time.Millisecond) }, // two looks of the worker
		Replica: func(t *testing.T) *conformance.Env { return process(t, database, at, s, solo) }}
	kerneltest.Mount(env.Root, launchPlugin, database, durablePlugin)
	env.Consumer = solo.Consumer(env.Root)
	env.Mounts(t, launcher, jobsline.On(s))
	return env
}
