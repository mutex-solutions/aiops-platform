// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// View makes dir read as the home once files, by their path in it, are written: each directory on the path of
// one is a directory of the view, whose other entries are symbolic links into the home. dir is below the home, which
// every process that writes one can write, a container with no directory for temporary files too.
func View(home, dir string, files map[string][]byte) error {
	in := func(rel string) string { return filepath.Join(home, filepath.FromSlash(rel)) }
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return err
	}
	made := map[string]bool{}
	var open func(rel string) error
	open = func(rel string) error {
		at := filepath.Join(dir, filepath.FromSlash(rel))
		switch {
		case made[rel]:
			return nil
		case rel != ".":
			err := open(path.Dir(rel))
			if err == nil {
				err = os.Remove(at) // the link to the home's directory
			}
			if err == nil || errors.Is(err, fs.ErrNotExist) {
				err = os.Mkdir(at, 0o700)
			}
			if err != nil {
				return err
			}
		}
		made[rel] = true
		es, err := os.ReadDir(in(rel))
		for _, e := range es {
			if err == nil {
				err = os.Symlink(filepath.Join(in(rel), e.Name()), filepath.Join(at, e.Name()))
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		err = open(path.Dir(name))
		if err == nil {
			err = os.Remove(p)
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			err = os.WriteFile(p, data, 0o600)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
