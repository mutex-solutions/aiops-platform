// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"path"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// A remote plugin leaves nothing after a purge by the id of its artifact (ADR-064 decision
// 33): it fills kv and blob through its callbacks, a disable and a removal keep both, and the
// purge drops them and records its secret scope purged. The other remote plugin, which wrote
// the same keys, keeps its data and runs on.
func TestResidueRemoteOnDSN(t *testing.T) {
	s := newRemoteSite(t, callbacksA, callbacksB)
	s.does("", call{}) // the operation of each row config: an entry with the name of the plugin
	s.does("", call{Op: "kv.set", Key: "second", Value: "v"})
	for _, key := range []string{"shared", "a/b"} {
		s.does("", call{Op: "blob.put", Key: key, Value: "v"})
	}
	held := func(id string) []string {
		return []string{"kv entry " + id + " second", "kv entry " + id + " shared", "object aiops/default/" + id + "/a/b", "object aiops/default/" + id + "/shared"}
	}
	keeps := func(what, id, state string) {
		t.Helper()
		s.presents(what, id, residue.Entry, residue.Object)
		s.leaves(what, id, held(id)...)
		s.records(what, id, state, durableKinds...)
	}
	other := s.data(callbacksB)
	keeps("after the fill", callbacksA, "active")
	keeps("after the fill", callbacksB, "active")

	s.refuses("durable: the scope has a row in the running composition: "+callbacksA, "purge", callbacksA, "--confirm")
	s.row("disable", remoteRow(callbacksA))
	keeps("after the disable", callbacksA, "active")
	s.refuses("durable: the scope has a row in the running composition: "+callbacksA, "purge", callbacksA, "--confirm")
	s.plugin("remove", callbacksA)
	keeps("after the removal", callbacksA, "detached")

	s.purges(callbacksA, "blob "+callbacksA, "kv "+callbacksA, "secrets "+callbacksA)
	s.leaves("after the purge", callbacksA)
	s.records("after the purge", callbacksA, "purged", durableKinds...)
	s.refuses("nothing is recorded for "+callbacksA, "purge", callbacksA, "--confirm")

	s.ids = []string{callbacksB}
	if now := s.data(callbacksB); !slices.Equal(other, now) {
		t.Errorf("the purge of %s changed what %s holds:\nbefore %q\n after %q", callbacksA, callbacksB, other, now)
	}
	keeps("after the purge of the other plugin", callbacksB, "active")
	s.wants(callbacksB, call{Op: "kv.get", Key: "shared"}, path.Base(callbacksB))
	s.wants(callbacksB, call{Op: "blob.get", Key: "a/b"}, "v")
}
