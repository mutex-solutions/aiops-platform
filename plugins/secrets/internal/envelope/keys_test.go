// SPDX-License-Identifier: Apache-2.0

package envelope

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestAnOpenKeyIsKeptForABoundedTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var k Keys
		want := func(when, tenant, wrapped, key string) {
			t.Helper()
			if got := k.Get(tenant, []byte(wrapped)); string(got) != key {
				t.Errorf("%s: %d bytes for %s, want %d", when, len(got), tenant, len(key))
			}
		}
		key := []byte("key")
		k.Put("a", []byte("wrapped"), key)
		clear(key) // the caller's own copy
		want("at first", "a", "wrapped", "key")
		clear(k.Get("a", []byte("wrapped")))
		want("after a reader cleared its copy", "a", "wrapped", "key")
		want("for another tenant", "b", "wrapped", "")
		want("for other bytes", "a", "wrappee", "")

		time.Sleep(Keep / 2)
		k.Put("a", []byte("wrapped"), []byte("key")) // no use of a key makes it live longer
		k.Put("b", []byte("wrapped"), []byte("other"))
		want("at half of the time", "a", "wrapped", "key")
		k.Sweep()
		want("after a sweep at half of the time", "a", "wrapped", "key")
		time.Sleep(Keep/2 + time.Second)
		want("past the time", "a", "wrapped", "")
		want("half a time later", "b", "wrapped", "other")

		k.Sweep()
		if len(k.open) != 1 {
			t.Errorf("a sweep leaves %d keys in memory, want the one of b", len(k.open))
		}
		k.Close()
		want("after Close", "b", "wrapped", "")
		k.Put("b", []byte("wrapped"), []byte("other")) // by a call that Close overtook
		want("put after Close", "b", "wrapped", "")
	})
}
