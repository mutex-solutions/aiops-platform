// SPDX-License-Identifier: Apache-2.0

package senders

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
)

// The address in each file for a sender, and in the help of the command that sends findings, is a route of the
// profile as it is shipped. A row that stands in a group has the id of the group before its own.
func TestTheAddressesAreRoutes(t *testing.T) {
	g, _, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped()}, boot.Options{Server: true})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../plugins/signal-ingest-*/senders/*.yaml")
	help, _ := filepath.Glob("../../plugins/command-*/testdata/help/*.golden")
	n := 0
	for _, f := range append(files, help...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`/v1/ingest/([^/"'\s]+)`).FindAllStringSubmatch(string(b), -1) {
			if n++; !slices.ContainsFunc(g.Rows, func(r boot.ComposedRow) bool { return r.ID == m[1] }) {
				t.Errorf("%s names the route of the row %q, which the profile has not", f, m[1])
			}
		}
	}
	if n < 5 {
		t.Errorf("%d addresses were found in %d files", n, len(files)+len(help))
	}
}
