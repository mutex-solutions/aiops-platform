// SPDX-License-Identifier: Apache-2.0

package queue

import (
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The queue is that of aiops-test/jobs-test, whose files TestThirdPartyJobsMigrator copies
// beside this one: a third-party module imports no package of the root module.

// Store holds the jobs of a site.
type Store = store

// Open returns an empty store on the clock now.
func Open(now func() time.Time) *Store { return &store{now: now} }

// Provide provides jobs over s in c.
func Provide(c *kernel.Context, s *Store) error { return provide(c, s) }
