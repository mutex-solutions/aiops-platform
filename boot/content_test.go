// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The content of a composition is that of the bundles that it has an enabled row of: the shipped files,
// those of the home in their place, and of a pack what install unpacked, as long as the lock names it.
func TestTheContentOfAComposition(t *testing.T) {
	home, digest := keptHome(t, nil)
	home["verified/"+strings.Replace(digest, ":", "-", 1)+"/record.yaml"] = &fstest.MapFile{Data: []byte("kind: artifact\ndigest: " + digest + "\nsigner: " + keyP256ID + "\nid: acme/connector-x\nversion: 0.1.0\nruntimes: []\n")}
	kept, err := ReadKept(home, "acme/connector-x", digest)
	if err != nil {
		t.Fatal(err)
	}
	home["bundles/base/rules/b.yaml"] = &fstest.MapFile{Data: []byte("of the home")}
	home["bundles/base/rules/link"] = &fstest.MapFile{Data: []byte("a"), Mode: fs.ModeSymlink}
	shipped := fstest.MapFS{"bundles/base/bundle.yaml": {Data: []byte("[]")}, "bundles/base/rules/a.yaml": {Data: []byte("a")}, "bundles/base/rules/b.yaml": {Data: []byte("b")},
		"bundles/bare/bundle.yaml": {Data: []byte("[]")}, "bundles/other/runbooks/x.md": {Data: []byte("x")}, "bundles/off/runbooks/y.md": {Data: []byte("y")}}
	row := func(bundle string, enabled bool) ComposedRow {
		return ComposedRow{Row: Row{ID: bundle, Enabled: enabled}, Provenance: Provenance{Fields: []FieldOrigin{{Origin: Origin{Layer: 1, Source: "bundle:" + bundle}}, {Origin: Origin{Layer: 3, Source: "site"}}}}}
	}
	c := Composition{Rows: []ComposedRow{row("base", true), row("bare", true), row("off", false), row("acme/connector-x", true)},
		Locks: []LockDigest{{Name: "acme/connector-x", Digest: digest}, {Name: "content/acme/connector-x", Digest: kept.Content}}}
	read := func(home fs.FS) (names []string, all []launch.Carried) {
		p := &profileContext{profile: "p", src: Sources{Home: home, Bundles: overlay{home, shipped}}, committed: c}
		p.box = &toolbox{p: p, shipped: shipped}
		all = p.content()
		for _, x := range all {
			for _, f := range slices.Sorted(maps.Keys(x.Files)) {
				names = append(names, x.Owner+"/"+f+"="+strings.TrimSpace(string(x.Files[f])))
			}
		}
		return names, all
	}
	names, all := read(home)
	if len(all) != 2 || all[0].Owner != "acme/connector-x" || all[0].Err != nil || len(all[0].Files) != 4 || string(all[0].Files["b.txt"]) != string(home["content/acme/connector-x/b.txt"].Data) {
		t.Errorf("the content is %+v; want that of the pack with its four files first", all)
	}
	if got, want := names[4:], []string{"base/rules/a.yaml=a", "base/rules/b.yaml=of the home"}; !slices.Equal(got, want) {
		t.Errorf("the content of the bundle is %q, want %q", got, want)
	}
	changed := cloneFS(home)
	changed["content/acme/connector-x/b.txt"] = &fstest.MapFile{Data: []byte("changed")}
	if _, all := read(changed); all[0].Err == nil || all[0].Files != nil {
		t.Errorf("the content of a pack whose files changed is %+v, want an error", all[0])
	}
	if _, all := read(failOpen{home, "bundles/base/rules/b.yaml"}); !errors.Is(all[1].Err, fs.ErrPermission) || all[1].Files != nil {
		t.Errorf("a file that cannot be read gives %+v", all[1])
	}
}

// The catalog of a process has it.
func TestTheCatalogHasTheContent(t *testing.T) {
	b := newBox(t)
	b.files["bundles/b/runbooks/a.md"] = &fstest.MapFile{Data: []byte("# A")}
	b.start(t, nil)
	b.l.mu.Lock()
	defer b.l.mu.Unlock()
	if got := b.l.cat.Content(); len(got) != 1 || got[0].Err != nil || string(got[0].Files["runbooks/a.md"]) != "# A" || len(got[0].Files) != 1 {
		t.Errorf("Content = %+v", got)
	}
}
