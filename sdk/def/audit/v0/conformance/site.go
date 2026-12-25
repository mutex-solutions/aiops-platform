// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Memory is what surrounds a provider that keeps its chains in memory: the rows of the test
// plugins. A mount gives Table to the fake of launch, serves the fake of sql with StateSQL and
// State on it, and makes its Env with Env.
type Memory struct {
	mu   sync.Mutex
	rows map[kernel.Entry]string
}

// NewMemory returns a Memory with no row.
func NewMemory() *Memory {
	return &Memory{rows: map[kernel.Entry]string{}}
}

func (m *Memory) id(e kernel.Entry) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[e]
}

// Table answers launch.ModuleTable.Lookup.
func (m *Memory) Table(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
	id := m.id(e)
	return launch.ModuleInfo{ID: id, Scope: id}, id != ""
}

// Env mounts p on root, which serves launch and sql already, and returns its environment.
func (m *Memory) Env(t *testing.T, root *kernel.Root, p kernel.Plugin, seal func(context.Context) error) Env {
	t.Helper()
	_, _, platform := deftest.Consume(t, root, sql.PlatformKey)
	provider := root.Plugin(p, nil)
	deftest.Active(t, provider)
	return Env{
		Root: root, Provider: provider, Platform: platform, Seal: seal,
		Caller: func(t *testing.T, p kernel.Plugin) (*kernel.Fiber, string, string) {
			apply := p.Apply
			p.Apply = func(c *kernel.Context, cfg any) error { // known to moduleTable before its Apply
				e, _ := kernel.EntryOf(c)
				m.mu.Lock()
				m.rows[e] = p.ID
				m.mu.Unlock()
				return apply(c, cfg)
			}
			row := "row of " + p.ID // on its context, as the loader writes it
			return root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(p, nil), p.ID, row
		},
		// A provider in memory has no call that changes an event.
		Change: func(context.Context, int64) (error, error) { return errors.ErrUnsupported, errors.ErrUnsupported },
	}
}
