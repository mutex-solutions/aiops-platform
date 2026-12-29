// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// ReleaseManifest returns the signed manifest of the release of q as its first phase writes
// it, with the statements attested, by plugin id, in place of those of a run of the suites
// of every first-party plugin, which needs the stores of all of them; or that of the site of q.
func ReleaseManifest(ctx context.Context, q Request, attested map[string]string) ([]byte, error) {
	b := &build{q: q, recorded: map[string]string{}, from: map[string]string{}, progress: io.Discard}
	scratch, err := os.MkdirTemp("", "aiopsctl-build-")
	if b.scratch = scratch; err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	if err := b.inputs(ctx); err != nil {
		return nil, err
	}
	if b.goroot, err = Tree(q.ModCache, q.Cache, b.toolchainSum()); err != nil {
		return nil, err
	}
	b.g = Go{Bin: filepath.Join(b.goroot, "bin", "go"), Dir: scratch, Env: b.env(b.goroot)}
	if err := b.module(ctx); err != nil {
		return nil, err
	}
	unchecked, err := b.resolve(ctx)
	if err != nil {
		return nil, err
	}
	pkgs, gerr := b.graph(ctx, "./cmd/aiops")
	list, lerr := b.buildList(ctx)
	pins, _, verr := b.versions(ctx, list, unchecked)
	l, serr := ScanLicences(pkgs)
	if err := errors.Join(gerr, lerr, verr, serr); err != nil {
		return nil, err
	}
	return Manifest{Graph: pkgs, Licences: l.Modules, Pins: pins, Release: b.input, Site: b.site.Bindings, Contrib: b.contrib, Attested: attested}.Write()
}

// UpdateKeyGo is updateKeyGo.
func UpdateKeyGo(version string, key []byte) []byte { return updateKeyGo(version, key) }
