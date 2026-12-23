// SPDX-License-Identifier: Apache-2.0

package residue

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An object that the store does not give has left when the store lists it no more. While it
// is listed it is an error, since a purge that left it would else pass, and so is a bucket
// that gives no list.
func TestObjectsThatTheStoreDoesNotGive(t *testing.T) {
	const listed, empty = "<ListBucketResult><Contents><Key>k</Key></Contents></ListBucketResult>", "<ListBucketResult/>"
	objects := func(lists ...string) (map[string]string, error) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/bucket" || len(lists) == 0 {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(lists[0]))
			lists = lists[1:]
		}))
		defer srv.Close()
		b, err := OpenBucket(strings.Replace(srv.URL, "://", "://id:secret@", 1) + "/bucket")
		if err != nil {
			t.Fatal(err)
		}
		return b.Objects(t.Context())
	}
	if got, err := objects(listed, empty); err != nil || len(got) != 0 {
		t.Errorf("an object that left is %v, %v", got, err)
	}
	if got, err := objects(); err == nil {
		t.Errorf("a bucket without a list is %v and no error", got)
	}
	for _, lists := range [][]string{{listed, listed}, {listed}} {
		if got, err := objects(lists...); err == nil {
			t.Errorf("with %d lists an object that cannot be read is %v and no error", len(lists), got)
		}
	}
}
