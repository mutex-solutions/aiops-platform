// SPDX-License-Identifier: Apache-2.0

package secrets_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{secrets.Key, secrets.Bound, secrets.AdminKey}})
}

func TestHide(t *testing.T) {
	for text, want := range map[string]string{
		"nothing to see": "nothing to see", "the key k-1 is bad": "the key [credential] is bad", `{"m":"k\u002d1 and p\"w"}`: `{"m":"[credential] and [credential]"}`,
		`reader:p"w`: "[credential]", "reader": "reader",
	} {
		if got := secrets.Hide(text, "", `p"w`, "k-1", `reader:p"w`); got != want {
			t.Errorf("Hide(%q) = %q, want %q", text, got, want)
		}
	}
}
