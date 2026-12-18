// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// cleanRuntime is the clean machine's runtime inventory: its containers,
// networks and images, and which unit image of the artifacts the runtime
// held before verify.
type cleanRuntime struct {
	containers, networks, images []string
	held                         map[string]bool
}

func lines(out string) []string {
	var got []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" {
			got = append(got, line)
		}
	}
	slices.Sort(got)
	return got
}

func snapshotCleanRuntime(t *testing.T, m *exitenv.Machine, arts []artifact) cleanRuntime {
	t.Helper()
	var s cleanRuntime
	s.containers = lines(m.Must("", "docker", "ps", "-a", "--no-trunc", "--format", "{{.ID}} {{.Names}}").Out)
	s.networks = lines(m.Must("", "docker", "network", "ls", "--no-trunc", "--format", "{{.ID}} {{.Name}}").Out)
	s.images = lines(m.Must("", "docker", "image", "ls", "--all", "--no-trunc", "--digests", "--format", "{{.Repository}}@{{.Digest}} {{.ID}}").Out)
	s.held = map[string]bool{}
	for _, a := range arts {
		r := m.Run("", "docker", "image", "inspect", "-f", "{{.Id}}", a.image)
		switch {
		case r.Code == 0 && strings.HasPrefix(strings.TrimSpace(r.Out), "sha256:"):
			s.held[a.image] = true
		case r.Code == 1 && (strings.Contains(r.ErrOut, "No such image") || strings.Contains(r.ErrOut, "No such object")):
			s.held[a.image] = false
		default:
			t.Fatalf("inspect the unit image %s of %s: exit %d, %q %q", a.image, a.id, r.Code, r.Out, r.ErrOut)
		}
	}
	return s
}

// checkCleanRuntime requires that verify of both artifacts left no
// container, network or unit image, and did not remove what it found there
// (§4 (bs) 5; ADR-061 decision 54, "What it leaves").
func checkCleanRuntime(t *testing.T, m *exitenv.Machine, before cleanRuntime, arts []artifact) {
	t.Helper()
	m.T = t
	after := snapshotCleanRuntime(t, m, arts)
	for _, kind := range []struct {
		name          string
		before, after []string
	}{
		{"container", before.containers, after.containers},
		{"network", before.networks, after.networks},
		{"image", before.images, after.images},
	} {
		if added, removed := exitenv.DiffLines(kind.before, kind.after); len(added) != 0 || len(removed) != 0 {
			t.Errorf("verify changed the clean runtime's %ss: added %v, removed %v", kind.name, added, removed)
		}
	}
	for _, a := range arts {
		if was, now := before.held[a.image], after.held[a.image]; was != now {
			if !was {
				t.Errorf("verify left the unit image %s of %s that pull found absent", a.image, a.id)
			} else {
				t.Errorf("verify removed the unit image %s of %s that it found held", a.image, a.id)
			}
		}
	}
}
