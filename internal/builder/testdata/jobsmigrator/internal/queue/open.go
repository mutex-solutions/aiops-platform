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

// Provider is the plugin that provides jobs over s.
func Provider(s *Store) kernel.Plugin { return provider(func() *store { return s }) }
