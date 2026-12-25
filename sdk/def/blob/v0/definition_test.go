// SPDX-License-Identifier: Apache-2.0

package blob_test

import (
	"errors"
	"strings"
	"testing"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{blob.Key, blob.Bound}, Durable: true})
}

// A key that a store on S3, on a directory or in an XML answer would take for another one is
// refused, and nothing else is.
func TestCheckKey(t *testing.T) {
	for _, key := range []string{"a", "a/b", ".a", "a.", "...", "a/..b", " ", "a b+c%2Fd", "báo cáo/2026/日本.pdf", strings.Repeat("k", blob.MaxSegment), strings.Repeat("k/", blob.MaxKey/2-1) + "kk", "\ufffd"} {
		if err := blob.CheckKey(key); err != nil {
			t.Errorf("CheckKey(%q) = %v; want nil", key, err)
		}
	}
	for _, key := range []string{"", "/", "/a", "a/", "a//b", ".", "..", "./a", "a/.", "a/../b", "a\x00", "a\nb", "a\x7f", "a\u0085", "\xff", "a\uffff", "a\ufffe", "a/" + strings.Repeat("k", blob.MaxSegment+1), strings.Repeat("k/", blob.MaxKey/2) + "k"} {
		if err := blob.CheckKey(key); !errors.Is(err, blob.ErrKey) {
			t.Errorf("CheckKey(%q) = %v; want ErrKey", key, err)
		}
	}
}
