// SPDX-License-Identifier: Apache-2.0

package callbacks

import (
	"cmp"
	"fmt"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// The manifest is written by hand, since plugingen reads in-process code alone. It says what
// the value of the plugin says, and boot admits it as install would.
func TestTheManifestIsThatOfThePlugin(t *testing.T) {
	const id = "aiops-test/callbacks-a"
	m, err := boot.ReadManifest("plugin.yaml", Manifest(id), boot.ManifestStrict)
	if err != nil {
		t.Fatal(err)
	}
	g, err := plugin.Generate(Plugin(id))
	if err != nil {
		t.Fatal(err)
	}
	// The registry of a contribution and the logger are no use of a remote plugin.
	uses := slices.DeleteFunc(g.Uses, func(u plugin.Use) bool { return u.Key == "echoers" || u.Key == kernel.LoggerKey.Name() })
	slices.SortFunc(uses, func(a, b plugin.Use) int { return cmp.Compare(a.Key, b.Key) })
	got, want := fmt.Sprint(m.ID, m.Uses, m.Registers, m.Durable), fmt.Sprint(id, uses, g.Registers, g.Durable)
	if got != want {
		t.Errorf("the manifest says %s, and the plugin %s", got, want)
	}
}
