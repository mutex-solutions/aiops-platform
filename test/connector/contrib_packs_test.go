// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// TestTheContribPacksReplayOnDSN takes each data pack of contrib/, a directory with a plugin.yaml and no go.mod,
// the way that a release takes it: check, pack, sign with the release key and verify.
func TestTheContribPacksReplayOnDSN(t *testing.T) {
	needsDatabase(t)
	manifests, err := filepath.Glob(filepath.Join(repo(), "contrib", "*", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	home, packs := newDesk(t).home, 0
	for _, m := range manifests {
		dir := filepath.Dir(m)
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			continue // code, which make contrib holds
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		packs++
		name := filepath.Base(dir)
		t.Run(name, func(t *testing.T) {
			release, err := loaded()
			if err != nil {
				t.Fatal(err)
			}
			d := &desk{T: t, work: t.TempDir(), home: home}
			layout := filepath.Join(d.work, "artifact")
			d.passes(d.checks(dir))
			d.does(dir, "plugin", "pack", "--out", layout)
			d.release = trusted.Release(t, release.signed)
			trusted.SignPack(t, layout)
			code, out, errOut := d.run(d.work, "plugin", "verify", layout)
			if code != 0 || !strings.Contains(errOut, "connector scenario: replay passed for contrib/"+name) {
				t.Errorf("verify: exit %d\n%s\n%s", code, out, errOut)
			}
		})
	}
	if packs == 0 {
		t.Error("contrib/ has no data pack")
	}
}
