// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

// HomeKeeps are the paths of a home whose contents a step which writes
// nothing in the home leaves to others: write.lock, in which each command
// that may write the home records itself while it holds the lock (ADR-061
// decision 19), and the runtime files under run/ that the server and its
// rows write (ADR-047 decision 14). Their contents are legitimately
// volatile; their existence and mode are not, and no other entry under run/
// is left out.
func HomeKeeps(home string) []string {
	run := filepath.Join(home, "run")
	return []string{
		filepath.Join(home, "write.lock"),
		filepath.Join(run, "status.json"),
		filepath.Join(run, "test-state.json"),
		filepath.Join(run, "kernel.json"),
		filepath.Join(run, "disposed.json"),
		filepath.Join(run, "process.lock"),
		filepath.Join(run, "reload.sock"),
		filepath.Join(run, "reload.lock"),
		filepath.Join(run, "call.result.json"),   // the result of the example caller row
		filepath.Join(run, "submit.result.json"), // the result of the test-submit row
	}
}

// VolatileHome replaces the content hash of each path of HomeKeeps with a
// volatile marker while keeping its mode and existence, leaves the mode of a
// socket as Tree recorded it without content, drops the transient temporary
// files that an atomic write of one of its run/ files leaves
// (.<name>.<decimal>, the suffix os.CreateTemp gives the pattern "."+name+".*"),
// and keeps every other entry as Tree recorded it.
func VolatileHome(home string, entries map[string]string) map[string]string {
	out := maps.Clone(entries)
	run := filepath.Join(home, "run")
	known := map[string]bool{}
	for _, p := range HomeKeeps(home) {
		if filepath.Dir(p) != run {
			continue
		}
		known[filepath.Base(p)] = true
		if v, ok := out[p]; ok && !strings.HasPrefix(v, "socket ") {
			mode, _, _ := strings.Cut(v, " ")
			out[p] = mode + " volatile"
		}
	}
	if v, ok := out[filepath.Join(home, "write.lock")]; ok {
		mode, _, _ := strings.Cut(v, " ")
		out[filepath.Join(home, "write.lock")] = mode + " volatile"
	}
	for p := range out {
		if filepath.Dir(p) != run {
			continue
		}
		base := filepath.Base(p)
		if !strings.HasPrefix(base, ".") {
			continue
		}
		name := strings.TrimPrefix(base, ".")
		for k := range known {
			suffix, ok := strings.CutPrefix(name, k+".")
			if ok && suffix != "" && strings.Trim(suffix, "0123456789") == "" {
				delete(out, p)
				break
			}
		}
	}
	return out
}

// HomeTree returns the tree of home as Tree records it, with only the
// legitimately volatile contents of HomeKeeps normalized.
func HomeTree(t testing.TB, home string) map[string]string {
	t.Helper()
	return VolatileHome(home, Tree(t, nil, home))
}

// HomeAndDirs returns the tree of a home and of each extra dir for a step that
// writes nothing in them. The home is compared with HomeTree, so only the
// contents of HomeKeeps are volatile; each extra dir never holds run/ and is
// recorded with Tree and no skip.
func HomeAndDirs(t testing.TB, home string, dirs ...string) map[string]string {
	t.Helper()
	out := HomeTree(t, home)
	maps.Copy(out, Tree(t, nil, dirs...))
	return out
}
