// SPDX-License-Identifier: Apache-2.0

package contrib

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
)

// Each profile of the image that lists aiops-selfhost or aiops-cli holds what it holds in aiops,
// row for row, and behind that a disabled row of each plugin under contrib/, so an operator
// enables one and inserts none, also where the home has a copy of the profile. No such row is in
// the required set, whose rows and keys are those of aiops, and no plugin of the release needs a
// key that only a plugin under contrib/ provides (08-profiles-roadmap-adrs.md section 4).
func TestEveryContribRowIsDisabledAndNoneIsNeeded(t *testing.T) {
	reg, signed, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	man, err := boot.ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	contrib := func(id string) bool { return strings.HasPrefix(id, "contrib/") }
	var ids []string
	provided := map[string]bool{}
	for id, m := range reg.Modules {
		if contrib(id) {
			ids = append(ids, id)
			continue
		}
		for _, k := range m.Provides {
			provided[k] = true
		}
	}
	if slices.Sort(ids); len(ids) == 0 {
		t.Fatal("the image holds no plugin of contrib/")
	}
	for id, m := range reg.Modules {
		if !contrib(id) {
			continue
		}
		for _, k := range m.Provides {
			for other, o := range reg.Modules {
				if !contrib(other) && slices.Contains(o.Needs, k) && !provided[k] {
					t.Errorf("%s needs %s, which %s alone provides", other, k, id)
				}
			}
		}
	}

	// Each consumer under contrib/ that dist.yaml binds is a plugin of the image: a wrong name
	// would be in no manifest, and boot would not say so.
	input, err := os.ReadFile(filepath.Join("..", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rel, err := boot.ParseDist("dist.yaml", input)
	if err != nil {
		t.Fatal(err)
	}
	for i, b := range rel.Consumers {
		for _, id := range b.Plugins {
			if _, ok := reg.Modules[id]; !ok {
				t.Errorf("dist.yaml binds %s to %s, which the image does not hold", b.Key, id)
			}
		}
		if got := man.Bindings().Consumers[i]; got.Key != b.Key || !slices.Equal(slices.Sorted(slices.Values(got.Plugins)), slices.Sorted(slices.Values(b.Plugins))) {
			t.Errorf("the image binds %+v, and dist.yaml %+v", got, b)
		}
	}

	copied := fstest.MapFS{"profiles/self-host-full/profile.yaml": {Data: read(t, dist.Shipped(), "profiles/self-host-full/profile.yaml")}}
	for _, c := range []struct {
		profile string
		home    fs.FS // of the profile, nil for the shipped one
		rows    int   // of each plugin
	}{{"self-host-full", nil, 1}, {"dev", nil, 1}, {"cli", nil, 1}, {"agent-host", nil, 0}, {"self-host-full", copied, 1}} {
		server := c.profile != "cli" && c.profile != "agent-host"
		compose := func(files fs.FS) boot.Composition {
			t.Helper()
			src := boot.Sources{Profile: c.profile, Home: files, Bundles: files}
			if c.home != nil {
				src.Home = c.home
			}
			comp, _, err := boot.Compose(src, boot.Options{Server: server, Modules: reg.Modules})
			if err != nil {
				t.Fatalf("%s: %v", c.profile, err)
			}
			return comp
		}
		aiops, both := compose(dist.Shipped()), compose(Shipped())
		var own, added []string
		for _, r := range both.Rows {
			if !contrib(r.Plugin) {
				own = append(own, r.ID+" "+r.Plugin)
				continue
			}
			added = append(added, r.Plugin)
			if r.Enabled || r.Required || server && len(r.Roles) == 0 {
				t.Errorf("%s: the row %s of %s is enabled: %t, required: %t, with the roles %v", c.profile, r.ID, r.Plugin, r.Enabled, r.Required, r.Roles)
			}
		}
		var want []string
		for _, r := range aiops.Rows {
			want = append(want, r.ID+" "+r.Plugin)
		}
		if slices.Sort(added); !slices.Equal(own, want) || c.rows == 1 && !slices.Equal(added, ids) || c.rows == 0 && len(added) > 0 {
			t.Errorf("%s holds the rows %v and those of %v; want %v, and one of each of %v", c.profile, own, added, want, ids)
		}
		if !server {
			continue
		}
		admit := func(comp boot.Composition) boot.Admission {
			return boot.AdmitWith(boot.WithLoader(comp), boot.GateInput{Entry: boot.EntryBoot, Mods: reg.Modules, Bindings: man.Bindings()}, nil)
		}
		a, b := admit(aiops), admit(both)
		if b.Refused() || len(b.Gate.Detached) > 0 || !reflect.DeepEqual(a.Required, b.Required) {
			t.Errorf("%s: refused %v, detached %v, and the required set is %+v, in aiops %+v", c.profile, b.Refused(), b.Gate.Detached, b.Required, a.Required)
		}
	}
}

// The other files of the image are those of the release, byte for byte.
func TestOnlyTheTwoBundlesDiffer(t *testing.T) {
	files := Shipped()
	var differ []string
	err := fs.WalkDir(files, ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && string(read(t, files, p)) != string(read(t, dist.Shipped(), p)) {
			differ = append(differ, p)
		}
		return err
	})
	if want := []string{"bundles/aiops-cli/bundle.yaml", "bundles/aiops-selfhost/bundle.yaml"}; err != nil || !slices.Equal(differ, want) {
		t.Errorf("the files %v differ from those of aiops, %v; want %v", differ, err, want)
	}
}

func read(t *testing.T, files fs.FS, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
