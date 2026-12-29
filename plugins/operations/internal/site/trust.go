// SPDX-License-Identifier: Apache-2.0

package site

import (
	"context"
	"io/fs"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func trustOf(ctx context.Context, box launch.Toolbox, r def.SiteRequest, home fs.FS) (def.SiteTrust, error) {
	t, err := trust.ReadHome(r.Home, r.Trust)
	if err != nil {
		return def.SiteTrust{}, err
	}
	release, err := box.Release(ctx, "")
	if err != nil {
		return def.SiteTrust{}, err
	}
	var key string
	if len(release.Key) != 0 {
		if _, key, err = signing.LoadPublicKey(release.Key); err != nil {
			return def.SiteTrust{}, err
		}
	}
	out := def.SiteTrust{File: r.Trust, ReleaseKey: key, Release: key != "" && (t.Dists == nil || slices.Contains(t.Dists, def.Release)),
		Signers: []def.SiteSigner{}, Indexes: []def.SiteIndex{}, AllowUnsigned: list(t.Allow), Additions: t.Additions, Confirmers: list(t.Confirmers)}
	for _, s := range t.Signers {
		out.Signers = append(out.Signers, def.SiteSigner{KeyID: s.KeyID, IDs: list(s.IDs), Runtimes: list(s.Runtimes), Signed: list(s.Signed)})
	}
	for _, x := range t.Indexes {
		y := def.SiteIndex{Name: x.Name, URL: x.URL, KeyID: x.Key.ID, IDs: list(x.IDs), RequireAttestations: list(x.Types)}
		y.Serial, y.Expires, y.Read = document(home, x.Name)
		out.Indexes = append(out.Indexes, y)
	}
	return out, nil
}

func document(home fs.FS, name string) (uint64, time.Time, time.Time) {
	file := "index/" + name + ".json"
	b, err := fs.ReadFile(home, file)
	if err == nil {
		// The page also names a document that has expired; this read never uses it to install.
		d, err := index.Read(b, name, time.Time{}, 0)
		if err == nil {
			if info, err := fs.Stat(home, file); err == nil {
				return d.Serial, d.Expires, info.ModTime().UTC()
			}
		}
	}
	return 0, time.Time{}, time.Time{}
}
