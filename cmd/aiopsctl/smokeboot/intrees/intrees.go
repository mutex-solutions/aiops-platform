// SPDX-License-Identifier: Apache-2.0

// Package intrees is what plugin smoke does for a plugin of tenant scope, whose rows have no
// fiber in the process: the test-only profile makes two tenants and mounts their trees, and
// smoke answers for the copy of each row in both (07-c4-plugin-sdk.md section 8.1; ADR-065
// decision 5).
package intrees

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The copies come after the boot, once the saga made the tenants. bound is how long that may take,
// and grace how long a copy that does not run is waited for: one that waits for a key that no row
// of the profile provides does so for good.
const (
	first, second = "default", "acme"
	bound         = time.Minute
	grace         = 10 * time.Second
)

// Plugin is the plugin of a smoke. The zero value is one of process scope.
type Plugin struct {
	id             string    // of a plugin of tenant scope
	running, there time.Time // since when the process runs, and since when each copy is there
}

// Of reads the manifest of the plugin in dir. The bundle of a test may have none.
func Of(dir string) (*Plugin, error) {
	name := filepath.Join(dir, "plugin.yaml")
	src, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return &Plugin{}, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := boot.ReadManifest(name, src, boot.ManifestLenient)
	if err != nil || !slices.Equal(m.Scope, []string{"tenant"}) {
		return &Plugin{}, err
	}
	return &Plugin{id: m.ID}, nil
}

// Patch is the lines of a layer that have the rows of aiops-base make both tenants.
func (p *Plugin) Patch() string {
	if p.id == "" {
		return ""
	}
	return "- {id: tenant-lifecycle, config: {tenants: [" + first + ", " + second + "]}}\n"
}

// Entries are the rows of the status that show that the row id of plugin is mounted.
func (p *Plugin) Entries(id, plugin string) []string {
	if p.id == "" || plugin != p.id {
		return []string{id}
	}
	return []string{"@" + first + "/" + id, "@" + second + "/" + id}
}

// Settled reports whether nothing more is to come of the rows of a process that runs: each copy
// is there, and it runs, has failed or had its time. missing are the Entries that are not there.
func (p *Plugin) Settled(rows []launch.RowWait, missing []string) bool {
	now := time.Now()
	if p.running.IsZero() {
		p.running = now
	}
	if len(missing) > 0 {
		return p.id == "" || now.Sub(p.running) > bound
	}
	if p.there.IsZero() {
		p.there = now
	}
	return now.Sub(p.there) > grace || !slices.ContainsFunc(rows, func(r launch.RowWait) bool {
		return strings.HasPrefix(r.ID, "@") && r.State != kernel.Active && r.State != kernel.Failed
	})
}
