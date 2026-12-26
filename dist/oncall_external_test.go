// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The bundle aiops-oncall-external is for an operator to append: no shipped profile lists it (test/adr), its
// one row admits behind the bundles of a server profile with its config in a patch, and with it boot does not
// say any more that the site pages nobody (ADR-055 part 2, decisions 2 and 3).
func TestTheExternalOncallBundleAdmits(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, more := range []string{"", ", aiops-oncall-external"} {
		home := fstest.MapFS{"profiles/p/profile.yaml": {Data: []byte("bundles: [aiops-core, aiops-base, aiops-selfhost" + more + "]\n")}}
		if more != "" {
			home["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: on-call-provider-external, config: {endpoint: \"https://oncall.example.com\"}}\n")}
		}
		c, warnings, err := boot.Compose(boot.Sources{Profile: "p", Home: home, Bundles: Shipped()}, boot.Options{Server: true, Modules: reg.Modules})
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%v %v", err, warnings)
		}
		a := boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: bindings(t, signed)}, nil)
		said := strings.Join(a.Diagnostics(), "\n")
		if a.Refused() || len(a.Gate.Detached) > 0 || slices.Contains(a.Graph.Scoped, "on-call-provider-external") != (more != "") {
			t.Errorf("with %q: refused %v, detached %v, of tenant scope %q:\n%s", more, a.Refused(), a.Gate.Detached, a.Graph.Scoped, said)
		}
		if strings.Contains(said, "nobody is paged by this site") != (more == "") {
			t.Errorf("with %q boot says:\n%s", more, said)
		}
	}
}
