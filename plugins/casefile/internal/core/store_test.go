// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"testing"
)

// A stored document has no zero character, of which PostgreSQL makes no text, and keeps everything else, a
// backslash before the same letters too.
func TestADocumentHasNoZeroCharacter(t *testing.T) {
	got, err := text(map[string]any{"a": "x\x00\x00y", "b": `\u0000`, "c": json.RawMessage(`"\\\u0000\n"`)})
	if want := `{"a":"x\ufffd\ufffdy","b":"\\u0000","c":"\\\ufffd\n"}`; err != nil || got != want {
		t.Errorf("%s, %v, want %s", got, err, want)
	}
	if _, err := text(make(chan int)); err == nil {
		t.Error("what is no JSON has a document")
	}
}
