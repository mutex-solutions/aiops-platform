// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"errors"
	"io/fs"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// content is Catalog.Content: what the bundles of the committed composition carry beside their rows
// (07-c4-plugin-sdk.md section 7.1). A file of the home wins over the shipped one of the same path, as
// a bundle does. What install unpacked of an artifact is read once its kept files are those that the
// composition pins (ReadKept), so no tree that differs from the lock is served. A bundle with no enabled
// row gives nothing: an operator who enables no row of a pack has not taken its texts either.
func (p *profileContext) content() (out []launch.Carried) {
	p.mu.Lock()
	c := p.committed
	p.mu.Unlock()
	owners := map[string]bool{}
	for _, r := range c.Rows {
		for _, f := range r.Provenance.Fields {
			if name, ok := strings.CutPrefix(f.Origin.Source, "bundle:"); ok && r.Enabled {
				owners[name] = true
			}
		}
	}
	for _, name := range sortedKeys2(owners) {
		x := launch.Carried{Owner: name}
		if !strings.Contains(name, "/") {
			x.Files, x.Err = carried("bundles/"+name, p.box.shipped, orNone(p.src.Bundles))
			delete(x.Files, "bundle.yaml")
		} else if a := installedArtifact(p.src.Home, p.profile, name, pinnedLock(c.Locks), nil); a.Err != nil {
			x.Err = a.Err
		} else {
			x.Files, x.Err = carried("content/"+name, p.src.Home)
		}
		if x.Err != nil || len(x.Files) > 0 {
			out = append(out, x)
		}
	}
	return out
}

// carried returns the regular files under dir by their path in it, those of a later file system in
// place of those of an earlier one.
func carried(dir string, from ...fs.FS) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, f := range from {
		err := fs.WalkDir(f, dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			b, err := readFile(File{FS: f, Path: name})
			out[strings.TrimPrefix(name, dir+"/")] = b
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}
