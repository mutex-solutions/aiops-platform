// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"testing"
)

func TestATextIsShownWhole(t *testing.T) {
	deep := `{"a":` + strings.Repeat("[", 7000) + strings.Repeat("]", 7000) + "}"
	for name, c := range map[string]struct {
		in, out string
		cut     bool
	}{
		"an object":             {`{"a":1}`, "{\n  \"a\": 1\n}", false},
		"no object":             {"{ two\nlines", "{ two\nlines", false},
		"what nobody would see": {"a\u200bb\x1bc", "a\ufffdb\ufffdc", false},
		"a deep one":            {deep, deep, false}, // laid out it has 100 MB
		"a long one":            {strings.Repeat("é", longest), strings.Repeat("é", longest/2), true},
	} {
		if out, cut := whole(c.in); out != c.out || cut != c.cut {
			t.Errorf("%s: %d bytes, cut %v; want %d, %v", name, len(out), cut, len(c.out), c.cut)
		}
	}
}
